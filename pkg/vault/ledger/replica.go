package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	// Genesis is the digest of its first entry, which says who administers it.
	Genesis string `json:"genesis"`
}

type verifiers struct {
	trust Trust
	list  note.Verifiers
	log   note.Verifier
	clock note.Verifier
}

func newVerifiers(trust Trust) (*verifiers, error) {
	if _, _, err := ParseOrigin(trust.Origin); err != nil {
		return nil, err
	}
	v := &verifiers{trust: trust}
	var err error
	if v.log, err = note.NewVerifier(trust.Key); err != nil {
		return nil, fmt.Errorf("the key of ledger %s: %w", trust.Origin, err)
	}
	if v.log.Name() != trust.Origin {
		return nil, fmt.Errorf("the key of ledger %s is one of %s", trust.Origin, v.log.Name())
	}
	if v.clock, err = clockOf(trust.Origin, trust.Key); err != nil {
		return nil, err
	}
	v.list = note.VerifierList(v.log, v.clock)
	return v, nil
}

// seen is a checkpoint and when its ledger says that it signed it.
type seen struct {
	checkpoint
	At time.Time
}

// open reads a checkpoint that the ledger signed and dated.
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
	s, logged := &seen{checkpoint: c}, false
	for _, signature := range opened.Sigs {
		if signature.Hash == v.log.KeyHash() {
			logged = true
			continue
		}
		if s.At, err = signedAt(signature); err != nil {
			return nil, err
		}
	}
	if !logged || s.At.IsZero() {
		return nil, fmt.Errorf("%s did not sign and date its checkpoint", v.trust.Origin)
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
	Checkpoint(ctx context.Context, covering *Covering) ([]byte, error)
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
	latest  Latest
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
		if err := errors.Join(r.admit(r.tree.size, e, r.last()), r.tree.add(e)); err != nil {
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

// last is the time of the last entry.
func (r *Replica) last() int64 {
	if len(r.entries) == 0 {
		return 0
	}
	return r.entries[len(r.entries)-1].At
}

// admit checks an entry that was added after another time.
func (r *Replica) admit(index int64, e Entry, before int64) error {
	if err := errors.Join(e.Check(), e.follows(before)); err != nil {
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
	// What was not there at the last checkpoint cannot be from before it.
	last := r.last()
	if !r.latest.At.IsZero() {
		last = max(last, r.latest.At.Unix())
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
			if err := r.admit(r.tree.size, e, last); err != nil {
				return undo(err)
			}
			last = e.At
			if err := r.tree.add(e); err != nil {
				return undo(err)
			}
			added = append(added, e)
		}
	}
	if err := r.tree.has(latest.Tree); err != nil {
		return undo(fmt.Errorf("%s shows another version: %w", latest.Origin, err))
	}
	if n := len(added); n > 0 && added[n-1].Time().Sub(latest.At) > ahead {
		return undo(fmt.Errorf("%s dates an entry to %s, after its checkpoint", latest.Origin, added[n-1].Time().UTC().Format(time.RFC3339)))
	}
	if err := r.keep(added); err != nil {
		return undo(err)
	}
	r.latest = Latest{At: latest.At, Signed: signed}
	return nil
}

// ahead is how far an entry can be dated after the checkpoint that has it, as when
// the clock of the ledger was set back.
const ahead = 5 * time.Minute

// Latest is the checkpoint that a copy is of.
type Latest struct {
	// At is when the ledger says that there was nothing more.
	At time.Time
	// Signed is the checkpoint itself, with what witnesses added.
	Signed []byte
}

// Entries is the whole copy, and the checkpoint that it is of.
func (r *Replica) Entries() ([]Entry, Latest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.entries), r.latest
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

// Recorded is when the ledger added an entry. Everybody has the same time for it,
// though only what the ledger says: witnesses tell whether it is right.
func (r *Replica) Recorded(index int64) (time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if index < 0 || index >= int64(len(r.entries)) {
		return time.Time{}, fmt.Errorf("the copy of %s has no entry %d", r.trust.trust.Origin, index)
	}
	return r.entries[index].Time(), nil
}

// Holds checks that the ledger has an entry where it says, and for the same
// readers. Those who were left out could not see that.
func (r *Replica) Holds(ctx context.Context, index int64, e Entry) error {
	if err := r.Sync(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if index < 0 || index >= int64(len(r.entries)) || r.entries[index].Digest != e.Digest {
		return fmt.Errorf("%s does not have the entry as number %d", r.trust.trust.Origin, index)
	}
	if there := r.entries[index].Audience; !slices.Equal(there, e.Audience) {
		return fmt.Errorf("%s has the entry for %s, and not for %s", r.trust.trust.Origin, strings.Join(there, ", "), strings.Join(e.Audience, ", "))
	}
	return nil
}

// Witnessed is a time by which enough witnesses had seen an entry.
func (r *Replica) Witnessed(ctx context.Context, index int64, quorum Quorum) (time.Time, error) {
	signed, err := r.covering(ctx, quorum.covering(index))
	if err != nil {
		return time.Time{}, err
	}
	return quorum.cosigned(r.trust.trust.Origin, signed, func(time.Time) bool { return true })
}

// covering is a checkpoint that has an entry, and is of this copy.
func (r *Replica) covering(ctx context.Context, c Covering) ([]byte, error) {
	signed, err := r.source.Checkpoint(ctx, &c)
	if err != nil {
		return nil, err
	}
	first, err := r.trust.open(signed)
	if err != nil {
		return nil, err
	}
	if first.N <= c.Index {
		return nil, fmt.Errorf("the checkpoint does not have entry %d", c.Index)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.tree.has(first.Tree); err != nil {
		return nil, fmt.Errorf("the checkpoint of entry %d: %w", c.Index, err)
	}
	return signed, nil
}
