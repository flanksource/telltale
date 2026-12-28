package cli

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

func (v *vaultCommands) init() *cobra.Command {
	var environment, url, seed, in string
	cmd := &cobra.Command{Use: "init [genesis.yaml]", Short: "Begin an organization's ledger, and print what others add to their network", Args: cobra.MaximumNArgs(1),
		Long: `Begins an organization's ledger.

Without a file, it asks for what it needs in the terminal, makes your keys, and writes network.yaml and your settings next to the file of --identity. Nothing is written until you agree at the end. Set ACCESSIBLE=1 for plain questions, such as for a screen reader. A very narrow terminal gets them too.

With genesis.yaml, it asks nothing and prints what others add to their network.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				place, err := givenPlace(in)
				if err != nil {
					return err
				}
				if !cmd.Flags().Changed("seed") {
					seed = filepath.Join(filepath.Dir(v.settings), "ledger.seed")
				}
				return v.askToBegin(cmd, &vaultWizard{seed: seed, in: place, answers: vaultAnswers{Environment: ledger.Environment(environment), URL: url}})
			}
			genesis, err := service.Load[vault.Genesis](args[0])
			if err != nil {
				return err
			}
			key, err := service.EnsureSeed(seed)
			if err != nil {
				return err
			}
			organization, err := client.Begin{Environment: ledger.Environment(environment), Genesis: *genesis, Seed: key, URL: url, Now: time.Now()}.Make()
			if err != nil {
				return err
			}
			return printYAML(cmd, vault.Network{Organizations: []vault.Organization{*organization}})
		}}
	cmd.Flags().StringVar(&environment, "environment", string(ledger.Test), "test or production, for good")
	cmd.Flags().StringVar(&url, "url", "", "Address of the ledger")
	cmd.Flags().StringVar(&seed, "seed", "ledger.seed", "File with the seed of the ledger's key, made if it is not there. Without genesis.yaml, it is next to the file of --identity")
	inFlag(cmd, &in)
	return cmd
}

func (v *vaultCommands) askToBegin(cmd *cobra.Command, w *vaultWizard) error {
	q := questionsFor(cmd)
	if q == nil {
		return errors.New("give a genesis.yaml, or run this in a terminal to be asked for what it has")
	}
	settings, err := filepath.Abs(v.settings)
	if err != nil {
		return err
	}
	if w.seed, err = filepath.Abs(w.seed); err != nil {
		return err
	}
	w.settings, w.questions = settings, *q
	return w.run(cmd.Context())
}
