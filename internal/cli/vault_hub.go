package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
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

// hubClient waits for longer than a hub does before it answers.
var hubClient = &http.Client{Timeout: time.Minute}

var draftID = regexp.MustCompile(`^[0-9a-f]{6,64}$`)

func isDraftID(text string) bool { return draftID.MatchString(text) }

// atHub is who the person is, at their organization's hub.
func (v *vaultCommands) atHub(ctx context.Context, reason string) (*vault.Node, remote.Hub, error) {
	node, person, err := v.open(ctx, reason)
	if err != nil {
		return nil, remote.Hub{}, err
	}
	if person.Hub == "" {
		return nil, remote.Hub{}, fmt.Errorf("%s names no hub: connect one with telltale vault hub connect", v.settings)
	}
	return node, remote.Hub{URL: person.Hub, HTTP: hubClient, Node: node}, nil
}

func (v *vaultCommands) sharing(cmd *cobra.Command) *cobra.Command {
	cmd.Flags().BoolVar(&v.share, "share", false, "Leave the draft at your hub for the others to sign, and record it if yours is enough")
	return cmd
}

// draft prints a new draft, or leaves it at the hub.
func (v *vaultCommands) draft(cmd *cobra.Command, node *vault.Node, d *client.Draft, err error) error {
	if err != nil || !v.share {
		return printDraft(cmd, d, err)
	}
	person, err := service.Load[service.Person](v.settings)
	if err != nil {
		return err
	}
	if person.Hub == "" {
		return fmt.Errorf("%s names no hub to share it at", v.settings)
	}
	return finish(cmd, remote.Hub{URL: person.Hub, HTTP: hubClient, Node: node}, &d.Signed)
}

func finish(cmd *cobra.Command, h remote.Hub, signed *vault.Signed) error {
	outcome, err := h.Finish(cmd.Context(), signed)
	if err != nil {
		return err
	}
	if outcome.Waits != "" {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s waits: %s\n", outcome.ID[:12], outcome.Waits)
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s counts now\n", outcome.ID[:12])
	return err
}

// describe shows what somebody is about to sign.
func describe(cmd *cobra.Command, signed *vault.Signed) error {
	statement, err := signed.Statement()
	if err != nil {
		return err
	}
	text, err := yaml.JSONToYAML(statement.Body)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(cmd.ErrOrStderr(), "%s for %s as of %s, for %s to read:\n%s", statement.Kind, statement.Ledger, statement.At.Format(time.RFC3339), strings.Join(statement.Audience, ", "), text); err != nil {
		return err
	}
	cautions, err := vault.Cautions(signed)
	if err != nil {
		return err
	}
	for _, caution := range cautions {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Before you sign: %s\n", caution); err != nil {
			return err
		}
	}
	return nil
}

func (v *vaultCommands) hub() *cobra.Command {
	cmd := &cobra.Command{Use: "hub", Short: "Use a hub, which introduces devices, passes drafts on and tells people what waits"}
	cmd.AddCommand(
		&cobra.Command{Use: "connect <url>", Short: "Have a hub follow your organization's ledgers, and draft its membership", Args: cobra.ExactArgs(1),
			Long: "The hub's operator has to add your organization first, by the digest that telltale vault hub well-known prints. Your administrators then enrol the hub as a member that can read, and nothing else. telltale vault suspend <organization>/hub ends that.",
			RunE: func(cmd *cobra.Command, args []string) error {
				node, person, err := v.open(cmd.Context(), "connect a hub")
				if err != nil {
					return err
				}
				h := remote.Hub{URL: strings.TrimSuffix(args[0], "/"), HTTP: hubClient, Node: node}
				member, err := h.Connect(cmd.Context())
				if err != nil {
					return err
				}
				person.Hub = h.URL
				if err := v.save(person); err != nil {
					return err
				}
				state, err := node.Sync(cmd.Context())
				if err != nil {
					return err
				}
				digest, err := member.Digest()
				if err != nil {
					return err
				}
				if state.Enrolment(digest) != nil {
					_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is enrolled already\n", member.ID())
					return err
				}
				// Another administrator may have begun it.
				fetched, err := h.Fetch(cmd.Context())
				if err != nil {
					// A hub that was suspended can't read who may use it until it is enrolled again.
					if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "%v\nThe hub can't pass this draft on, so record it yourself with telltale vault record\n", err); err != nil {
						return err
					}
					d, err := client.Enrol(node, *member)
					return printDraft(cmd, d, err)
				}
				if d := draftOf(fetched.Drafts, digest); d != nil {
					_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s waits for your signature: telltale vault sign %s\n", member.ID(), d.ID()[:12])
					return err
				}
				d, err := client.Enrol(node, *member)
				if err != nil {
					return err
				}
				return finish(cmd, h, &d.Signed)
			}},
		&cobra.Command{Use: "well-known", Short: "Print what your domain has to serve at /.well-known/telltale-vault", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				node, person, err := v.open(cmd.Context(), "read the network")
				if err != nil {
					return err
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(remote.Hub{URL: person.Hub, Node: node}.Place())
			}},
		&cobra.Command{Use: "watch [organization/device]", Short: "Have a device told what waits for you as an administrator, or none", Args: cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				_, h, err := v.atHub(cmd.Context(), "choose a device")
				if err != nil {
					return err
				}
				return h.Watch(cmd.Context(), strings.Join(args, ""))
			}},
		&cobra.Command{Use: "webhook [url]", Short: "Have an address told what happens, such as a chat channel's, or none", Args: cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				_, h, err := v.atHub(cmd.Context(), "choose a webhook")
				if err != nil {
					return err
				}
				return h.Webhook(cmd.Context(), strings.Join(args, ""))
			}},
	)
	return cmd
}

// draftOf finds the enrolment of a member among drafts.
func draftOf(drafts []vault.Signed, digest string) *vault.Signed {
	for i := range drafts {
		statement, err := drafts[i].Statement()
		if err != nil {
			continue
		}
		var member vault.Member
		if statement.Read(vault.KindMember, &member) != nil {
			continue
		}
		if own, err := member.Digest(); err == nil && own == digest {
			return &drafts[i]
		}
	}
	return nil
}

func (v *vaultCommands) save(person *service.Person) error {
	data, err := yaml.Marshal(person)
	if err != nil {
		return err
	}
	return service.Replace(v.settings, data)
}

// waitingDraft is one line of `drafts`.
type waitingDraft struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Of     string   `json:"of"`
	About  string   `json:"about,omitempty"`
	Signed []string `json:"signed"`
	Waits  string   `json:"waits,omitempty"`
}

func (v *vaultCommands) drafts() *cobra.Command {
	return &cobra.Command{Use: "drafts", Short: "List the drafts at your hub that your organization has to sign", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			node, h, err := v.atHub(cmd.Context(), "read the drafts")
			if err != nil {
				return err
			}
			fetched, err := h.Fetch(cmd.Context())
			if err != nil {
				return err
			}
			state, err := node.Sync(cmd.Context())
			if err != nil {
				return err
			}
			list := []waitingDraft{}
			for i := range fetched.Drafts {
				one, err := waitingOf(state, &fetched.Drafts[i])
				if err != nil {
					return err
				}
				list = append(list, *one)
			}
			return printState(cmd, list)
		}}
}

func waitingOf(state *vault.State, signed *vault.Signed) (*waitingDraft, error) {
	statement, err := signed.Statement()
	if err != nil {
		return nil, err
	}
	_, organization, err := ledger.ParseOrigin(statement.Ledger)
	if err != nil {
		return nil, err
	}
	one := &waitingDraft{ID: signed.ID()[:12], Kind: string(statement.Kind), Of: organization, About: about(statement)}
	for _, signature := range signed.Signatures {
		one.Signed = append(one.Signed, signature.By)
	}
	if err := state.Enough(signed); err != nil {
		one.Waits = err.Error()
	}
	return one, nil
}

func about(statement *vault.Statement) string {
	var body struct {
		Organization, Name, Person, Secret, Trip string
		Policy                                   json.RawMessage
	}
	if json.Unmarshal(statement.Body, &body) != nil {
		return ""
	}
	switch statement.Kind {
	case vault.KindMember:
		return strings.TrimSpace(body.Organization + "/" + body.Name + " " + body.Person)
	case vault.KindAdministrators:
		var next vault.Administrators
		if statement.Read(vault.KindAdministrators, &next) == nil {
			return namesOf(next)
		}
	case vault.KindEnvelope:
		return body.Secret
	case vault.KindClear:
		return body.Trip
	case vault.KindPolicy:
		var p vault.Policy
		if statement.Read(vault.KindPolicy, &p) == nil {
			return fmt.Sprintf("%s, revision %d", p.Policy.Name, p.Policy.Spec.Revision)
		}
	}
	return ""
}

// inviteOne waits for somebody to join by three words, and has the person who invited
// them say that it was them.
func inviteOne(cmd *cobra.Command, h remote.Hub, invitation join.Invitation) (*join.Newcomer, error) {
	words, err := join.NewWords()
	if err != nil {
		return nil, err
	}
	newcomer, err := h.Invite(cmd.Context(), words, invitation, func() error {
		_, err := fmt.Fprintf(cmd.ErrOrStderr(), "Words: %s\nLink:  %s\n\nWaiting for %s, for ten minutes.\n", words, join.Link(h.Place(), words), invitation.Name)
		return err
	})
	if err != nil {
		return nil, err
	}
	joined, err := theirsJoined(cmd, invitation.Organization+"/"+invitation.Name, invitation.Person)
	if err != nil {
		return nil, fmt.Errorf("nobody answered, so nothing was signed: %w", err)
	}
	if !joined {
		return nil, fmt.Errorf("nothing was signed: somebody else may have used the words, so invite %s again", invitation.Person)
	}
	return newcomer, nil
}

func (v *vaultCommands) invite() *cobra.Command {
	var person string
	cmd := &cobra.Command{Use: "invite <device>", Short: "Let a device join by three words, and draft its membership", Args: cobra.ExactArgs(1),
		Long: "Prints three words, and a link for a QR code, and waits for the device. Say the words to that person only: whoever has them can join in their place. That is why it asks you at the end whether their device joined.",
		RunE: func(cmd *cobra.Command, args []string) error {
			node, h, err := v.atHub(cmd.Context(), "invite "+args[0])
			if err != nil {
				return err
			}
			newcomer, err := inviteOne(cmd, h, join.Invitation{Organization: node.Signer.Organization(), Name: args[0], Person: person, Network: *node.Network})
			if err != nil {
				return err
			}
			d, err := client.Enrol(node, *newcomer.Member)
			if err != nil {
				return err
			}
			return finish(cmd, h, &d.Signed)
		}}
	cmd.Flags().StringVar(&person, "person", "", "Whose device it is. All of a person's devices count as one")
	_ = cmd.MarkFlagRequired("person")
	return asking(cmd, askInvited)
}
