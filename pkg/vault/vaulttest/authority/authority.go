// Package authority stands in for the roots of AWS Nitro and Apple's App
// Attest in tests. It issues evidence in the real formats, which only a test
// ledger accepts.
package authority

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/flanksource/telltale/pkg/vault/attest"
)

// Authority is a root and one intermediate.
type Authority struct {
	root, middle       *x509.Certificate
	rootKey, middleKey *ecdsa.PrivateKey
}

// New makes an authority that is valid for a long time around now.
func New(name string) (*Authority, error) {
	a := &Authority{}
	var err error
	template := func(suffix string) *x509.Certificate {
		return &x509.Certificate{
			SerialNumber: serial(), Subject: pkix.Name{CommonName: name + " " + suffix}, IsCA: true, BasicConstraintsValid: true,
			NotBefore: time.Now().AddDate(-5, 0, 0), NotAfter: time.Now().AddDate(10, 0, 0), KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		}
	}
	if a.rootKey, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader); err != nil {
		return nil, err
	}
	if a.middleKey, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader); err != nil {
		return nil, err
	}
	root := template("root")
	if a.root, err = issue(root, root, &a.rootKey.PublicKey, a.rootKey); err != nil {
		return nil, err
	}
	a.middle, err = issue(template("intermediate"), a.root, &a.middleKey.PublicKey, a.rootKey)
	return a, err
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 100))
	return n
}

func issue(template, parent *x509.Certificate, public *ecdsa.PublicKey, key *ecdsa.PrivateKey) (*x509.Certificate, error) {
	der, err := x509.CreateCertificate(rand.Reader, template, parent, public, key)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// PEM is the root certificate.
func (a *Authority) PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.root.Raw})
}

// Pool trusts the root.
func (a *Authority) Pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(a.root)
	return pool
}

// Leaf issues a short-lived certificate and its key.
func (a *Authority) Leaf(template x509.Certificate, curve elliptic.Curve, at time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	certificate, err := a.certify(template, &key.PublicKey, at)
	return certificate, key, err
}

func (a *Authority) certify(template x509.Certificate, key *ecdsa.PublicKey, at time.Time) (*x509.Certificate, error) {
	template.SerialNumber, template.NotBefore, template.NotAfter = serial(), at.Add(-time.Hour), at.Add(3*time.Hour)
	template.KeyUsage = x509.KeyUsageDigitalSignature
	return issue(&template, a.middle, key, a.middleKey)
}

// Chain is the certificates below the root, from it down.
func (a *Authority) Chain() [][]byte { return [][]byte{a.root.Raw, a.middle.Raw} }

// Nitro issues what the hypervisor would for a document.
func (a *Authority) Nitro(d attest.Document) ([]byte, error) {
	leaf, key, err := a.Leaf(x509.Certificate{Subject: pkix.Name{CommonName: d.ModuleID}}, elliptic.P384(), d.At)
	if err != nil {
		return nil, err
	}
	registers := map[int][]byte{}
	for index, value := range d.PCRs {
		number, err := strconv.Atoi(index)
		if err != nil {
			return nil, err
		}
		if registers[number], err = hex.DecodeString(value); err != nil {
			return nil, err
		}
	}
	name := "nitrotpm_pcrs"
	if d.Enclave {
		name = "pcrs"
	}
	payload, err := cbor.Marshal(map[string]any{
		"module_id": d.ModuleID, "timestamp": uint64(d.At.UnixMilli()), "digest": "SHA384", name: registers,
		"certificate": leaf.Raw, "cabundle": a.Chain(), "public_key": d.PublicKey, "user_data": d.UserData, "nonce": d.Nonce,
	})
	if err != nil {
		return nil, err
	}
	protected, err := cbor.Marshal(map[int]int{1: -35})
	if err != nil {
		return nil, err
	}
	text, err := attest.SignatureText(protected, payload)
	if err != nil {
		return nil, err
	}
	sum := sha512.Sum384(text)
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return nil, err
	}
	signature := make([]byte, 96)
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	return cbor.Marshal(cbor.Tag{Number: 18, Content: []any{protected, map[any]any{}, payload, signature}})
}

// App is what a device attests to in Apple's format.
type App struct {
	ID             string
	ClientDataHash []byte
	Mac            bool
	// Category is how the app was distributed. The App Store is 4. Without one, the evidence
	// is as before iOS 27, which says nothing of it.
	Category uint32
	At       time.Time
}

// fullSecurity is what Apple documents for a Mac with everything on.
const fullSecurity = "MEAMAjExMDowCQwCb2uhAwEB/zAJDAJvYaEDAQH/MAsMBG9kZWyhAwEB/zAVDARvc2duoAYMBHJzZWMwBaYDAgEB"

// Apple issues what App Attest would.
func (a *Authority) Apple(app App) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	point, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	id, name := sha256.Sum256(point), sha256.Sum256([]byte(app.ID))
	public, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	if err != nil {
		return nil, err
	}
	var extensions []byte
	if app.Category != 0 {
		if extensions, err = cbor.Marshal(map[string]any{"apple_bundle_version_01": "1.0", "apple_validation_category_01": binary.LittleEndian.AppendUint32(nil, app.Category)}); err != nil {
			return nil, err
		}
	}
	data := slices.Concat(name[:], []byte{0x40, 0, 0, 0, 0}, []byte("appattest\x00\x00\x00\x00\x00\x00\x00"), []byte{0, 32}, id[:], public, extensions)
	nonce := sha256.Sum256(append(slices.Clone(data), app.ClientDataHash...))
	leaf := x509.Certificate{Subject: pkix.Name{CommonName: hex.EncodeToString(id[:])}, ExtraExtensions: []pkix.Extension{appleExtension(2, 1, nonce[:])}}
	if app.Mac {
		acl, err := base64.StdEncoding.DecodeString(fullSecurity)
		if err != nil {
			return nil, err
		}
		leaf.ExtraExtensions = append(leaf.ExtraExtensions, appleExtension(6, 3, acl))
	}
	certificate, err := a.certify(leaf, &key.PublicKey, app.At)
	if err != nil {
		return nil, err
	}
	return cbor.Marshal(map[string]any{
		"fmt": "apple-appattest", "attStmt": map[string]any{"x5c": [][]byte{certificate.Raw, a.middle.Raw}, "receipt": []byte{}}, "authData": data,
	})
}

func appleExtension(last, tag int, value []byte) pkix.Extension {
	inner := encode(0x30, encode(byte(0xa0|tag), encode(asn1.TagOctetString, value)))
	return pkix.Extension{Id: asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 8, last}, Value: inner}
}

func encode(tag byte, content ...[]byte) []byte {
	body := slices.Concat(content...)
	header := []byte{tag}
	switch n := len(body); {
	case n < 0x80:
		header = append(header, byte(n))
	case n < 0x100:
		header = append(header, 0x81, byte(n))
	default:
		header = append(header, 0x82, byte(n>>8), byte(n))
	}
	return append(header, body...)
}

// indefinite is encode without a length, as KMS writes.
func indefinite(tag byte, content ...[]byte) []byte {
	return slices.Concat([]byte{tag, 0x80}, slices.Concat(content...), []byte{0, 0})
}

// CMS encrypts plaintext as KMS does for an attested caller.
func CMS(plaintext []byte, key *rsa.PublicKey) ([]byte, error) {
	secret, iv := make([]byte, 32), make([]byte, aes.BlockSize)
	_, _ = rand.Read(secret)
	_, _ = rand.Read(iv)
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	padding := aes.BlockSize - len(plaintext)%aes.BlockSize
	content := append(slices.Clone(plaintext), slices.Repeat([]byte{byte(padding)}, padding)...)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(content, content)
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, key, secret, nil)
	if err != nil {
		return nil, err
	}
	object := func(id ...int) []byte {
		encoded, err := asn1.Marshal(asn1.ObjectIdentifier(id))
		if err != nil {
			panic(fmt.Sprintf("authority: %v", err))
		}
		return encoded
	}
	version := []byte{asn1.TagInteger, 1, 2}
	recipient := encode(0x30, version, encode(0x80, make([]byte, 32)), encode(0x30, object(1, 2, 840, 113549, 1, 1, 7)), encode(asn1.TagOctetString, wrapped))
	return indefinite(0x30, object(1, 2, 840, 113549, 1, 7, 3), indefinite(0xa0, indefinite(0x30, version, encode(0x31, recipient),
		indefinite(0x30, object(1, 2, 840, 113549, 1, 7, 1), encode(0x30, object(2, 16, 840, 1, 101, 3, 4, 1, 42), encode(asn1.TagOctetString, iv)),
			indefinite(0xa0, encode(asn1.TagOctetString, content[:len(content)/2]), encode(asn1.TagOctetString, content[len(content)/2:])))))), nil
}
