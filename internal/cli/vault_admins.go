package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// namesOf is who a list of administrators has, in one line.
func namesOf(a vault.Administrators) string {
	var names []string
	for _, admin := range a.Admins {
		names = append(names, admin.Name)
	}
	return fmt.Sprintf("%s, and %d of them have to sign", strings.Join(names, ", "), a.Need)
}

// newAdministrator makes keys, and has them agree to administer an organization.
func (v *vaultCommands) newAdministrator(ctx context.Context, in service.Place, i join.Invitation) (*vault.Administrator, *service.Person, error) {
	made, err := service.NewKeys{In: in, Directory: v.beside("keys"), TouchID: true}.Make()
	if err != nil {
		return nil, nil, err
	}
	person := &service.Person{Identity: service.Identity{Name: i.Organization + "/" + i.Name, Key: made.Key, Network: v.beside("network.yaml"), Directory: v.beside("ledgers")}}
	keys, err := made.Key.Open(ctx, "agree to administer "+i.Organization)
	if err != nil {
		return nil, nil, err
	}
	a := &vault.Administrator{Name: i.Name, Person: i.Person, Key: made.SignKey}
	return a, person, a.Accept(i.Network.Find(i.Organization).Ledger.Origin, keys.Sign)
}

func (v *vaultCommands) admins() *cobra.Command {
	cmd := &cobra.Command{Use: "admins", Short: "See and change who administers your organization", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			node, _, err := v.open(cmd.Context(), "read who administers your organization")
			if err != nil {
				return err
			}
			state, err := node.Sync(cmd.Context())
			if err != nil {
				return err
			}
			return printState(cmd, state.Administration(node.Signer.Organization()))
		}}
	cmd.AddCommand(v.addAdmin(), v.removeAdmin(), v.prepareAdmin())
	return cmd
}

func changing(cmd *cobra.Command, change *client.Administration) {
	cmd.Flags().IntVar(&change.Need, "need", 0, "How many people have to sign from then on. Without it, that stays as it is")
	cmd.Flags().StringVar(&change.Reason, "reason", "", "Why, for everybody to read")
}

func (v *vaultCommands) addAdmin() *cobra.Command {
	var change client.Administration
	var person, file string
	cmd := &cobra.Command{Use: "add <name>", Short: "Let somebody join as an administrator by three words, and draft that for the others to sign", Args: cobra.ExactArgs(1),
		Long: `Prints three words, and waits for the person to run telltale vault join --administrator with them. Say the words to that person only.

Without a hub, they run telltale vault admins prepare, and you give the file that it prints with --from.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if file != "" {
				a, err := service.Load[vault.Administrator](file)
				if err != nil {
					return err
				}
				if a.Name != args[0] || a.Person != person {
					return fmt.Errorf("%s is of %s, person %s, and not of %s, person %s", file, a.Name, a.Person, args[0], person)
				}
				change.Add = a
				return v.administer(cmd, "add administrator "+args[0], change)
			}
			node, h, err := v.atHub(cmd.Context(), "invite administrator "+args[0])
			if err != nil {
				return err
			}
			state, err := node.Sync(cmd.Context())
			if err != nil {
				return err
			}
			if err := state.CheckNewcomer(node.Signer.Organization(), vault.Administrator{Name: args[0], Person: person}, change.Need); err != nil {
				return err
			}
			newcomer, err := inviteOne(cmd, h, join.Invitation{Organization: node.Signer.Organization(), Name: args[0], Person: person, Network: *node.Network, Administrator: true})
			if err != nil {
				return err
			}
			change.Add = newcomer.Administrator
			return v.administer(cmd, "add administrator "+args[0], change)
		}}
	cmd.Flags().StringVar(&person, "person", "", "Who it is. All keys of a person count as one signature")
	cmd.Flags().StringVar(&file, "from", "", "What telltale vault admins prepare printed for them, in place of three words")
	_ = cmd.MarkFlagRequired("person")
	changing(cmd, &change)
	return v.sharing(cmd)
}

func (v *vaultCommands) removeAdmin() *cobra.Command {
	var change client.Administration
	cmd := &cobra.Command{Use: "remove <name>", Short: "Draft that somebody administers your organization no more", Args: cobra.ExactArgs(1),
		Long: `Drafts the change for as many administrators to sign as your organization needs now. What the person signed counts if it was recorded before, and not after.

It changes nothing about their devices, which stay enrolled until you suspend them.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			change.Remove = args[0]
			return v.administer(cmd, "remove administrator "+args[0], change)
		}}
	changing(cmd, &change)
	return v.sharing(cmd)
}

// administer drafts a change. At a hub it goes there at once, since the others hear of
// it, and a new administrator waits there.
func (v *vaultCommands) administer(cmd *cobra.Command, reason string, change client.Administration) error {
	node, person, err := v.open(cmd.Context(), reason)
	if err != nil {
		return err
	}
	d, err := client.Administer(cmd.Context(), node, change)
	if err != nil {
		return err
	}
	cautions, err := vault.Cautions(&d.Signed)
	if err != nil {
		return err
	}
	for _, caution := range cautions {
		if _, err := fmt.Fprintln(cmd.ErrOrStderr(), caution); err != nil {
			return err
		}
	}
	if v.share || change.Add != nil && person.Hub != "" {
		if person.Hub == "" {
			return fmt.Errorf("%s names no hub to share it at", v.settings)
		}
		return finish(cmd, remote.Hub{URL: person.Hub, HTTP: hubClient, Node: node}, &d.Signed)
	}
	return printDraft(cmd, d, nil)
}

func (v *vaultCommands) prepareAdmin() *cobra.Command {
	var name, person, in string
	cmd := &cobra.Command{Use: "prepare <network.yaml>", Short: "Make your keys to administer an organization, and print what its administrators add", Args: cobra.ExactArgs(1),
		Long: "For an organization without a hub. Take network.yaml from one of its administrators, who prints it with telltale vault network show. It says whose ledgers you believe. Then send them what this prints, which has nothing secret.",
		RunE: func(cmd *cobra.Command, args []string) error {
			organization, short, isID := strings.Cut(name, "/")
			if !isID || short == "" {
				return errors.New("--name is organization/name, such as acme/carla")
			}
			if err := v.canJoin(joinOptions{administrator: true}); err != nil {
				return err
			}
			place, err := readPlace(in)
			if err != nil {
				return err
			}
			network, err := vault.LoadNetwork(args[0])
			if err != nil {
				return err
			}
			if o := network.Find(organization); o == nil || o.Ledger.Origin != ledger.Origin(network.Environment(), organization) {
				return fmt.Errorf("%s has no organization %s", args[0], organization)
			}
			a, settings, err := v.newAdministrator(cmd.Context(), place, join.Invitation{Organization: organization, Name: short, Person: person, Network: *network})
			if err != nil {
				return err
			}
			if err := v.writeJoining(*settings, *network, nil); err != nil {
				return err
			}
			return printYAML(cmd, a)
		}}
	cmd.Flags().StringVar(&name, "name", "", "Who you will be, as organization/name")
	cmd.Flags().StringVar(&person, "person", "", "Who you are. All of your keys count as one signature")
	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("person")
	inFlag(cmd, &in)
	return cmd
}
