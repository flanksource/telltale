package mcp

import (
	"io"
	"net/http"
)

// Relay gives a Worker the server's own stream, so that an answer does not
// pass through Go.
func Relay(w http.ResponseWriter, from io.Reader) { _, _ = io.Copy(w, from) }
