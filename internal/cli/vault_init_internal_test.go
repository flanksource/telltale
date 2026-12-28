package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing/iotest"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/keychain"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/keychaintest"
)

// withKeychain has keys go into a keychain of the test, and none into this Mac's enclave.
func withKeychain() {
	GinkgoHelper()
	before := keychain.Items
	DeferCleanup(func() { keychain.Items = before })
	keychain.Items = keychaintest.Folder(GinkgoT().TempDir())
	GinkgoT().Setenv("TELLTALE_ENCLAVE", filepath.Join(GinkgoT().TempDir(), "gone"))
}

// enclaveFile is what a Mac keeps of its keys.
func enclaveFile() string {
	GinkgoHelper()
	made, err := service.NewKeys{In: service.InKeychain, Directory: rand.Text()}.Make()
	Expect(err).NotTo(HaveOccurred())
	data, err := json.Marshal(enclave.Pair{Sign: enclave.Key{Public: made.SignKey}, Share: enclave.Key{Public: made.ShareKey}})
	Expect(err).NotTo(HaveOccurred())
	path := filepath.Join(GinkgoT().TempDir(), "enclave.json")
	Expect(os.WriteFile(path, data, 0o600)).To(Succeed())
	return path
}

var _ = Describe("beginning an organization with questions", func() {
	var (
		folder string
		shown  *bytes.Buffer
	)
	// answer gives one line for each question, as somebody with a screen reader does.
	answer := func(lines ...string) error {
		shown = &bytes.Buffer{}
		return (&vaultWizard{
			settings: filepath.Join(folder, "vault-identity.yaml"), seed: filepath.Join(folder, "ledger.seed"),
			questions: questions{in: iotest.OneByteReader(strings.NewReader(strings.Join(lines, "\n") + "\n")), out: shown, plain: true},
			answers:   vaultAnswers{Environment: ledger.Test},
		}).run(context.Background())
	}
	keysOf := func(name string) *service.Made {
		GinkgoHelper()
		made, err := service.NewKeys{In: service.InKeychain, Directory: name}.Make()
		Expect(err).NotTo(HaveOccurred())
		return made
	}
	network := func() *vault.Network {
		GinkgoHelper()
		n, err := vault.LoadNetwork(filepath.Join(folder, "network.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(n.Validate()).To(Succeed())
		return n
	}

	// ownKey is the first administrator's in the ledger.
	ownKey := func() []byte {
		GinkgoHelper()
		var signed vault.Signed
		Expect(json.Unmarshal(network().Organizations[0].First.Content, &signed)).To(Succeed())
		statement, err := signed.Statement()
		Expect(err).NotTo(HaveOccurred())
		var genesis vault.Genesis
		Expect(statement.Read(vault.KindGenesis, &genesis)).To(Succeed())
		return genesis.Admins[0].Key
	}

	BeforeEach(func() {
		folder = filepath.Join(GinkgoT().TempDir(), "vault")
		withKeychain()
	})

	It("makes the keys, the network and the settings of somebody alone, and no plain file of a key", func() {
		Expect(answer("acme", "1", "", "alice", "1", "n", "1")).To(Succeed(), shown.String())
		Expect(network().Everybody()).To(Equal([]string{"acme"}))
		person, err := service.Load[service.Person](filepath.Join(folder, "vault-identity.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(*person).To(Equal(service.Person{Identity: service.Identity{
			Name: "acme/alice", Key: service.Key{Keychain: &service.KeychainKey{Item: filepath.Join(folder, "keys")}},
			Network: filepath.Join(folder, "network.yaml"), Directory: filepath.Join(folder, "ledgers"),
		}}))
		keys, err := person.Key.Open(context.Background(), "")
		Expect(err).NotTo(HaveOccurred())
		Expect(keys.Point()).To(Equal(ownKey()))
		Expect(filepath.Join(folder, "keys")).NotTo(BeAnExistingFile())
		Expect(shown.String()).To(And(ContainSubstring("the Secure Enclave can't be used"), ContainSubstring("gone, which can't be run"), Not(ContainSubstring("in files"))))
		_, err = service.ReadSeed(filepath.Join(folder, "ledger.seed"))
		Expect(err).NotTo(HaveOccurred())
	})

	It("asks again for what cannot be, and has several administrators agree", func() {
		bob := base64.StdEncoding.EncodeToString(keysOf("bob").SignKey)
		Expect(answer(
			"ac me", "acme", "2", "http://ledger.example", "https://ledger.example",
			"alice", "1",
			"y", "alice", "bob", "not a key", bob,
			"n", "2", "1",
		)).To(Succeed(), shown.String())
		n := network()
		Expect(n.Environment()).To(Equal(ledger.Production))
		Expect(n.Organizations[0].URL).To(Equal("https://ledger.example"))
		Expect(shown.String()).To(And(ContainSubstring("https address"), ContainSubstring("alice is there already"), ContainSubstring("2 of 2")))
	})

	It("uses a key that is there", func() {
		file := enclaveFile()
		Expect(answer("acme", "1", "", "alice", "2", file, "n", "1")).To(Succeed(), shown.String())
		person, err := service.Load[service.Person](filepath.Join(folder, "vault-identity.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(person.Key).To(Equal(service.Key{Enclave: &service.EnclaveKey{File: file}}))
		Expect(filepath.Join(folder, "keys")).NotTo(BeADirectory())
	})

	It("uses the key that telltale vault keys made before", func() {
		made := keysOf(filepath.Join(folder, "keys"))
		Expect(answer("acme", "1", "", "alice", "1", "y", "bob", base64.StdEncoding.EncodeToString(made.SignKey), base64.StdEncoding.EncodeToString(keysOf("bob").SignKey), "n", "1", "1")).To(Succeed(), shown.String())
		Expect(ownKey()).To(Equal(made.SignKey))
		Expect(shown.String()).To(And(ContainSubstring("Use the key that I made"), ContainSubstring("that is your own key")))
	})

	It("refuses a plain file of a key, and says how to move it", func() {
		plain, err := service.NewKeys{In: service.InFiles, Directory: GinkgoT().TempDir()}.Make()
		Expect(err).NotTo(HaveOccurred())
		file := plain.Key.Insecure.File
		Expect(answer("acme", "1", "", "alice", "2", file, enclaveFile(), "n", "1")).To(Succeed(), shown.String())
		Expect(shown.String()).To(ContainSubstring("telltale vault keys --in keychain --from " + filepath.Dir(file)))
	})

	It("says what is missing where no place for a key works", func() {
		keychain.Items = keychaintest.Broken{Err: errors.New("no D-Bus")}
		Expect(answer("acme", "1", "", "alice")).To(MatchError(And(ContainSubstring("the Secure Enclave can't be used"), ContainSubstring("no D-Bus"))))
		Expect(folder).NotTo(BeADirectory())
	})

	It("lets somebody change an answer at the end", func() {
		Expect(answer("acme", "1", "", "alice", "1", "n", "2", "partner", "1", "", "", "1", "n", "1")).To(Succeed(), shown.String())
		Expect(network().Everybody()).To(Equal([]string{"partner"}))
	})

	It("makes nothing if somebody stops at the end", func() {
		Expect(answer("acme", "1", "", "alice", "1", "n", "3")).To(MatchError(ContainSubstring("nothing was made")))
		Expect(folder).NotTo(BeADirectory())
	})

	It("asks nothing where there is an organization already", func() {
		Expect(os.MkdirAll(folder, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(folder, "network.yaml"), []byte("mine"), 0o600)).To(Succeed())
		Expect(answer("acme")).To(MatchError(And(ContainSubstring("network.yaml"), ContainSubstring("--identity"))))
		Expect(shown.String()).To(BeEmpty())
	})

	It("erases a form that is done, and no more", func() {
		var out bytes.Buffer
		Expect((&shownForm{last: "one\ntwo\nthree"}).erase(&out)).To(Succeed())
		Expect((&shownForm{last: "one"}).erase(&out)).To(Succeed())
		Expect(out.String()).To(Equal("\r\x1b[2A\x1b[J" + "\r\x1b[J"))
	})

	It("outlives a window that gets too narrow", func() {
		name := ""
		shown := &shownForm{form: huh.NewForm(huh.NewGroup(huh.NewInput().Placeholder("acme").Value(&name)))}
		shown.Init()
		shown.Update(tea.WindowSizeMsg{Width: 3, Height: 20})
		Expect(ansi.Strip(shown.View().Content)).To(ContainSubstring("acme"))
	})

	It("needs a terminal or a file", func() {
		cmd := newVaultCommand()
		cmd.SetArgs([]string{"--identity", filepath.Join(folder, "vault-identity.yaml"), "init"})
		cmd.SetIn(strings.NewReader(""))
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		Expect(cmd.Execute()).To(MatchError(And(ContainSubstring("genesis.yaml"), ContainSubstring("terminal"))))
	})
})
