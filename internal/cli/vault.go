package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/flanksource/clicky"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// vaultCommands are those of `vault`, for one person's settings.
type vaultCommands struct {
	settings string
	// share has drafts left at the hub, and not printed.
	share bool
	// platform is what this runs on, as Go names it.
	platform string
}

// newVaultCommand is `vault`: secrets that several organizations keep together,
// and use without ever seeing them.
func newVaultCommand() *cobra.Command {
	v := &vaultCommands{platform: runtime.GOOS}
	root := &cobra.Command{Use: "vault", Short: "Use secrets that nobody can open alone"}
	home, err := os.UserHomeDir()
	if err == nil {
		v.settings = filepath.Join(home, ".config", "telltale", "vault-identity.yaml")
	}
	root.PersistentFlags().StringVar(&v.settings, "identity", v.settings, "File with who you are, your keys and your network")
	root.AddCommand(v.keys(), newVaultSealCommand(), v.init(), v.member(), v.policy(), v.sign(), v.record(), v.put(), v.request(), v.result(), v.show(), v.approve(), v.refuse(), v.suspend(), v.clear(), v.log(), v.lock(), newVaultAWSCommand(), newVaultAzureCommand(), v.hub(), v.drafts(), v.invite(), v.join(), v.admins(), v.network(), newVaultAppCommand())
	return root
}

func (v *vaultCommands) open(ctx context.Context, reason string) (*vault.Node, *service.Person, error) {
	person, err := service.Load[service.Person](v.settings)
	if err != nil {
		return nil, nil, err
	}
	node, _, err := person.Open(ctx, reason)
	return node, person, err
}

func (v *vaultCommands) keys() *cobra.Command {
	var o service.NewKeys
	var in string
	var c cloudKey
	cmd := &cobra.Command{Use: "keys [directory]", Short: "Make your keys to sign and to open shares with, and print their public halves", Args: cobra.MaximumNArgs(1),
		Long: `Makes your keys in this Mac's Secure Enclave or in the keychain of your computer, and never in files. In a terminal, it asks which. It prints the public halves, which others need, and the key setting for the file of --identity.

The directory is keys, next to the file of --identity, unless you give another. A key in the Secure Enclave has a file there, which is of no use on another Mac. A key in the keychain has the directory's path as its name.

With --from, it moves keys that an earlier version made as files. It leaves the files: delete them once the keychain has the keys.

For a service or job, --in aws-kms or --in gcp-kms makes a key in the cloud that you are signed in to, which never leaves its key service. That shows what it would do, and does it once you agree, or with --apply. A second run finds the same key by its --name. With --for storage, the key encrypts what a service keeps, such as the seed of a ledger.`,
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			if in == inAWSKMS || in == inGCPKMS {
				return c.run(cmd, in, args)
			}
			if err := c.unused(cmd); err != nil {
				return err
			}
			if o.In, err = readPlace(in); err != nil {
				return err
			}
			if cmd.Flags().Changed("touch-id") && o.In != service.InEnclave {
				return errors.New("--touch-id is for --in enclave: a key in the keychain has no Touch ID")
			}
			o.Directory = v.beside("keys")
			if len(args) > 0 {
				o.Directory = args[0]
			}
			if o.Directory, err = filepath.Abs(o.Directory); err != nil {
				return err
			}
			made, err := o.Make()
			if err != nil {
				return err
			}
			return printYAML(cmd, made)
		}}
	cmd.Flags().StringVar(&in, "in", "", "Where the keys are kept: enclave, for this Mac's Secure Enclave with Touch ID, or keychain. For a service or job, aws-kms or gcp-kms. A terminal asks")
	c.flags(cmd)
	cmd.Flags().StringVar(&o.From, "from", "", "Directory with sign.pem and share.pem, to move those keys into the keychain")
	cmd.Flags().BoolVar(&o.TouchID, "touch-id", true, "Have keys in the Secure Enclave need a finger: once to read for an hour, and once for each approval")
	return asking(cmd, v.askKeys)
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

func (v *vaultCommands) member() *cobra.Command {
	var described *vault.Member
	cmd := &cobra.Command{Use: "enrol <member.yaml>", Short: "Draft a member for the administrators to sign", Args: cobra.ExactArgs(1),
		Long: "Drafts a member for the administrators to sign. In a terminal without a file, it asks for what the member has. A device joins with telltale vault invite.",
		RunE: func(cmd *cobra.Command, args []string) error {
			member := described
			if member == nil {
				var err error
				if member, err = service.Load[vault.Member](args[0]); err != nil {
					return err
				}
			}
			node, _, err := v.open(cmd.Context(), "enrol "+member.Name)
			if err != nil {
				return err
			}
			draft, err := client.Enrol(node, *member)
			return v.draft(cmd, node, draft, err)
		}}
	return asking(v.sharing(cmd), func(q *questions, cmd *cobra.Command, args []string) (_ []string, err error) {
		if len(args) == 0 {
			described, err = v.askMember(q, cmd)
		}
		return args, err
	})
}

func printDraft(cmd *cobra.Command, draft *client.Draft, err error) error {
	if err != nil {
		return err
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(draft)
}

func (v *vaultCommands) policy() *cobra.Command {
	cmd := &cobra.Command{Use: "policy", Short: "Check a vault policy, and draft it for every organization to sign"}
	cmd.AddCommand(
		&cobra.Command{Use: "validate <policy.yaml>", Short: "Validate a VaultPolicy with its Cedar rules, and show who has to agree", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			decoded, err := readPolicy(args[0])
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
		v.sharing(&cobra.Command{Use: "apply <policy.yaml>", Short: "Draft a policy with its members as they are now", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			decoded, err := readPolicy(args[0])
			if err != nil {
				return err
			}
			node, _, err := v.open(cmd.Context(), "sign policy "+decoded.Name)
			if err != nil {
				return err
			}
			draft, err := client.Apply(cmd.Context(), node, decoded)
			return v.draft(cmd, node, draft, err)
		}}),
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
	return &cobra.Command{Use: "sign <draft.json|ID>", Short: "Add your signature to a draft, after showing what it says", Args: cobra.ExactArgs(1),
		Long: "Shows a draft, and adds your signature. A file is printed again with it. The ID of one that waits at your hub, or the start of it, leaves the signature there, and records the draft if it was the last one needed.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if isDraftID(args[0]) {
				_, h, err := v.atHub(cmd.Context(), "read the drafts at your hub")
				if err != nil {
					return err
				}
				signed, err := h.Find(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				if err := describe(cmd, signed); err != nil {
					return err
				}
				// The finger that asked the hub came before anybody saw the draft.
				node, h, err := v.atHub(cmd.Context(), signReason(signed))
				if err != nil {
					return err
				}
				if err := signed.Sign(node.Signer); err != nil {
					return err
				}
				return finish(cmd, h, signed)
			}
			draft, err := service.Load[client.Draft](args[0])
			if err != nil {
				return err
			}
			if err := describe(cmd, &draft.Signed); err != nil {
				return err
			}
			node, _, err := v.open(cmd.Context(), signReason(&draft.Signed))
			if err != nil {
				return err
			}
			return printDraft(cmd, draft, draft.Signed.Sign(node.Signer))
		}}
}

func signReason(signed *vault.Signed) string { return "sign draft " + shortID(signed.ID()) }

// shortID is enough of an ID for somebody to compare.
func shortID(id string) string { return id[:min(8, len(id))] }

func (v *vaultCommands) record() *cobra.Command {
	return &cobra.Command{Use: "record <draft.json|ID>", Short: "Record a draft that enough administrators signed", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if isDraftID(args[0]) {
				node, h, err := v.atHub(cmd.Context(), "record a draft")
				if err != nil {
					return err
				}
				signed, err := h.Find(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return (&client.Draft{Signed: *signed}).Record(cmd.Context(), node)
			}
			draft, err := service.Load[client.Draft](args[0])
			if err != nil {
				return err
			}
			node, _, err := v.open(cmd.Context(), "record a draft")
			if err != nil {
				return err
			}
			return draft.Record(cmd.Context(), node)
		}}
}

func (v *vaultCommands) put() *cobra.Command {
	var secret []byte
	cmd := &cobra.Command{Use: "put <secret>", Short: "Split a secret from stdin between the holders of its policy, and draft that for the administrators to sign", Args: cobra.ExactArgs(1),
		Long: "Splits a secret between the holders of its policy, and drafts that for the administrators to sign. The secret comes from stdin. In a terminal, you type it without it being shown, or name a file that has it.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if secret == nil {
				var err error
				if secret, err = io.ReadAll(cmd.InOrStdin()); err != nil {
					return err
				}
			}
			defer clear(secret)
			if len(secret) == 0 {
				return errors.New("there is no secret on stdin")
			}
			node, _, err := v.open(cmd.Context(), "put "+args[0])
			if err != nil {
				return err
			}
			draft, err := client.Put(cmd.Context(), node, args[0], secret)
			return v.draft(cmd, node, draft, err)
		}}
	return asking(v.sharing(cmd), func(q *questions, cmd *cobra.Command, args []string) (_ []string, err error) {
		args, secret, err = v.askSecret(q, cmd, args)
		return args, err
	})
}

func (v *vaultCommands) request() *cobra.Command {
	var wish client.Wish
	var input, files map[string]string
	var wait time.Duration
	cmd := &cobra.Command{Use: "request <secret> <operation>", Short: "Ask for an operation, and print its result once enough agreed", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			wish.Secret, wish.Operation, wish.Input = args[0], args[1], map[string]any{}
			for name, value := range input {
				wish.Input[name] = value
			}
			for name, path := range files {
				if wish.Input[name] != nil {
					return fmt.Errorf("%s is given twice, with --input and --input-file", name)
				}
				text, err := os.ReadFile(path)
				if err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				wish.Input[name] = string(text)
			}
			node, person, err := v.open(cmd.Context(), "ask for "+args[1])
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
	cmd.Flags().StringToStringVar(&files, "input-file", nil, "What the operation needs, from a file, such as digests=checksums.txt")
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
			node, person, err := v.open(cmd.Context(), "read a result")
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
			node, _, err := v.open(cmd.Context(), "read a request")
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
		Long: "Checks a request on this device, records your approval and gives your share. With keys in the Secure Enclave, one touch is for all of that, and says what you approve. Reading the ledgers takes one more touch if none did in the last hour.",
		RunE: func(cmd *cobra.Command, args []string) error {
			person, err := service.Load[service.Person](v.settings)
			if err != nil {
				return err
			}
			reader, _, err := person.Open(cmd.Context(), "read a request")
			if err != nil {
				return err
			}
			asked, err := client.Show(cmd.Context(), reader, args[0])
			if err != nil {
				return err
			}
			node, share, err := person.Open(cmd.Context(), fmt.Sprintf("approve %s with %s, request %s", asked.Operation, asked.Secret, shortID(asked.ID)))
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
			node, _, err := v.open(cmd.Context(), "refuse request "+shortID(args[0]))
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
			node, _, err := v.open(cmd.Context(), "suspend "+args[0])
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
			node, _, err := v.open(cmd.Context(), "draft the end of canary "+shortID(args[0]))
			if err != nil {
				return err
			}
			draft, err := client.Clear(cmd.Context(), node, args[0], reason)
			return v.draft(cmd, node, draft, err)
		}}
	cmd.Flags().StringVar(&reason, "reason", "", "What was found")
	return v.sharing(cmd)
}

// NeedsTouch is the exit code of what would have asked for a finger, and may not.
const NeedsTouch = 77

func (v *vaultCommands) log() *cobra.Command {
	var noTouch bool
	cmd := &cobra.Command{Use: "log", Short: "Check every ledger, and show open requests, tripped canaries and what was ignored", Args: cobra.NoArgs,
		Long: "Checks every ledger, and shows open requests, tripped canaries and what was ignored. Under waiting are the open requests that lack your answer.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			person, err := service.Load[service.Person](v.settings)
			if err != nil {
				return err
			}
			person.Quiet = noTouch
			node, _, err := person.Open(cmd.Context(), "read the ledgers")
			if err != nil {
				return err
			}
			overview, err := client.Overview(cmd.Context(), node)
			if errors.Is(err, vault.ErrReadingOver) {
				return &ExitError{Code: NeedsTouch, Err: err}
			}
			if err != nil {
				return err
			}
			return printState(cmd, overview)
		}}
	cmd.Flags().BoolVar(&noTouch, "no-touch", false, fmt.Sprintf("Never ask for a finger, for a program that runs while you do something else. Once the hour of reading is over, it exits with code %d", NeedsTouch))
	return cmd
}

func (v *vaultCommands) lock() *cobra.Command {
	return &cobra.Command{Use: "lock", Short: "End the hour in which your vault is read without another touch", Args: cobra.NoArgs,
		Long: "Ends the hour in which your vault is read without another touch, so that the next command asks for your finger. A command that runs now goes on until it ends. Only keys in the Secure Enclave have such an hour.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			person, err := service.Load[service.Person](v.settings)
			if err != nil {
				return err
			}
			was, err := person.Lock()
			if err != nil {
				return err
			}
			said := "Reading your vault needs a touch again."
			if !was {
				said = "Nothing was open: your vault was not read for an hour with one touch."
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), said)
			return err
		}}
}
