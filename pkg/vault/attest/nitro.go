// Package attest verifies what a platform's hardware says of a vault or a
// device: AWS Nitro documents, AWS identity tokens and Apple's App Attest.
package attest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha512"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/fxamacker/cbor/v2"
)

// The roots of real hardware. Only a test ledger accepts others.
var (
	//go:embed roots/nitro.pem
	nitroRoot []byte
	//go:embed roots/app-attest.pem
	appleRoot []byte
)

// Roots are the authorities that attestations have to come from.
type Roots struct {
	Nitro *x509.CertPool
	Apple *x509.CertPool
}

// RealRoots are those of AWS and Apple.
func RealRoots() Roots {
	return Roots{Nitro: pool(nitroRoot), Apple: pool(appleRoot)}
}

func pool(certificate []byte) *x509.CertPool {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certificate) {
		panic("attest: an embedded root is not a certificate")
	}
	return roots
}

// Document is what the Nitro hypervisor says of an instance or an enclave.
type Document struct {
	ModuleID string
	At       time.Time
	// PCRs are its measurements in hexadecimal by register number.
	PCRs map[string]string
	// Enclave tells an enclave from an instance with NitroTPM, whose registers
	// mean different things.
	Enclave   bool
	PublicKey []byte
	UserData  []byte
	Nonce     []byte
}

// Instance is the EC2 instance that the document is of.
func (d *Document) Instance() string {
	id := strings.TrimPrefix(d.ModuleID, "i-")
	id, _, _ = strings.Cut(id, "-")
	return "i-" + id
}

type coseSign1 struct {
	_           struct{} `cbor:",toarray"`
	Protected   []byte
	Unprotected map[any]any
	Payload     []byte
	Signature   []byte
}

type nitroPayload struct {
	ModuleID     string         `cbor:"module_id"`
	Timestamp    uint64         `cbor:"timestamp"`
	Digest       string         `cbor:"digest"`
	EnclavePCRs  map[int][]byte `cbor:"pcrs"`
	NitroTPMPCRs map[int][]byte `cbor:"nitrotpm_pcrs"`
	Certificate  []byte         `cbor:"certificate"`
	CABundle     [][]byte       `cbor:"cabundle"`
	PublicKey    []byte         `cbor:"public_key"`
	UserData     []byte         `cbor:"user_data"`
	Nonce        []byte         `cbor:"nonce"`
}

// strict refuses a map that has a key twice, which two readers could take
// differently.
var strict = func() cbor.DecMode {
	mode, err := cbor.DecOptions{DupMapKey: cbor.DupMapKeyEnforcedAPF, MaxNestedLevels: 8}.DecMode()
	if err != nil {
		panic(err)
	}
	return mode
}()

// Window is when a document must have been made.
type Window struct{ From, To time.Time }

// Recent is a window that ends now, with some tolerance for clocks.
func Recent(now time.Time, age time.Duration) Window {
	return Window{From: now.Add(-age), To: now.Add(time.Minute)}
}

// Nitro verifies a document of a Nitro enclave or of NitroTPM.
func Nitro(raw []byte, roots *x509.CertPool, window Window) (*Document, error) {
	const tag = 0xd2 // COSE_Sign1, which may be left out.
	var signed coseSign1
	if err := strict.Unmarshal(bytes.TrimPrefix(raw, []byte{tag}), &signed); err != nil {
		return nil, fmt.Errorf("the attestation document: %w", err)
	}
	var header map[int]int
	if err := strict.Unmarshal(signed.Protected, &header); err != nil || len(header) != 1 || header[1] != -35 {
		return nil, errors.New("the attestation document is not signed with ES384")
	}
	var payload nitroPayload
	if err := strict.Unmarshal(signed.Payload, &payload); err != nil {
		return nil, fmt.Errorf("the attestation document: %w", err)
	}
	at := time.UnixMilli(int64(payload.Timestamp)).UTC()
	if at.Before(window.From) || at.After(window.To) {
		return nil, fmt.Errorf("the attestation document is of %s, not between %s and %s", at.Format(time.RFC3339), window.From.UTC().Format(time.RFC3339), window.To.UTC().Format(time.RFC3339))
	}
	key, err := payload.signer(roots, at)
	if err != nil {
		return nil, err
	}
	if !verifyCOSE(key, signed) {
		return nil, errors.New("the signature of the attestation document is wrong")
	}
	return payload.document(at)
}

func (p *nitroPayload) signer(roots *x509.CertPool, at time.Time) (*ecdsa.PublicKey, error) {
	leaf, err := x509.ParseCertificate(p.Certificate)
	if err != nil {
		return nil, fmt.Errorf("the certificate of the attestation document: %w", err)
	}
	intermediates := x509.NewCertPool()
	for i, der := range p.CABundle {
		certificate, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("certificate %d of the attestation document: %w", i, err)
		}
		// The first is the root, which counts only if we trust it already.
		if i > 0 {
			intermediates.AddCert(certificate)
		}
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return nil, fmt.Errorf("the attestation document is not from a trusted Nitro root: %w", err)
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve.Params().BitSize != 384 {
		return nil, errors.New("the attestation document is not signed with a P-384 key")
	}
	return key, nil
}

func verifyCOSE(key *ecdsa.PublicKey, signed coseSign1) bool {
	if len(signed.Signature) != 96 {
		return false
	}
	text, err := SignatureText(signed.Protected, signed.Payload)
	if err != nil {
		return false
	}
	sum := sha512.Sum384(text)
	return ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(signed.Signature[:48]), new(big.Int).SetBytes(signed.Signature[48:]))
}

// SignatureText is what a COSE_Sign1 signature covers.
func SignatureText(protected, payload []byte) ([]byte, error) {
	return cbor.Marshal([]any{"Signature1", protected, []byte{}, payload})
}

func (p *nitroPayload) document(at time.Time) (*Document, error) {
	d := &Document{ModuleID: p.ModuleID, At: at, PCRs: map[string]string{}, Enclave: len(p.EnclavePCRs) > 0, PublicKey: p.PublicKey, UserData: p.UserData, Nonce: p.Nonce}
	if p.Digest != "SHA384" || (len(p.EnclavePCRs) > 0) == (len(p.NitroTPMPCRs) > 0) {
		return nil, errors.New("the attestation document has no SHA384 measurements of one kind")
	}
	kind := "-tpm"
	registers := p.NitroTPMPCRs
	if d.Enclave {
		kind, registers = "-enc", p.EnclavePCRs
	}
	if !strings.HasPrefix(p.ModuleID, "i-") || !strings.Contains(p.ModuleID, kind) {
		return nil, fmt.Errorf("the attestation document is of module %q, which does not match its measurements", p.ModuleID)
	}
	for index, value := range registers {
		if len(value) != 48 {
			return nil, fmt.Errorf("PCR %d of the attestation document has %d bytes", index, len(value))
		}
		d.PCRs[fmt.Sprint(index)] = hex.EncodeToString(value)
	}
	return d, nil
}

// Matches reports whether the document has all of a release's measurements.
// PCR 0 is of an enclave's image, and any other set is of an instance.
func (d *Document) Matches(pcrs map[string]string) bool {
	if len(pcrs) == 0 || (pcrs["0"] != "") != d.Enclave {
		return false
	}
	for index, want := range pcrs {
		if got := d.PCRs[index]; got == "" || !strings.EqualFold(got, want) {
			return false
		}
	}
	return true
}
