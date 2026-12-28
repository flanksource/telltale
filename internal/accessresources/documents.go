package accessresources

import (
	"bytes"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	keep        = time.Minute
	maxDocument = 1 << 20
)

// Documents reads what issuers publish, and keeps what it got for a minute.
type Documents struct {
	transport http.RoundTripper
	mu        sync.Mutex
	kept      map[string]document
}

type document struct {
	body []byte
	read time.Time
}

// NewDocuments reads through transport, which must follow no redirect.
func NewDocuments(transport http.RoundTripper) *Documents {
	return &Documents{transport: transport, kept: map[string]document{}}
}

func (d *Documents) RoundTrip(r *http.Request) (*http.Response, error) {
	address := r.URL.String()
	d.mu.Lock()
	had, found := d.kept[address]
	d.mu.Unlock()
	if !found || time.Since(had.read) > keep {
		response, err := d.transport.RoundTrip(r)
		if err != nil || response.StatusCode != http.StatusOK {
			return response, err
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(response.Body, maxDocument))
		if err != nil {
			return nil, err
		}
		had = document{body, time.Now()}
		d.mu.Lock()
		d.kept[address] = had
		d.mu.Unlock()
	}
	return &http.Response{Status: "200 OK", StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(had.body)), ContentLength: int64(len(had.body)), Request: r}, nil
}
