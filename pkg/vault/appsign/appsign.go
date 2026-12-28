// Package appsign signs a Mac app with a key that only a vault has: it gives the vault
// the digests to sign, and puts the signatures in the app.
package appsign

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"howett.net/plist"

	"github.com/flanksource/telltale/pkg/vault/operation/sign"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

const resourcesFile = "_CodeSignature/CodeResources"

// Request is what has to be kept until the vault gave its signatures: with another time
// or certificate, they would not be of the same app.
type Request struct {
	SignedAt     time.Time `json:"signedAt"`
	Certificates string    `json:"certificates"`
	// Digests is the list for sign-batch, as shasum -a 256 prints one.
	Digests string `json:"digests"`
}

// Stamp gives the token of a server that a signature was made by now.
type Stamp func(ctx context.Context, signature []byte) ([]byte, error)

// Prepare finds what has to be signed in an app that has an ad hoc signature, and does
// not change it. The certificates are PEM: a Developer ID first, and then each that
// issued the one before.
func Prepare(app string, certificates []byte, at time.Time) (*Request, error) {
	r := &Request{SignedAt: at.UTC().Truncate(time.Second), Certificates: string(certificates)}
	var list strings.Builder
	_, err := r.sign(app, func(name string, digest [sha256.Size]byte) ([]byte, []byte, error) {
		_, err := fmt.Fprintf(&list, "%x  %s\n", digest, name)
		return nil, nil, err
	})
	if err != nil {
		return nil, err
	}
	r.Digests = list.String()
	if _, err := policy.ParseDigests(r.Digests); err != nil {
		return nil, err
	}
	return r, nil
}

// Finish puts the signatures of the vault in the app. It changes nothing unless all of
// them are right, and are of the app as it is now. Without a stamp, the signatures end
// with the certificate, and Apple does not notarize the app.
func (r *Request) Finish(ctx context.Context, app string, signed *sign.Signatures, stamp Stamp) error {
	chain, err := readChain([]byte(r.Certificates), r.SignedAt)
	if err != nil {
		return err
	}
	given := map[string]sign.Named{}
	for _, s := range signed.Signatures {
		given[s.Name] = s
	}
	check := func(name string, digest [sha256.Size]byte) (signature, timestamp []byte, err error) {
		s, ok := given[name]
		if !ok {
			return nil, nil, errors.New("there is no signature")
		}
		if s.SHA256 != hex.EncodeToString(digest[:]) {
			return nil, nil, errors.New("it changed after it was prepared")
		}
		if err := rsa.VerifyPKCS1v15(chain[0].PublicKey.(*rsa.PublicKey), crypto.SHA256, digest[:], s.Signature); err != nil {
			return nil, nil, errors.New("the signature is not by the key of the certificate")
		}
		return s.Signature, nil, nil
	}
	checked := 0
	files, err := r.sign(app, func(name string, digest [sha256.Size]byte) ([]byte, []byte, error) {
		checked++
		return check(name, digest)
	})
	if err != nil {
		return err
	}
	if checked != len(signed.Signatures) {
		return fmt.Errorf("there are %d signatures, and the app has %d to sign", len(signed.Signatures), checked)
	}
	if stamp != nil {
		// Only now, so that no server is asked about signatures that are wrong.
		files, err = r.sign(app, func(name string, digest [sha256.Size]byte) ([]byte, []byte, error) {
			signature, _, err := check(name, digest)
			if err != nil {
				return nil, nil, err
			}
			token, err := stamp(ctx, signature)
			return signature, token, err
		})
		if err != nil {
			return err
		}
	}
	return replace(app, files)
}

// signer gives the signature of a digest, and its timestamp if it has one.
type signer func(name string, digest [sha256.Size]byte) (signature, timestamp []byte, err error)

// file is one to replace in the app.
type file struct {
	name string
	data []byte
}

// sign gives the files of the app that signatures are in, in the order to write them.
// The hash of a program does not depend on its signature, so what has to be signed is
// the same before there is any.
func (r *Request) sign(app string, by signer) ([]file, error) {
	chain, err := readChain([]byte(r.Certificates), r.SignedAt)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Join(app, "Contents"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.ReadFile("Info.plist")
	if err != nil {
		return nil, err
	}
	var bundle struct {
		Executable string `plist:"CFBundleExecutable"`
	}
	if _, err := plist.Unmarshal(info, &bundle); err != nil || bundle.Executable == "" {
		return nil, errors.Join(errors.New("there is no CFBundleExecutable in Info.plist"), err)
	}
	with := func(name string, codeDirectory []byte) ([]byte, error) {
		attributes, err := signedAttributes(codeDirectory, r.SignedAt)
		if err != nil {
			return nil, err
		}
		signature, timestamp, err := by(name, sha256.Sum256(attributes))
		if err != nil {
			return nil, err
		}
		return detached(chain, attributes, signature, timestamp)
	}
	files, resources, err := signNested(root, chain, with)
	if err != nil {
		return nil, err
	}
	main := program{name: "MacOS/" + bundle.Executable, info: info, resources: resources}
	if main.data, err = root.ReadFile(main.name); err != nil {
		return nil, err
	}
	signed, _, err := main.sign(chain, with)
	if err != nil {
		return nil, err
	}
	return append(files, file{resourcesFile, resources}, file{main.name, signed}), nil
}

// signNested signs the other programs, and gives the list of what the app has with
// their new identities. The rest of that list is what codesign made.
func signNested(root *os.Root, chain []*x509.Certificate, with embed) (files []file, resources []byte, err error) {
	data, err := root.ReadFile(resourcesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, errors.New("the app has no signature: sign it ad hoc first, with codesign --sign -")
	}
	if err != nil {
		return nil, nil, err
	}
	var list map[string]any
	if _, err := plist.Unmarshal(data, &list); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", resourcesFile, err)
	}
	entries, ok := list["files2"].(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("%s has no files2", resourcesFile)
	}
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		entry, ok := entries[name].(map[string]any)
		if !ok || entry["cdhash"] == nil {
			continue
		}
		about, err := root.Lstat(name)
		if err != nil {
			return nil, nil, err
		}
		if !about.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("%s is not a file: an app with a framework or another app in it cannot be signed yet", name)
		}
		nested := program{name: name}
		if nested.data, err = root.ReadFile(name); err != nil {
			return nil, nil, err
		}
		signed, found, err := nested.sign(chain, with)
		if err != nil {
			return nil, nil, err
		}
		entry["cdhash"], entry["requirement"] = found.cdHash, found.requirement
		files = append(files, file{name, signed})
	}
	resources, err = plist.MarshalIndent(list, plist.XMLFormat, "\t")
	return files, resources, err
}

// replace writes new files over those of the app. macOS remembers the signature of a
// file that ran, so each is a new one.
func replace(app string, files []file) error {
	root, err := os.OpenRoot(filepath.Join(app, "Contents"))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	const suffix = ".signed"
	for _, f := range files {
		about, err := root.Stat(f.name)
		if err != nil {
			return err
		}
		if err := root.WriteFile(f.name+suffix, f.data, about.Mode().Perm()); err != nil {
			return errors.Join(err, root.Remove(f.name+suffix))
		}
	}
	for _, f := range files {
		if err := root.Rename(f.name+suffix, f.name); err != nil {
			return err
		}
	}
	return nil
}
