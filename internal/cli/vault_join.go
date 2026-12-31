package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// joining is a device or an administrator that waits for administrators to sign.
type joining struct {
	Place         join.Place `json:"place"`
	join.Newcomer `json:",inline"`
}

type joinOptions struct {
	in, attest    string
	every         time.Duration
	administrator bool
}

func (v *vaultCommands) join() *cobra.Command {
	var o joinOptions
	cmd := &cobra.Command{Use: "join [domain|link] [word word word]", Short: "Join a vault as a device or an administrator, by the words of one", Args: cobra.MaximumNArgs(4),
		Long: `Finds the vault at https://<domain>/.well-known/telltale-vault, or by the link that telltale vault invite printed. Makes this device's keys, writes its settings next to the file of --identity, and waits until enough administrators signed.

A Mac joins without proof from Apple that its keys are in the genuine app. A policy with requireAttestedDevices refuses it. Any other device needs --attest.

With --administrator, you join to sign for your organization, and not as a device that holds shares.

If you stop it while it waits, run it again without arguments.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			settings, err := filepath.Abs(v.settings)
			if err != nil {
				return err
			}
			v.settings = settings
			pending := v.beside("joining.json")
			if len(args) > 0 {
				if err := v.meet(cmd, args, o); err != nil {
					return err
				}
			}
			waiting, err := service.Load[joining](pending)
			if errors.Is(err, os.ErrNotExist) {
				return errors.New("give the domain and the three words, or the link, that an administrator gave you")
			}
			if err != nil {
				return err
			}
			return v.awaitEnrolment(cmd, waiting, o.every)
		}}
	inFlag(cmd, &o.in)
	cmd.Flags().BoolVar(&o.administrator, "administrator", false, "Join as an administrator, whom telltale vault admins add invited")
	cmd.Flags().StringVar(&o.attest, "attest", "", "Program that has Apple vouch for the keys: it gets a hash in base64 on stdin, and prints platform, appId and attestation as JSON")
	cmd.Flags().DurationVar(&o.every, "every", 3*time.Second, "How often to ask whether it is enrolled")
	return asking(cmd, func(q *questions, cmd *cobra.Command, args []string) ([]string, error) {
		return v.askInvite(q, cmd, args, o)
	})
}

func (v *vaultCommands) beside(name ...string) string {
	return filepath.Join(append([]string{filepath.Dir(v.settings)}, name...)...)
}

// canJoin finds what would stop a device, before anybody gives an invite away.
func (v *vaultCommands) canJoin(o joinOptions) error {
	if o.attest == "" && !o.administrator && v.platform != "darwin" {
		return errors.New("a device other than a Mac has to prove what it runs, which only the Telltale vault app can do yet: give --attest a program that does")
	}
	for _, path := range []string{v.settings, v.beside("network.yaml"), v.beside("joining.json")} {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%s is there already: give --identity a file in another folder to join another vault", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// meet does the exchange with the administrator, and writes down who this device
// is. Nothing is written before the administrator proved to know the words.
func (v *vaultCommands) meet(cmd *cobra.Command, args []string, o joinOptions) error {
	if err := v.canJoin(o); err != nil {
		return err
	}
	in, err := readPlace(o.in)
	if err != nil {
		return err
	}
	place, words, err := findVault(cmd.Context(), args)
	if err != nil {
		return err
	}
	var waiting joining
	invitation, err := remote.Join(cmd.Context(), hubClient, place, words, func(ctx context.Context, i join.Invitation) (*join.Newcomer, error) {
		if i.Administrator != o.administrator {
			return nil, errors.New("--administrator is for who was invited with telltale vault admins add, and only for them: ask for new words")
		}
		if i.Administrator {
			a, person, err := v.newAdministrator(ctx, in, i)
			if err != nil {
				return nil, err
			}
			person.Hub = place.Hub
			waiting = joining{Place: place, Newcomer: join.Newcomer{Administrator: a}}
			return &waiting.Newcomer, v.writeJoining(*person, i.Network, &waiting)
		}
		made, err := service.NewKeys{In: in, Directory: v.beside("keys"), TouchID: true}.Make()
		if err != nil {
			return nil, err
		}
		m := vault.Member{Organization: i.Organization, Name: i.Name, Role: vault.RoleDevice, Person: i.Person, SignKey: made.SignKey, ShareKey: made.ShareKey}
		if m.Device, err = attestDevice(ctx, o.attest, &m); err != nil {
			return nil, err
		}
		waiting = joining{Place: place, Newcomer: join.Newcomer{Member: &m}}
		person := service.Person{Identity: service.Identity{Name: m.ID(), Key: made.Key, Member: v.beside("member.json"), Network: v.beside("network.yaml"), Directory: v.beside("ledgers")}, Hub: place.Hub}
		return &waiting.Newcomer, v.writeJoining(person, i.Network, &waiting)
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "This device joined %s as %s/%s. Tell the administrator that it did.\n", invitation.Organization, invitation.Organization, invitation.Name)
	return err
}

func (v *vaultCommands) writeJoining(person service.Person, network vault.Network, waiting *joining) error {
	files := map[string]any{person.Network: network, v.settings: person}
	if waiting != nil {
		files[v.beside("joining.json")] = waiting
	}
	for path, value := range files {
		data, err := yaml.Marshal(value)
		if err != nil {
			return err
		}
		if err := service.WriteNew(path, data); err != nil {
			return err
		}
	}
	return nil
}

// attestDevice asks the program for Apple's evidence. A Mac can be without.
func attestDevice(ctx context.Context, program string, m *vault.Member) (*vault.Device, error) {
	if program == "" {
		return &vault.Device{Platform: vault.MacOS}, nil
	}
	hash, err := m.ClientDataHash()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, program)
	var stderr bytes.Buffer
	command.Stdin, command.Stderr = strings.NewReader(base64.StdEncoding.EncodeToString(hash)), &stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", program, err, bytes.TrimSpace(stderr.Bytes()))
	}
	var device vault.Device
	if err := json.Unmarshal(output, &device); err != nil {
		return nil, fmt.Errorf("%s: %w", program, err)
	}
	return &device, nil
}

// findVault reads what an administrator gave: a link, or a domain and words.
func findVault(ctx context.Context, args []string) (place join.Place, words join.Words, err error) {
	if len(args) == 1 && strings.HasPrefix(args[0], "telltale-vault:") {
		return join.ParseLink(args[0])
	}
	if words, err = join.ParseWords(strings.Join(args[1:], " ")); err != nil {
		return place, words, err
	}
	address := args[0]
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(address, "/")+"/.well-known/telltale-vault", nil)
	if err != nil {
		return place, words, err
	}
	response, err := hubClient.Do(request)
	if err != nil {
		return place, words, err
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return place, words, err
	}
	if response.StatusCode != http.StatusOK || json.Unmarshal(text, &place) != nil {
		return place, words, fmt.Errorf("%s names no vault: status %d", address, response.StatusCode)
	}
	if !strings.HasPrefix(address, "https://") {
		// Whoever is between could name another vault.
		if environment, _, err := ledger.ParseOrigin(place.Ledger); err != nil || environment != ledger.Test {
			return place, words, fmt.Errorf("%s is not an https address, which a production vault needs", address)
		}
	}
	return place, words, place.Check()
}

func (v *vaultCommands) awaitEnrolment(cmd *cobra.Command, waiting *joining, every time.Duration) error {
	network, err := vault.LoadNetwork(v.beside("network.yaml"))
	if err != nil {
		return err
	}
	last := ""
	for {
		got, err := remote.Enrolment(cmd.Context(), hubClient, waiting.Place, network, &waiting.Newcomer)
		switch {
		case err != nil:
			return err
		case got.Signed != nil:
			who := ""
			if waiting.Member != nil {
				who = waiting.Member.ID() + " is enrolled"
				data, err := json.Marshal(got.Signed)
				if err != nil {
					return err
				}
				if err := service.WriteNew(v.beside("member.json"), data); err != nil {
					return err
				}
			} else {
				who = waiting.Administrator.Name + " is an administrator now"
			}
			data, err := yaml.Marshal(got.Network)
			if err != nil {
				return err
			}
			if err := errors.Join(service.Replace(v.beside("network.yaml"), data), os.Remove(v.beside("joining.json"))); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), who)
			return err
		}
		if now := fmt.Sprintf("%d of %d administrators signed", got.Has, got.Need); now != last {
			last = now
			if _, err := fmt.Fprintln(cmd.ErrOrStderr(), now); err != nil {
				return err
			}
		}
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-time.After(every):
		}
	}
}

func (v *vaultCommands) network() *cobra.Command {
	cmd := &cobra.Command{Use: "network", Short: "Change which organizations and apps your vault network has"}
	var apps []string
	add := &cobra.Command{Use: "add [network.yaml]", Short: "Add another organization by what its telltale vault init wrote, or an app", Args: cobra.MaximumNArgs(1),
		Long: `Add an organization only if you got the file from it directly: it says whose ledger you believe from now on.

Without a hub, it changes your own network.yaml, and everybody has to do the same. With one, it drafts the change for your administrators to sign, and then everybody gets it with telltale vault network update.

Do this before you enrol anybody: a new organization cannot read who was enrolled before it came, until they are enrolled again.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			node, person, err := v.open(cmd.Context(), "change the network")
			if err != nil {
				return err
			}
			next := node.Network
			if len(args) > 0 {
				others, err := vault.LoadNetwork(args[0])
				if err != nil {
					return err
				}
				if next, err = next.Add(others); err != nil {
					return err
				}
			}
			changed := *next
			for _, app := range apps {
				if !slices.Contains(changed.Apps, app) {
					changed.Apps = append(slices.Clone(changed.Apps), app)
				}
			}
			if person.Hub == "" {
				return writeNetwork(person, &changed)
			}
			d, err := client.ChangeNetwork(node, &changed)
			if err != nil {
				return err
			}
			return finish(cmd, remote.Hub{URL: person.Hub, HTTP: hubClient, Node: node}, &d.Signed)
		}}
	add.Flags().StringSliceVar(&apps, "app", nil, "ID of an app that devices may use, as team and bundle ID")
	cmd.AddCommand(add,
		&cobra.Command{Use: "show", Short: "Print your network with everybody who administers it now, for a partner or a new administrator", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				node, _, err := v.open(cmd.Context(), "read the network")
				if err != nil {
					return err
				}
				state, err := node.Sync(cmd.Context())
				if err != nil {
					return err
				}
				return printYAML(cmd, state.Complete(node.Network))
			}},
		&cobra.Command{Use: "update", Short: "Take the network that your administrators changed, from your hub", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				node, h, err := v.atHub(cmd.Context(), "read the network")
				if err != nil {
					return err
				}
				person, err := service.Load[service.Person](v.settings)
				if err != nil {
					return err
				}
				return updateNetwork(cmd, node, h, person)
			}})
	return cmd
}

func writeNetwork(person *service.Person, network *vault.Network) error {
	data, err := yaml.Marshal(network)
	if err != nil {
		return err
	}
	return service.Replace(person.Network, data)
}

// updateNetwork checks what the hub gives by the network of now. When that was
// signed is next to it, so that a hub cannot go back to an older one.
func updateNetwork(cmd *cobra.Command, node *vault.Node, h remote.Hub, person *service.Person) error {
	fetched, err := h.Fetch(cmd.Context())
	if err != nil {
		return err
	}
	var since time.Time
	stamp := person.Network + ".at"
	if text, err := os.ReadFile(stamp); err == nil {
		if since, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(string(text))); err != nil {
			return fmt.Errorf("%s: %w", stamp, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	say := func(text string) error {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), text)
		return err
	}
	if fetched.Network == nil {
		return say("your administrators changed nothing")
	}
	statement, err := fetched.Network.Statement()
	if err != nil {
		return err
	}
	if statement.At.Equal(since) {
		return say("you have the latest network")
	}
	state, err := node.Sync(cmd.Context())
	if err != nil {
		return err
	}
	next, at, err := state.NextNetwork(node.Signer.Organization(), fetched.Network, since)
	if err != nil {
		return fmt.Errorf("%w. If one of them is no administrator any more, have yours run telltale vault network add again without a file", err)
	}
	if err := writeNetwork(person, next); err != nil {
		return err
	}
	if err := service.Replace(stamp, []byte(at.Format(time.RFC3339Nano)+"\n")); err != nil {
		return err
	}
	return say("your network is now of " + strings.Join(next.Everybody(), ", "))
}
