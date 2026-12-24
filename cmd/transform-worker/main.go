//go:build js && wasm

// Command transform-worker is pkg/proxy/transform as a Cloudflare Worker, for
// telltale's gateways alone.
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
	var err error
	if asked.Check != nil {
		err = transform.Check(asked.Expression, asked.Check)
	} else {
		given.Value, err = transform.Evaluate(asked.Expression, asked.Variables)
	}
	if err != nil {
		given.Error = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, given)
}
