package exec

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
	"regexp"
	"sync"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/telltale/internal/gooverlay"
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

// socket takes the commands that the go run it is exported to reports.
type socket struct {
	listener *net.UnixListener
	dir      string
	mu       sync.Mutex
	open     map[net.Conn]struct{}
	readers  sync.WaitGroup
}

func listen() (*socket, error) {
	dir, err := os.MkdirTemp("", "telltale-exec-")
	if err == nil && len(filepath.Join(dir, "exec.sock")) > maxSocketPath {
		if err = os.Remove(dir); err == nil {
			dir, err = os.MkdirTemp("/tmp", "telltale-exec-")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("exec socket: %w", err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "exec.sock"), Net: "unix"})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("exec socket: %w", err), os.RemoveAll(dir))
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

func prepareProxy(ctx dbcontext.Context, out tracing.Emitter[ExecRecord]) (dbcontext.Context, func() error, error) {
	s, err := listen()
	if err != nil {
		return ctx, nil, err
	}
	out.Export(gooverlay.SocketEnv, s.listener.Addr().String())
	return ctx.WithValue(socketKey{}, s), s.close, nil
}

// serve emits the reports of every process that connects until ctx is done,
// then what they had sent by then.
func (s *socket) serve(ctx context.Context, name string, out tracing.Emitter[ExecRecord]) error {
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
			return fmt.Errorf("exec socket: %w", err)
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
			if err := read(conn, name, out); err != nil {
				out.Warn(err.Error())
			}
		})
	}
}

func read(conn io.Reader, name string, out tracing.Emitter[ExecRecord]) error {
	lines := json.NewDecoder(bufio.NewReader(conn))
	for {
		var record ExecRecord
		err := lines.Decode(&record.Record)
		if errors.Is(err, io.EOF) || errors.Is(err, os.ErrDeadlineExceeded) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("a process's report of its commands: %w", err)
		}
		if match, _ := filepath.Match(name, filepath.Base(record.Name)); !match {
			continue
		}
		for i, arg := range record.Args {
			record.Args[i] = urlUserInfo.ReplaceAllString(arg, "$1")
		}
		out.TryEmit(record)
	}
}

// urlUserInfo is a URL's credentials: masking keeps the user name, which is
// where a Git token often is.
var urlUserInfo = regexp.MustCompile(`(://)[^/\s@]+@`)
