//go:build js && wasm

// Command transform-worker is pkg/proxy/transform as a Cloudflare Worker, for
// the MCP gateway alone.
package main

import (
	"encoding/json/v2"
	"net/http"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func main() {
	cfworker.Serve(func() (http.Handler, error) { return http.HandlerFunc(answer), nil }, func() error { return nil })
}

func answer(w http.ResponseWriter, r *http.Request) {
	var asked cfworker.Transformation
	if err := json.UnmarshalRead(r.Body, &asked); err != nil {
		http.Error(w, "send an expression and its variables", http.StatusBadRequest)
		return
	}
	var given cfworker.Transformed
	value, err := transform.Evaluate(asked.Expression, asked.Variables)
	if given.Value = value; err != nil {
		given.Error = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, given)
}
