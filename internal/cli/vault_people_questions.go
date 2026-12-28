package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

func (v *vaultCommands) askKeys(q *questions, cmd *cobra.Command, args []string) ([]string, error) {
	if len(args) > 0 {
		return args, nil
	}
	directory := v.beside("keys")
	if err := q.texts(cmd.Context(), text{title: "Folder for the keys", about: "It is made if it is not there.", answer: &directory, path: true, check: func(path string) error {
		for _, name := range []string{"sign.pem", "share.pem", "enclave.json"} {
			if _, err := os.Lstat(filepath.Join(path, name)); err == nil {
				return fmt.Errorf("%s has %s already", path, name)
			}
		}
		return needed(path)
	}}); err != nil {
		return nil, err
	}
	q.asked = true
	// Without the helper, keys in the Secure Enclave are not offered.
	helper, err := exec.LookPath("telltale-enclave")
	if err != nil || cmd.Flags().Changed("enclave") {
		return []string{directory}, nil
	}
	where := newKeyFiles
	if err := choose(cmd.Context(), q, "Where are the keys kept?", "", &where,
		huh.NewOption("In files that only you can read", newKeyFiles), huh.NewOption("In this Mac's Secure Enclave", newInEnclave)); err != nil {
		return nil, err
	}
	if where == newInEnclave {
		return []string{directory}, q.set(cmd, "enclave", helper)
	}
	return []string{directory}, nil
}

// askMember asks for what a member has, and shows that before it is signed. A device
// has to prove its keys, so it joins by itself.
func (v *vaultCommands) askMember(q *questions, cmd *cobra.Command) (*vault.Member, error) {
	ctx := cmd.Context()
	person, err := service.Load[service.Person](v.settings)
	if err != nil {
		return nil, err
	}
	network, err := vault.LoadNetwork(person.Network)
	if err != nil {
		return nil, err
	}
	organization, _, _ := strings.Cut(person.Name, "/")
	member := &vault.Member{Organization: organization, Role: vault.RoleRequester}
	const inAWS, inPod = "aws", "pod"
	joins := string(vault.RoleRequester)
	if err := choose(ctx, q, "What joins "+organization+"?", "A phone or a Mac joins with telltale vault invite.", &joins,
		huh.NewOption("A requester, which only asks, such as a deploy job", string(vault.RoleRequester)),
		huh.NewOption("An observer, which checks vaults", string(vault.RoleObserver)),
		huh.NewOption("A vault in AWS, which holds shares", inAWS),
		huh.NewOption("A vault in a pod, which holds shares that whoever runs its cluster could use", inPod)); err != nil {
		return nil, err
	}
	member.Role = vault.Role(joins)
	if joins == inAWS || joins == inPod {
		path, title, kind := "member.yaml", "File that telltale vault aws init printed", "in AWS"
		if joins == inPod {
			path, title, kind = "pod.yaml", "File with what telltale-vault member printed in the pod", "in a pod"
		}
		if err := q.texts(ctx, text{title: title, answer: &path, path: true, check: func(path string) error {
			read, err := service.Load[vault.Member](path)
			if err == nil && (read.Role != vault.RoleVault || (joins == inAWS && read.AWS == nil) || (joins == inPod && read.Kubernetes == nil)) {
				err = fmt.Errorf("%s does not describe a vault %s", path, kind)
			}
			return err
		}}); err != nil {
			return nil, err
		}
		if member, err = service.Load[vault.Member](path); err != nil {
			return nil, err
		}
	}
	if err := askMemberFields(ctx, q, member, network.Environment()); err != nil {
		return nil, err
	}
	shown, err := yaml.Marshal(member)
	if err != nil {
		return nil, err
	}
	q.say(string(shown))
	if caution := member.Caution(); caution != "" {
		q.say("Before you sign: " + caution)
	}
	agrees, err := q.confirm(ctx, "Draft this member?", "Your administrators sign what is above. Keep it in a file to enrol it without questions.")
	if err != nil {
		return nil, err
	}
	if !agrees {
		return nil, errStopped
	}
	err = v.askShare(ctx, q, cmd)
	// A command would need the file.
	q.asked = false
	return member, err
}

// askMemberFields asks for those that a member lacks.
func askMemberFields(ctx context.Context, q *questions, member *vault.Member, environment ledger.Environment) error {
	key := ""
	var fields []text
	if member.Name == "" {
		fields = append(fields, text{title: "Its name", example: "deploy", answer: &member.Name, check: setup.CheckMemberName})
	}
	if len(member.SignKey) == 0 {
		fields = append(fields, text{title: "Its signKey", about: "One long line, which telltale vault keys prints where the key is.", answer: &key, check: func(line string) error {
			_, err := setup.ParseSignKey(line)
			return err
		}})
	}
	if member.Role == vault.RoleVault && member.URL == "" {
		fields = append(fields, text{title: "Its address", about: "Where devices reach the vault.", example: "https://vault.example.com", answer: &member.URL, check: func(address string) error {
			return errors.Join(needed(address), setup.CheckLedgerURL(address, environment))
		}})
	}
	if len(fields) == 0 {
		return nil
	}
	if err := q.texts(ctx, fields...); err != nil {
		return err
	}
	if len(member.SignKey) > 0 {
		return nil
	}
	point, err := setup.ParseSignKey(key)
	member.SignKey = point
	return err
}

// askShare offers the hub, where there is one.
func (v *vaultCommands) askShare(ctx context.Context, q *questions, cmd *cobra.Command) error {
	person, err := service.Load[service.Person](v.settings)
	if err != nil || person.Hub == "" || cmd.Flags().Changed("share") {
		return err
	}
	shares, err := q.confirm(ctx, "Leave the draft at your hub for the others to sign?", "Otherwise it is printed here. If your signature is enough, it counts at once.")
	if err != nil || !shares {
		return err
	}
	return q.set(cmd, "share", "true")
}

// askSecret asks for a secret, which is never shown or in a command line.
func (v *vaultCommands) askSecret(q *questions, cmd *cobra.Command, args []string) ([]string, []byte, error) {
	ctx := cmd.Context()
	if len(args) == 0 {
		name := ""
		if err := q.texts(ctx, text{title: "Name of the secret", about: "As its policy has it.", example: "github-app-key", answer: &name, check: needed}); err != nil {
			return nil, nil, err
		}
		args, q.asked = []string{name}, true
	}
	fromFile := false
	if err := choose(ctx, q, "Where is the secret?", "", &fromFile, huh.NewOption("I type or paste it, on one line", false), huh.NewOption("In a file, such as a key in PEM", true)); err != nil {
		return nil, nil, err
	}
	var secret []byte
	var err error
	if fromFile {
		path := ""
		if err := q.texts(ctx, text{title: "File with the secret", about: "All of it is taken as it is.", answer: &path, path: true, check: func(path string) error {
			info, err := os.Stat(path)
			if err == nil && (!info.Mode().IsRegular() || info.Size() == 0) {
				err = fmt.Errorf("%s has no secret", path)
			}
			return err
		}}); err != nil {
			return nil, nil, err
		}
		secret, err = os.ReadFile(path)
	} else {
		secret, err = q.hidden(ctx, "The secret")
	}
	if err != nil {
		return nil, nil, err
	}
	return args, secret, v.askShare(ctx, q, cmd)
}

// hidden asks twice for what the terminal does not show, until both are the same.
func (q *questions) hidden(ctx context.Context, title string) ([]byte, error) {
	for {
		var first, again string
		if err := q.ask(ctx, huh.NewInput().Title(title).Description("It is not shown.").EchoMode(huh.EchoModePassword).Value(&first).Validate(needed),
			huh.NewInput().Title("The same again").EchoMode(huh.EchoModePassword).Value(&again)); err != nil {
			return nil, err
		}
		if err := needed(first); err != nil {
			return nil, err
		}
		if first == again {
			return []byte(first), nil
		}
		q.say("Those are not the same. Type it again.")
	}
}

func askInvited(q *questions, cmd *cobra.Command, args []string) ([]string, error) {
	if len(args) == 0 {
		name := ""
		if err := q.texts(cmd.Context(), text{title: "Name for the device", about: "Policies name it by this.", example: "alice-iphone", answer: &name, check: setup.CheckMemberName}); err != nil {
			return nil, err
		}
		args, q.asked = []string{name}, true
	}
	return args, q.flags(cmd, flagText{flag: "person", title: "Whose device is it?", about: "All of a person's devices count as one.", example: "alice", check: needed})
}

// theirsJoined asks whether it was the person's own device. Only a clear yes is one.
func theirsJoined(cmd *cobra.Command, member, person string) (bool, error) {
	title := fmt.Sprintf("Ask %s: does your device say that it joined?", person)
	if q := questionsFor(cmd); q != nil {
		q.say("", lipgloss.NewStyle().Bold(true).Render("A device joined as "+member+"."))
		return q.confirm(cmd.Context(), title, "Somebody else may have used the words.")
	}
	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "\nA device joined as %s. %s Only yes goes on: ", member, title); err != nil {
		return false, err
	}
	answer, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && answer == "" {
		return false, err
	}
	return strings.ToLower(strings.TrimSpace(answer)) == "yes", nil
}

// askInvite asks for what the administrator gave, which is not repeated in a command:
// whoever has the words can join. A device that waits already has nothing to answer.
func (v *vaultCommands) askInvite(q *questions, cmd *cobra.Command, args []string, o joinOptions) ([]string, error) {
	if len(args) > 0 {
		return args, nil
	}
	if _, err := os.Stat(v.beside("joining.json")); err == nil {
		return nil, nil
	}
	if err := v.canJoin(o); err != nil {
		return nil, err
	}
	where, words := "", ""
	if err := q.texts(cmd.Context(), text{title: "Domain of the vault, or the link that you got", example: "acme.com", answer: &where, check: func(where string) error {
		if strings.HasPrefix(where, "telltale-vault:") {
			_, _, err := join.ParseLink(where)
			return err
		}
		return needed(where)
	}}); err != nil {
		return nil, err
	}
	if strings.HasPrefix(where, "telltale-vault:") {
		return []string{where}, nil
	}
	if err := q.texts(cmd.Context(), text{title: "The three words", about: "Your administrator says them to you.", example: "harbor violin copper", answer: &words, check: func(words string) error {
		_, err := join.ParseWords(words)
		return err
	}}); err != nil {
		return nil, err
	}
	return append([]string{where}, strings.Fields(words)...), nil
}
