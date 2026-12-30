// Command telltale-vault-hub runs a hub. It is a module of its own, so that
// Tailscale's code and what it needs stay out of telltale and of telltale-vault,
// which is measured and trusted.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/cmd/telltale-vault-hub/tailnet"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/accounts"
	"github.com/flanksource/telltale/pkg/vault/hub/brokered"
	"github.com/flanksource/telltale/pkg/vault/hub/internet"
	"github.com/flanksource/telltale/pkg/vault/hub/notify"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/keys/places"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/webapp/hubpage"
)

// settings of a hub. It answers in each place that is given.
type settings struct {
	Internet *internet.Place `json:"internet,omitempty"`
	Tailnet  *tailnet.Place  `json:"tailnet,omitempty"`
	// Broker lets the workloads of an access broker use the secrets, without a tailnet.
	Broker *brokered.Place `json:"broker,omitempty"`
	// Secrets make it an offline hub, which the internet cannot reach.
	Secrets *secrets.Settings `json:"secrets,omitempty"`
	// Directory has the hub's database and its copies of the ledgers.
	Directory string `json:"directory,omitempty"`
	// Key is where the key is that protects what the hub keeps.
	Key json.RawMessage `json:"key,omitempty"`
	// Organizations may connect. Each is the digest of its ledger's first entry, as
	// `telltale vault hub well-known` prints it.
	Organizations []string `json:"organizations,omitempty"`
	// Hosting has the hub run ledgers for people who sign up.
	Hosting *hub.Hosting `json:"hosting,omitempty"`
	// Accounts opens a page where anybody can sign up for one of those.
	Accounts *accounts.Settings `json:"accounts,omitempty"`
	APNs     *apns              `json:"apns,omitempty"`
	// Interval is how often the hub reads the ledgers.
	Interval string `json:"interval,omitempty"`
	// PrivateAddresses lets ledgers and webhooks be on private networks and without
	// HTTPS. Every organization can then have this hub reach what it can.
	PrivateAddresses bool `json:"privateAddresses,omitempty"`
}

// apns is how the hub reaches the app through Apple.
type apns struct {
	// Topic is the app's bundle ID.
	Topic string `json:"topic"`
	// URL is Apple's own unless it is given, such as for its sandbox.
	URL string         `json:"url,omitempty"`
	Key notify.KeyFile `json:"key"`
}

func (s *settings) validate() error {
	if s.Hosting != nil && s.PrivateAddresses {
		return errors.New("a hub that hosts ledgers cannot have privateAddresses: whoever signs up could have it reach your network")
	}
	if s.signsUp() {
		if s.Hosting == nil || s.Internet == nil {
			return errors.New("accounts: people sign up on the internet, for vaults that the hub hosts, so it needs internet and hosting")
		}
		if err := s.Accounts.Validate(); err != nil {
			return err
		}
	}
	if s.Secrets == nil {
		if s.Broker != nil {
			return errors.New("broker is for a hub with secrets")
		}
		return nil
	}
	if s.Hosting != nil {
		return errors.New("a hub with secrets hosts no ledgers: give each a hub of its own")
	}
	if s.Internet != nil {
		return errors.New("a hub with secrets does not answer on the internet: give each a hub of its own")
	}
	if s.Tailnet == nil && s.Broker == nil {
		return errors.New("a hub with secrets needs a tailnet or a broker, which says who calls")
	}
	if s.Broker != nil {
		if len(s.Organizations) > 0 {
			return errors.New("a hub that takes the tokens of a broker has no organizations: give each a hub of its own")
		}
		if err := s.Broker.Validate(); err != nil {
			return err
		}
	}
	return s.Secrets.Validate()
}

func (s *settings) signsUp() bool { return s.Accounts != nil && s.Accounts.SignUp }

func (s *settings) places() (places []hub.Place) {
	if s.Internet != nil {
		places = append(places, s.Internet)
	}
	if s.Tailnet != nil {
		places = append(places, s.Tailnet)
	}
	if s.Broker != nil {
		places = append(places, s.Broker)
	}
	return places
}

// open makes the hub that organizations connect to.
func (s *settings) open(ctx context.Context, log *slog.Logger) (*hub.Hub, error) {
	if s.Directory == "" || len(s.Key) == 0 {
		return nil, errors.New("a hub that organizations connect to needs directory and key")
	}
	place, err := places.All.Read(s.Key)
	if err != nil {
		return nil, fmt.Errorf("key: %w", err)
	}
	options := hub.Options{Directory: s.Directory, Organizations: s.Organizations, Hosting: s.Hosting, Log: log}
	if options.Key, err = keys.Open(ctx, place, "telltale hub"); err != nil {
		return nil, err
	}
	if s.Interval != "" {
		if options.Interval, err = time.ParseDuration(s.Interval); err != nil {
			return nil, fmt.Errorf("interval: %w", err)
		}
	}
	if s.PrivateAddresses {
		options.Client, options.Address = &http.Client{Timeout: 30 * time.Second}, func(string) error { return nil }
	}
	if s.APNs != nil {
		if s.APNs.Topic == "" {
			return nil, errors.New("apns: it needs the app's bundle ID as topic")
		}
		if err := s.APNs.Key.Validate(); err != nil {
			return nil, fmt.Errorf("apns: %w", err)
		}
		push := &notify.APNs{Client: &http.Client{Timeout: 30 * time.Second}, URL: s.APNs.URL, Topic: s.APNs.Topic, Tokens: s.APNs.Key}
		if push.URL == "" {
			push.URL = notify.Audience
		}
		options.Push = push
	}
	if err := os.MkdirAll(s.Directory, 0o700); err != nil {
		return nil, err
	}
	return hub.New(ctx, options)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	page, err := hubpage.Assets()
	if err != nil {
		return err
	}
	return newCommand(page).ExecuteContext(ctx)
}

// newCommand has the files of the page for whoever signs up.
func newCommand(page fs.FS) *cobra.Command {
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
		return s.serve(cmd.Context(), program{log, page})
	}})
	root.AddCommand(newSecretsCommand(), newKeyCommand(), newRecoverCommand())
	return root
}

// program is what a hub runs with besides its settings.
type program struct {
	log  *slog.Logger
	page fs.FS
}

func (s *settings) serve(ctx context.Context, p program) (err error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if s.Secrets != nil {
		kept, openErr := s.Secrets.Open(ctx)
		if openErr != nil {
			return openErr
		}
		defer func() { err = errors.Join(err, kept.Close()) }()
		if s.Broker != nil {
			if err := kept.ForBroker(); err != nil {
				return err
			}
		}
		mux.Handle(secrets.Path, kept)
	}
	if len(s.Organizations) > 0 || s.Hosting != nil {
		h, err := s.open(ctx, p.log)
		if err != nil {
			return err
		}
		mux.Handle("/", h)
		if s.signsUp() {
			page, err := accounts.New(h, accounts.Options{Settings: *s.Accounts, URL: s.Hosting.URL, Production: s.Hosting.Production, Page: p.page, Transport: identity.Transport(nil)})
			if err != nil {
				return errors.Join(err, h.Close())
			}
			page.Register(mux)
		}
		following, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); h.Run(following) }()
		defer func() { stop(); <-done; err = errors.Join(err, h.Close()) }()
	}
	doors, err := hub.Open(ctx, s.places()...)
	if err != nil {
		return err
	}
	for _, door := range doors {
		p.log.Info("the hub answers", "address", door.Addr().String())
	}
	return hub.Serve(ctx, mux, doors...)
}
