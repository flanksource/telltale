package cli

import (
	"fmt"
	"log/slog"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/flanksource/telltale/internal/accessoperator"
)

func newAccessOperatorCommand() *cobra.Command {
	var options accessoperator.Options
	cmd := &cobra.Command{
		Use: "operator", Short: "Run the brokers that AccessBroker resources describe", Args: cobra.NoArgs,
		Long: `Runs on Kubernetes, and makes what each AccessBroker needs: a Deployment of telltale access serve, its volume, service account, role and Service, and a Gateway and HTTPRoute if the resource has a route. Its status says whether the broker runs, and why not.

The volume stays when the resource is removed, because the record of the grants is on it.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctrl.SetLogger(logr.FromSlogHandler(slog.NewJSONHandler(cmd.ErrOrStderr(), nil)))
			var err error
			if options.Config, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig(); err != nil {
				return fmt.Errorf("reach Kubernetes: %w", err)
			}
			return accessoperator.Run(cmd.Context(), options)
		},
	}
	cmd.Flags().StringVar(&options.Image, "image", "", "Image that the brokers run, which should be the operator's own")
	cmd.Flags().StringVar(&options.Namespace, "namespace", "", "Only look after this namespace (default all)")
	cmd.Flags().StringVar(&options.Health, "health", ":8081", "Address of /healthz and /readyz")
	_ = cmd.MarkFlagRequired("image")
	return cmd
}
