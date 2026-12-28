package vaultconnection

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/vault/hub/client"
)

// The settings. A host gives a plugin only the variables that start with the plugin's
// own name.
const (
	// EnvHub is the hub's address: http://telltale-offline on a tailnet, or https with
	// the token of a broker.
	EnvHub = "TELLTALE_VAULT_HUB"
	// EnvBroker is the address of the access broker, EnvRole the role to ask it for, and
	// EnvTokenFile the token of this workload for the broker.
	EnvBroker    = "TELLTALE_VAULT_BROKER"
	EnvRole      = "TELLTALE_VAULT_ROLE"
	EnvTokenFile = "TELLTALE_VAULT_TOKEN_FILE"
	// EnvCA is a PEM file of further authorities for both.
	EnvCA = "TELLTALE_VAULT_CA"
	// EnvTokens are the connections that are a token made with a secret, as JSON.
	EnvTokens = "TELLTALE_VAULT_TOKENS"
)

// Issue is a token to have made with a secret of the hub.
type Issue struct {
	Secret string         `json:"secret"`
	Input  map[string]any `json:"input,omitempty"`
}

// FromEnv is the provider that the variables describe.
func FromEnv(getenv func(string) string) (*Provider, error) {
	p := &Provider{}
	var err error
	if p.tokens, err = readTokens(getenv(EnvTokens)); err != nil {
		return nil, err
	}
	options := client.Options{Address: getenv(EnvHub)}
	if options.Address == "" {
		return nil, errors.New(EnvHub + " is not set: it is the address of the offline hub")
	}
	broker, role, file := getenv(EnvBroker), getenv(EnvRole), getenv(EnvTokenFile)
	switch {
	case broker != "" && role != "" && file != "":
		if u, err := url.Parse(broker); err != nil || u.Scheme != "https" || u.Host == "" || "https://"+u.Host != broker {
			return nil, fmt.Errorf("%s must be https and a host alone, such as https://access.example.com, not %q", EnvBroker, broker)
		}
		transport, err := trusting(getenv(EnvCA))
		if err != nil {
			return nil, err
		}
		options.Through = &http.Client{Transport: transport}
		options.Token = newExchange(exchange{endpoint: oauth.NewServerMetadata(broker, false).TokenEndpoint, role: role, file: file}, transport).token
	case broker != "" || role != "" || file != "":
		return nil, fmt.Errorf("%s, %s and %s go together", EnvBroker, EnvRole, EnvTokenFile)
	case getenv(EnvCA) != "":
		return nil, fmt.Errorf("%s is for a hub with %s: one on a tailnet has no TLS", EnvCA, EnvBroker)
	}
	if p.hub, err = client.New(options); err != nil {
		return nil, fmt.Errorf("%s: %w", EnvHub, err)
	}
	return p, nil
}

func readTokens(text string) (map[string]Issue, error) {
	if text == "" {
		return nil, nil
	}
	var tokens map[string]Issue
	decoder := json.NewDecoder(bytes.NewBufferString(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&tokens); err != nil {
		return nil, fmt.Errorf(`%s must be JSON such as {"deploy-token":{"secret":"acme/github","input":{"repository":"deploy"}}}: %w`, EnvTokens, err)
	}
	for name, issue := range tokens {
		if name == "" || strings.ContainsAny(name, "/%@?# \t\n") || issue.Secret == "" {
			return nil, fmt.Errorf("%s: %q needs a secret, and a name without / %% @ ? # or a space", EnvTokens, name)
		}
	}
	return tokens, nil
}

// trusting has the system's authorities and those of a file, and no proxy.
func trusting(file string) (*http.Transport, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if file != "" {
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", EnvCA, err)
		}
		if config.RootCAs, err = x509.SystemCertPool(); err != nil {
			return nil, fmt.Errorf("%s: %w", EnvCA, err)
		}
		if !config.RootCAs.AppendCertsFromPEM(text) {
			return nil, fmt.Errorf("%s: %s has no certificate", EnvCA, file)
		}
	}
	return &http.Transport{TLSClientConfig: config, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: time.Minute}, nil
}
