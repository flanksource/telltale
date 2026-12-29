// Package hub is the service that introduces devices to a vault network, passes
// drafts between administrators and tells people that something waits for them. It
// answers on the internet, on a tailnet, or on both, and each of these is a Place.
package hub

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Place is somewhere that a hub answers, with its settings.
type Place interface {
	// Validate finds settings that cannot work, without opening anything.
	Validate() error
	Open(ctx context.Context) (Door, error)
}

// Door is a place that is open.
type Door interface {
	net.Listener
	// Caller is who sent a request, or nil where nothing says who that is. An error
	// refuses the request: see ErrToken and ErrUnavailable.
	Caller(r *http.Request) (*identity.Caller, error)
}

var (
	// ErrToken is a token that a door does not take, or that is missing.
	ErrToken = errors.New("the token is not accepted")
	// ErrUnavailable is when a door cannot find out who calls now.
	ErrUnavailable = errors.New("who calls cannot be checked now")
)

// Open opens every place, or none.
func Open(ctx context.Context, places ...Place) ([]Door, error) {
	if len(places) == 0 {
		return nil, errors.New("a hub needs somewhere to answer")
	}
	for _, p := range places {
		if err := p.Validate(); err != nil {
			return nil, err
		}
	}
	var doors []Door
	for _, p := range places {
		door, err := p.Open(ctx)
		if err != nil {
			for _, d := range doors {
				err = errors.Join(err, d.Close())
			}
			return nil, err
		}
		doors = append(doors, door)
	}
	return doors, nil
}

type callerKey struct{}

// Caller is who sent the request of a context, or nil if nobody knows.
func Caller(ctx context.Context) *identity.Caller {
	caller, _ := ctx.Value(callerKey{}).(*identity.Caller)
	return caller
}

func admit(door Door, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, err := door.Caller(r)
		switch {
		case errors.Is(err, ErrToken):
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, ErrToken.Error(), http.StatusUnauthorized)
			return
		case errors.Is(err, ErrUnavailable):
			http.Error(w, ErrUnavailable.Error()+": try again", http.StatusServiceUnavailable)
			return
		case err != nil:
			http.Error(w, "nobody knows who calls", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller)))
	})
}

// Serve answers at every door until the context ends or one of them fails, and
// closes them all.
func Serve(ctx context.Context, handler http.Handler, doors ...Door) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var running sync.WaitGroup
	for _, door := range doors {
		server := &http.Server{Handler: admit(door, handler), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
		running.Go(func() {
			if err := server.Serve(door); !errors.Is(err, http.ErrServerClosed) {
				stop(err)
			}
		})
		running.Go(func() {
			<-ctx.Done()
			ending, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if server.Shutdown(ending) != nil {
				_ = server.Close()
			}
		})
	}
	running.Wait()
	if err := context.Cause(ctx); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
