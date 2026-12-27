package ledger

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/sumdb/note"
)

// ErrUnwitnessed is when fewer witnesses cosigned than somebody needs.
var ErrUnwitnessed = errors.New("too few witnesses cosigned the ledger")

// WitnessKey is what others know a witness by: its name as organization/name,
// and its P-256 key.
type WitnessKey struct {
	Name  string
	Point []byte
}

func (k WitnessKey) validate() error {
	if k.Name == "" || strings.ContainsAny(k.Name, "+ \n") {
		return fmt.Errorf("%q cannot be the name of a witness", k.Name)
	}
	return nil
}

func (k WitnessKey) hash() uint32 {
	return keyHash(k.Name, ownType, append([]byte(ownKind), k.Point...))
}

// cosigned is when this witness signed a checkpoint, if it did.
func (k WitnessKey) cosigned(signed []byte) (at time.Time, did bool) {
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), k.Point)
	if err != nil || k.validate() != nil {
		return at, false
	}
	opened, err := note.Open(signed, note.VerifierList(&cosignerVerifier{name: k.Name, hash: k.hash(), verify: func(message, signature []byte) bool {
		return ecdsa.VerifyASN1(key, witnessHash(message), signature)
	}}))
	if err != nil {
		return at, false
	}
	at, err = signedAt(opened.Sigs[0])
	return at, err == nil
}

// Quorum are the witnesses that somebody relies on for one ledger, of whom Need
// have to cosign. Whoever runs the ledger must not have the key of any of them, and
// Need is more than half: then any two groups that are enough share a witness that
// signs only one version.
type Quorum struct {
	Keys []WitnessKey
	Need int
}

func (q Quorum) enough(origin string, have int) error {
	if have < q.Need {
		return fmt.Errorf("%w: %s has %d of %d", ErrUnwitnessed, origin, have, q.Need)
	}
	return nil
}

// cosigned checks that enough of the witnesses signed a checkpoint, and gives the
// time by which enough of them say that they had. One that lies about the time
// changes nothing, as long as enough others signed.
func (q Quorum) cosigned(origin string, signed []byte, counts func(at time.Time) bool) (time.Time, error) {
	var times []time.Time
	seen := map[string]bool{}
	for _, key := range q.Keys {
		at, did := key.cosigned(signed)
		if !did || seen[string(key.Point)] || !counts(at) {
			continue
		}
		seen[string(key.Point)] = true
		times = append(times, at)
	}
	if err := q.enough(origin, len(times)); err != nil {
		return time.Time{}, err
	}
	slices.SortFunc(times, time.Time.Compare)
	return times[q.Need-1], nil
}

// Current checks that enough witnesses cosigned a checkpoint within some time of
// now. Whoever has it has to have checked that it is the ledger's.
func (q Quorum) Current(origin string, signed []byte, now time.Time, within time.Duration) error {
	_, err := q.cosigned(origin, signed, func(at time.Time) bool {
		age := now.Sub(at)
		return age <= within && age >= -within
	})
	return err
}

// Covering asks for the first checkpoint that has an entry, and that Need of some
// witnesses cosigned. By has each as its name and the hash of its key.
type Covering struct {
	Index int64
	By    []string
	Need  int
}

func (k WitnessKey) id() string { return witnessID(k.Name, k.hash()) }

func witnessID(name string, hash uint32) string { return fmt.Sprintf("%s+%08x", name, hash) }

// by reports whether a checkpoint is as somebody asks. They verify it.
func (c *Covering) by(checkpoint signedCheckpoint) bool {
	have := 0
	for _, id := range c.By {
		if slices.Contains(checkpoint.by, id) {
			have++
		}
	}
	return have >= c.Need
}

// signers are the IDs of all whose signatures a checkpoint has.
func signers(signed string) (ids []string) {
	for line := range strings.Lines(signed) {
		name, encoded, _ := strings.Cut(strings.TrimPrefix(line, "\u2014 "), " ")
		if raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded)); err == nil && len(raw) >= 4 {
			ids = append(ids, witnessID(name, binary.BigEndian.Uint32(raw)))
		}
	}
	return ids
}

// covering is the question that a quorum has about an entry.
func (q Quorum) covering(index int64) Covering {
	c := Covering{Index: index, Need: q.Need}
	for _, key := range q.Keys {
		c.By = append(c.By, key.id())
	}
	return c
}
