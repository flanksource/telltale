package main

import (
	"context"
	"log"

	"github.com/flanksource/telltale/internal/recording"
	"github.com/spf13/pflag"
)

var version = "dev"

func main() {
	options := recording.Options{Version: version}
	pflag.StringVar(&options.Socket, "socket", "/run/telltale/telltale.sock", "Private Unix socket")
	pflag.StringVar(&options.DataDir, "data-dir", "/var/lib/telltale", "Private recording directory")
	options.BindLimits(pflag.CommandLine)
	pflag.Parse()
	if err := recording.Serve(context.Background(), options); err != nil {
		log.Fatal(err)
	}
}
