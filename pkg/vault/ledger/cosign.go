package ledger

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/sumdb/note"
	"golang.org/x/mod/sumdb/tlog"
)

// cosignature is the type of an Ed25519 witness key in C2SP's tlog-cosignature.
const cosignature = 0x04

const signatureSize = 8 + ed25519.SignatureSize

// Cosigner signs checkpoints as a witness, with the time at which it did.
type Cosigner struct {
	name string
	key  ed25519.PrivateKey
	now  func() time.Time
}

// NewCosigner makes a witness's signer from the seed of its key.
func NewCosigner(name string, seed []byte, now func() time.Time) (*Cosigner, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("a witness key has %d bytes, not %d", ed25519.SeedSize, len(seed))
	}
	if name == "" || strings.ContainsAny(name, "+ \n") {
		return nil, fmt.Errorf("%q cannot be the name of a witness", name)
	}
	return &Cosigner{name: name, key: ed25519.NewKeyFromSeed(seed), now: now}, nil
}

// NewSeed is a random seed for a key.
func NewSeed() []byte {
	seed := make([]byte, ed25519.SeedSize)
	_, _ = rand.Read(seed)
	return seed
}

func (c *Cosigner) Name() string { return c.name }

func (c *Cosigner) KeyHash() uint32 {
	return cosignerHash(c.name, c.key.Public().(ed25519.PublicKey))
}

func (c *Cosigner) Sign(text []byte) ([]byte, error) {
	at := uint64(c.now().Unix())
	return append(binary.BigEndian.AppendUint64(nil, at), ed25519.Sign(c.key, cosigned(at, text))...), nil
}

// VerifierKey is what others know the witness by.
func (c *Cosigner) VerifierKey() string {
	public := append([]byte{cosignature}, c.key.Public().(ed25519.PublicKey)...)
	return fmt.Sprintf("%s+%08x+%s", c.name, c.KeyHash(), base64.StdEncoding.EncodeToString(public))
}

func cosignerHash(name string, key ed25519.PublicKey) uint32 {
	sum := sha256.Sum256(append([]byte(name+"\n"+string(rune(cosignature))), key...))
	return binary.BigEndian.Uint32(sum[:])
}

func cosigned(at uint64, text []byte) []byte {
	return append([]byte("cosignature/v1\ntime "+strconv.FormatUint(at, 10)+"\n"), text...)
}

type cosignerVerifier struct {
	name string
	key  ed25519.PublicKey
}

func (v *cosignerVerifier) Name() string    { return v.name }
func (v *cosignerVerifier) KeyHash() uint32 { return cosignerHash(v.name, v.key) }
func (v *cosignerVerifier) Verify(text, signature []byte) bool {
	return len(signature) == signatureSize && ed25519.Verify(v.key, cosigned(binary.BigEndian.Uint64(signature), text), signature[8:])
}

// newWitnessVerifier reads what VerifierKey wrote.
func newWitnessVerifier(encoded string) (*cosignerVerifier, error) {
	name, rest, _ := strings.Cut(encoded, "+")
	hash, data, _ := strings.Cut(rest, "+")
	key, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(key) != 1+ed25519.PublicKeySize || key[0] != cosignature {
		return nil, fmt.Errorf("%q is not the key of a witness", encoded)
	}
	v := &cosignerVerifier{name: name, key: key[1:]}
	if fmt.Sprintf("%08x", v.KeyHash()) != hash {
		return nil, fmt.Errorf("the key of witness %s does not match its hash", name)
	}
	return v, nil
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
