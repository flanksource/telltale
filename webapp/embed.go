package webapp

import (
	"embed"
	"io/fs"
)

//go:generate pnpm run build

//go:embed all:dist
var assets embed.FS

func Assets() (fs.FS, error) {
	return fs.Sub(assets, "dist")
}
