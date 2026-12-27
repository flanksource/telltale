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

// Quorum are the witnesses that somebody relies on. Need of them have to cosign,
// of whom Independent are of another organization than the ledger's.
type Quorum struct {
	Keys        []WitnessKey
	Need        int
	Independent int
}

// count checks that enough of the names are there for the ledger with an origin.
func count(origin string, names []string, need, independent int) error {
	_, organization, err := ParseOrigin(origin)
	if err != nil {
		return err
	}
	others := 0
	for _, name := range names {
		if !strings.HasPrefix(name, organization+"/") {
			others++
		}
	}
	if len(names) < need || others < independent {
		return fmt.Errorf("%w: %s has %d of %d, and %d of %d from other organizations", ErrUnwitnessed, origin, len(names), need, others, independent)
	}
	return nil
}

// cosigned checks that enough of the witnesses signed a checkpoint, and gives the
// time by which enough of them say that they had. One that lies about the time
// changes nothing, as long as enough others signed.
func (q Quorum) cosigned(origin string, signed []byte, counts func(at time.Time) bool) (time.Time, error) {
	type signature struct {
		name string
		at   time.Time
	}
	var signatures []signature
	seen := map[string]bool{}
	for _, key := range q.Keys {
		at, did := key.cosigned(signed)
		if !did || seen[string(key.Point)] || !counts(at) {
			continue
		}
		seen[string(key.Point)] = true
		signatures = append(signatures, signature{name: key.Name, at: at})
	}
	slices.SortFunc(signatures, func(a, b signature) int { return a.at.Compare(b.at) })
	var names []string
	for _, s := range signatures {
		if names = append(names, s.name); count(origin, names, q.Need, q.Independent) == nil {
			return s.at, nil
		}
	}
	return time.Time{}, count(origin, names, q.Need, q.Independent)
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

// Covering asks for the first checkpoint that has an entry, and that enough of
// some witnesses cosigned. By has each as its name and the hash of its key.
type Covering struct {
	Index       int64
	By          []string
	Need        int
	Independent int
}

func (k WitnessKey) id() string { return fmt.Sprintf("%s+%08x", k.Name, k.hash()) }

// by reports whether a checkpoint looks like that. The reader verifies it.
func (c Covering) by(origin, signed string) bool {
	var names []string
	for line := range strings.Lines(signed) {
		name, encoded, _ := strings.Cut(strings.TrimPrefix(line, "\u2014 "), " ")
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil || len(raw) < 4 {
			continue
		}
		if slices.Contains(c.By, fmt.Sprintf("%s+%08x", name, binary.BigEndian.Uint32(raw))) {
			names = append(names, name)
		}
	}
	return count(origin, names, c.Need, c.Independent) == nil
}

// covering is the question that a quorum has about an entry.
func (q Quorum) covering(index int64) Covering {
	c := Covering{Index: index, Need: q.Need, Independent: q.Independent}
	for _, key := range q.Keys {
		c.By = append(c.By, key.id())
	}
	return c
}
