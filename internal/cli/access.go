package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

// newAccessCommand is `access policies pin|validate|explain|crd` over AccessPolicy
// files, and what a person does with the broker that they sign in to.
func newAccessCommand(signIn accessSignIn) *cobra.Command {
	policies := &cobra.Command{Use: "policies", Short: "Check and explain access policies"}
	policies.AddCommand(
		newPinCommand(gitHubLookup),
		&cobra.Command{
			Use: "validate <path>", Short: "Validate the AccessPolicy documents of a file or directory, with their Cedar policies and CEL transforms", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				loaded, err := loadAccessPolicies(args[0])
				if err != nil {
					return err
				}
				return printRecords(cmd, loaded)
			},
		},
		&cobra.Command{
			Use: "explain <path>", Short: "Show what each role opens, who has to agree, how it reaches tools and which rules do not reach it", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				loaded, err := loadAccessPolicies(args[0])
				if err != nil {
					return err
				}
				var explained []access.Explanation
				for i := range loaded {
					roles, err := loaded[i].Explain()
					if err != nil {
						return err
					}
					explained = append(explained, roles...)
				}
				return printRecords(cmd, explained)
			},
		},
		&cobra.Command{
			Use: "crd", Short: "Print the AccessPolicy CustomResourceDefinition", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				data, err := definition.AccessPolicyCRD()
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(data)
				return err
			},
		},
	)
	root := &cobra.Command{Use: "access", Short: "Time-limited access to clouds, clusters and APIs"}
	root.AddCommand(policies, &cobra.Command{
		Use: "types", Short: "Show what a role can open, and what a command gets for it", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return printRecords(cmd, access.Types()) },
	})
	root.AddCommand(
		inTerminal(newAccessServeCommand(), "is a server of its own on this device"),
		newAccessGatewayCommand(),
		inTerminal(newAccessOperatorCommand(), "changes a cluster as whoever is at this device"),
	)
	root.AddCommand(signIn.commands()...)
	root.AddCommand(defaultAccessSetup(signIn.browse).commands()...)
	root.AddCommand(inTerminal(newGitHubActionsCommand(signIn.gateway), "acts as the job that it runs in"))
	return withAccessHelp(root)
}

func loadAccessPolicies(path string) ([]access.AccessPolicy, error) {
	loaded, err := access.LoadPath(path)
	if err != nil {
		return nil, err
	}
	errs := []error{access.Validate(loaded)}
	for i := range loaded {
		if err := loaded[i].CheckTransforms(transform.Check); err != nil {
			errs = append(errs, fmt.Errorf("access policy %s: %w", loaded[i].Name, err))
		}
	}
	return loaded, errors.Join(errs...)
}
