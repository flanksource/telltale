package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/flanksource/telltale/internal/terminalui"
	"github.com/flanksource/telltale/pkg/vault/service"
)

const vaultSteps = 4

func (w *vaultWizard) welcome() {
	w.say("", terminalui.Title.Render("Begin a vault organization"),
		terminalui.Muted.Render("Nothing is written until you agree at the end. Ctrl+C stops."), "")
}

func (w *vaultWizard) whereKey() string {
	switch w.answers.Key {
	case newInEnclave:
		return "new keys in the Secure Enclave"
	case newInKeychain:
		return "new keys in the keychain"
	case keyFromFile:
		return short(w.answers.KeyFile)
	}
	return "the one in " + keyPlace(w.answers.There)
}

// keyPlace is where a person's key is, for them to read.
func keyPlace(key service.Key) string {
	switch {
	case key.Enclave != nil:
		return "the Secure Enclave, with " + short(key.Enclave.File)
	case key.Keychain != nil:
		return "the keychain, as " + short(key.Keychain.Item)
	}
	return "a file"
}

// short has ~ for the home directory.
func short(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if inside, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return filepath.Join("~", inside)
	}
	return path
}

func (w *vaultWizard) summary() {
	a := w.answers
	address := a.URL
	if address == "" {
		address = "not known yet"
	}
	w.say(w.rows(
		"Organization", a.Organization,
		"Ledger", string(a.Environment)+", for good",
		"Address", address,
		"Your key", w.whereKey(),
		"Administrators", strings.Join(a.admins(), ", "),
		"Have to sign", strconv.Itoa(a.Need)+" of "+strconv.Itoa(len(a.Others)+1),
		"Folder", short(w.beside()),
	), "")
}

func (w *vaultWizard) finished(person *service.Person) {
	w.say(questionGood.Bold(true).Render("✓ "+w.answers.Organization+" has begun"), w.rows(
		"Network", short(person.Network),
		"Your settings", short(w.settings),
		"Your key", keyPlace(person.Key),
		"Ledger's seed", short(w.seed),
	), "", terminalui.Title.Render("Next"),
		w.next("1", "Give "+filepath.Base(person.Network)+" to your other administrators and organizations. It has nothing secret, but they have to be sure that it is from you."),
		w.next("2", "Start the ledger with the seed. Whoever has the seed can run your ledger, so keep it safe."),
		w.next("3", "Enrol a first device: "+questionAccent.Render("telltale vault enrol <member.yaml>")), "")
}

func (w *vaultWizard) next(number, text string) string {
	style := lipgloss.NewStyle()
	if w.width > 0 {
		style = style.Width(max(20, w.width-5))
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, "  "+number+". ", style.Render(text))
}
