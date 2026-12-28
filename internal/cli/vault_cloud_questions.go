package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/provision"
	"github.com/flanksource/telltale/pkg/vault/service"
)

func askAWS(q *questions, cmd *cobra.Command, paths []string) ([]string, error) {
	if len(paths) > 0 && !lacksRequired(cmd) {
		return paths, nil
	}
	paths, policies, err := askVault(q, cmd, paths)
	if err != nil {
		return nil, err
	}
	if err := askVaultOrganization(q, cmd, policies); err != nil {
		return nil, err
	}
	settings, err := config.LoadDefaultConfig(cmd.Context())
	if err != nil {
		return nil, err
	}
	return paths, q.flags(cmd, flagText{flag: "region", title: "AWS region", example: "eu-west-1", suggested: settings.Region, check: needed})
}

func askAzure(q *questions, cmd *cobra.Command, paths []string) ([]string, error) {
	if len(paths) > 0 && !lacksRequired(cmd) {
		return paths, nil
	}
	paths, _, err := askVault(q, cmd, paths)
	if err != nil {
		return nil, err
	}
	return paths, q.flags(cmd,
		flagText{flag: "subscription", title: "ID of the Azure subscription", check: needed},
		flagText{flag: "location", title: "Azure region", example: "westeurope", check: needed},
		flagText{flag: "release-policy", title: "File with the Secure Key Release policy", about: "What the machine has to prove before it gets the key.", example: "release.json", path: true, check: func(path string) error {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			_, err = provision.ParseReleasePolicy(data)
			return err
		}},
	)
}

// askVault asks for the policies, and then for one of the vaults that they have.
func askVault(q *questions, cmd *cobra.Command, paths []string) ([]string, []*policy.VaultPolicy, error) {
	for more := len(paths) == 0; more; {
		path := ""
		if err := q.texts(cmd.Context(), text{title: "File with a VaultPolicy that names the vault", example: "policy.yaml", answer: &path, path: true, check: func(path string) error {
			if slices.Contains(paths, path) {
				return fmt.Errorf("%s is there already", path)
			}
			_, err := readPolicy(path)
			return err
		}}); err != nil {
			return nil, nil, err
		}
		paths, q.asked = append(paths, path), true
		var err error
		if more, err = q.confirm(cmd.Context(), "Does another policy name the vault?", "It needs every one that does."); err != nil {
			return nil, nil, err
		}
	}
	var policies []*policy.VaultPolicy
	for _, path := range paths {
		decoded, err := readPolicy(path)
		if err != nil {
			return nil, nil, err
		}
		policies = append(policies, decoded)
	}
	if cmd.Flags().Changed("vault") {
		return paths, policies, nil
	}
	names := provision.Vaults(policies...)
	if len(names) == 0 {
		return nil, nil, errors.New("there is no cloud vault that all of these policies have, with a trust that checks how long logs are kept")
	}
	name := names[0]
	if err := choose(cmd.Context(), q, "Which vault?", "The policies don't say which holders are phones. Choose one that is in the cloud.", &name, huh.NewOptions(names...)...); err != nil {
		return nil, nil, err
	}
	return paths, policies, q.set(cmd, "vault", name)
}

// askVaultOrganization has the person's own chosen first, if the policies have it.
func askVaultOrganization(q *questions, cmd *cobra.Command, policies []*policy.VaultPolicy) error {
	if cmd.Flags().Changed("organization") {
		return nil
	}
	var names []string
	for _, p := range policies {
		names = append(names, p.Spec.Organizations...)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	name := names[0]
	person, err := service.Load[service.Person](cmd.Flag("identity").Value.String())
	switch {
	case err == nil:
		if own, _, _ := strings.Cut(person.Name, "/"); slices.Contains(names, own) {
			name = own
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := choose(cmd.Context(), q, "Whose vault is it?", "", &name, huh.NewOptions(names...)...); err != nil {
		return err
	}
	return q.set(cmd, "organization", name)
}
