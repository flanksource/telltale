package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"

	cloudgcp "github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/internal/accessserver"
	"github.com/flanksource/telltale/pkg/access/github"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

func newAccessServeCommand() *cobra.Command {
	var listen, database, secrets, namespace string
	cmd := &cobra.Command{
		Use: "serve", Short: "Run the access broker on Kubernetes", Args: cobra.NoArgs,
		Long: `Runs the access broker, with the AccessPolicy and VaultPolicy resources of its namespace. A policy that does not hold grants nothing, and its status says why.

SIGN_IN, ADMINISTRATORS, ISSUERS, GCP_PROVIDER, GATEWAY and GOOGLE_GROUPS are environment variables, with the contents that they have for the Worker. CLUSTER_CONNECTIONS is a list of selectors in JSON, for the Connection resources of type kubernetes that policies can name as a cluster. SIGNING_KEY, and the client secret that SIGN_IN names, are files in --secrets.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			config := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{})
			if namespace == "" {
				var err error
				if namespace, _, err = config.Namespace(); err != nil {
					return fmt.Errorf("the namespace of the policies: %w", err)
				}
			}
			settings, err := config.ClientConfig()
			if err != nil {
				return fmt.Errorf("reach Kubernetes: %w", err)
			}
			resources, err := dynamic.NewForConfig(settings)
			if err != nil {
				return fmt.Errorf("reach Kubernetes: %w", err)
			}
			server, err := accessserver.New(accessserver.Options{
				Setting: os.Getenv, Secrets: secrets, Database: database, Resources: resources, Namespace: namespace,
				Sign: googleSign(cmd.Context()), Transport: silentTransport(), Log: accessLog(cmd),
			})
			if err != nil {
				return err
			}
			return serveAccess(cmd.Context(), listen, server)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", ":8080", "Address to listen on, behind something that ends TLS")
	cmd.Flags().StringVar(&database, "database", "/data/access.db", "SQLite file with the grants and sign-ins")
	cmd.Flags().StringVar(&secrets, "secrets", "/secrets", "Directory with a file for each secret")
	cmd.Flags().StringVar(&namespace, "namespace", "", "Namespace of the policies (default the one that it runs in)")
	return cmd
}

// silentTransport is for requests with secrets: the default transport can log what
// passes through it.
func silentTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2: true, MaxIdleConns: 20, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second,
	}
}

// accessLog prints each entry as a line of JSON.
func accessLog(cmd *cobra.Command) func(any) {
	var mu sync.Mutex
	encoder := json.NewEncoder(cmd.OutOrStdout())
	return func(entry any) {
		mu.Lock()
		defer mu.Unlock()
		_ = encoder.Encode(entry)
	}
}

// googleSign signs with Cloud KMS, as whoever this program runs as. It looks for
// credentials only when there is something to sign.
func googleSign(ctx context.Context) github.Sign {
	var mu sync.Mutex
	var client *cloudgcp.KMSClient
	connect := func() (*cloudgcp.KMSClient, error) {
		mu.Lock()
		defer mu.Unlock()
		if client != nil {
			return client, nil
		}
		tokens, err := cloudgcp.DefaultTokenSource(ctx, cloudgcp.ScopeKMS)
		if err != nil {
			return nil, err
		}
		client, err = cloudgcp.NewKMSClient(cloudgcp.Options{TokenSource: tokens})
		return client, err
	}
	return func(ctx context.Context, key string, digest []byte) ([]byte, error) {
		version, ok := vaultpolicy.GoogleKeyVersion(key)
		if !ok {
			return nil, fmt.Errorf("%q is not a key of Google Cloud KMS", key)
		}
		kms, err := connect()
		if err != nil {
			return nil, err
		}
		return kms.Sign(ctx, version, digest)
	}
}

func serveAccess(ctx context.Context, listen string, server *accessserver.Server) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listen)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	web := &http.Server{Handler: server, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	ended := make(chan error, 2)
	go func() { ended <- web.Serve(listener) }()
	go func() { ended <- server.Run(ctx) }()
	select {
	case err = <-ended:
	case <-ctx.Done():
		err = nil
	}
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(err, web.Shutdown(closing))
}
