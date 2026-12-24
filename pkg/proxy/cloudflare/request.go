package cloudflare

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"sync"
)

// maxJudged bounds what is read into memory: a JSON body, or the metadata of
// an upload. Files and modules are passed on as they arrive.
const maxJudged = 1 << 20

// apiDate is the behaviour of the subdomain request that Hostnames assumes.
// Wrangler asks for the same.
const apiDate = "2025-08-01"

// Refusal is why a request is not passed on, and the status to answer with.
type Refusal struct {
	Status int
	Reason string
}

func (r *Refusal) Error() string { return r.Reason }

func refuse(status int, format string, args ...any) error {
	return &Refusal{Status: status, Reason: fmt.Sprintf(format, args...)}
}

// Read judges r, and returns the request to send in its place. That is built
// from what was judged, and carries no header of r that could change it. Every
// error is a *Refusal.
func Read(account string, r *http.Request) (Access, *http.Request, error) {
	target := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	kind, err := Body(account, r.Method, target)
	if err != nil {
		return Access{}, nil, refuse(http.StatusForbidden, "%s", err)
	}
	out := outgoing(r)
	var judged any
	switch kind {
	case BodyNone:
		if err = refuseHeaders(r); err != nil {
			break
		}
		if n, _ := io.ReadFull(body(r), make([]byte, 1)); n > 0 {
			err = refuse(http.StatusBadRequest, "%s %s takes no body", r.Method, r.URL.Path)
		}
	case BodyJSON:
		if judged, err = decodeJSON(body(r)); err == nil {
			setJSON(out, judged)
		}
	case BodyOptional:
		err = refuseHeaders(r)
		if err == nil {
			judged, err = optionalJSON(out, r)
		}
	case BodyVersion:
		judged, err = readVersion(out, r)
	case BodyObject:
		err = readObject(out, r)
	}
	if err != nil {
		return Access{}, nil, err
	}
	access, err := Decode(account, Request{Method: r.Method, Target: target, Body: judged})
	if err != nil {
		return Access{}, nil, refuse(http.StatusForbidden, "%s", err)
	}
	if r.Method == http.MethodPost && access.Operation == "worker:configure" {
		out.Header.Set("Cloudflare-Workers-Script-Api-Date", apiDate)
	}
	return access, out, nil
}

// refuseHeaders refuses a request with a header that changes what it means.
// Headers are not sent on, so it would act on something else.
func refuseHeaders(r *http.Request) error {
	for _, name := range meaningfulHeaders {
		if r.Header.Get(name) != "" {
			return refuse(http.StatusBadRequest, "this gateway cannot send on the header %s", name)
		}
	}
	return nil
}

func optionalJSON(out, r *http.Request) (any, error) {
	text := bufio.NewReader(body(r))
	if _, err := text.Peek(1); errors.Is(err, io.EOF) {
		return nil, nil
	}
	value, err := decodeJSON(text)
	if err == nil {
		setJSON(out, value)
	}
	return value, err
}

func outgoing(r *http.Request) *http.Request {
	to := &url.URL{Scheme: r.URL.Scheme, Host: r.URL.Host, Path: r.URL.Path, RawQuery: r.URL.Query().Encode()}
	return (&http.Request{Method: r.Method, URL: to, Host: to.Host, Header: http.Header{"User-Agent": {"telltale"}}}).WithContext(r.Context())
}

func body(r *http.Request) io.Reader {
	if r.Body == nil {
		return http.NoBody
	}
	return r.Body
}

func decodeJSON(from io.Reader) (any, error) {
	text, err := io.ReadAll(io.LimitReader(from, maxJudged+1))
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "the body cannot be read: %s", err)
	}
	if len(text) > maxJudged {
		return nil, refuse(http.StatusRequestEntityTooLarge, "the body is larger than %d bytes", maxJudged)
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, refuse(http.StatusBadRequest, "the body is not JSON: %s", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, refuse(http.StatusBadRequest, "the body has more than one JSON value")
	}
	return value, nil
}

func encodeJSON(value any) []byte {
	var text bytes.Buffer
	encoder := json.NewEncoder(&text)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		panic(fmt.Sprintf("cloudflare: encode what was decoded: %v", err))
	}
	return bytes.TrimSuffix(text.Bytes(), []byte("\n"))
}

func setJSON(out *http.Request, value any) {
	text := encodeJSON(value)
	out.Header.Set("Content-Type", "application/json")
	out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(text)), int64(len(text))
}

// described are the headers an object is stored with.
var described = []string{"Content-Type", "Content-Encoding", "Content-Language", "Content-Disposition", "Cache-Control", "Expires"}

func readObject(out, r *http.Request) error {
	for _, name := range []string{"Cf-R2-Jurisdiction", "Cf-R2-Storage-Class"} {
		if r.Header.Get(name) != "" {
			return refuse(http.StatusBadRequest, "this gateway cannot store a file by %s", name)
		}
	}
	if r.ContentLength < 0 {
		return refuse(http.StatusLengthRequired, "the file's length is missing")
	}
	for _, name := range described {
		if value := r.Header.Get(name); value != "" {
			out.Header.Set(name, value)
		}
	}
	out.Body, out.ContentLength = r.Body, r.ContentLength
	return nil
}

// readVersion reads the metadata, which must come first, and leaves the
// modules to be copied while they are sent.
func readVersion(out, r *http.Request) (any, error) {
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/form-data" || params["boundary"] == "" {
		return nil, refuse(http.StatusBadRequest, "the upload is not a form")
	}
	source := &ending{Reader: body(r), want: "--" + params["boundary"] + "--"}
	from := multipart.NewReader(source, params["boundary"])
	first, err := from.NextRawPart()
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "the upload cannot be read: %s", err)
	}
	if name, _ := partNames(first); name != "metadata" {
		return nil, refuse(http.StatusBadRequest, "the upload starts with %q, not its metadata", name)
	}
	metadata, err := decodeJSON(first)
	if err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	to := multipart.NewWriter(writer)
	out.Header.Set("Content-Type", to.FormDataContentType())
	out.ContentLength = -1
	out.Body = &copied{PipeReader: reader, start: func() { writer.CloseWithError(copyVersion(to, from, source, metadata)) }}
	return metadata, nil
}

// copied starts copying when it is first read, so a refused upload never does.
type copied struct {
	*io.PipeReader
	once  sync.Once
	start func()
}

func (c *copied) Read(p []byte) (int, error) {
	c.once.Do(func() { go c.start() })
	return c.PipeReader.Read(p)
}

// copyVersion writes the upload out again part by part. An error leaves it
// without its end, so nothing can take it for whole.
func copyVersion(to *multipart.Writer, from *multipart.Reader, source *ending, metadata any) error {
	field, err := to.CreateFormField("metadata")
	if err != nil {
		return err
	}
	if _, err := field.Write(encodeJSON(metadata)); err != nil {
		return err
	}
	seen := map[string]bool{"metadata": true}
	for {
		part, err := from.NextRawPart()
		if errors.Is(err, io.EOF) {
			if err := source.check(); err != nil {
				return err
			}
			return to.Close()
		}
		if err != nil {
			return err
		}
		if err := copyPart(to, part, seen); err != nil {
			return err
		}
	}
}

// ending remembers how a form ends: Go's reader takes one that was cut off
// between two parts for whole.
type ending struct {
	io.Reader
	want string
	last []byte
}

func (e *ending) Read(p []byte) (int, error) {
	n, err := e.Reader.Read(p)
	e.last = append(e.last, p[:n]...)
	// Room for the end and the blank space after it.
	if keep := len(e.want) + 16; len(e.last) > keep {
		e.last = append(e.last[:0], e.last[len(e.last)-keep:]...)
	}
	return n, err
}

func (e *ending) check() error {
	if _, err := io.Copy(io.Discard, e); err != nil {
		return err
	}
	if !bytes.HasSuffix(bytes.TrimSpace(e.last), []byte(e.want)) {
		return errors.New("the upload was cut short")
	}
	return nil
}

func copyPart(to *multipart.Writer, part *multipart.Part, seen map[string]bool) error {
	name, filename := partNames(part)
	if seen[name] {
		return fmt.Errorf("the upload has two parts named %q", name)
	}
	if name == "" || filename == "" {
		return errors.New("the upload has a part that is not a named file")
	}
	seen[name] = true
	header := textproto.MIMEHeader{"Content-Disposition": {multipart.FileContentDisposition(name, filename)}}
	if kind := part.Header.Get("Content-Type"); kind != "" {
		header.Set("Content-Type", kind)
	}
	copy, err := to.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = io.Copy(copy, part)
	return err
}

// partNames reads a part's names whole; Part.FileName drops folders.
func partNames(part *multipart.Part) (name, filename string) {
	kind, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	if err != nil || kind != "form-data" {
		return "", ""
	}
	return params["name"], params["filename"]
}
