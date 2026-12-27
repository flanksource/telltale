package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/flanksource/clicky"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// vaultCommands are those of `vault`, for one person's settings.
type vaultCommands struct{ settings string }

// newVaultCommand is `vault`: secrets that several organizations keep together,
// and use without ever seeing them.
func newVaultCommand() *cobra.Command {
	v := &vaultCommands{}
	root := &cobra.Command{Use: "vault", Short: "Use secrets that nobody can open alone"}
	home, err := os.UserHomeDir()
	if err == nil {
		v.settings = filepath.Join(home, ".config", "telltale", "vault-identity.yaml")
	}
	root.PersistentFlags().StringVar(&v.settings, "identity", v.settings, "File with who you are, your keys and your network")
	root.AddCommand(v.keys(), v.init(), v.member(), v.policy(), v.sign(), v.record(), v.put(), v.request(), v.result(), v.show(), v.approve(), v.refuse(), v.suspend(), v.clear(), v.log(), newVaultAWSCommand(), newVaultAzureCommand())
	return root
}

func (v *vaultCommands) open(reason string) (*vault.Node, *service.Person, error) {
	person, err := service.Load[service.Person](v.settings)
	if err != nil {
		return nil, nil, err
	}
	node, _, err := person.Open(reason)
	return node, person, err
}

func (v *vaultCommands) keys() *cobra.Command {
	var o service.NewKeys
	cmd := &cobra.Command{Use: "keys <directory>", Short: "Make keys to sign and to open shares with, and print their public halves", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.Directory = args[0]
			made, err := o.Make()
			if err != nil {
				return err
			}
			return printYAML(cmd, made)
		}}
	cmd.Flags().StringVar(&o.Enclave, "enclave", "", "Path of telltale-enclave, to keep the keys in this Mac's Secure Enclave")
	cmd.Flags().BoolVar(&o.TouchID, "touch-id", true, "Ask for a finger each time that a key in the Secure Enclave is used")
	return cmd
}

func printYAML(cmd *cobra.Command, value any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return err
	}
	_, err = cmd.OutOrStdout().Write(data)
	return err
}

// printState is YAML for a person, and JSON for an app that asks for it.
func printState(cmd *cobra.Command, value any) error {
	if clicky.Flags.ResolveFormat() != "json" {
		return printYAML(cmd, value)
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(value)
}

func (v *vaultCommands) init() *cobra.Command {
	var environment, url, seed string
	cmd := &cobra.Command{Use: "init <genesis.yaml>", Short: "Begin an organization's ledger, and print what others add to their network", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
	cmd.Flags().StringVar(&seed, "seed", "ledger.seed", "File with the seed of the ledger's key, made if it is not there")
	return cmd
}

func (v *vaultCommands) member() *cobra.Command {
	return &cobra.Command{Use: "enrol <member.yaml>", Short: "Draft a member for the administrators to sign", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			member, err := service.Load[vault.Member](args[0])
			if err != nil {
				return err
			}
			node, _, err := v.open("enrol " + member.Name)
			if err != nil {
				return err
			}
			draft, err := client.Enrol(node, *member)
			return printDraft(cmd, draft, err)
		}}
}

func printDraft(cmd *cobra.Command, draft *client.Draft, err error) error {
	if err != nil {
		return err
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(draft)
}

func (v *vaultCommands) policy() *cobra.Command {
	read := func(path string) (*policy.VaultPolicy, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		decoded, err := policy.Decode(data)
		if err != nil {
			return nil, err
		}
		return decoded, decoded.Validate()
	}
	cmd := &cobra.Command{Use: "policy", Short: "Check a vault policy, and draft it for every organization to sign"}
	cmd.AddCommand(
		&cobra.Command{Use: "validate <policy.yaml>", Short: "Validate a VaultPolicy with its Cedar rules, and show who has to agree", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			decoded, err := read(args[0])
			if err != nil {
				return err
			}
			if decoded.Spec.Witnesses == nil {
				if _, err := fmt.Fprintln(cmd.ErrOrStderr(), "The policy needs no witnesses: whoever runs a ledger could show a different version of it to somebody, unseen."); err != nil {
					return err
				}
			}
			return printRecords(cmd, decoded.Spec.Groups)
		}},
		&cobra.Command{Use: "apply <policy.yaml>", Short: "Draft a policy with its members as they are now", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			decoded, err := read(args[0])
			if err != nil {
				return err
			}
			node, _, err := v.open("sign policy " + decoded.Name)
			if err != nil {
				return err
			}
			draft, err := client.Apply(cmd.Context(), node, decoded)
			return printDraft(cmd, draft, err)
		}},
		&cobra.Command{Use: "crd", Short: "Print the VaultPolicy CustomResourceDefinition", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := definition.VaultPolicyCRD()
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		}},
	)
	return cmd
}

func (v *vaultCommands) sign() *cobra.Command {
	return &cobra.Command{Use: "sign <draft.json>", Short: "Add your signature to a draft, after showing what it says", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			draft, err := service.Load[client.Draft](args[0])
			if err != nil {
				return err
			}
			statement, err := draft.Signed.Statement()
			if err != nil {
				return err
			}
			text, err := yaml.JSONToYAML(statement.Body)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "%s for %s as of %s, for %s to read:\n%s", statement.Kind, statement.Ledger, statement.At.Format(time.RFC3339), strings.Join(statement.Audience, ", "), text); err != nil {
				return err
			}
			node, _, err := v.open("sign a " + string(statement.Kind))
			if err != nil {
				return err
			}
			return printDraft(cmd, draft, draft.Signed.Sign(node.Signer))
		}}
}

func (v *vaultCommands) record() *cobra.Command {
	return &cobra.Command{Use: "record <draft.json>", Short: "Record a draft that enough administrators signed", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			draft, err := service.Load[client.Draft](args[0])
			if err != nil {
				return err
			}
			node, _, err := v.open("record a draft")
			if err != nil {
				return err
			}
			return draft.Record(cmd.Context(), node)
		}}
}

func (v *vaultCommands) put() *cobra.Command {
	return &cobra.Command{Use: "put <secret>", Short: "Split a secret from stdin between the holders of its policy, and draft that for the administrators to sign", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			secret, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return err
			}
			defer clear(secret)
			if len(secret) == 0 {
				return errors.New("there is no secret on stdin")
			}
			node, _, err := v.open("put " + args[0])
			if err != nil {
				return err
			}
			draft, err := client.Put(cmd.Context(), node, args[0], secret)
			return printDraft(cmd, draft, err)
		}}
}

func (v *vaultCommands) request() *cobra.Command {
	var wish client.Wish
	var input map[string]string
	var wait time.Duration
	cmd := &cobra.Command{Use: "request <secret> <operation>", Short: "Ask for an operation, and print its result once enough agreed", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			wish.Secret, wish.Operation, wish.Input = args[0], args[1], map[string]any{}
			for name, value := range input {
				wish.Input[name] = value
			}
			node, person, err := v.open("ask for " + args[1])
			if err != nil {
				return err
			}
			asked, err := client.Ask(cmd.Context(), node, wish)
			if err != nil {
				return err
			}
			kept := service.Requests{Directory: person.Directory}
			if err := kept.Keep(asked); err != nil {
				return fmt.Errorf("request %s was made, but its result cannot be read later: %w", asked.ID, err)
			}
			if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "request %s waits for approval\n", asked.ID); err != nil {
				return err
			}
			if wait == 0 {
				wait = asked.Expires.Sub(node.Now()) + time.Minute
			}
			result, err := client.Wait(cmd.Context(), node, asked, wait)
			if errors.Is(err, client.ErrNoResult) {
				return fmt.Errorf("%w: ask again with telltale vault result %s", err, asked.ID)
			}
			if err != nil {
				return err
			}
			return printResult(cmd, kept, asked.ID, result)
		}}
	cmd.Flags().StringToStringVar(&input, "input", nil, "What the operation needs, such as repository=deploy")
	cmd.Flags().StringVar(&wish.Reason, "reason", "", "Why, for those who have to agree")
	cmd.Flags().StringVar(&wish.Executor, "executor", "", "The vault that should do it, as organization/name")
	cmd.Flags().DurationVar(&wait, "wait", 0, "How long to wait for the result (default: until the request is over)")
	return cmd
}

func printResult(cmd *cobra.Command, kept service.Requests, id string, result []byte) error {
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), string(result)); err != nil {
		return err
	}
	return kept.Forget(id)
}

func (v *vaultCommands) result() *cobra.Command {
	return &cobra.Command{Use: "result <request>", Short: "Print the result of a request that you made here before", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			node, person, err := v.open("read a result")
			if err != nil {
				return err
			}
			kept := service.Requests{Directory: person.Directory}
			asked, err := kept.Find(args[0])
			if err != nil {
				return err
			}
			result, err := client.Result(cmd.Context(), node, asked)
			if err != nil {
				return err
			}
			return printResult(cmd, kept, asked.ID, result)
		}}
}

func (v *vaultCommands) show() *cobra.Command {
	return &cobra.Command{Use: "show <request>", Short: "Show a request, and whether you can approve it now", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			node, _, err := v.open("read a request")
			if err != nil {
				return err
			}
			shown, err := client.Show(cmd.Context(), node, args[0])
			if err != nil {
				return err
			}
			return printState(cmd, shown)
		}}
}

func (v *vaultCommands) approve() *cobra.Command {
	return &cobra.Command{Use: "approve <request>", Short: "Check a request on this device, and give your share for it", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			person, err := service.Load[service.Person](v.settings)
			if err != nil {
				return err
			}
			node, share, err := person.Open("approve request " + args[0][:min(8, len(args[0]))])
			if err != nil {
				return err
			}
			if share == nil {
				return fmt.Errorf("%s has no key for shares", person.Name)
			}
			return client.Approve(cmd.Context(), node, &http.Client{Timeout: 30 * time.Second}, share, args[0])
		}}
}

func (v *vaultCommands) refuse() *cobra.Command {
	var reason string
	cmd := &cobra.Command{Use: "refuse <request>", Short: "Record that you do not agree", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			node, _, err := v.open("refuse a request")
			if err != nil {
				return err
			}
			return client.Refuse(cmd.Context(), node, args[0], reason)
		}}
	cmd.Flags().StringVar(&reason, "reason", "", "Why, for everybody who takes part")
	return cmd
}

func (v *vaultCommands) suspend() *cobra.Command {
	var reason string
	cmd := &cobra.Command{Use: "suspend <organization/member>", Short: "Take a member out at once, such as a lost phone", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			node, _, err := v.open("suspend " + args[0])
			if err != nil {
				return err
			}
			return client.Suspend(cmd.Context(), node, args[0], reason)
		}}
	cmd.Flags().StringVar(&reason, "reason", "", "Why")
	return cmd
}

func (v *vaultCommands) clear() *cobra.Command {
	var reason string
	cmd := &cobra.Command{Use: "clear <trip>", Short: "Draft the end of a tripped canary, for every affected organization to sign", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			node, _, err := v.open("clear a canary")
			if err != nil {
				return err
			}
			draft, err := client.Clear(cmd.Context(), node, args[0], reason)
			return printDraft(cmd, draft, err)
		}}
	cmd.Flags().StringVar(&reason, "reason", "", "What was found")
	return cmd
}

func (v *vaultCommands) log() *cobra.Command {
	return &cobra.Command{Use: "log", Short: "Check every ledger, and show open requests, tripped canaries and what was ignored", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			node, _, err := v.open("read the ledgers")
			if err != nil {
				return err
			}
			overview, err := client.Overview(cmd.Context(), node)
			if err != nil {
				return err
			}
			return printState(cmd, overview)
		}}
}
