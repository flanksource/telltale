package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// keyChoice is where an administrator's key comes from.
type keyChoice string

const (
	newKeyFiles  keyChoice = "files"
	newInEnclave keyChoice = "enclave"
	keyFromFile  keyChoice = "there"
)

// vaultAnswers are what somebody says of an organization that begins.
type vaultAnswers struct {
	Organization string
	Environment  ledger.Environment
	URL          string
	Admin        string
	Key          keyChoice
	KeyFile      string
	Others       []vault.Admin
	Need         int
}

// vaultWizard asks for the answers, and makes what they say.
type vaultWizard struct {
	// settings is the file with who the person is. Everything else is next to it.
	settings, seed string
	// enclave is the path of telltale-enclave, or empty.
	enclave string
	questions
	answers vaultAnswers
}

type reviewed string

const (
	agreed   reviewed = "create"
	toChange reviewed = "change"
	stopped  reviewed = "stop"
)

func (w *vaultWizard) beside(name ...string) string {
	return filepath.Join(append([]string{filepath.Dir(w.settings)}, name...)...)
}

func (w *vaultWizard) run(ctx context.Context) error {
	for _, path := range []string{w.settings, w.beside("network.yaml")} {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%s is there already: give --identity a file in another folder to begin another organization", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	w.welcome()
	for {
		for _, step := range []func(context.Context) error{w.askOrganization, w.askAdmin, w.askOthers, w.askNeed} {
			if err := step(ctx); err != nil {
				return err
			}
		}
		decision, err := w.review(ctx)
		if err != nil {
			return err
		}
		switch decision {
		case agreed:
			return w.create()
		case stopped:
			return errStopped
		}
	}
}

func (w *vaultWizard) askOrganization(ctx context.Context) error {
	a := &w.answers
	w.step(1, vaultSteps, "Organization")
	err := w.ask(ctx,
		huh.NewInput().Title("Name of the organization").Description("Short, such as acme. It is part of the name of every member.").Placeholder("acme").
			Value(&a.Organization).Validate(w.keeping(a.Organization, setup.CheckOrganization)),
		huh.NewSelect[ledger.Environment]().Title("What is it for?").Description("This can't be changed later.").
			Options(huh.NewOption("Test: also takes Macs and simulated phones", ledger.Test), huh.NewOption("Production: takes only iPhones for now, and needs HTTPS", ledger.Production)).
			Value(&a.Environment),
		huh.NewInput().Title("Address of its ledger").Description("Where the others will reach it. Leave it empty if you don't know yet, and add it to network.yaml later.").Placeholder("https://ledger.example.com").
			Value(&a.URL).Validate(func(text string) error { return setup.CheckLedgerURL(strings.TrimSpace(text), a.Environment) }))
	if err != nil {
		return err
	}
	a.Organization, a.URL = strings.TrimSpace(a.Organization), strings.TrimSpace(a.URL)
	if err := errors.Join(setup.CheckOrganization(a.Organization), setup.CheckLedgerURL(a.URL, a.Environment)); err != nil {
		return err
	}
	w.done(a.Organization, string(a.Environment), a.URL)
	return nil
}

func (w *vaultWizard) askAdmin(ctx context.Context) error {
	a := &w.answers
	w.step(2, vaultSteps, "You, its first administrator")
	var choices []huh.Option[keyChoice]
	if made := w.madeKeys(); made != "" {
		a.Key, a.KeyFile = keyFromFile, made
	} else {
		choices = append(choices, huh.NewOption("Make new keys, in files that only you can read", newKeyFiles))
		if w.enclave != "" {
			choices = append(choices, huh.NewOption("Make new keys in this Mac's Secure Enclave, with Touch ID", newInEnclave))
		}
	}
	choices = append(choices, huh.NewOption("Use a key that I have", keyFromFile))
	err := w.ask(ctx,
		huh.NewInput().Title("Your name").Description("Without spaces, such as alice.").Placeholder("alice").
			Value(&a.Admin).Validate(w.keeping(a.Admin, setup.CheckMemberName)),
		huh.NewSelect[keyChoice]().Title("Your key").Description("It signs what you agree to.").Options(choices...).Value(&a.Key))
	if err != nil {
		return err
	}
	if a.Admin = strings.TrimSpace(a.Admin); setup.CheckMemberName(a.Admin) != nil {
		return setup.CheckMemberName(a.Admin)
	}
	if a.Key == keyFromFile {
		if err := w.ask(ctx, huh.NewInput().Title("File with your key").Description("sign.pem or enclave.json, as telltale vault keys made it.").
			Value(&a.KeyFile).Validate(w.keeping(a.KeyFile, checkKeyFile))); err != nil {
			return err
		}
		if a.KeyFile, err = filepath.Abs(strings.TrimSpace(a.KeyFile)); err != nil {
			return err
		}
		if err := checkKeyFile(a.KeyFile); err != nil {
			return err
		}
	}
	w.done(a.Organization+"/"+a.Admin, w.whereKey())
	return nil
}

// madeKeys is a key that is where new ones would go, or empty.
func (w *vaultWizard) madeKeys() string {
	for _, name := range []string{"enclave.json", "sign.pem"} {
		if path := w.beside("keys", name); checkKeyFile(path) == nil {
			return path
		}
	}
	return ""
}

func (w *vaultWizard) askOthers(ctx context.Context) error {
	a := &w.answers
	w.step(3, vaultSteps, "Other administrators")
	// The first administrator may have another name now.
	a.Others = slices.DeleteFunc(a.Others, func(o vault.Admin) bool { return o.Name == a.Admin })
	for {
		title := "Is there another administrator?"
		if len(a.Others) > 0 {
			title = fmt.Sprintf("There are %s. Is there another administrator?", strings.Join(a.admins(), ", "))
		}
		another := false
		if err := w.ask(ctx, huh.NewConfirm().Title(title).Description("They run telltale vault keys on their own computer, and send you the signKey that it prints.").WithButtonAlignment(lipgloss.Left).Value(&another)); err != nil {
			return err
		}
		if !another {
			break
		}
		var name, key string
		if err := w.ask(ctx,
			huh.NewInput().Title("Their name").Placeholder("bob").Value(&name).Validate(func(text string) error { return a.checkOther(strings.TrimSpace(text)) }),
			huh.NewInput().Title("Their signKey").Value(&key).Validate(func(text string) error {
				_, err := a.readSignKey(text)
				return err
			})); err != nil {
			return err
		}
		point, err := a.readSignKey(key)
		if err = errors.Join(err, a.checkOther(strings.TrimSpace(name))); err != nil {
			return err
		}
		a.Others = append(a.Others, vault.Admin{Name: strings.TrimSpace(name), Key: point})
	}
	w.done(strings.Join(a.admins(), ", "))
	return nil
}

func (w *vaultWizard) askNeed(ctx context.Context) error {
	a := &w.answers
	all := len(a.Others) + 1
	if all == 1 {
		a.Need = 1
		return nil
	}
	if a.Need < 1 || a.Need > all {
		a.Need = all/2 + 1
	}
	var choices []huh.Option[int]
	for need := 1; need <= all; need++ {
		label := fmt.Sprintf("%d of %d", need, all)
		switch need {
		case 1:
			label += ": each of them can act alone"
		case all:
			label += ": if one key is lost, nothing more can be agreed"
		}
		choices = append(choices, huh.NewOption(label, need))
	}
	w.step(4, vaultSteps, "Agreement")
	if err := w.ask(ctx, huh.NewSelect[int]().Title("How many administrators have to sign?").Description("For every new member, policy and secret.").Options(choices...).Value(&a.Need)); err != nil {
		return err
	}
	w.done(fmt.Sprintf("%d of %d", a.Need, all))
	return nil
}

func (w *vaultWizard) review(ctx context.Context) (reviewed, error) {
	w.summary()
	decision := agreed
	err := w.ask(ctx, huh.NewSelect[reviewed]().Title("Is this right?").
		Options(huh.NewOption("Yes, create it", agreed), huh.NewOption("Change an answer", toChange), huh.NewOption("Stop, and make nothing", stopped)).
		Value(&decision))
	return decision, err
}

func (w *vaultWizard) create() error {
	a := w.answers
	if err := os.MkdirAll(w.beside(), 0o700); err != nil {
		return err
	}
	person, point, err := w.person()
	if err != nil {
		return err
	}
	seed, err := service.EnsureSeed(w.seed)
	if err != nil {
		return err
	}
	genesis := vault.Genesis{Organization: a.Organization, Need: a.Need, Admins: append([]vault.Admin{{Name: a.Admin, Key: point}}, a.Others...)}
	begun, err := client.Begin{Environment: a.Environment, Genesis: genesis, Seed: seed, URL: a.URL, Now: time.Now()}.Make()
	if err != nil {
		return err
	}
	for _, file := range []struct {
		path  string
		value any
	}{{person.Network, vault.Network{Organizations: []vault.Organization{*begun}}}, {w.settings, person}} {
		data, err := yaml.Marshal(file.value)
		if err != nil {
			return err
		}
		if err := service.WriteNew(file.path, data); err != nil {
			return err
		}
	}
	w.finished(person)
	return nil
}

// person are the settings of who answered, whose keys it makes if they have none.
func (w *vaultWizard) person() (*service.Person, []byte, error) {
	a := w.answers
	path := a.KeyFile
	if a.Key != keyFromFile {
		keys := service.NewKeys{Directory: w.beside("keys"), TouchID: true}
		if a.Key == newInEnclave {
			keys.Enclave = w.enclave
		}
		made, err := keys.Make()
		if err != nil {
			return nil, nil, err
		}
		path = made.Files[0]
	}
	point, inEnclave, err := service.PublicKey(path)
	if err != nil {
		return nil, nil, err
	}
	person := &service.Person{Identity: service.Identity{Name: a.Organization + "/" + a.Admin, Network: w.beside("network.yaml"), Directory: w.beside("ledgers")}}
	if inEnclave {
		person.Enclave = path
		return person, point, nil
	}
	person.Key = path
	share := filepath.Join(filepath.Dir(path), "share.pem")
	if _, err := os.Stat(share); err == nil {
		person.Share = share
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	return person, point, nil
}

func (a *vaultAnswers) admins() []string {
	names := []string{a.Admin}
	for _, other := range a.Others {
		names = append(names, other.Name)
	}
	return names
}

func (a *vaultAnswers) checkOther(name string) error {
	if slices.Contains(a.admins(), name) {
		return fmt.Errorf("%s is there already", name)
	}
	return setup.CheckMemberName(name)
}

func (a *vaultAnswers) readSignKey(text string) ([]byte, error) {
	point, err := setup.ParseSignKey(text)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(a.Others, func(o vault.Admin) bool { return string(o.Key) == string(point) }) {
		return nil, errors.New("another administrator has that key")
	}
	if a.Key == keyFromFile {
		if own, _, err := service.PublicKey(a.KeyFile); err != nil || string(own) == string(point) {
			return nil, errors.Join(err, errors.New("that is your own key"))
		}
	}
	return point, nil
}

func checkKeyFile(path string) error {
	_, _, err := service.PublicKey(path)
	return err
}
