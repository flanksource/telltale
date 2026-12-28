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
			config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig()
			if err != nil {
				return fmt.Errorf("reach Kubernetes: %w", err)
			}
			resources, err := dynamic.NewForConfig(config)
			if err != nil {
				return fmt.Errorf("reach Kubernetes: %w", err)
			}
			cluster, err := kubernetes.NewForConfig(config)
			if err != nil {
				return fmt.Errorf("reach Kubernetes: %w", err)
			}
			never, err := accessgateway.APIServers(cmd.Context(), config)
			if err != nil {
				return err
			}
			// The gateway reads its token by itself. This is for whatever else commons-db reads.
			properties.Set("envvar.oidc.token.dirs", accessgateway.Tokens)
			server, err := accessgateway.New(accessgateway.Options{
				Setting: os.Getenv, Resources: resources, Kubernetes: cluster, Config: config,
				Client: accessgateway.Reach(never), Tokens: accessgateway.Tokens, Log: accessLog(cmd),
			})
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
	root.AddCommand(inTerminal(serve, "is a server of its own on this device"))
	return root
}
