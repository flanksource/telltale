package recording

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/flanksource/telltale/pkg/traceserve"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
)

// maxAnswer bounds one answer of the trace routes: a proxy in front of the
// socket may pass on whole answers only.
const maxAnswer = 8 << 20

type traceRefs struct {
	Tree    tracing.TraceRef `json:"tree"`
	Samples tracing.TraceRef `json:"samples"`
	Facets  tracing.TraceRef `json:"facets"`
}

type traceError struct {
	Code  string `json:"code"`
	Error string `json:"error"`
	// ToSeq ends the longest window after the one asked for that fits.
	ToSeq int64 `json:"toSeq,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Print(err)
	}
}

// traced is the recording that r names once its capture has started, or nil
// with the refusal written.
func (s *store) traced(w http.ResponseWriter, r *http.Request) (*run, meta) {
	s.Lock()
	found := s.runs[r.PathValue("id")]
	s.Unlock()
	if found == nil {
		writeJSON(w, http.StatusNotFound, traceError{Code: "recording_not_found", Error: "recording expired or missing"})
		return nil, meta{}
	}
	select {
	case <-found.trace.ready:
	case <-r.Context().Done():
		return nil, meta{}
	}
	s.Lock()
	info := found.meta
	s.Unlock()
	if info.Untraced != "" {
		writeJSON(w, http.StatusNotFound, traceError{Code: "process_capture_unavailable", Error: info.Untraced})
		return nil, meta{}
	}
	if info.Trace == "" {
		writeJSON(w, http.StatusNotFound, traceError{Code: "no_process_trace", Error: "this recording has no process trace"})
		return nil, meta{}
	}
	return found, info
}

// describeTrace answers which streams a recording's process trace is in.
func (s *store) describeTrace(w http.ResponseWriter, r *http.Request) {
	found, info := s.traced(w, r)
	if found == nil {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"live": found.trace.live(), "process": traceRefs{
		Tree:    tracing.TraceRef{Kind: processcapture.Kind, Stream: info.Trace},
		Samples: tracing.TraceRef{Kind: processcapture.MetricsTable, Stream: info.Trace + "-metrics"},
		Facets:  tracing.TraceRef{Kind: processcapture.FacetsTable, Stream: info.Trace + "-facets"},
	}})
}

// readable reports the paths of traceserve that only read a stream's records.
func readable(path string) bool {
	rest, ok := strings.CutPrefix("/"+path, traceserve.APIPrefix+"/traces/")
	if !ok {
		return false
	}
	kind, action, _ := strings.Cut(rest, "/")
	switch kind {
	case "kinds":
		return rest == kind
	case processcapture.Kind, processcapture.MetricsTable, processcapture.FacetsTable:
		return action == "seq" || action == "export"
	}
	return false
}

// readTrace serves the recording's store, read-only.
func (s *store) readTrace(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("path")
	if !readable(path) {
		writeJSON(w, http.StatusNotFound, traceError{Code: "unknown_route", Error: "no such trace route"})
		return
	}
	if format := r.URL.Query().Get("format"); strings.HasSuffix(path, "/export") && format != "ndjson" {
		writeJSON(w, http.StatusBadRequest, traceError{Code: "unsupported_format", Error: "records are read with format=ndjson"})
		return
	}
	found, _ := s.traced(w, r)
	if found == nil {
		return
	}
	request := r.Clone(r.Context())
	request.URL.Path, request.URL.RawPath = "/"+path, ""
	answer := &answer{header: http.Header{}, status: http.StatusOK}
	if err := answer.from(found.trace, request); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, traceError{Code: "recording_not_found", Error: "recording expired or missing"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, traceError{Code: "trace_unreadable", Error: err.Error()})
		return
	}
	answer.write(w)
}

// answer holds a response until the store is no longer needed, so a client
// that reads slowly never keeps a recording from ending.
type answer struct {
	header http.Header
	status int
	body   bytes.Buffer
	full   bool
	// toSeq is the last record that fits when full, 0 when not even one does.
	toSeq int64
}

var errAnswerFull = errors.New("answer exceeds the limit")

func (a *answer) Header() http.Header    { return a.header }
func (a *answer) WriteHeader(status int) { a.status = status }
func (a *answer) Write(p []byte) (int, error) {
	if a.body.Len()+len(p) > maxAnswer {
		a.body.Write(p[:maxAnswer-a.body.Len()])
		a.full = true
		return 0, errAnswerFull
	}
	return a.body.Write(p)
}

func (a *answer) from(source *trace, r *http.Request) error {
	if err := a.serve(source, r); err != nil || !a.full {
		return err
	}
	after := int64(0)
	if raw := r.URL.Query().Get("afterSeq"); raw != "" {
		var err error
		if after, err = strconv.ParseInt(raw, 10, 64); err != nil {
			return err
		}
	}
	whole := bytes.Count(a.body.Bytes(), []byte("\n"))
	var err error
	a.toSeq, err = source.seqAfter(r.Context(), r.URL.Query().Get("stream"), after, whole)
	return err
}

func (a *answer) serve(source *trace, r *http.Request) error {
	defer func() {
		// The handler aborts a download that could not be written whole.
		if failure := recover(); failure != nil && !a.full {
			panic(failure)
		}
	}()
	return source.serve(a, r)
}

func (a *answer) write(w http.ResponseWriter) {
	if a.full {
		refused := traceError{Code: "window_too_large", Error: "the window's records exceed one answer: read it in parts, up to toSeq first", ToSeq: a.toSeq}
		writeJSON(w, http.StatusRequestEntityTooLarge, refused)
		return
	}
	for name, values := range a.header {
		w.Header()[name] = values
	}
	w.WriteHeader(a.status)
	if _, err := w.Write(a.body.Bytes()); err != nil {
		log.Print(err)
	}
}
