//go:build !js

package mcp

import (
	"io"
	"net/http"
)

// Relay copies an answer as it comes, since one may be a stream of events. The
// status is sent and logged by now; a reader that left needs no more.
func Relay(w http.ResponseWriter, from io.Reader) {
	_, _ = io.Copy(flushing{w, http.NewResponseController(w)}, from)
}

type flushing struct {
	io.Writer
	control *http.ResponseController
}

func (f flushing) Write(text []byte) (int, error) {
	n, err := f.Writer.Write(text)
	if err == nil {
		_ = f.control.Flush() // not every writer keeps anything back
	}
	return n, err
}
