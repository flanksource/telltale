package accessgateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	// keep is how long a credential without an end is used before it is read again.
	keep = time.Minute
	// loading is how long one lookup may take.
	loading = 30 * time.Second
	// pause is how long a source is left alone after it failed, and a new credential is
	// kept though its service refuses it. Otherwise each request would ask the source,
	// which can be a person who has to approve.
	pause = 10 * time.Second
)

// loaded is a connection with its credentials.
type loaded struct {
	// transport adds the credential to each request.
	transport http.RoundTripper
	// header is what a gateway that runs elsewhere sends in place of transport.
	header *Header
	// address is what the credential is for, and goes nowhere else.
	address *url.URL
	// end is when the credential stops working, or zero, and endless whether any part of
	// it has none.
	end     time.Time
	endless bool

	since, until time.Time
}

// loader keeps the credentials of one connection for as long as they are good. It looks
// for them when they are needed, one lookup at a time.
type loader struct {
	load func(context.Context) (*loaded, error)
	now  func() time.Time
	// early is how long before its end a credential is read again, if it lasts longer.
	early time.Duration

	mu     sync.Mutex
	kept   *loaded
	flight *flight
	// failed is the last failure, which holds until retry.
	failed error
	retry  time.Time
}

// flight is a lookup that requests wait for.
type flight struct {
	done chan struct{}
	got  *loaded
	err  error
}

func newLoader(now func() time.Time, early time.Duration, load func(context.Context) (*loaded, error)) *loader {
	return &loader{load: load, now: now, early: early}
}

func (l *loader) get(ctx context.Context) (*loaded, error) {
	l.mu.Lock()
	if l.kept != nil && l.now().Before(l.kept.until) {
		defer l.mu.Unlock()
		return l.kept, nil
	}
	if l.flight == nil && l.failed != nil && l.now().Before(l.retry) {
		defer l.mu.Unlock()
		return nil, l.failed
	}
	waiting := l.flight
	if waiting == nil {
		waiting = &flight{done: make(chan struct{})}
		l.flight = waiting
		// Others wait for it too, so it does not end with this request.
		go l.run(context.WithoutCancel(ctx), waiting)
	}
	l.mu.Unlock()
	select {
	case <-waiting.done:
		return waiting.got, waiting.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *loader) run(ctx context.Context, f *flight) {
	ctx, cancel := context.WithTimeout(ctx, loading)
	defer cancel()
	got, err := l.load(ctx)
	if err == nil {
		got.since = l.now()
		got.until, err = until(got.since, got, l.early)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		f.got, l.kept = got, got
	}
	l.failed, l.retry = err, l.now().Add(pause)
	f.err, l.flight = err, nil
	close(f.done)
}

// drop forgets a credential that its service refused, if it is still the one in use and
// not a new one.
func (l *loader) drop(refused *loaded) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.kept == refused && !l.now().Before(refused.since.Add(pause)) {
		l.kept = nil
	}
}

// until is when to look for a credential again: some time before its end.
func until(now time.Time, got *loaded, before time.Duration) (time.Time, error) {
	again := now.Add(keep)
	if got.end.IsZero() {
		return again, nil
	}
	left := got.end.Sub(now)
	if left <= 0 {
		return time.Time{}, says(errors.New("what its source gave is over already"))
	}
	early := got.end.Add(-min(before, left/2))
	if got.endless && again.Before(early) {
		return again, nil
	}
	return early, nil
}
