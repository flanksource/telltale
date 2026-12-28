package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/vault/appsign"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
)

// newVaultAppCommand signs Mac apps. It needs no identity, so a build can do it: only
// the request between the two commands is a person's.
func newVaultAppCommand() *cobra.Command {
	root := &cobra.Command{Use: "app", Short: "Sign a Mac app with a key that only a vault has"}
	root.AddCommand(newVaultAppPrepareCommand(), newVaultAppFinishCommand())
	return root
}

func newVaultAppPrepareCommand() *cobra.Command {
	var certificates, kept string
	cmd := &cobra.Command{Use: "prepare <app>", Short: "Print the digests of an app to have signed, and leave the app as it is", Args: cobra.ExactArgs(1),
		Long: "Prints the digests of an app to have signed with sign-batch, and leaves the app as it is. The app needs an ad hoc signature with the hardened runtime: codesign --sign - --options runtime.",
		RunE: func(cmd *cobra.Command, args []string) error {
			chain, err := os.ReadFile(certificates)
			if err != nil {
				return err
			}
			request, err := appsign.Prepare(args[0], chain, time.Now())
			if err != nil {
				return err
			}
			data, err := json.MarshalIndent(request, "", "  ")
			if err != nil {
				return err
			}
			if err := os.WriteFile(kept, data, 0o600); err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), request.Digests)
			return err
		}}
	cmd.Flags().StringVar(&certificates, "certificates", "", "PEM file with the Developer ID Application certificate, and those that issued it up to the root")
	cmd.Flags().StringVar(&kept, "request", "", "File to keep what finish needs in")
	cobra.CheckErr(cmd.MarkFlagRequired("certificates"))
	cobra.CheckErr(cmd.MarkFlagRequired("request"))
	return cmd
}

func newVaultAppFinishCommand() *cobra.Command {
	var kept, signatures, timestamps string
	cmd := &cobra.Command{Use: "finish <app>", Short: "Put the signatures of a vault in an app", Args: cobra.ExactArgs(1),
		Long: "Puts the signatures of a vault in an app. It changes nothing unless all of them are right, and are of the app as it is now.",
		RunE: func(cmd *cobra.Command, args []string) error {
			var request appsign.Request
			if err := readJSON(cmd, kept, &request); err != nil {
				return err
			}
			var signed sign.Signatures
			if err := readJSON(cmd, signatures, &signed); err != nil {
				return err
			}
			var stamp appsign.Stamp
			if timestamps != "" {
				stamp = appsign.StampWith(&http.Client{Timeout: 30 * time.Second}, timestamps)
			}
			return request.Finish(cmd.Context(), args[0], &signed, stamp)
		}}
	cmd.Flags().StringVar(&kept, "request", "", "File that prepare kept")
	cmd.Flags().StringVar(&signatures, "signatures", "-", "File with the result of sign-batch, or - for stdin")
	cmd.Flags().StringVar(&timestamps, "timestamps", appsign.AppleTimestamps, "Server that proves when each signature was made. Empty for none, which Apple does not notarize")
	cobra.CheckErr(cmd.MarkFlagRequired("request"))
	return cmd
}

func readJSON(cmd *cobra.Command, path string, into any) error {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(cmd.InOrStdin())
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
