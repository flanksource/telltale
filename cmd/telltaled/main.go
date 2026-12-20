package main

import (
	"context"
	"flag"
	"log"

	"github.com/flanksource/telltale/internal/recording"
)

var version = "dev"

func main() {
	socket := flag.String("socket", "/run/telltale/telltale.sock", "Private Unix socket")
	dir := flag.String("data-dir", "/var/lib/telltale", "Private recording directory")
	flag.Parse()
	if err := recording.Serve(context.Background(), *socket, *dir, version); err != nil {
		log.Fatal(err)
	}
}
