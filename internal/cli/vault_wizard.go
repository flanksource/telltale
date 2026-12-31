package cli

import (
	"context"
	"encoding/pem"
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
	newInEnclave  = keyChoice(service.InEnclave)
	newInKeychain = keyChoice(service.InKeychain)
	// keyThere is one that telltale vault keys made where new ones would go.
	keyThere    keyChoice = "there"
	keyFromFile keyChoice = "file"
)

// vaultAnswers are what somebody says of an organization that begins.
type vaultAnswers struct {
	Organization string
	Environment  ledger.Environment
	URL          string
	Admin        string
	Key          keyChoice
	KeyFile      string
	There        service.Key
	Others       []vault.Admin
	Need         int
}

// vaultWizard asks for the answers, and makes what they say.
type vaultWizard struct {
	// settings is the file with who the person is. Everything else is next to it.
	settings, seed string
	// in is where a flag says that new keys go, or empty.
	in service.Place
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
			Options(huh.NewOption("Test: also takes test versions of the app, and simulated phones", ledger.Test), huh.NewOption("Production: takes iPhones with the app from the App Store, and Macs, and needs HTTPS", ledger.Production)).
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
	if a.There = w.madeKeys(); !a.There.IsZero() {
		choices = append(choices, huh.NewOption("Use the key that I made, in "+keyPlace(a.There), keyThere))
	} else {
		offered, err := w.offerPlaces(w.in)
		if err != nil {
			return err
		}
		for _, place := range offered {
			choices = append(choices, huh.NewOption("Make new keys "+place.label, keyChoice(place.in)))
		}
		w.sayPlaces(offered)
	}
	choices = append(choices, huh.NewOption("Use a key of this Mac's Secure Enclave, from its file", keyFromFile))
	if !slices.ContainsFunc(choices, func(o huh.Option[keyChoice]) bool { return o.Value == a.Key }) {
		a.Key = choices[0].Value
	}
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
		if err := w.ask(ctx, huh.NewInput().Title("File with your key").Description("enclave.json, as telltale vault keys made it.").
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

// madeKeys is a key that is where new ones would go, or none.
func (w *vaultWizard) madeKeys() service.Key {
	for _, in := range []service.Place{service.InEnclave, service.InKeychain} {
		key := service.NewKeys{In: in, Directory: w.beside("keys")}.Where()
		if _, err := key.Open(context.Background(), ""); err == nil {
			return key
		}
	}
	return service.Key{}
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
	key := a.There
	switch a.Key {
	case keyFromFile:
		key = service.Key{Enclave: &service.EnclaveKey{File: a.KeyFile}}
	case newInEnclave, newInKeychain:
		made, err := service.NewKeys{In: service.Place(a.Key), Directory: w.beside("keys"), TouchID: true}.Make()
		if err != nil {
			return nil, nil, err
		}
		key = made.Key
	}
	point, err := pointOf(key)
	if err != nil {
		return nil, nil, err
	}
	return &service.Person{Identity: service.Identity{Name: a.Organization + "/" + a.Admin, Key: key, Network: w.beside("network.yaml"), Directory: w.beside("ledgers")}}, point, nil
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
	own := a.There
	if a.Key == keyFromFile {
		own = service.Key{Enclave: &service.EnclaveKey{File: a.KeyFile}}
	}
	if a.Key == keyFromFile || a.Key == keyThere {
		mine, err := pointOf(own)
		if err != nil {
			return nil, err
		}
		if string(mine) == string(point) {
			return nil, errors.New("that is your own key")
		}
	}
	return point, nil
}

// pointOf is the public half of the key that signs. It asks nobody for a finger.
func pointOf(key service.Key) ([]byte, error) {
	keys, err := key.Open(context.Background(), "")
	if err != nil {
		return nil, err
	}
	return keys.Point()
}

func checkKeyFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if block, _ := pem.Decode(data); block != nil {
		return fmt.Errorf("that is a plain file, which whoever copies it can use: move it with telltale vault keys --in keychain --from %s", filepath.Dir(path))
	}
	_, err = pointOf(service.Key{Enclave: &service.EnclaveKey{File: path}})
	return err
}
