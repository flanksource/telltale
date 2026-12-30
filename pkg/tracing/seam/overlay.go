package seam

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/telltale/pkg/tracing"
)

const (
	// maxSocketPath is the shortest limit on a Unix socket's path, macOS's.
	maxSocketPath = 103
	// drainTimeout bounds how long a stopped capture waits for what the
	// command's processes had already sent.
	drainTimeout = 2 * time.Second
)

type socketKey struct{}

// socket takes the events that the go run it is exported to reports.
type socket struct {
	listener *net.UnixListener
	dir      string
	mu       sync.Mutex
	open     map[net.Conn]struct{}
	readers  sync.WaitGroup
}

func listen() (*socket, error) {
	dir, err := os.MkdirTemp("", "telltale-go-")
	if err == nil && len(filepath.Join(dir, "go.sock")) > maxSocketPath {
		if err = os.Remove(dir); err == nil {
			dir, err = os.MkdirTemp("/tmp", "telltale-go-")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("overlay socket: %w", err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "go.sock"), Net: "unix"})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("overlay socket: %w", err), os.RemoveAll(dir))
	}
	return &socket{listener: listener, dir: dir, open: map[net.Conn]struct{}{}}, nil
}

func (s *socket) close() error {
	err := s.listener.Close()
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return errors.Join(err, os.RemoveAll(s.dir))
}

func PrepareOverlay[T any](ctx dbcontext.Context, env string, out tracing.Emitter[T]) (dbcontext.Context, func() error, error) {
	s, err := listen()
	if err != nil {
		return ctx, nil, err
	}
	out.Export(env, s.listener.Addr().String())
	return ctx.WithValue(socketKey{}, s), s.close, nil
}

// ServeOverlay emits the reports of every process that connects until ctx is done,
// then what they had sent by then.
func ServeOverlay[T any](ctx context.Context, out tracing.Emitter[T], receive func(json.RawMessage) error) error {
	s, ok := ctx.Value(socketKey{}).(*socket)
	if !ok {
		return errors.New("overlay socket was not prepared")
	}
	stop := context.AfterFunc(ctx, func() {
		// What is waiting to be accepted still is, for this long.
		_ = s.listener.SetDeadline(time.Now().Add(100 * time.Millisecond))
		s.mu.Lock()
		defer s.mu.Unlock()
		for conn := range s.open {
			_ = conn.SetReadDeadline(time.Now().Add(drainTimeout))
		}
	})
	defer stop()
	defer s.readers.Wait()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("overlay socket: %w", err)
		}
		s.mu.Lock()
		s.open[conn] = struct{}{}
		if ctx.Err() != nil {
			_ = conn.SetReadDeadline(time.Now().Add(drainTimeout))
		}
		s.mu.Unlock()
		s.readers.Go(func() {
			defer func() {
				s.mu.Lock()
				delete(s.open, conn)
				s.mu.Unlock()
				_ = conn.Close()
			}()
			lines := json.NewDecoder(bufio.NewReader(conn))
			for {
				var raw json.RawMessage
				err := lines.Decode(&raw)
				if errors.Is(err, io.EOF) || errors.Is(err, os.ErrDeadlineExceeded) {
					return
				}
				if err == nil {
					err = receive(raw)
				}
				if err != nil {
					out.Warn(fmt.Sprintf("Go overlay report: %v", err))
					return
				}
			}
		})
	}
}
