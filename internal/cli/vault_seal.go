package cli

import (
	"bytes"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/provision"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// newVaultSealCommand encrypts a file that a service reads, such as a ledger's seed.
func newVaultSealCommand() *cobra.Command {
	c := &cloudKey{}
	var in string
	cmd := &cobra.Command{Use: "seal <file>", Short: "Encrypt the seed of a ledger with a key in a cloud, and print it", Args: cobra.ExactArgs(1),
		Long: `Encrypts a file with a key that telltale vault keys --for storage made, and prints what the ledger reads in its place. Name the same key as seedKey in the ledger's settings.

You have to be allowed to use the key, as --allow of telltale vault keys does. The ledger stays the same one. Delete the file that is not encrypted, and every copy of it, once the ledger runs.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			if service.IsSealed(data) {
				return fmt.Errorf("%s is encrypted already", args[0])
			}
			if _, err := service.ReadSeed(args[0]); err != nil {
				return err
			}
			place, _, err := provision.StorageKey(in, c.ID, c.region)
			if err != nil {
				return err
			}
			key, err := keys.Open(cmd.Context(), place, service.SeedPurpose)
			if err != nil {
				return err
			}
			defer func() { _ = key.Close() }()
			sealed, err := service.Seal(cmd.Context(), key, bytes.TrimSpace(data))
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(sealed)
			return err
		}}
	f := cmd.Flags()
	f.StringVar(&in, "in", "", "Where the key is: aws-kms or gcp-kms")
	f.StringVar(&c.ID, "key-id", "", "ARN or alias of the key in AWS, or its resource name in Google Cloud")
	f.StringVar(&c.region, "region", "", "With aws-kms: AWS region, or else that of your AWS settings")
	for _, name := range []string{"in", "key-id"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
