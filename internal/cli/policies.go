package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	policystore "github.com/flanksource/telltale/pkg/proxy/policy/store"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

// newPoliciesCommand is `policies list|get|validate|crd` over EgressPolicy
// resources in .telltale/policies and ~/.config/telltale/policies.
func newPoliciesCommand() *cobra.Command {
	policies := &cobra.Command{
		Use:   "policies",
		Short: "Show and check egress policies: .telltale/policies, then ~/.config/telltale/policies",
	}
	list := &cobra.Command{
		Use: "list", Short: "List effective egress policies across config layers", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := policystore.Open()
			if err != nil {
				return err
			}
			all, err := store.List()
			if err != nil {
				return err
			}
			return printRecords(cmd, all)
		},
	}
	get := &cobra.Command{
		Use: "get <name>", Short: "Show one egress policy", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := policystore.Open()
			if err != nil {
				return err
			}
			stored, err := store.Get(args[0])
			if err != nil {
				return err
			}
			return printRecords(cmd, stored)
		},
	}
	validate := &cobra.Command{
		Use: "validate <path>", Short: "Validate one or more EgressPolicy files statically; definitions validate --policy checks them against a TraceDefinition", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			loaded, err := policy.LoadPath(args[0])
			if err != nil {
				return err
			}
			for i := range loaded {
				err := loaded[i].Validate()
				if err == nil {
					err = errors.Join(egress.CheckPolicy(&loaded[i]), loaded[i].CheckTransform(transform.Check))
				}
				if err != nil {
					return fmt.Errorf("egress policy %s: %w", loaded[i].Name, err)
				}
			}
			return printRecords(cmd, loaded)
		},
	}
	crd := &cobra.Command{
		Use: "crd", Short: "Print the EgressPolicy CustomResourceDefinition", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := definition.PolicyCRD()
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	policies.AddCommand(list, get, validate, crd)
	return policies
}
