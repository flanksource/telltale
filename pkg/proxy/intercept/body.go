package intercept

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/flanksource/telltale/internal/jsonvalue"
)

// maxBody bounds a body that an expression is given.
const maxBody = 8 << 20

// Why an expression is not given a body. The body then passes as it is, unless
// the expression makes another; one that reads it fails, since it is not there.
const (
	unreadBinary  = "binary"
	unreadEncoded = "encoded"
	unreadLarge   = "large"
	unreadStream  = "stream"
)

// content is a body as an expression is given it.
type content struct {
	value  jsontext.Value // nil when there is none
	unread string
}

var none = content{}

// describe adds the body to what an expression is given.
func (c content) describe(to object) {
	if c.value != nil {
		to["body"] = c.value
	}
	if c.unread != "" {
		to["unread"] = text(c.unread)
	}
}

// readBody reads a body that an expression can work with, and returns one to
// use in place of it. Any other is left unread as far as can be told before.
func readBody(headers http.Header, length int64, body io.ReadCloser, stream bool) (content, io.ReadCloser, error) {
	if body == nil || body == http.NoBody {
		return none, body, nil
	}
	kind := mediaType(headers)
	encoding := headers.Get("Content-Encoding")
	switch {
	case stream:
		return content{unread: unreadStream}, body, nil
	case encoding != "" && !strings.EqualFold(encoding, "identity"):
		return content{unread: unreadEncoded}, body, nil
	case !isJSON(kind) && !isText(kind) && length == 0:
		return none, body, nil
	case !isJSON(kind) && !isText(kind):
		return content{unread: unreadBinary}, body, nil
	case length > maxBody:
		return content{unread: unreadLarge}, body, nil
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxBody+1))
	if err != nil {
		return none, body, err
	}
	again := struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(raw), body), body}
	switch {
	case len(raw) > maxBody:
		return content{unread: unreadLarge}, again, nil
	case len(raw) == 0:
		return none, again, nil
	case !utf8.Valid(raw):
		return content{unread: unreadBinary}, again, nil
	case isJSON(kind) && jsontext.Value(raw).IsValid():
		return content{value: raw}, again, nil
	}
	return content{value: text(string(raw))}, again, nil
}

// replace is the body that an expression made, or nil when the one there is
// stays. headers are those it goes with.
func (c content) replace(made jsontext.Value, headers http.Header) (*stored, error) {
	switch {
	case made == nil && c.value == nil, made != nil && c.value != nil && jsonvalue.Same(c.value, made):
		return nil, nil
	case made == nil:
		return changed(nil, headers), nil
	}
	kind := mediaType(headers)
	if made.Kind() == jsontext.KindString && !isJSON(kind) {
		var value string
		if err := json.Unmarshal(made, &value); err != nil {
			return nil, errors.New("its body cannot be read")
		}
		if kind == "" {
			headers.Set("Content-Type", "text/plain; charset=utf-8")
		}
		return changed([]byte(value), headers), nil
	}
	if kind == "" {
		headers.Set("Content-Type", "application/json")
	} else if !isJSON(kind) {
		return nil, errors.New("its body is not text, as its content-type says")
	}
	return changed(made, headers), nil
}

func changed(raw []byte, headers http.Header) *stored {
	for _, name := range append([]string{"content-encoding", "content-length"}, digests...) {
		remove(headers, name)
	}
	return &stored{raw}
}

// stored is a body that an expression made.
type stored struct{ raw []byte }

// instead is the body to use in place of before, which is closed with it.
func (s *stored) instead(before io.ReadCloser) io.ReadCloser {
	if before == nil {
		return s.open()
	}
	if len(s.raw) == 0 {
		_ = before.Close() // nothing of it is used
		return http.NoBody
	}
	return struct {
		io.Reader
		io.Closer
	}{bytes.NewReader(s.raw), before}
}

func (s *stored) size() int64 { return int64(len(s.raw)) }

func (s *stored) open() io.ReadCloser {
	if len(s.raw) == 0 {
		return http.NoBody
	}
	return io.NopCloser(bytes.NewReader(s.raw))
}

func (s *stored) reopen() (io.ReadCloser, error) { return s.open(), nil }

// endless reports whether a response may not end by itself, so that nothing
// waits for all of it: a stream of events or of lines, another protocol, or
// what follows a resource or a log, as the Kubernetes API does.
func endless(r *http.Request, response *http.Response) bool {
	kind := mediaType(response.Header)
	return response.StatusCode < 200 || kind == "text/event-stream" || strings.HasSuffix(kind, "ndjson") || strings.HasSuffix(kind, "jsonl") ||
		asks(r.URL.Query(), "watch") || asks(r.URL.Query(), "follow")
}

func asks(query url.Values, name string) bool {
	if !query.Has(name) {
		return false
	}
	no, err := strconv.ParseBool(query.Get(name))
	return err != nil || no
}

func mediaType(headers http.Header) string {
	kind, _, _ := mime.ParseMediaType(headers.Get("Content-Type"))
	return kind
}

func isJSON(kind string) bool { return kind == "application/json" || strings.HasSuffix(kind, "+json") }

func isText(kind string) bool {
	if strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "+xml") || strings.HasSuffix(kind, "+yaml") {
		return true
	}
	switch kind {
	case "application/x-www-form-urlencoded", "application/xml", "application/yaml", "application/x-yaml",
		"application/javascript", "application/graphql", "application/x-ndjson", "application/jsonl":
		return true
	}
	return false
}
