package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/hub/client"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/keys/device"
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// newSecretsCommand works from any machine on the tailnet of an offline hub.
func newSecretsCommand() *cobra.Command {
	var address string
	root := &cobra.Command{Use: "secrets", Short: "Use and change the secrets of an offline hub, from a machine on its tailnet"}
	root.PersistentFlags().StringVar(&address, "hub", "", "Address of the offline hub, such as http://telltale-offline")
	do := func(cmd *cobra.Command, action secrets.Action, ask secrets.Ask, into any) error {
		if address == "" {
			return errors.New("--hub is required")
		}
		h, err := client.New(client.Options{Address: address})
		if err != nil {
			return err
		}
		return h.Do(cmd.Context(), action, ask, into)
	}
	show := func(cmd *cobra.Command, answer any) error {
		encoder := json.NewEncoder(cmd.OutOrStdout())
		encoder.SetIndent("", "  ")
		return encoder.Encode(answer)
	}
	numbered := func(use, short string, action secrets.Action) *cobra.Command {
		return &cobra.Command{Use: use + " <name> <version>", Short: short, Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
			version, err := strconv.Atoi(args[1])
			if err != nil {
				return fmt.Errorf("version %q is not a number", args[1])
			}
			var changed secrets.Changed
			if err := do(cmd, action, secrets.Ask{Name: args[0], Version: version}, &changed); err != nil {
				return err
			}
			return show(cmd, changed)
		}}
	}
	var input map[string]string
	issue := &cobra.Command{Use: "issue <name>", Short: "Print a short-lived token that is made with a secret", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		given := map[string]any{}
		for name, value := range input {
			given[name] = value
		}
		var token operation.Token
		if err := do(cmd, secrets.Issue, secrets.Ask{Name: args[0], Input: given}, &token); err != nil {
			return err
		}
		return show(cmd, token)
	}}
	issue.Flags().StringToStringVar(&input, "input", nil, "What the token is for, such as repository=deploy")
	root.AddCommand(
		&cobra.Command{Use: "list", Short: "Show the secrets that you may see, without their values", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			infos := []secrets.Info{}
			if err := do(cmd, secrets.List, secrets.Ask{}, &infos); err != nil {
				return err
			}
			return show(cmd, infos)
		}},
		&cobra.Command{Use: "info <name>", Short: "Show the versions of a secret, without their values", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			var info secrets.Info
			if err := do(cmd, secrets.Show, secrets.Ask{Name: args[0]}, &info); err != nil {
				return err
			}
			return show(cmd, info)
		}},
		&cobra.Command{Use: "put <name>", Short: "Add a version from stdin; the first is active at once", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			value, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return err
			}
			defer clear(value)
			var changed secrets.Changed
			if err := do(cmd, secrets.Put, secrets.Ask{Name: args[0], Value: value}, &changed); err != nil {
				return err
			}
			return show(cmd, changed)
		}},
		numbered("activate", "Make a version the one that everybody gets", secrets.Activate),
		numbered("delete", "Delete a version that is not active", secrets.Delete),
		&cobra.Command{Use: "get <name>", Short: "Print the value of a secret", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			var value secrets.Value
			if err := do(cmd, secrets.Get, secrets.Ask{Name: args[0]}, &value); err != nil {
				return err
			}
			_, err := cmd.OutOrStdout().Write(value.Value)
			return err
		}},
		issue,
		&cobra.Command{Use: "sign-batch <name>", Short: "Sign the digests on stdin with a secret, as shasum -a 256 prints them", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			list, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return err
			}
			var signed sign.Signatures
			if err := do(cmd, secrets.SignBatch, secrets.Ask{Name: args[0], Input: map[string]any{"digests": string(list)}}, &signed); err != nil {
				return err
			}
			return show(cmd, signed)
		}},
	)
	return root
}

// newKeyCommand makes the keys that a Mac's Secure Enclave has.
func newKeyCommand() *cobra.Command {
	var helper string
	root := &cobra.Command{Use: "key", Short: "Make a key in the Secure Enclave of this Mac"}
	root.PersistentFlags().StringVar(&helper, "helper", "telltale-enclave", "Path of telltale-enclave, from clients/apple")
	root.AddCommand(
		&cobra.Command{Use: "hub <file>", Short: "Make the key that protects the secrets of a hub on this Mac", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
			return (&device.Place{File: args[0]}).Make(enclave.Helper(helper))
		}},
		&cobra.Command{Use: "administrator <file>", Short: "Make your key for a recovery, and print its public half for the hub's settings", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			var made *enclave.Key
			if err := enclave.Save(args[0], func() (_ *enclave.Key, err error) {
				made, err = enclave.CreateExchange(enclave.Helper(helper), enclave.Person)
				return made, err
			}); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), base64.StdEncoding.EncodeToString(made.Public))
			return err
		}},
	)
	return root
}

// newRecoverCommand moves the secrets of a machine that is gone to another.
func newRecoverCommand() *cobra.Command {
	root := &cobra.Command{Use: "recover", Short: "Move the secrets of an offline hub to another machine, with its administrators"}
	root.AddCommand(&cobra.Command{Use: "start <settings.yaml>", Short: "On the new machine: open a copy of the secrets with the answers of administrators", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		s, err := service.Load[settings](args[0])
		if err != nil {
			return err
		}
		if s.Secrets == nil {
			return fmt.Errorf("%s has no secrets", args[0])
		}
		key, err := s.Secrets.OpenKey(cmd.Context())
		if err != nil {
			return err
		}
		defer func() { _ = key.Close() }()
		r, err := secrets.Recover(s.Secrets.File)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Send this to %d administrators:\n\n%s\n\nTell each of them this code yourself, by voice: %s\nThen paste each answer here.\n", r.Need(), r.Request(), r.Code()); err != nil {
			return err
		}
		lines := bufio.NewScanner(cmd.InOrStdin())
		lines.Buffer(nil, 1<<20)
		var answers []string
		for len(answers) < r.Need() && lines.Scan() {
			if line := strings.TrimSpace(lines.Text()); line != "" {
				answers = append(answers, line)
			}
		}
		if err := lines.Err(); err != nil {
			return err
		}
		if err := r.Finish(cmd.Context(), key, answers); err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is now for the key of this machine.\n", s.Secrets.File)
		return err
	}})
	var name, file, code string
	give := &cobra.Command{Use: "give", Short: "As an administrator: answer the request on stdin, with the code that you were told", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		request, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 1<<20))
		if err != nil {
			return err
		}
		key, err := enclave.Load(file, "move the secrets of the offline hub to another machine")
		if err != nil {
			return err
		}
		exchanger, err := enclave.NewExchanger(key)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		answer, err := secrets.Give(string(bytes.TrimSpace(request)), code, name, exchanger)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), answer)
		return err
	}}
	give.Flags().StringVar(&name, "as", "", "Your name in the hub's settings")
	give.Flags().StringVar(&file, "key", "", "The file that key administrator made")
	give.Flags().StringVar(&code, "code", "", "The code that whoever is at the new machine told you")
	for _, flag := range []string{"as", "key", "code"} {
		_ = give.MarkFlagRequired(flag)
	}
	root.AddCommand(give)
	return root
}
