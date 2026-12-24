package mcp

import (
	"io"
	"net/http"
)

// relay gives a Worker the server's own stream, so that an answer does not
// pass through Go.
func relay(w http.ResponseWriter, from io.Reader) { _, _ = io.Copy(w, from) }
