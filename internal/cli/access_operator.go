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
		Use: "operator", Short: "Run the brokers and gateways that AccessBroker and AccessGateway resources describe", Args: cobra.NoArgs,
		Long: `Runs on Kubernetes, and makes what each AccessBroker needs: a Deployment of telltale access serve, its volume, service account, role and Service, and a Gateway and HTTPRoute if the resource has a route. Its status says whether the broker runs, and why not.

The volume stays when the resource is removed, because the record of the grants is on it.

With --gateway-role and --gateway-policies-role it also makes what each AccessGateway needs: a Deployment of telltale access gateway serve, its service account, Service and disruption budget, a Gateway and HTTPRoute if it has a route, and a RoleBinding to each of the two ClusterRoles. A gateway only runs while its AccessBroker names its address in accessGateway and its namespace in accessGatewayNamespace, and while no broker is in its own namespace, whose Secrets it could read. Otherwise it loses its rights and its pods.

An AccessBroker with clusters needs --broker-clusters-role, a ClusterRole to read Connections. The operator only binds these ClusterRoles, and needs none of their rights itself.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctrl.SetLogger(logr.FromSlogHandler(slog.NewJSONHandler(cmd.ErrOrStderr(), nil)))
			var err error
			if options.Config, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig(); err != nil {
				return fmt.Errorf("reach Kubernetes: %w", err)
			}
			return accessoperator.Run(cmd.Context(), options)
		},
	}
	cmd.Flags().StringVar(&options.Image, "image", "", "Image that the brokers and gateways run, which should be the operator's own")
	cmd.Flags().StringArrayVar(&options.Namespaces, "namespace", nil, "Only look after this namespace; can be given several times (default all)")
	cmd.Flags().StringVar(&options.GatewayRole, "gateway-role", "", "ClusterRole that an access gateway gets in its own namespace (default leaves AccessGateway resources alone)")
	cmd.Flags().StringVar(&options.GatewayPoliciesRole, "gateway-policies-role", "", "ClusterRole that an access gateway gets in the namespace of its broker")
	cmd.Flags().StringVar(&options.BrokerClustersRole, "broker-clusters-role", "", "ClusterRole that a broker with clusters gets in its namespace (default refuses such a broker)")
	cmd.Flags().StringVar(&options.Health, "health", ":8081", "Address of /healthz and /readyz")
	_ = cmd.MarkFlagRequired("image")
	cmd.MarkFlagsRequiredTogether("gateway-role", "gateway-policies-role")
	return cmd
}
