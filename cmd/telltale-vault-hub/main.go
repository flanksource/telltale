// Command telltale-vault-hub runs a hub. It is a module of its own, so that
// Tailscale's code and what it needs stay out of telltale and of telltale-vault,
// which is measured and trusted.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/cmd/telltale-vault-hub/tailnet"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/internet"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// settings of a hub. It answers in each place that is given.
type settings struct {
	Internet *internet.Place `json:"internet,omitempty"`
	Tailnet  *tailnet.Place  `json:"tailnet,omitempty"`
}

func (s *settings) places() (places []hub.Place) {
	if s.Internet != nil {
		places = append(places, s.Internet)
	}
	if s.Tailnet != nil {
		places = append(places, s.Tailnet)
	}
	return places
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newCommand().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newCommand() *cobra.Command {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	root := &cobra.Command{Use: "telltale-vault-hub", Short: "Run a hub of vault networks", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(&cobra.Command{Use: "serve <settings.yaml>", Short: "Answer on the internet, on a tailnet, or on both", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		s, err := service.Load[settings](args[0])
		if err != nil {
			return err
		}
		doors, err := hub.Open(cmd.Context(), s.places()...)
		if err != nil {
			return err
		}
		for _, door := range doors {
			log.Info("the hub answers", "address", door.Addr().String())
		}
		return hub.Serve(cmd.Context(), handler(), doors...)
	}})
	return root
}

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux
}
