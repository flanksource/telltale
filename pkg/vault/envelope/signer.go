package envelope

import (
	"crypto/ecdh"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/vault/threshold"
)

// SignerSuite names the algorithms of an envelope whose shares sign, and never open
// anything.
const SignerSuite = "rsa-circl-tss-pkcs1v15-sha256/hpke-p256-sha256-aes256gcm"

const signInfo = "telltale vault partial signature v1"

// Signs reports whether holders sign with their shares, so that nobody can rebuild
// the key.
func (e *Envelope) Signs() bool { return e.Suite == SignerSuite }

// SealKey splits an RSA key between the members of the one group, for shares that only
// sign. The envelope has its public half, and nothing that the shares could open.
func SealKey(header Header, groups []Group, key *rsa.PrivateKey) (*Envelope, error) {
	if err := check(groups); err != nil {
		return nil, err
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	e := &Envelope{Header: header, Suite: SignerSuite, PublicKey: public}
	if len(groups) != 1 {
		return nil, fmt.Errorf("a key that holders sign with takes one group of them, and not %d", len(groups))
	}
	g := groups[0]
	sealed := SealedGroup{Name: g.Name, Need: g.Need}
	for j, m := range g.Members {
		sealed.Shares = append(sealed.Shares, SealedShare{Holder: m.Name, Index: uint64(j + 1)})
	}
	e.Groups = []SealedGroup{sealed}
	shares, err := threshold.Split(key, e.quorum())
	if err != nil {
		return nil, err
	}
	for j, m := range g.Members {
		if err := e.sealShare(0, j, m, shares[j]); err != nil {
			return nil, err
		}
		clear(shares[j])
	}
	return e, nil
}

// quorum is the one group as package threshold counts it.
func (e *Envelope) quorum() threshold.Quorum {
	return threshold.Quorum{Need: e.Groups[0].Need, Members: len(e.Groups[0].Shares)}
}

// Public is the public half of the key whose shares these are.
func (e *Envelope) Public() (*rsa.PublicKey, error) {
	if !e.Signs() {
		return nil, fmt.Errorf("the shares of %s do not sign", e.Secret)
	}
	if len(e.Groups) != 1 {
		return nil, fmt.Errorf("%s is split between %d groups, and shares that sign are of one", e.Secret, len(e.Groups))
	}
	parsed, err := x509.ParsePKIXPublicKey(e.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("the public key of %s: %w", e.Secret, err)
	}
	public, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("the public key of %s is a %T, not an RSA one", e.Secret, parsed)
	}
	return public, threshold.CheckKey(public)
}

// Sign signs digests with the share of holder, and seals what that gives to executor
// for request alone. The share itself stays here. It was sealed together with the
// public key, so it does not open beside another.
func (e *Envelope) Sign(holder string, key ecdh.KeyExchanger, executor, request []byte, digests [][sha256.Size]byte) (*Released, error) {
	public, err := e.Public()
	if err != nil {
		return nil, err
	}
	_, sealed := e.find(holder)
	if sealed == nil {
		return nil, fmt.Errorf("%s holds no share of %s", holder, e.Secret)
	}
	info, err := e.info(shareInfo, holder, nil)
	if err != nil {
		return nil, err
	}
	share, err := OpenWith(key, info, sealed.Sealed)
	if err != nil {
		return nil, fmt.Errorf("the share of %s cannot be opened: %w", holder, err)
	}
	defer clear(share)
	parts := map[string][]byte{}
	for _, digest := range digests {
		if parts[hex.EncodeToString(digest[:])], err = threshold.Sign(public, share, digest); err != nil {
			return nil, fmt.Errorf("the share of %s: %w", holder, err)
		}
	}
	text, err := json.Marshal(parts)
	if err != nil {
		return nil, err
	}
	if info, err = e.info(signInfo, holder, request); err != nil {
		return nil, err
	}
	released := &Released{Holder: holder}
	if released.Sealed, err = SealTo(executor, info, text); err != nil {
		return nil, fmt.Errorf("the executor's key: %w", err)
	}
	return released, nil
}

// Signing is what several holders signed for one request.
type Signing struct {
	envelope *Envelope
	public   *rsa.PublicKey
	given    []signed
}

type signed struct {
	holder string
	index  int
	parts  map[string][]byte
}

// Signing opens what holders gave to an executor.
func (e *Envelope) Signing(executor ecdh.KeyExchanger, request []byte, released []Released) (*Signing, error) {
	public, err := e.Public()
	if err != nil {
		return nil, err
	}
	s := &Signing{envelope: e, public: public}
	for _, r := range released {
		_, share := e.find(r.Holder)
		if share == nil {
			return nil, fmt.Errorf("%s holds no share of %s", r.Holder, e.Secret)
		}
		info, err := e.info(signInfo, r.Holder, request)
		if err != nil {
			return nil, err
		}
		text, err := OpenWith(executor, info, r.Sealed)
		if err != nil {
			return nil, fmt.Errorf("what %s signed cannot be opened: %w", r.Holder, err)
		}
		given := signed{holder: r.Holder, index: int(share.Index)}
		if err := json.Unmarshal(text, &given.parts); err != nil {
			return nil, fmt.Errorf("what %s signed cannot be read: %w", r.Holder, err)
		}
		s.given = append(s.given, given)
	}
	return s, nil
}

// Has reports whether every one of the holders signed a digest.
func (s *Signing) Has(digest [sha256.Size]byte) bool {
	return !slices.ContainsFunc(s.given, func(g signed) bool { return g.parts[hex.EncodeToString(digest[:])] == nil })
}

// Signature is the RS256 signature of a digest that all of them signed. The key is
// not rebuilt for it.
func (s *Signing) Signature(digest [sha256.Size]byte) ([]byte, error) {
	if !s.Has(digest) {
		return nil, errors.New("not every holder signed that")
	}
	var partials []threshold.Partial
	var holders []string
	for _, g := range s.given {
		partials = append(partials, threshold.Partial{Index: g.index, Value: g.parts[hex.EncodeToString(digest[:])]})
		holders = append(holders, g.holder)
	}
	signature, err := threshold.Combine(s.public, s.envelope.quorum(), partials, digest)
	if err != nil {
		return nil, fmt.Errorf("what %s signed: %w", strings.Join(holders, ", "), err)
	}
	return signature, nil
}
