// Package ledger is an append-only Merkle log of what an organization's vaults,
// observers and devices state. Vaults can cosign it as witnesses, so it
// cannot show two versions. Whoever relies on it keeps a Replica, which refuses
// to go back.
package ledger

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/sumdb/note"
	"golang.org/x/mod/sumdb/tlog"
)

// Environment is what a ledger is for. It is part of the ledger's origin, which
// every signature covers, so a ledger never changes it.
type Environment string

const (
	// Test accepts emulated clouds and devices.
	Test Environment = "test"
	// Production accepts only real ones.
	Production Environment = "production"
)

// Origin names a ledger in its checkpoints.
func Origin(environment Environment, organization string) string {
	return "telltale-vault/" + string(environment) + "/" + organization
}

// ParseOrigin is the reverse of Origin.
func ParseOrigin(origin string) (environment Environment, organization string, err error) {
	parts := strings.Split(origin, "/")
	if len(parts) != 3 || parts[0] != "telltale-vault" || parts[2] == "" || strings.ContainsAny(origin, "+ \n") {
		return "", "", fmt.Errorf("%q is not the origin of a ledger", origin)
	}
	if environment = Environment(parts[1]); environment != Test && environment != Production {
		return "", "", fmt.Errorf("%q is neither a test ledger nor a production one", origin)
	}
	return environment, parts[2], nil
}

// Entry is a line of the ledger. What the log commits to is its Audience, Digest
// and At. The rest goes only to organizations of the audience.
type Entry struct {
	Audience []string `json:"audience"`
	Digest   string   `json:"digest"`
	// At is when the ledger added it, in seconds, so that everybody has the same
	// time for it. The digest does not cover it: whoever makes an entry leaves it
	// out.
	At      int64  `json:"at,omitempty"`
	Salt    []byte `json:"salt,omitempty"`
	Content []byte `json:"content,omitempty"`
}

// NewEntry salts content, so that nobody can guess it from its digest.
func NewEntry(audience []string, content []byte) Entry {
	audience = slices.Clone(audience)
	slices.Sort(audience)
	e := Entry{Audience: slices.Compact(audience), Salt: make([]byte, 32), Content: content}
	_, _ = rand.Read(e.Salt)
	e.Digest = e.digest()
	return e
}

func (e Entry) digest() string {
	sum := sha256.Sum256(slices.Concat([]byte("telltale vault entry v1\n"), e.Salt, e.Content))
	return hex.EncodeToString(sum[:])
}

// record is the data of the entry's leaf.
func (e Entry) record() ([]byte, error) {
	return json.Marshal(Entry{Audience: e.Audience, Digest: e.Digest, At: e.At})
}

// Time is when the ledger says that it added the entry.
func (e Entry) Time() time.Time { return time.Unix(e.At, 0) }

// follows checks the time of an entry that was added after another time.
func (e Entry) follows(before int64) error {
	switch {
	case e.At <= 0:
		return errors.New("the entry does not say when it was added")
	case e.At < before:
		return fmt.Errorf("the entry is dated back to %s, before %s", e.Time().UTC().Format(time.RFC3339), time.Unix(before, 0).UTC().Format(time.RFC3339))
	}
	return nil
}

// Hidden reports whether the entry came without its content.
func (e Entry) Hidden() bool { return len(e.Salt) == 0 && len(e.Content) == 0 }

// Check verifies the content of an entry by its digest.
func (e Entry) Check() error {
	switch {
	case len(e.Audience) == 0:
		return errors.New("an entry needs an audience")
	case !e.Hidden() && (len(e.Salt) != 32 || e.digest() != e.Digest):
		return errors.New("the content of an entry is not what its digest says")
	}
	return nil
}

func (e Entry) hide(reader string) Entry {
	if slices.Contains(e.Audience, reader) {
		return e
	}
	return Entry{Audience: e.Audience, Digest: e.Digest, At: e.At}
}

// tree keeps the hashes of a log in memory.
type tree struct {
	size   int64
	hashes []tlog.Hash
}

func (t *tree) ReadHashes(indexes []int64) ([]tlog.Hash, error) {
	hashes := make([]tlog.Hash, len(indexes))
	for i, index := range indexes {
		if index < 0 || index >= int64(len(t.hashes)) {
			return nil, fmt.Errorf("the ledger has no hash %d", index)
		}
		hashes[i] = t.hashes[index]
	}
	return hashes, nil
}

func (t *tree) add(e Entry) error {
	data, err := e.record()
	if err != nil {
		return err
	}
	hashes, err := tlog.StoredHashes(t.size, data, t)
	if err != nil {
		return err
	}
	t.hashes, t.size = append(t.hashes, hashes...), t.size+1
	return nil
}

func (t *tree) cut(size int64) {
	t.size, t.hashes = size, t.hashes[:tlog.StoredHashCount(size)]
}

// Submit asks a witness to cosign a checkpoint that extends one of size old,
// and gives its signature lines.
type Submit func(ctx context.Context, old int64, proof tlog.TreeProof, signed []byte) ([]byte, error)

// Asked is a witness that a ledger asks, with its key.
type Asked struct {
	Point  []byte
	Submit Submit
}

// Options are what a log is made of.
type Options struct {
	Environment  Environment
	Organization string
	// Directory keeps the entries and checkpoints.
	Directory string
	// Seed is of the log's Ed25519 key.
	Seed []byte
	// Witnesses are those to ask for their signature, by name, when the ledger has
	// some entries. It needs none of them: whoever relies on them checks.
	Witnesses func(entries []Entry) map[string]Asked
	// Refresh is how old a checkpoint may be before it is cosigned again.
	Refresh time.Duration
	Now     func() time.Time
}

// Log is a ledger's one writer.
type Log struct {
	options Options
	origin  string
	signer  note.Signer
	clock   *Cosigner
	key     string
	trust   *verifiers

	mu      sync.Mutex
	tree    tree
	entries []Entry
	signed  []signedCheckpoint
	// cosigned is the size that each witness signed last.
	cosigned map[string]int64
	// asked are the witnesses of the last checkpoint, and resting is until when
	// one that did not answer is left alone.
	asked   []string
	resting map[string]time.Time
	// size is of the content of every entry.
	size int64
	// passing is whether the last of signed only says again what the one before it did.
	// It is in a file of its own.
	passing bool
}

type signedCheckpoint struct {
	Size int64  `json:"size"`
	At   int64  `json:"at"`
	Note string `json:"note"`
	// by are who signed it.
	by []string
}

// OpenLog reads a log, or starts it.
func OpenLog(options Options) (*Log, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Refresh == 0 {
		options.Refresh = 30 * time.Second
	}
	if options.Witnesses == nil {
		options.Witnesses = func([]Entry) map[string]Asked { return nil }
	}
	l := &Log{options: options, origin: Origin(options.Environment, options.Organization), cosigned: map[string]int64{}, resting: map[string]time.Time{}}
	if _, _, err := ParseOrigin(l.origin); err != nil {
		return nil, err
	}
	private, public, err := logKey(l.origin, options.Seed)
	if err != nil {
		return nil, err
	}
	if l.signer, err = note.NewSigner(private); err != nil {
		return nil, err
	}
	l.key, l.clock = public, newClock(l.origin, options.Seed, options.Now)
	if l.trust, err = newVerifiers(Trust{Origin: l.origin, Key: public}); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(options.Directory, 0o700); err != nil {
		return nil, err
	}
	if err := readLines(l.path("entries"), func(e Entry) error {
		err := errors.Join(e.Check(), e.follows(l.last()), l.tree.add(e))
		l.entries = append(l.entries, e)
		l.size += int64(len(e.Content))
		return err
	}); err != nil {
		return nil, err
	}
	if err := readLines(l.path("checkpoints"), func(c signedCheckpoint) error {
		c.by = signers(c.Note)
		l.signed = append(l.signed, c)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := readLines(l.path("passing"), func(c signedCheckpoint) error {
		// One that is of another size was there before the last that was written.
		if n := len(l.signed); n > 0 && l.signed[n-1].Size == c.Size && c.At > l.signed[n-1].At {
			c.by = signers(c.Note)
			l.signed, l.passing = append(l.signed, c), true
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(l.signed) > 0 {
		last := l.signed[len(l.signed)-1]
		seen, err := l.trust.open([]byte(last.Note))
		if err != nil {
			return nil, fmt.Errorf("the last checkpoint: %w", err)
		}
		if err := l.tree.has(seen.Tree); err != nil {
			return nil, fmt.Errorf("the entries on disk are not those that were signed: %w", err)
		}
	}
	return l, nil
}

func logKey(origin string, seed []byte) (private, public string, err error) {
	return note.GenerateKey(bytes.NewReader(seed), origin)
}

// Key is the verifier key that a log with a seed has.
func Key(origin string, seed []byte) (string, error) {
	_, public, err := logKey(origin, seed)
	return public, err
}

// Key is the verifier key of the log.
func (l *Log) Key() string { return l.key }

func (l *Log) path(name string) string {
	return filepath.Join(l.options.Directory, name+".jsonl")
}

// last is the time of the last entry.
func (l *Log) last() int64 {
	if len(l.entries) == 0 {
		return 0
	}
	return l.entries[len(l.entries)-1].At
}

// Append adds an entry as of now, and has the log cosigned with it by those
// witnesses that answer.
func (l *Log) Append(ctx context.Context, e Entry) (index int64, err error) {
	if e.Hidden() {
		return 0, errors.New("an entry needs its content")
	}
	if err := e.Check(); err != nil {
		return 0, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.entries {
		if l.entries[i].Digest == e.Digest {
			if !slices.Equal(l.entries[i].Audience, e.Audience) {
				return 0, fmt.Errorf("the entry is there already, for %s", strings.Join(l.entries[i].Audience, ", "))
			}
			index = int64(i)
			return index, l.publish(ctx)
		}
	}
	// A clock that was set back changes nothing: copies refuse an entry that is dated
	// before what they have seen.
	e.At = max(l.options.Now().Unix(), l.last())
	if n := len(l.signed); n > 0 {
		e.At = max(e.At, l.signed[n-1].At)
	}
	if err := appendLine(l.path("entries"), e); err != nil {
		return 0, err
	}
	if err := l.tree.add(e); err != nil {
		return 0, err
	}
	l.entries = append(l.entries, e)
	l.size += int64(len(e.Content))
	return l.tree.size - 1, l.publish(ctx)
}

// answers is how long a ledger waits for its witnesses.
const answers = 5 * time.Second

// publish signs the current tree, and adds what witnesses say to it.
func (l *Log) publish(ctx context.Context) error {
	root, err := tlog.TreeHash(l.tree.size, &l.tree)
	if err != nil {
		return err
	}
	signed, err := note.Sign(&note.Note{Text: checkpoint{Origin: l.origin, Tree: tlog.Tree{N: l.tree.size, Hash: root}}.text()}, l.signer, l.clock)
	if err != nil {
		return err
	}
	now := l.options.Now()
	collected := l.ask(ctx, signed, now)
	if _, err := l.trust.open(collected); err != nil {
		return err
	}
	c := signedCheckpoint{Size: l.tree.size, At: now.Unix(), Note: string(collected), by: signers(string(collected))}
	return l.keep(c)
}

// hourly is how often the word that nothing changed is written down.
const hourly = time.Hour

// keep adds a checkpoint. One that says what the last did takes the place of the one
// before that did too: a ledger that nobody adds to would grow each time that
// somebody reads it.
func (l *Log) keep(c signedCheckpoint) error {
	n := len(l.signed)
	if n > 0 && l.signed[n-1].Size == c.Size && slices.Equal(l.signed[n-1].by, c.by) {
		written := l.signed[n-1]
		if l.passing {
			written = l.signed[n-2]
		}
		if c.At-written.At < int64(hourly/time.Second) {
			// An entry that is added after a restart may not be dated before this.
			if err := replaceLine(l.path("passing"), c); err != nil {
				return err
			}
			if l.passing {
				l.signed[n-1] = c
			} else {
				l.signed = append(l.signed, c)
			}
			l.passing = true
			return nil
		}
	}
	if err := appendLine(l.path("checkpoints"), c); err != nil {
		return err
	}
	l.signed, l.passing = append(l.signed, c), false
	return nil
}

// Size is how many entries there are, and how large their content is together.
func (l *Log) Size() (entries int, content int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries), l.size
}

// ask has every witness cosign at once. One that does not is left alone for a
// while, so that it does not hold up everybody.
func (l *Log) ask(ctx context.Context, signed []byte, now time.Time) []byte {
	ctx, cancel := context.WithTimeout(ctx, answers)
	defer cancel()
	witnesses := l.options.Witnesses(l.entries)
	l.asked = slices.Sorted(maps.Keys(witnesses))
	type answer struct {
		line []byte
		size int64
		err  error
	}
	got := make([]answer, len(l.asked))
	var all sync.WaitGroup
	for i, name := range l.asked {
		if now.Before(l.resting[name]) {
			got[i].err = errors.New("it rests")
			continue
		}
		size := l.cosigned[name]
		all.Go(func() {
			line, size, err := l.submit(ctx, size, witnesses[name].Submit, signed)
			got[i] = answer{line: line, size: size, err: err}
		})
	}
	all.Wait()
	collected := slices.Clone(signed)
	for i, name := range l.asked {
		if now.Before(l.resting[name]) {
			continue
		}
		l.cosigned[name] = got[i].size
		with := slices.Concat(collected, got[i].line)
		// Nobody could tell later that a wrong signature is why an entry is stuck.
		_, did := WitnessKey{Name: name, Point: witnesses[name].Point}.cosigned(with)
		if got[i].err != nil || !did || bytes.Count(got[i].line, []byte("\n")) != 1 {
			l.resting[name] = now.Add(l.options.Refresh)
			continue
		}
		collected = with
	}
	return collected
}

// submit gives a witness's signature, and the size that it is at.
func (l *Log) submit(ctx context.Context, old int64, submit Submit, signed []byte) ([]byte, int64, error) {
	// The witness says if it is at another size, as after a restart.
	for range 2 {
		var proof tlog.TreeProof
		if old > 0 && old < l.tree.size {
			var err error
			if proof, err = tlog.ProveTree(l.tree.size, old, &l.tree); err != nil {
				return nil, old, err
			}
		}
		line, err := submit(ctx, old, proof, signed)
		var conflict *ConflictError
		if errors.As(err, &conflict) && conflict.Size != old && conflict.Size <= l.tree.size {
			old = conflict.Size
			continue
		}
		if err == nil {
			old = l.tree.size
		}
		return line, old, err
	}
	return nil, old, errors.New("it keeps changing its size")
}

// Checkpoint is the latest checkpoint, or the first that is as somebody asks.
func (l *Log) Checkpoint(ctx context.Context, covering *Covering) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if covering != nil {
		first := sort.Search(len(l.signed), func(i int) bool { return l.signed[i].Size > covering.Index })
		for _, c := range l.signed[first:] {
			if covering.by(c) {
				return []byte(c.Note), nil
			}
		}
		return nil, fmt.Errorf("%w: none of its checkpoints has entry %d with enough of them", ErrUnwitnessed, covering.Index)
	}
	if n := len(l.signed); n == 0 || l.signed[n-1].Size < l.tree.size || l.options.Now().Sub(time.Unix(l.signed[n-1].At, 0)) >= l.options.Refresh || !slices.Equal(l.asked, slices.Sorted(maps.Keys(l.options.Witnesses(l.entries)))) {
		if err := l.publish(ctx); err != nil {
			return nil, err
		}
	}
	return []byte(l.signed[len(l.signed)-1].Note), nil
}

// Entries are those from an index on, as reader may see them.
func (l *Log) Entries(_ context.Context, reader string, from int64) ([]Entry, error) {
	const most = 1000
	l.mu.Lock()
	defer l.mu.Unlock()
	if from < 0 || from > int64(len(l.entries)) {
		return nil, fmt.Errorf("the ledger has no entry %d", from)
	}
	entries := make([]Entry, 0, min(most, int64(len(l.entries))-from))
	for _, e := range l.entries[from:min(from+most, int64(len(l.entries)))] {
		entries = append(entries, e.hide(reader))
	}
	return entries, nil
}

// All is every entry, as reader may see them.
func (l *Log) All(reader string) ([]Entry, error) {
	var all []Entry
	for {
		more, err := l.Entries(context.Background(), reader, int64(len(all)))
		if err != nil || len(more) == 0 {
			return all, err
		}
		all = append(all, more...)
	}
}

func readLines[T any](path string, each func(T) error) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for i, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var value T
		if err := json.Unmarshal(line, &value); err != nil {
			return fmt.Errorf("%s line %d: %w", path, i+1, err)
		}
		if err := each(value); err != nil {
			return fmt.Errorf("%s line %d: %w", path, i+1, err)
		}
	}
	return nil
}

func appendLine(path string, value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return appendBytes(path, append(line, '\n'))
}

func replaceLine(path string, value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", append(line, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func appendBytes(path string, data []byte) (err error) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	before, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		// A part of a line, as on a full disk, would keep the file from being read.
		return errors.Join(err, file.Truncate(before))
	}
	return file.Sync()
}
