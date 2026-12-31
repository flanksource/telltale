package recording

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale/pkg/traceserve"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/process"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
)

const (
	traceDir = "trace"
	// traceForever outlasts every recording: the recording's own limits remove
	// its store, never the store's.
	traceForever = 100 * 365 * 24 * time.Hour
	// traceIdle is how long the store of a finished recording stays open after
	// its last read.
	traceIdle = time.Minute

	// facetsEvery is how often open files and sockets are read: they take most
	// of a store's space, and are read by the process, not by the second.
	facetsEvery = 5 * time.Second
	// failedTicks is how many readings in a row may fail. All recordings share
	// one listing of the host, so a bad one must not end them all.
	failedTicks = 10
)

var captureParams = json.RawMessage(`{"facets":["files","sockets","connections"]}`)

// trace is the process store of a recording: written while it is recorded,
// and reopened to be read afterwards.
type trace struct {
	dir string
	// ready is closed once the capture has started or failed to.
	ready chan struct{}

	// mu is held to read while a request is served, and to write while the
	// store is opened or closed.
	mu      sync.RWMutex
	runtime *tracing.Runtime
	handler http.Handler
	release func() error
	session *query.Session
	removed bool

	usedMu sync.Mutex
	used   time.Time
}

func traceKinds(sampler *process.Sampler, options processcapture.KindOptions) (*tracing.Kinds, error) {
	options.FacetsEvery, options.FailedTicks = facetsEvery, failedTicks
	options.NoFacetIndex = true // the trace routes read by sequence number
	kinds := tracing.NewKinds()
	return kinds, kinds.RegisterKind(processcapture.Kind, processcapture.NewKind(sampler, options))
}

// start captures the processes of options into a new store, and returns the
// capture's stream.
func (t *trace) start(sampler *process.Sampler, options processcapture.KindOptions) (string, error) {
	kinds, err := traceKinds(sampler, options)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.open(kinds); err != nil {
		return "", err
	}
	managed, err := t.runtime.Start(dbcontext.New(), tracing.StartRequest{Kind: processcapture.Kind, Params: captureParams})
	if err != nil {
		return "", errors.Join(err, t.closeStore(), os.RemoveAll(t.dir))
	}
	t.session = managed.Session()
	events := t.session.Snapshot().Events
	if events == nil {
		t.session.Stop("no stream")
		<-t.session.Done()
		return "", errors.Join(errors.New("the process capture names no stream"), t.closeStore())
	}
	return events.Stream, nil
}

// open needs mu held to write.
func (t *trace) open(kinds *tracing.Kinds) error {
	runtime, release, err := traceserve.Open(traceserve.OpenOptions{
		Dir: t.dir, Kinds: kinds, Retention: traceForever, Registry: query.RegistryOptions{MaxDuration: traceForever},
	})
	if err != nil {
		return err
	}
	handler, err := traceserve.Handler(runtime)
	if err != nil {
		return errors.Join(err, release())
	}
	t.runtime, t.handler, t.release = runtime, handler, release
	t.touch()
	return nil
}

// closeStore needs mu held to write.
func (t *trace) closeStore() error {
	if t.release == nil {
		return nil
	}
	release := t.release
	t.runtime, t.handler, t.release, t.session = nil, nil, nil, nil
	return release()
}

// stop ends the capture with a last reading and closes the store. It returns
// what the capture failed with, or missed.
func (t *trace) stop() error {
	t.mu.RLock()
	session, runtime := t.session, t.runtime
	t.mu.RUnlock()
	session.Stop("recording ended")
	<-session.Done()
	ended := session.Snapshot()
	var err error
	if failed := cmp.Or(ended.Error, ended.Warning); failed != "" {
		err = errors.New(failed)
	}
	meta, metaErr := runtime.Results.Backend.Meta(context.Background(), ended.Events.Stream)
	switch {
	case metaErr != nil && !errors.Is(metaErr, recordstore.ErrNotFound):
		err = errors.Join(err, metaErr)
	case err == nil && meta.HighSeq == 0:
		err = errors.New("run ended before process sampling completed")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return errors.Join(err, t.closeStore())
}

// serve answers r from the store, opening it when it is closed.
func (t *trace) serve(w http.ResponseWriter, r *http.Request) error {
	t.mu.RLock()
	for t.handler == nil {
		t.mu.RUnlock()
		if err := t.reopen(); err != nil {
			return err
		}
		t.mu.RLock()
	}
	defer t.mu.RUnlock()
	t.touch()
	t.handler.ServeHTTP(w, r)
	return nil
}

var errScanned = errors.New("enough records")

// seqAfter is the number of the count'th record of stream after the number
// after, or 0 when count is 0.
func (t *trace) seqAfter(ctx context.Context, stream string, after int64, count int) (int64, error) {
	if count == 0 {
		return 0, nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.runtime == nil {
		return 0, fs.ErrNotExist
	}
	last := int64(0)
	err := t.runtime.Results.Backend.Scan(ctx, stream, after, func(seq int64, _ recordstore.Row) error {
		last = seq
		if count--; count == 0 {
			return errScanned
		}
		return nil
	})
	if errors.Is(err, errScanned) {
		err = nil
	}
	return last, err
}

func (t *trace) reopen() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handler != nil {
		return nil
	}
	if t.removed {
		return fs.ErrNotExist
	}
	if _, err := os.Stat(t.dir); err != nil {
		return err
	}
	kinds, err := traceKinds(process.NewSampler(), processcapture.KindOptions{})
	if err != nil {
		return err
	}
	return t.open(kinds)
}

// remove closes the store for good.
func (t *trace) remove() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.removed = true
	return t.closeStore()
}

// closeIdle closes a store that nothing writes or has read of late.
func (t *trace) closeIdle(now time.Time) (bool, error) {
	t.usedMu.Lock()
	idle := now.Sub(t.used) >= traceIdle
	t.usedMu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !idle || t.release == nil || t.session != nil {
		return false, nil
	}
	return true, t.closeStore()
}

// ended is closed once the capture has ended by itself or was stopped.
func (t *trace) ended() <-chan struct{} {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.session.Done()
}

func (t *trace) live() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.session != nil
}

func (t *trace) touch() {
	t.usedMu.Lock()
	defer t.usedMu.Unlock()
	t.used = time.Now()
}

// size is what the store takes on disk, with SQLite's own files.
func (t *trace) size() (int64, error) {
	var total int64
	err := filepath.WalkDir(t.dir, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			var info fs.FileInfo
			if info, err = entry.Info(); err == nil {
				total += info.Size()
			}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // SQLite removes its own files as it goes
		}
		return err
	})
	return total, err
}

// captureReason is err without the command lines that a listing of the host
// may hold, which can be those of other recordings.
func captureReason(err error, mask func(string) string) string {
	if _, failed, ok := strings.Cut(err.Error(), processcapture.ErrReadings.Error()); ok {
		failed, _, _ = strings.Cut(failed, "\n")
		return processcapture.ErrReadings.Error() + failed
	}
	if strings.Contains(err.Error(), process.ErrList.Error()) {
		return "process capture failed: the host's processes could not be listed"
	}
	if errors.Is(err, errTraceFull) {
		return fmt.Sprintf("process capture ended: %v", errTraceFull)
	}
	reason := mask(fmt.Sprintf("process capture failed: %v", err))
	return strings.ToValidUTF8(reason[:min(len(reason), maxReason)], "")
}

// maxReason bounds a reason, which the recording's metadata must have room for.
const maxReason = 500

var (
	errNoMask    = errors.New("the sender did not name the secrets to mask, not even as an empty list, so it may be too old")
	errTraceFull = errors.New("the process records reached the most that one recording may take")
)

// observe records the processes of r until ctx ends. A failure is the
// recording's reason, and ends nothing but this capture.
func (s *store) observe(ctx context.Context, r *run, h header) {
	mask, err := newMask(h.Mask)
	if h.Mask == nil {
		err = errNoMask
	}
	if err != nil {
		// Not even masked: there is nothing to mask it with.
		s.untraced(r, fmt.Sprintf("processes are not recorded: %v", err))
		return
	}
	stream, err := r.trace.start(s.sampler, processcapture.KindOptions{PIDs: s.members(h.Group), Mask: mask})
	if err != nil {
		s.untraced(r, captureReason(err, mask))
		return
	}
	if err := s.captureProcesses(ctx, r, stream); err != nil {
		s.Lock()
		defer s.Unlock()
		r.because(captureReason(err, mask))
	}
}

func (r *run) because(reason string) {
	if r.Reason == "" {
		r.Reason = reason
	}
}

// untraced says why r has no process trace, before anyone may ask for it.
func (s *store) untraced(r *run, reason string) {
	defer close(r.trace.ready)
	s.Lock()
	defer s.Unlock()
	r.Untraced = reason
	r.because(reason)
	if err := s.save(r); err != nil {
		log.Printf("recording %s: %v", r.ID, err)
	}
}

func (s *store) captureProcesses(ctx context.Context, r *run, stream string) error {
	s.Lock()
	r.Trace = stream
	err := s.save(r)
	s.Unlock()
	close(r.trace.ready)
	if err == nil {
		err = s.whileCaptured(ctx, r)
	}
	return errors.Join(err, r.trace.stop(), s.account(r))
}

// whileCaptured counts r's store as it grows, until ctx or the capture ends.
func (s *store) whileCaptured(ctx context.Context, r *run) error {
	ended := r.trace.ended()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ended:
			return nil
		case <-ticker.C:
			if err := s.account(r); err != nil {
				return err
			}
			s.Lock()
			err := s.prune(0)
			if err == nil && r.traced > s.maxTrace {
				err = errTraceFull
			}
			s.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

// account brings r's size, and the total, up to what its store takes now.
func (s *store) account(r *run) error {
	size, err := r.trace.size()
	if err != nil {
		return err
	}
	s.Lock()
	defer s.Unlock()
	if s.runs[r.ID] == r {
		s.used += size - r.traced
		r.Size += size - r.traced
		r.traced = size
	}
	return nil
}

// sweep closes the stores that are no longer read, and removes what the limits
// no longer keep.
func (s *store) sweep(now time.Time) error {
	s.Lock()
	runs := slices.Collect(maps.Values(s.runs))
	s.Unlock()
	var errs []error
	for _, r := range runs {
		closed, err := r.trace.closeIdle(now)
		if closed {
			err = errors.Join(err, s.account(r))
		}
		errs = append(errs, err)
	}
	s.Lock()
	defer s.Unlock()
	return errors.Join(append(errs, s.prune(0))...)
}
