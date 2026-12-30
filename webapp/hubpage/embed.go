// Package hubpage has the page of the vault hub, which webapp/src/hub is built into.
package hubpage

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var assets embed.FS

func Assets() (fs.FS, error) { return fs.Sub(assets, "dist") }
