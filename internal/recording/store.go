package recording

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/tracing/process"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

const reserve = 4096

var validID = regexp.MustCompile("^[a-f0-9]{2,64}$")

type meta struct {
	ID       string    `json:"id"`
	Org      string    `json:"org"`
	Repo     string    `json:"repo"`
	Phase    string    `json:"phase"`
	SHA      string    `json:"sha"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Result   string    `json:"result,omitempty"`
	Size     int64     `json:"size"`
	// Trace is the stream of the recording's processes, empty without any.
	Trace string `json:"trace,omitempty"`
	// Untraced is why this recorder recorded no processes at all. It is empty
	// too for a recording of an older one.
	Untraced string `json:"untraced,omitempty"`
}
type run struct {
	meta
	trace *trace
	// traced is how much of Size is the trace's store.
	traced int64
}
type store struct {
	sync.Mutex
	root        *os.Root
	used, limit int64
	maxAge      time.Duration
	// maxTrace is how large the process store of one recording may grow.
	maxTrace int64
	runs     map[string]*run
	// sampler lists the host's processes once a tick for all recordings.
	sampler *process.Sampler
	members func(target.Cgroup) func() (map[int]bool, error)
}

func (s *store) newTrace(id string) *trace {
	return &trace{dir: filepath.Join(s.root.Name(), id, traceDir), ready: make(chan struct{})}
}

func openStore(dir string, limits Limits) (*store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	s := &store{root: root, limit: limits.MaxBytes, maxAge: limits.MaxAge, maxTrace: limits.MaxProcessBytes, runs: map[string]*run{}, sampler: process.NewSampler(),
		members: func(group target.Cgroup) func() (map[int]bool, error) { return group.PIDs }}
	if err := s.load(); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return s, nil
}

func (s *store) load() error {
	dirs, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() || !validID.MatchString(d.Name()) {
			continue
		}
		r := new(run)
		b, err := s.root.ReadFile(filepath.Join(d.Name(), "meta"))
		if err != nil {
			return err
		}
		if err = json.Unmarshal(b, &r.meta); err != nil {
			return err
		}
		if r.ID != d.Name() {
			return errors.New("recording ID mismatch")
		}
		r.trace = s.newTrace(r.ID)
		close(r.trace.ready)
		if err := s.measure(r); err != nil {
			return err
		}
		s.runs[r.ID] = r
		s.used += r.Size
		if r.Finished.IsZero() {
			if err := s.finish(r, "", "recording interrupted by restart"); err != nil {
				return err
			}
		}
	}
	return s.prune(0)
}

// measure takes r's size from its files.
func (s *store) measure(r *run) (err error) {
	files, err := fs.ReadDir(s.root.FS(), r.ID)
	if err != nil {
		return err
	}
	if r.traced, err = r.trace.size(); err != nil {
		return err
	}
	r.Size = reserve + r.traced
	for _, f := range files {
		if f.IsDir() || f.Name() == "meta" || f.Name() == "pending" {
			continue
		}
		info, err := f.Info()
		if err != nil {
			return err
		}
		r.Size += info.Size()
	}
	return nil
}
func (s *store) save(r *run) error {
	b, err := json.Marshal(r.meta)
	if err != nil {
		return err
	}
	if len(b) > reserve {
		return errors.New("metadata too large")
	}
	pending := filepath.Join(r.ID, "pending")
	if err = s.root.WriteFile(pending, b, 0600); err != nil {
		return err
	}
	return s.root.Rename(pending, filepath.Join(r.ID, "meta"))
}
func (s *store) start(m meta) (*run, error) {
	if !validID.MatchString(m.ID) || s.runs[m.ID] != nil || m.Started.IsZero() {
		return nil, errors.New("invalid or duplicate recording")
	}
	if err := s.prune(reserve); err != nil {
		return nil, err
	}
	m.Trace, m.Untraced = "", ""
	r := &run{meta: m, trace: s.newTrace(m.ID)}
	r.Size = reserve
	r.Finished = time.Time{}
	if err := s.root.Mkdir(r.ID, 0700); err != nil {
		return nil, err
	}
	if err := s.save(r); err != nil {
		return nil, errors.Join(err, s.root.RemoveAll(r.ID))
	}
	s.used += reserve
	s.runs[r.ID] = r
	return r, nil
}
func (s *store) finish(r *run, result, reason string) error {
	r.Finished = time.Now().UTC()
	r.Result = result
	if r.Reason == "" {
		r.Reason = reason
	}
	return s.save(r)
}
func (s *store) prune(extra int64) error {
	var done []*run
	for _, r := range s.runs {
		if !r.Finished.IsZero() {
			done = append(done, r)
		}
	}
	sort.Slice(done, func(i, j int) bool { return done[i].Finished.Before(done[j].Finished) })
	for _, r := range done {
		if time.Since(r.Finished) < s.maxAge && s.used+extra <= s.limit {
			break
		}
		if err := errors.Join(r.trace.remove(), s.root.RemoveAll(r.ID)); err != nil {
			return err
		}
		delete(s.runs, r.ID)
		s.used -= r.Size
	}
	if s.used+extra > s.limit {
		return fmt.Errorf("recording capacity reached (%d bytes)", s.limit)
	}
	return nil
}
func (s *store) append(r *run, kind string, b []byte) error {
	extra := int64(len(b) + 1)
	if s.used+extra > s.limit {
		if err := s.prune(extra); err != nil {
			return err
		}
	}
	f, err := s.root.OpenFile(filepath.Join(r.ID, kind), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	n, err := f.Write(append(b, '\n'))
	s.used += int64(n)
	r.Size += int64(n)
	return errors.Join(err, f.Close())
}
