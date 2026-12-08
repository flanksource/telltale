package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/proxy/policy"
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
			store, err := policy.OpenStore()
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
			store, err := policy.OpenStore()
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
	var defRef string
	validate := &cobra.Command{
		Use: "validate <path>", Short: "Validate one or more EgressPolicy files statically, optionally against a TraceDefinition", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			loaded, err := policy.LoadPath(args[0])
			if err != nil {
				return err
			}
			for i := range loaded {
				if err := loaded[i].Validate(); err != nil {
					return fmt.Errorf("egress policy %s: %w", loaded[i].Name, err)
				}
			}
			if defRef != "" {
				stored, err := loadDefinition(defRef)
				if err != nil {
					return err
				}
				opts, err := definitionOptions()
				if err != nil {
					return err
				}
				opts.Policies = append(stored.Policies, loaded...)
				validation := definition.Check(stored.Definition, opts)
				if err := printRecords(cmd, validation); err != nil {
					return err
				}
				if len(validation.Errors) > 0 {
					return fmt.Errorf("egress policies against %s: %d error(s)", defRef, len(validation.Errors))
				}
				return nil
			}
			return printRecords(cmd, loaded)
		},
	}
	validate.Flags().StringVar(&defRef, "definition", "", "Also validate policy provider and endpoint references against this TraceDefinition")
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
