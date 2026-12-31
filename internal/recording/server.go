package recording

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"syscall"
	"time"

	"github.com/flanksource/commons/properties"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/spf13/pflag"
)

// Options configure the recording daemon.
type Options struct {
	Socket, DataDir, Version string
	Limits
}

// Limits are how much is kept. Finished recordings are removed after MaxAge, and the oldest first
// once all recordings exceed MaxBytes. A recording's processes are recorded until they take
// MaxProcessBytes, so that no job alone pushes out the recordings of others.
type Limits struct {
	MaxAge                    time.Duration
	MaxBytes, MaxProcessBytes int64
}

// BindLimits adds the retention flags.
func (o *Options) BindLimits(flags *pflag.FlagSet) {
	o.Limits = Limits{MaxAge: 7 * 24 * time.Hour, MaxBytes: 20 << 30, MaxProcessBytes: 1 << 30}
	flags.DurationVar(&o.MaxAge, "recording-max-age", o.MaxAge, "Remove finished recordings after this time")
	flags.Var((*byteSize)(&o.MaxBytes), "recording-max-size", "Remove the oldest finished recordings beyond this total size")
	flags.Var((*byteSize)(&o.MaxProcessBytes), "recording-max-process-size", "Stop recording the processes of a recording once they take this size")
}

type byteSize int64

func (b byteSize) String() string { return strconv.FormatInt(int64(b), 10) }
func (byteSize) Type() string     { return "size" }
func (b *byteSize) Set(value string) error {
	size, err := properties.ParseBytes(value)
	if err != nil {
		return err
	}
	*b = byteSize(size)
	return nil
}

func (o Options) validate() error {
	if !filepath.IsAbs(o.Socket) {
		return errors.New("absolute recording socket required")
	}
	if o.MaxAge <= 0 || o.MaxBytes < reserve {
		return fmt.Errorf("recordings require a positive maximum age and at least %d bytes, got %s and %d", reserve, o.MaxAge, o.MaxBytes)
	}
	if o.MaxProcessBytes <= 0 {
		return fmt.Errorf("the process records of a recording require a positive maximum size, got %d", o.MaxProcessBytes)
	}
	return nil
}

// removeStaleSocket deletes a socket that a killed daemon left behind. A live daemon answers and is kept.
func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s exists and is not a socket", path)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		return errors.Join(fmt.Errorf("another recorder is serving %s", path), conn.Close())
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return err
	}
	return os.Remove(path)
}

func Serve(ctx context.Context, options Options) error {
	if err := options.validate(); err != nil {
		return err
	}
	if err := removeStaleSocket(options.Socket); err != nil {
		return err
	}
	listener, err := net.Listen("unix", options.Socket)
	if err != nil {
		return err
	}
	defer func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Print(err)
		}
	}()
	if err = os.Chmod(options.Socket, 0600); err != nil {
		return err
	}
	s, err := openStore(filepath.Join(options.DataDir, "recordings"), options.Limits)
	if err != nil {
		return err
	}
	defer func() {
		if err := s.root.Close(); err != nil {
			log.Print(err)
		}
	}()
	server := http.Server{Handler: s.routes(options.Version), ReadHeaderTimeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				if err := server.Close(); err != nil {
					log.Print(err)
				}
				return
			case <-ticker.C:
				if err := s.sweep(time.Now()); err != nil {
					log.Print(err)
				}
			}
		}
	}()
	return server.Serve(listener)
}

func (s *store) routes(version string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /recordings", s.capture)
	mux.HandleFunc("GET /recordings", s.query)
	mux.HandleFunc("GET /recordings/{id}/trace", s.describeTrace)
	mux.HandleFunc("GET /recordings/{id}/traces/{path...}", s.readTrace)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { s.health(w, version) })
	return mux
}

func (s *store) health(w http.ResponseWriter, version string) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	s.Lock()
	defer s.Unlock()
	active, incomplete := 0, 0
	for _, r := range s.runs {
		if r.Finished.IsZero() {
			active++
		}
		if r.Reason != "" {
			incomplete++
		}
	}
	if err := json.NewEncoder(w).Encode(map[string]interface{}{"pid": os.Getpid(), "version": version, "heapBytes": mem.Alloc, "active": active, "incomplete": incomplete, "count": len(s.runs), "bytes": s.used, "limit": s.limit, "days": s.maxAge.Hours() / 24}); err != nil {
		log.Print(err)
	}
}

type header struct {
	meta
	Group target.Cgroup `json:"group"`
	PID   int           `json:"pid"`
	// Mask are the job's secret values: they are replaced in what is recorded
	// of its processes, and are themselves never stored, logged or answered. A
	// producer that does not name them, not even as an empty list, may be one that
	// does not know of them.
	Mask []string `json:"mask"`
}
type frame struct {
	Kind    string          `json:"kind"`
	At      time.Time       `json:"at"`
	Text    string          `json:"text,omitempty"`
	Metrics json.RawMessage `json:"metrics,omitempty"`
	Result  string          `json:"result,omitempty"`
	Reason  string          `json:"reason,omitempty"`
}

func (s *store) capture(w http.ResponseWriter, req *http.Request) {
	scanner := bufio.NewScanner(req.Body)
	scanner.Buffer(nil, 2<<20)
	var h header
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &h) != nil || h.PID <= 0 || h.Group.Validate() != nil {
		http.Error(w, "invalid recording header", 400)
		return
	}
	s.Lock()
	r, err := s.start(h.meta)
	s.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(req.Context())
	go func() { defer close(done); s.observe(ctx, r, h) }()
	result, reason := "", "producer disconnected"
	var writeFailure string
	for scanner.Scan() {
		var f frame
		if json.Unmarshal(scanner.Bytes(), &f) != nil {
			reason = "invalid frame"
			break
		}
		if f.Kind == "finish" {
			result, reason = f.Result, f.Reason
			if writeFailure != "" {
				reason = writeFailure
			}
			break
		}
		if writeFailure != "" {
			continue
		}
		kind := "output"
		switch f.Kind {
		case "stdout", "stderr":
		case "metrics":
			kind = "metrics"
		default:
			reason = "invalid stream"
			goto end
		}
		s.Lock()
		err = s.append(r, kind, scanner.Bytes())
		s.Unlock()
		if err != nil {
			writeFailure = err.Error()
			s.Lock()
			r.Reason = writeFailure
			s.Unlock()
			cancel()
		}
	}
end:
	cancel()
	<-done
	if scanner.Err() != nil {
		reason = "recording stream read failed"
	}
	s.Lock()
	err = s.finish(r, result, reason)
	s.Unlock()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *store) query(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	w.Header().Set("Content-Type", "application/json")
	if q.Get("id") == "" {
		s.Lock()
		rows := make([]meta, 0, len(s.runs))
		for _, r := range s.runs {
			rows = append(rows, r.meta)
		}
		s.Unlock()
		sort.Slice(rows, func(i, j int) bool { return rows[i].Started.After(rows[j].Started) })
		if err := json.NewEncoder(w).Encode(rows); err != nil {
			log.Print(err)
		}
		return
	}
	s.Lock()
	r := s.runs[q.Get("id")]
	s.Unlock()
	if r == nil {
		http.Error(w, "recording expired or missing", 404)
		return
	}
	kind := q.Get("kind")
	switch kind {
	case "output", "metrics":
	default:
		http.Error(w, "unknown recording stream", 400)
		return
	}
	offset, err := strconv.ParseInt(q.Get("offset"), 10, 64)
	if q.Get("offset") != "" && (err != nil || offset < 0) {
		http.Error(w, "invalid offset", 400)
		return
	}
	page, err := s.readPage(r.ID, kind, offset)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if _, err := w.Write(page); err != nil {
		log.Print(err)
	}
}
func (s *store) readPage(id, kind string, offset int64) ([]byte, error) {
	var rows = []json.RawMessage{}
	more := false
	f, err := s.root.Open(filepath.Join(id, kind))
	if err == nil {
		defer func() {
			if err := f.Close(); err != nil {
				log.Print(err)
			}
		}()
		if _, err = f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
		reader := bufio.NewReader(f)
		start := offset
		for {
			b, err := reader.ReadBytes('\n')
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if offset-start >= 256<<10 || len(rows) >= 500 {
				more = true
				break
			}
			if !json.Valid(b) {
				return nil, fmt.Errorf("invalid recording offset %d", offset)
			}
			rows = append(rows, b)
			offset += int64(len(b))
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return json.Marshal(map[string]interface{}{"rows": rows, "next": offset, "more": more})
}
