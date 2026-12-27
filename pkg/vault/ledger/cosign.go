package ledger

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/sumdb/note"
	"golang.org/x/mod/sumdb/tlog"
)

// The types of keys that cosign, of which the first is that of an Ed25519 key in
// C2SP's tlog-cosignature. The other is for keys that it has no type for.
const (
	cosignature = 0x04
	ownType     = 0xff
)

// ownKind says which of those a P-256 key of a vault is.
const ownKind = "telltale-vault-p256-cosignature/v1"

// NewSeed is a random seed for a key.
func NewSeed() []byte {
	seed := make([]byte, ed25519.SeedSize)
	_, _ = rand.Read(seed)
	return seed
}

// Cosigner signs checkpoints with the time at which it did: as the ledger
// itself, or as a witness.
type Cosigner struct {
	name string
	hash uint32
	sign func(message []byte) ([]byte, error)
	now  func() time.Time
}

// NewCosigner makes a witness's signer from the key that it signs its statements
// with. No signature for one of these counts as the other.
func NewCosigner(name string, key crypto.Signer, now func() time.Time) (*Cosigner, error) {
	public, ok := key.Public().(*ecdsa.PublicKey)
	if !ok || public.Curve != elliptic.P256() {
		return nil, fmt.Errorf("witness %s needs a P-256 key, not a %T", name, key.Public())
	}
	point, err := public.Bytes()
	if err != nil {
		return nil, err
	}
	if err := (WitnessKey{Name: name, Point: point}).validate(); err != nil {
		return nil, err
	}
	return &Cosigner{name: name, hash: WitnessKey{Name: name, Point: point}.hash(), now: now, sign: func(message []byte) ([]byte, error) {
		return key.Sign(rand.Reader, witnessHash(message), crypto.SHA256)
	}}, nil
}

// newClock has a ledger date its own checkpoints.
func newClock(origin string, seed []byte, now func() time.Time) *Cosigner {
	key := ed25519.NewKeyFromSeed(seed)
	return &Cosigner{name: origin, hash: clockHash(origin, key.Public().(ed25519.PublicKey)), now: now, sign: func(message []byte) ([]byte, error) {
		return ed25519.Sign(key, message), nil
	}}
}

func (c *Cosigner) Name() string    { return c.name }
func (c *Cosigner) KeyHash() uint32 { return c.hash }

func (c *Cosigner) Sign(text []byte) ([]byte, error) {
	at := uint64(c.now().Unix())
	signature, err := c.sign(cosigned(at, text))
	return append(binary.BigEndian.AppendUint64(nil, at), signature...), err
}

func keyHash(name string, kind byte, key []byte) uint32 {
	sum := sha256.Sum256(slices.Concat([]byte(name+"\n"), []byte{kind}, key))
	return binary.BigEndian.Uint32(sum[:])
}

func clockHash(origin string, key ed25519.PublicKey) uint32 { return keyHash(origin, cosignature, key) }

func witnessHash(message []byte) []byte {
	sum := sha256.Sum256(append([]byte("telltale vault cosignature v1\n"), message...))
	return sum[:]
}

func cosigned(at uint64, text []byte) []byte {
	return append([]byte("cosignature/v1\ntime "+strconv.FormatUint(at, 10)+"\n"), text...)
}

type cosignerVerifier struct {
	name   string
	hash   uint32
	verify func(message, signature []byte) bool
}

func (v *cosignerVerifier) Name() string    { return v.name }
func (v *cosignerVerifier) KeyHash() uint32 { return v.hash }
func (v *cosignerVerifier) Verify(text, signature []byte) bool {
	return len(signature) > 8 && v.verify(cosigned(binary.BigEndian.Uint64(signature), text), signature[8:])
}

// clockOf verifies the dates of the ledger with a verifier key.
func clockOf(origin, key string) (*cosignerVerifier, error) {
	parts := strings.SplitN(key, "+", 3)
	raw, err := base64.StdEncoding.DecodeString(parts[len(parts)-1])
	if err != nil || len(raw) != 1+ed25519.PublicKeySize {
		return nil, fmt.Errorf("the key of ledger %s is not an Ed25519 key", origin)
	}
	public := ed25519.PublicKey(raw[1:])
	return &cosignerVerifier{name: origin, hash: clockHash(origin, public), verify: func(message, signature []byte) bool {
		return ed25519.Verify(public, message, signature)
	}}, nil
}

// signedAt is the time in a cosignature.
func signedAt(signature note.Signature) (time.Time, error) {
	raw, err := base64.StdEncoding.DecodeString(signature.Base64)
	if err != nil || len(raw) < 12 {
		return time.Time{}, fmt.Errorf("the signature of %s has no time", signature.Name)
	}
	return time.Unix(int64(binary.BigEndian.Uint64(raw[4:])), 0), nil
}

// SignAs signs a text with the key of a ledger, for who has to know that it is
// from there. The text ends its lines, and is no checkpoint.
func SignAs(origin string, seed, text []byte) ([]byte, error) {
	private, _, err := logKey(origin, seed)
	if err != nil {
		return nil, err
	}
	signer, err := note.NewSigner(private)
	if err != nil {
		return nil, err
	}
	if _, err := parseCheckpoint(string(text)); err == nil {
		return nil, errors.New("a checkpoint is signed only for witnesses")
	}
	return note.Sign(&note.Note{Text: string(text)}, signer)
}

// VerifyAs checks what SignAs made, with the key that others know a ledger by.
func VerifyAs(key string, text, signed []byte) error {
	verifier, err := note.NewVerifier(key)
	if err != nil {
		return err
	}
	opened, err := note.Open(signed, note.VerifierList(verifier))
	if err != nil {
		return err
	}
	if opened.Text != string(text) {
		return fmt.Errorf("%s signed something else", verifier.Name())
	}
	return nil
}

// checkpoint is the state of a log that was signed.
type checkpoint struct {
	Origin string
	tlog.Tree
}

func (c checkpoint) text() string {
	return fmt.Sprintf("%s\n%d\n%s\n", c.Origin, c.N, c.Hash)
}

func parseCheckpoint(text string) (checkpoint, error) {
	lines := strings.Split(text, "\n")
	if len(lines) < 4 {
		return checkpoint{}, errors.New("a checkpoint has at least three lines")
	}
	size, err := strconv.ParseInt(lines[1], 10, 64)
	if err != nil || size < 0 || strconv.FormatInt(size, 10) != lines[1] {
		return checkpoint{}, fmt.Errorf("a checkpoint of size %q", lines[1])
	}
	hash, err := tlog.ParseHash(lines[2])
	if err != nil {
		return checkpoint{}, fmt.Errorf("the hash of a checkpoint: %w", err)
	}
	return checkpoint{Origin: lines[0], Tree: tlog.Tree{N: size, Hash: hash}}, nil
}
