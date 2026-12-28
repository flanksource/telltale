// Command connection-telltale-vault gives programs that use commons-db the secrets of an
// offline hub, as connection://telltale-vault/<name>. They run it by its name.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/flanksource/commons-db/connection/plugin"

	"github.com/flanksource/telltale/internal/vaultconnection"
)

func main() {
	provider, err := vaultconnection.FromEnv(os.Getenv)
	if err == nil {
		err = plugin.Serve(context.Background(), provider)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
