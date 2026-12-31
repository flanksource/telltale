package processcapture

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/flanksource/telltale/pkg/tracing/process"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

// facetSchedule is when what each process has open is read (KindOptions.FacetsEvery).
type facetSchedule struct {
	every, interval time.Duration
	now             time.Time
	final           bool
	readAt          map[string]time.Time
}

func (s *facetSchedule) begin(now time.Time, final bool) { s.now, s.final = now, final }

// due allows for ticks that come a little early.
func (s *facetSchedule) due(key string) bool {
	last, read := s.readAt[key]
	return s.final || !read || s.now.Sub(last) >= s.every-s.interval/2
}

// stands reports that key was read before and is not due.
func (s *facetSchedule) stands(key string) bool { return !s.due(key) }

func (s *facetSchedule) done(key string) {
	if s.readAt == nil {
		s.readAt = map[string]time.Time{}
	}
	s.readAt[key] = s.now
}

func (s *facetSchedule) forget(key string) { delete(s.readAt, key) }

// ErrReadings ends a capture whose readings failed KindOptions.FailedTicks
// times in a row. Its text holds nothing of what was read.
var ErrReadings = errors.New("process readings failed")

// errStore is a store that refused an observation.
var errStore = errors.New("store process records")

// outage counts the readings that failed.
type outage struct {
	allowed    int
	interval   time.Duration
	row, total int
	unlisted   bool
}

// tolerate is nil for a failure that the next tick may heal.
func (o *outage) tolerate(err error) error {
	if err == nil {
		o.row = 0
		return nil
	}
	if o.allowed == 0 || errors.Is(err, errStore) || errors.Is(err, target.ErrUnsupportedSeam) || errors.Is(err, target.ErrInvalidTarget) {
		return err
	}
	o.row++
	o.total++
	o.unlisted = errors.Is(err, process.ErrList)
	if o.row >= o.allowed {
		return fmt.Errorf("%w for %d s: %s", ErrReadings, o.seconds(), o.cause())
	}
	return nil
}

func (o *outage) seconds() int {
	return int(math.Ceil((time.Duration(o.total) * o.interval).Seconds()))
}

func (o *outage) cause() string {
	if o.unlisted {
		return "the host's processes could not be listed"
	}
	return "the processes could not be read"
}

// message says what is missing from a capture that went on, or is empty.
func (o *outage) message() string {
	if o.total == 0 {
		return ""
	}
	return fmt.Sprintf("%v for %d s: %s", ErrReadings, o.seconds(), o.cause())
}

// finish takes the last reading. If only that fails, what is known is stored.
func (r *capture) finish(ctx context.Context) error {
	err := r.observe(ctx, true)
	if err == nil {
		return nil
	}
	if err := r.outage.tolerate(err); err != nil && !errors.Is(err, ErrReadings) {
		return err
	}
	return r.flush(ctx)
}

// flush stores the peaks without a new reading.
func (r *capture) flush(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.store.Apply(ctx, Observation{At: time.Now().UTC(), Tick: r.store.tick + 1, Final: true}); err != nil {
		return fmt.Errorf("%w: %w", errStore, err)
	}
	return nil
}
