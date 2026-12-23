package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// Bucket takes files without going through Cloudflare's API, which accepts
// only tokens that may edit every bucket. header holds what a file is stored
// with, such as its Content-Type.
type Bucket interface {
	Put(ctx context.Context, key string, file io.Reader, size int64, header http.Header) error
}

// AttachBuckets answers requests for buckets itself, and leaves the rest to
// next. It judges nothing: it takes what Read returned.
func AttachBuckets(next http.RoundTripper, account string, buckets map[string]Bucket) http.RoundTripper {
	return attached{next: next, account: account, buckets: buckets}
}

type attached struct {
	next    http.RoundTripper
	account string
	buckets map[string]Bucket
}

func (a attached) RoundTrip(r *http.Request) (*http.Response, error) {
	rest, ok := strings.CutPrefix(r.URL.Path, apiPrefix+"accounts/"+a.account+"/r2/buckets/")
	name, object, _ := strings.Cut(rest, "/")
	bucket, known := a.buckets[name]
	if !ok || !known {
		return a.next.RoundTrip(r)
	}
	key, isObject := strings.CutPrefix(object, "objects/")
	switch {
	case r.Method == http.MethodGet && object == "":
		return answered(r, map[string]string{"name": name}), nil
	case r.Method == http.MethodPut && isObject && key != "":
		if err := bucket.Put(r.Context(), key, r.Body, r.ContentLength, r.Header); err != nil {
			return nil, fmt.Errorf("store %s in %s: %w", key, name, err)
		}
		return answered(r, map[string]string{"key": key}), nil
	}
	return nil, fmt.Errorf("%s %s is not possible on an attached bucket", r.Method, r.URL.Path)
}

// answered is a success in Cloudflare's own shape.
func answered(r *http.Request, result map[string]string) *http.Response {
	text, err := json.Marshal(map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result})
	if err != nil {
		panic(err)
	}
	return &http.Response{
		Status: "200 OK", StatusCode: http.StatusOK, Request: r, ContentLength: int64(len(text)),
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(text)),
	}
}

var assetBatch = regexp.MustCompile(`^[0-9a-f]{32}$`)

// IsAssetUpload reports whether r sends the static files of an upload session,
// which carries that session's own token.
func IsAssetUpload(account string, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), apiPrefix+"accounts/"+account+"/workers/assets/upload")
	if !ok || r.Method != http.MethodPost {
		return false
	}
	if rest == "" {
		return r.URL.RawQuery == "base64=true"
	}
	return r.URL.RawQuery == "" && assetBatch.MatchString(strings.TrimPrefix(rest, "/"))
}
