package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

// newAccessCommand is `access policies validate|explain|crd` over AccessPolicy
// files.
func newAccessCommand() *cobra.Command {
	policies := &cobra.Command{Use: "policies", Short: "Check and explain access policies"}
	policies.AddCommand(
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
	root.AddCommand(policies)
	return root
}

func loadAccessPolicies(path string) ([]access.AccessPolicy, error) {
	loaded, err := access.LoadPath(path)
	if err != nil {
		return nil, err
	}
	for i := range loaded {
		if err := errors.Join(loaded[i].Validate(), loaded[i].CheckTransforms(transform.Check)); err != nil {
			return nil, fmt.Errorf("access policy %s: %w", loaded[i].Name, err)
		}
	}
	return loaded, nil
}
