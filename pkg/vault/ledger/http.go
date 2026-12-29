package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/mod/sumdb/note"
	"golang.org/x/mod/sumdb/tlog"
)

const maxBody = 4 << 20

// ConflictError is a witness's answer when it last cosigned another size.
type ConflictError struct{ Size int64 }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("the witness is at size %d", e.Size)
}

// Witness cosigns checkpoints of the logs it knows, if each extends the last.
// It serves C2SP's tlog-witness protocol.
type Witness struct {
	cosigner *Cosigner
	logs     map[string]note.Verifier
	path     string

	mu    sync.Mutex
	trees map[string]tlog.Tree
}

// NewWitness knows logs by their verifier keys, and keeps what it signed in a
// file.
func NewWitness(cosigner *Cosigner, logs []string, path string) (*Witness, error) {
	w := &Witness{cosigner: cosigner, logs: map[string]note.Verifier{}, path: path, trees: map[string]tlog.Tree{}}
	for _, encoded := range logs {
		v, err := note.NewVerifier(encoded)
		if err != nil {
			return nil, fmt.Errorf("the key of a ledger: %w", err)
		}
		w.logs[v.Name()] = v
	}
	return w, readLines(path, func(c checkpoint) error {
		w.trees[c.Origin] = c.Tree
		return nil
	})
}

func (w *Witness) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/add-checkpoint" {
		http.NotFound(out, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(out, r.Body, maxBody))
	if err != nil {
		http.Error(out, err.Error(), http.StatusBadRequest)
		return
	}
	lines, status, err := w.add(body)
	var conflict *ConflictError
	switch {
	case errors.As(err, &conflict):
		out.Header().Set("Content-Type", "text/x.tlog.size")
		out.WriteHeader(http.StatusConflict)
		_, _ = fmt.Fprintf(out, "%d\n", conflict.Size)
	case err != nil:
		http.Error(out, err.Error(), status)
	default:
		_, _ = out.Write(lines)
	}
}

func (w *Witness) add(body []byte) (lines []byte, status int, err error) {
	old, proof, signed, err := parseSubmission(body)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	origin, _, _ := bytes.Cut(signed, []byte("\n"))
	verifier := w.logs[string(origin)]
	if verifier == nil {
		return nil, http.StatusNotFound, fmt.Errorf("the ledger %q is unknown here", origin)
	}
	opened, err := note.Open(signed, note.VerifierList(verifier))
	if err != nil {
		return nil, http.StatusForbidden, err
	}
	c, err := parseCheckpoint(opened.Text)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	if old > c.N {
		return nil, http.StatusBadRequest, errors.New("the old size is larger than the new one")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	last := w.trees[c.Origin]
	if last.N != old {
		return nil, http.StatusConflict, &ConflictError{Size: last.N}
	}
	switch {
	case old == 0 && len(proof) > 0:
		return nil, http.StatusUnprocessableEntity, errors.New("a proof from nothing must be empty")
	case old == c.N && old > 0 && last.Hash != c.Hash:
		return nil, http.StatusUnprocessableEntity, errors.New("another tree of this size was cosigned before")
	case old > 0 && old < c.N:
		if err := tlog.CheckTree(proof, c.N, c.Hash, last.N, last.Hash); err != nil {
			return nil, http.StatusUnprocessableEntity, err
		}
	}
	if err := appendLine(w.path, c); err != nil {
		return nil, http.StatusInternalServerError, err
	}
	w.trees[c.Origin] = c.Tree
	text := &note.Note{Text: opened.Text}
	cosigned, err := note.Sign(text, w.cosigner)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	return cosigned[len(opened.Text)+1:], http.StatusOK, nil
}

func parseSubmission(body []byte) (old int64, proof tlog.TreeProof, signed []byte, err error) {
	head, rest, found := strings.Cut(string(body), "\n\n")
	lines := strings.Split(head, "\n")
	size, isOld := strings.CutPrefix(lines[0], "old ")
	if !found || !isOld || len(lines) > 64 {
		return 0, nil, nil, errors.New("that is not a checkpoint submission")
	}
	if old, err = strconv.ParseInt(size, 10, 64); err != nil || old < 0 {
		return 0, nil, nil, fmt.Errorf("the old size %q", size)
	}
	for _, line := range lines[1:] {
		hash, err := tlog.ParseHash(line)
		if err != nil {
			return 0, nil, nil, err
		}
		proof = append(proof, hash)
	}
	return old, proof, []byte(rest), nil
}

// SubmitTo is the client of a witness at a URL.
func SubmitTo(client *http.Client, address string) Submit {
	return func(ctx context.Context, old int64, proof tlog.TreeProof, signed []byte) ([]byte, error) {
		var body bytes.Buffer
		_, _ = fmt.Fprintf(&body, "old %d\n", old)
		for _, hash := range proof {
			_, _ = fmt.Fprintf(&body, "%s\n", hash)
		}
		body.WriteString("\n")
		body.Write(signed)
		answer, status, err := send(ctx, client, http.MethodPost, strings.TrimSuffix(address, "/")+"/add-checkpoint", &body, nil)
		if err != nil {
			return nil, err
		}
		switch status {
		case http.StatusOK:
			return answer, nil
		case http.StatusConflict:
			size, err := strconv.ParseInt(strings.TrimSpace(string(answer)), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("a conflict with size %q", answer)
			}
			return nil, &ConflictError{Size: size}
		}
		return nil, fmt.Errorf("status %d: %s", status, bytes.TrimSpace(answer))
	}
}

// Handler serves a log. Admit decides on each new entry, and Reader says which
// organization a request to read is from.
type Handler struct {
	// Path is what comes before the ledger's own paths, where there are several.
	Path   string
	Log    *Log
	Admit  func(ctx context.Context, e Entry) error
	Reader func(r *http.Request) (string, error)
}

func (h Handler) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	path, _ := strings.CutPrefix(r.URL.Path, h.Path)
	switch r.Method + " " + path {
	case "POST /v1/ledger/entries":
		h.append(out, r)
	case "GET /v1/ledger/entries":
		h.entries(out, r)
	case "GET /v1/ledger/checkpoint":
		h.checkpoint(out, r)
	default:
		http.NotFound(out, r)
	}
}

func (h Handler) append(out http.ResponseWriter, r *http.Request) {
	var e Entry
	if err := json.NewDecoder(http.MaxBytesReader(out, r.Body, maxBody)).Decode(&e); err != nil {
		http.Error(out, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.Admit(r.Context(), e); err != nil {
		http.Error(out, err.Error(), http.StatusForbidden)
		return
	}
	index, err := h.Log.Append(r.Context(), e)
	if err != nil {
		http.Error(out, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(out, map[string]int64{"index": index})
}

func (h Handler) entries(out http.ResponseWriter, r *http.Request) {
	reader, err := h.Reader(r)
	if err != nil {
		http.Error(out, err.Error(), http.StatusUnauthorized)
		return
	}
	from, err := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	if err != nil {
		http.Error(out, "from is not a number", http.StatusBadRequest)
		return
	}
	entries, err := h.Log.Entries(r.Context(), reader, from)
	if err != nil {
		http.Error(out, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(out, entries)
}

func (h Handler) checkpoint(out http.ResponseWriter, r *http.Request) {
	covering, err := parseCovering(r.URL.Query())
	if err != nil {
		http.Error(out, err.Error(), http.StatusBadRequest)
		return
	}
	signed, err := h.Log.Checkpoint(r.Context(), covering)
	if err != nil {
		http.Error(out, err.Error(), http.StatusServiceUnavailable)
		return
	}
	_, _ = out.Write(signed)
}

func (c *Covering) query() url.Values {
	query := url.Values{}
	if c == nil {
		return query
	}
	query.Set("covering", strconv.FormatInt(c.Index, 10))
	for _, name := range c.By {
		query.Add("by", name)
	}
	query.Set("need", strconv.Itoa(c.Need))
	return query
}

func parseCovering(query url.Values) (*Covering, error) {
	if query.Get("covering") == "" {
		return nil, nil
	}
	c := &Covering{By: query["by"]}
	var err error
	if c.Index, err = strconv.ParseInt(query.Get("covering"), 10, 64); err != nil || c.Index < 0 {
		return nil, errors.New("covering is not the number of an entry")
	}
	if query.Has("need") {
		if c.Need, err = strconv.Atoi(query.Get("need")); err != nil {
			return nil, errors.New("need is not a number")
		}
	}
	return c, nil
}

func writeJSON(out http.ResponseWriter, value any) {
	out.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(out).Encode(value)
}

// Client reads a log over HTTP and adds to it. Sign proves whom it reads for.
type Client struct {
	URL  string
	HTTP *http.Client
	Sign func(r *http.Request) error
}

func (c *Client) Checkpoint(ctx context.Context, covering *Covering) ([]byte, error) {
	return c.do(ctx, http.MethodGet, "/v1/ledger/checkpoint?"+covering.query().Encode(), nil)
}

func (c *Client) Entries(ctx context.Context, from int64) (entries []Entry, err error) {
	answer, err := c.do(ctx, http.MethodGet, "/v1/ledger/entries?from="+strconv.FormatInt(from, 10), nil)
	if err != nil {
		return nil, err
	}
	return entries, json.Unmarshal(answer, &entries)
}

// Append adds an entry.
func (c *Client) Append(ctx context.Context, e Entry) (int64, error) {
	body, err := json.Marshal(e)
	if err != nil {
		return 0, err
	}
	answer, err := c.do(ctx, http.MethodPost, "/v1/ledger/entries", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	var added struct {
		Index int64 `json:"index"`
	}
	return added.Index, json.Unmarshal(answer, &added)
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	answer, status, err := send(ctx, c.HTTP, method, strings.TrimSuffix(c.URL, "/")+path, body, c.Sign)
	if err != nil {
		return nil, fmt.Errorf("the ledger at %s: %w", c.URL, err)
	}
	if status == http.StatusUnauthorized && bytes.Contains(answer, []byte("unknown field")) {
		return nil, fmt.Errorf("the ledger at %s is of an older version than this program, and doesn't know how it reads: upgrade the ledger first", c.URL)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("the ledger at %s: status %d: %s", c.URL, status, bytes.TrimSpace(answer))
	}
	return answer, nil
}

func send(ctx context.Context, client *http.Client, method, address string, body io.Reader, sign func(*http.Request) error) ([]byte, int, error) {
	r, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, 0, err
	}
	if sign != nil {
		if err := sign(r); err != nil {
			return nil, 0, err
		}
	}
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(r)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	return answer, response.StatusCode, err
}
