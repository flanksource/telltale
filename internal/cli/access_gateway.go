package cli

import (
	"fmt"
	"net"
	"os"
	"time"

	"github.com/flanksource/commons/properties"
	"github.com/spf13/cobra"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/flanksource/telltale/internal/accessgateway"
	"github.com/flanksource/telltale/internal/shutdown"
)

func newAccessGatewayCommand() *cobra.Command {
	root := &cobra.Command{Use: "gateway", Short: "Open the roles whose secret must not reach whoever has them"}
	var listen string
	limits := accessgateway.DefaultLimits
	serve := &cobra.Command{
		Use: "serve", Short: "Run an access gateway on Kubernetes", Args: cobra.NoArgs,
		Long: `Runs an access gateway, as the operator does for each AccessGateway resource. It opens the roles with the access remote-proxy of the broker's AccessPolicy resources, with the credentials of the Connection resources in its own namespace. A role that it cannot serve is left out, and the status of the AccessGateway says why.

These are environment variables: GATEWAY and BROKER are the addresses of both, POLICIES_NAMESPACE is where the policies are, NAMESPACE and NAME are those of the AccessGateway, and CONNECTIONS and POLICIES are lists of selectors in JSON. POLICIES can be left out for all of them. CONNECTION_PLUGINS_DIR is the only place that plugins are run from.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limits.Grace < 0 {
				return fmt.Errorf("--grace %s is less than nothing", limits.Grace)
			}
			options, err := gatewayOptions(cmd)
			if err != nil {
				return err
			}
			server, err := accessgateway.New(*options)
			if err != nil {
				return err
			}
			listener, err := (&net.ListenConfig{}).Listen(cmd.Context(), "tcp", listen)
			if err != nil {
				return err
			}
			// Closing comes after the streams.
			shutdown.Allow(cmd.Context(), limits.Grace+10*time.Second)
			return server.Serve(cmd.Context(), listener, limits)
		},
	}
	serve.Flags().StringVar(&listen, "listen", ":8080", "Address to listen on, behind something that ends TLS")
	serve.Flags().DurationVar(&limits.Grace, "grace", limits.Grace, "How long streams may go on once the gateway has to stop; its pod needs 10 seconds more than this and its preStop hook")
	root.AddCommand(inTerminal(serve, "is a server of its own on this device"), inTerminal(newPublishCommand(), "is a server of its own on this device"))
	return root
}

// gatewayOptions are what every gateway of an AccessGateway resource is made of.
func gatewayOptions(cmd *cobra.Command) (*accessgateway.Options, error) {
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("reach Kubernetes: %w", err)
	}
	resources, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("reach Kubernetes: %w", err)
	}
	cluster, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("reach Kubernetes: %w", err)
	}
	never, err := accessgateway.APIServers(cmd.Context(), config)
	if err != nil {
		return nil, err
	}
	// The gateway reads its token by itself. This is for whatever else commons-db reads.
	properties.Set("envvar.oidc.token.dirs", accessgateway.Tokens)
	return &accessgateway.Options{
		Setting: os.Getenv, Resources: resources, Kubernetes: cluster, Config: config,
		Client: accessgateway.Reach(never), Tokens: accessgateway.Tokens, Log: accessLog(cmd),
	}, nil
}

func newPublishCommand() *cobra.Command {
	var listen string
	cmd := &cobra.Command{
		Use: "publish", Short: "Keep an access gateway at Cloudflare as its AccessGateway says", Args: cobra.NoArgs,
		Long: `Publishes an access gateway as a Cloudflare Worker, as the operator does for each AccessGateway resource with spec.cloudflare. It loads the credentials of the Connection resources in its own namespace, stores them in the Secrets Store of the account, and deploys a version of the Worker with the policies whenever these change. If a version doesn't answer, it goes back to the one before. When the resource is deleted, it deletes what it made.

Its environment variables are those of telltale access gateway serve, and these: CLOUDFLARE_ACCOUNT, CLOUDFLARE_ZONE and CLOUDFLARE_STORE say where, CLOUDFLARE_CONNECTION is the Connection with the API token, WORKER is the name of the Worker, and WORKER_DIR has access-gateway.js and access-gateway.wasm of the same release.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options, err := gatewayOptions(cmd)
			if err != nil {
				return err
			}
			publisher, err := accessgateway.NewPublisher(accessgateway.PublisherOptions{Options: *options, Files: os.Getenv("WORKER_DIR"), Cloudflare: accessgateway.Account, Patience: 2 * time.Minute})
			if err != nil {
				return err
			}
			listener, err := (&net.ListenConfig{}).Listen(cmd.Context(), "tcp", listen)
			if err != nil {
				return err
			}
			return publisher.Serve(cmd.Context(), listener)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", ":8080", "Address of /health, which says whether the gateway is published")
	return cmd
}
