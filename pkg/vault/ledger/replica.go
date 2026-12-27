package ledger

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/mod/sumdb/note"
	"golang.org/x/mod/sumdb/tlog"
)

// Trust is what somebody has to know of a ledger to rely on it.
type Trust struct {
	Origin string `json:"origin"`
	Key    string `json:"key"`
	// Witnesses are the keys of those who cosign it, of whom Need must.
	Witnesses []string `json:"witnesses"`
	Need      int      `json:"need"`
	// Genesis is the digest of its first entry, which says who administers it.
	Genesis string `json:"genesis"`
}

type verifiers struct {
	trust     Trust
	list      note.Verifiers
	log       note.Verifier
	witnesses []*cosignerVerifier
}

// Majority is how many witnesses have to sign so that any two groups of them
// have one in common, which signs only one version.
func Majority(witnesses int) int { return witnesses/2 + 1 }

func newVerifiers(trust Trust) (*verifiers, error) {
	if _, _, err := ParseOrigin(trust.Origin); err != nil {
		return nil, err
	}
	if trust.Need < 1 || trust.Need > len(trust.Witnesses) {
		return nil, fmt.Errorf("ledger %s needs %d of %d witnesses", trust.Origin, trust.Need, len(trust.Witnesses))
	}
	if trust.Need < Majority(len(trust.Witnesses)) {
		return nil, fmt.Errorf("ledger %s needs %d of %d witnesses, and it could show two versions to two halves: it needs at least %d", trust.Origin, trust.Need, len(trust.Witnesses), Majority(len(trust.Witnesses)))
	}
	v := &verifiers{trust: trust}
	var err error
	if v.log, err = note.NewVerifier(trust.Key); err != nil {
		return nil, fmt.Errorf("the key of ledger %s: %w", trust.Origin, err)
	}
	if v.log.Name() != trust.Origin {
		return nil, fmt.Errorf("the key of ledger %s is one of %s", trust.Origin, v.log.Name())
	}
	for _, encoded := range trust.Witnesses {
		witness, err := newWitnessVerifier(encoded)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(v.witnesses, func(other *cosignerVerifier) bool { return other.key.Equal(witness.key) }) {
			return nil, fmt.Errorf("witness %s is there twice", witness.Name())
		}
		v.witnesses = append(v.witnesses, witness)
	}
	all := []note.Verifier{v.log}
	for _, witness := range v.witnesses {
		all = append(all, witness)
	}
	v.list = note.VerifierList(all...)
	return v, nil
}

// seen is a checkpoint and when its witnesses signed it.
type seen struct {
	checkpoint
	Earliest, Latest time.Time
}

// open reads a checkpoint that the log and enough witnesses signed.
func (v *verifiers) open(signed []byte) (*seen, error) {
	opened, err := note.Open(signed, v.list)
	if err != nil {
		return nil, fmt.Errorf("the checkpoint of %s: %w", v.trust.Origin, err)
	}
	c, err := parseCheckpoint(opened.Text)
	if err != nil {
		return nil, err
	}
	if c.Origin != v.trust.Origin {
		return nil, fmt.Errorf("the checkpoint is of %s, not %s", c.Origin, v.trust.Origin)
	}
	s := &seen{checkpoint: c}
	logged, witnessed := false, map[uint32]bool{}
	for _, signature := range opened.Sigs {
		if signature.Hash == v.log.KeyHash() && signature.Name == v.log.Name() {
			logged = true
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(signature.Base64)
		if err != nil || len(raw) != 4+signatureSize || witnessed[signature.Hash] {
			continue
		}
		witnessed[signature.Hash] = true
		at := time.Unix(int64(binary.BigEndian.Uint64(raw[4:])), 0)
		if s.Earliest.IsZero() || at.Before(s.Earliest) {
			s.Earliest = at
		}
		if at.After(s.Latest) {
			s.Latest = at
		}
	}
	if !logged {
		return nil, fmt.Errorf("the checkpoint of %s is not signed by it", v.trust.Origin)
	}
	if len(witnessed) < v.trust.Need {
		return nil, fmt.Errorf("the checkpoint of %s has %d of the %d witnesses that it needs", v.trust.Origin, len(witnessed), v.trust.Need)
	}
	return s, nil
}

// has checks that the tree has a signed one as its beginning.
func (t *tree) has(signed tlog.Tree) error {
	if signed.N > t.size {
		return fmt.Errorf("it has %d entries of the %d that were signed", t.size, signed.N)
	}
	root, err := tlog.TreeHash(signed.N, t)
	if err != nil {
		return err
	}
	if root != signed.Hash {
		return fmt.Errorf("its first %d entries are not those that were signed", signed.N)
	}
	return nil
}

// Source is where a replica gets a ledger from, which it does not trust.
type Source interface {
	Checkpoint(ctx context.Context, covering *int64) ([]byte, error)
	Entries(ctx context.Context, from int64) ([]Entry, error)
}

// Replica is somebody's own copy of a ledger. It has every entry, so nothing
// can be left out of what it is asked about.
type Replica struct {
	source Source
	trust  *verifiers
	reader string
	path   string

	mu      sync.Mutex
	tree    tree
	entries []Entry
	fresh   time.Time
	// kept is how much of the file this has read or written.
	kept int64
}

// OpenReplica reads a copy for an organization, or starts it. It keeps it in
// directory, so that it also refuses to go back after a restart.
func OpenReplica(trust Trust, source Source, reader, directory string) (*Replica, error) {
	v, err := newVerifiers(trust)
	if err != nil {
		return nil, err
	}
	_, organization, _ := ParseOrigin(trust.Origin)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	r := &Replica{source: source, trust: v, reader: reader, path: filepath.Join(directory, "ledger-"+organization+".jsonl")}
	return r, r.locked(context.Background(), r.catchUp)
}

// locked does something while no other process changes the file.
func (r *Replica) locked(ctx context.Context, do func() error) (err error) {
	lock := flock.New(r.path + ".lock")
	if _, err := lock.TryLockContext(ctx, 50*time.Millisecond); err != nil {
		return fmt.Errorf("another process has the copy %s: %w", r.path, err)
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()
	return do()
}

// catchUp reads what another process added to the file. A last line without an
// end is of one that stopped while it wrote, and goes.
func (r *Replica) catchUp() error {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) && r.kept == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	whole := int64(bytes.LastIndexByte(data, '\n') + 1)
	if whole < r.kept {
		return fmt.Errorf("the copy %s became shorter", r.path)
	}
	for _, line := range bytes.Split(data[r.kept:whole], []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return fmt.Errorf("%s: entry %d: %w", r.path, len(r.entries), err)
		}
		if err := errors.Join(r.admit(r.tree.size, e), r.tree.add(e)); err != nil {
			return fmt.Errorf("%s: %w", r.path, err)
		}
		r.entries = append(r.entries, e)
	}
	if whole < int64(len(data)) {
		if err := os.Truncate(r.path, whole); err != nil {
			return err
		}
	}
	r.kept = whole
	return nil
}

// keep adds entries to the file, all or none.
func (r *Replica) keep(added []Entry) error {
	if len(added) == 0 {
		return nil
	}
	var lines bytes.Buffer
	encoder := json.NewEncoder(&lines)
	for _, e := range added {
		if err := encoder.Encode(e); err != nil {
			return err
		}
	}
	if err := appendBytes(r.path, lines.Bytes()); err != nil {
		if cutting := os.Truncate(r.path, r.kept); cutting != nil && !errors.Is(cutting, os.ErrNotExist) {
			return errors.Join(err, cutting)
		}
		return err
	}
	r.kept += int64(lines.Len())
	r.entries = append(r.entries, added...)
	return nil
}

// admit checks an entry on its own.
func (r *Replica) admit(index int64, e Entry) error {
	if err := e.Check(); err != nil {
		return fmt.Errorf("entry %d of %s: %w", index, r.trust.trust.Origin, err)
	}
	if e.Hidden() && slices.Contains(e.Audience, r.reader) {
		return fmt.Errorf("%s withholds entry %d, which is for %s", r.trust.trust.Origin, index, r.reader)
	}
	if index == 0 && e.Digest != r.trust.trust.Genesis {
		return fmt.Errorf("%s does not begin with the entry that is trusted", r.trust.trust.Origin)
	}
	return nil
}

// Sync brings the copy up to the latest checkpoint, or leaves it as it was.
func (r *Replica) Sync(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.locked(ctx, func() error {
		if err := r.catchUp(); err != nil {
			return err
		}
		return r.sync(ctx)
	})
}

func (r *Replica) sync(ctx context.Context) error {
	signed, err := r.source.Checkpoint(ctx, nil)
	if err != nil {
		return err
	}
	latest, err := r.trust.open(signed)
	if err != nil {
		return err
	}
	before := r.tree.size
	if latest.N < before {
		return fmt.Errorf("%s went back from %d entries to %d", latest.Origin, before, latest.N)
	}
	var added []Entry
	undo := func(err error) error {
		r.tree.cut(before)
		return err
	}
	for r.tree.size < latest.N {
		more, err := r.source.Entries(ctx, r.tree.size)
		if err != nil {
			return undo(err)
		}
		if len(more) == 0 {
			return undo(fmt.Errorf("%s gives %d of its %d entries", latest.Origin, r.tree.size, latest.N))
		}
		for _, e := range more[:min(int64(len(more)), latest.N-r.tree.size)] {
			if err := r.admit(r.tree.size, e); err != nil {
				return undo(err)
			}
			if err := r.tree.add(e); err != nil {
				return undo(err)
			}
			added = append(added, e)
		}
	}
	if err := r.tree.has(latest.Tree); err != nil {
		return undo(fmt.Errorf("%s shows another version: %w", latest.Origin, err))
	}
	if err := r.keep(added); err != nil {
		return undo(err)
	}
	r.fresh = latest.Earliest
	return nil
}

// Entries is the whole copy, and when its witnesses last vouched that there is
// nothing more.
func (r *Replica) Entries() (entries []Entry, fresh time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.entries), r.fresh
}

// Head is the size and root of the copy.
func (r *Replica) Head() (Head, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	root, err := tlog.TreeHash(r.tree.size, &r.tree)
	return Head{Origin: r.trust.trust.Origin, Size: r.tree.size, Root: root.String()}, err
}

// Head is the state of a ledger that somebody has seen.
type Head struct {
	Origin string `json:"origin"`
	Size   int64  `json:"size"`
	Root   string `json:"root"`
}

// Has checks that a head is of this ledger's past or present.
func (r *Replica) Has(h Head) error {
	if h.Origin != r.trust.trust.Origin {
		return fmt.Errorf("the head is of %s, not %s", h.Origin, r.trust.trust.Origin)
	}
	root, err := tlog.ParseHash(h.Root)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tree.has(tlog.Tree{N: h.Size, Hash: root})
}

// Recorded is a time by which every witness says that an entry was there. The
// real one may be earlier.
func (r *Replica) Recorded(ctx context.Context, index int64) (time.Time, error) {
	signed, err := r.source.Checkpoint(ctx, &index)
	if err != nil {
		return time.Time{}, err
	}
	first, err := r.trust.open(signed)
	if err != nil {
		return time.Time{}, err
	}
	if first.N <= index {
		return time.Time{}, fmt.Errorf("the checkpoint does not have entry %d", index)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.tree.has(first.Tree); err != nil {
		return time.Time{}, fmt.Errorf("the checkpoint of entry %d: %w", index, err)
	}
	return first.Latest, nil
}
