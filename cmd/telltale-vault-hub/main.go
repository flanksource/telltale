// Command telltale-vault-hub runs a hub. It is a module of its own, so that
// Tailscale's code and what it needs stay out of telltale and of telltale-vault,
// which is measured and trusted.
package main

import (
	"context"
	"errors"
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
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// settings of a hub. It answers in each place that is given.
type settings struct {
	Internet *internet.Place `json:"internet,omitempty"`
	Tailnet  *tailnet.Place  `json:"tailnet,omitempty"`
	// Secrets make it an offline hub, which the internet cannot reach.
	Secrets *secrets.Settings `json:"secrets,omitempty"`
}

func (s *settings) validate() error {
	if s.Secrets == nil {
		return nil
	}
	if s.Internet != nil {
		return errors.New("a hub with secrets does not answer on the internet: give each a hub of its own")
	}
	if s.Tailnet == nil {
		return errors.New("a hub with secrets needs a tailnet, which says who calls")
	}
	return s.Secrets.Validate()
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
		if err := s.validate(); err != nil {
			return fmt.Errorf("%s: %w", args[0], err)
		}
		return s.serve(cmd.Context(), log)
	}})
	root.AddCommand(newSecretsCommand(), newKeyCommand(), newRecoverCommand())
	return root
}

func (s *settings) serve(ctx context.Context, log *slog.Logger) (err error) {
	var kept *secrets.Service
	if s.Secrets != nil {
		if kept, err = s.Secrets.Open(ctx); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, kept.Close()) }()
	}
	doors, err := hub.Open(ctx, s.places()...)
	if err != nil {
		return err
	}
	for _, door := range doors {
		log.Info("the hub answers", "address", door.Addr().String())
	}
	return hub.Serve(ctx, handler(kept), doors...)
}

func handler(kept *secrets.Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if kept != nil {
		mux.Handle(secrets.Path, kept)
	}
	return mux
}
