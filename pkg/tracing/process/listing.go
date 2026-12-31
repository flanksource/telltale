package process

import (
	"context"
	"fmt"
	"strings"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
)

// MaxCommandBytes is as much of a command line as a listing keeps: a process
// may have one of megabytes, and every capture holds the latest listing.
const MaxCommandBytes = 64 << 10

// listTimeout is how long a listing of the host may take before it has failed.
const listTimeout = 5 * time.Second

// listing is one reading of the host's processes, which all that ask for one
// meanwhile share.
type listing struct {
	started time.Time
	done    chan struct{}
	err     error
}

// list starts a listing, or joins the one that runs, and returns once it is
// taken, has failed, or takes longer than listTimeout. One that does not end
// even then, as of a ps the kernel can't kill, is not started again.
func (s *Sampler) list(ctx context.Context) error {
	s.mu.Lock()
	running := s.running
	if running == nil {
		if s.listed != nil && time.Since(s.listedAt) < reuseWithin {
			s.mu.Unlock()
			return nil
		}
		running = &listing{started: time.Now(), done: make(chan struct{})}
		s.running = running
		go s.take(running)
	}
	s.mu.Unlock()
	overdue := time.NewTimer(time.Until(running.started.Add(s.timeout)))
	defer overdue.Stop()
	select {
	case <-running.done:
		return running.err
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrList, ctx.Err())
	case <-overdue.C:
		return fmt.Errorf("%w: ps took longer than %s", ErrList, s.timeout)
	}
}

func (s *Sampler) take(running *listing) {
	defer close(running.done)
	// Not the context of who asked first: others may wait for this one too.
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	listed, err := s.discover(ctx, clickyprocess.SnapshotOptions{})
	if err == nil {
		listed = cutCommands(listed)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = nil
	if err != nil {
		running.err = fmt.Errorf("%w: %w", ErrList, err)
		return
	}
	s.listed, s.listedAt = listed, time.Now().UTC()
	s.rates.forget(listed.All())
}

// cutCommands is listed with no command longer than MaxCommandBytes.
func cutCommands(listed *clickyprocess.Snapshot) *clickyprocess.Snapshot {
	processes := listed.All()
	cut := false
	for i := range processes {
		if command := processes[i].Command; len(command) > MaxCommandBytes {
			// A copy, so the whole one can be freed.
			processes[i].Command, cut = strings.Clone(command[:MaxCommandBytes]), true
		}
	}
	if !cut {
		return listed
	}
	return clickyprocess.NewSnapshot(processes)
}
