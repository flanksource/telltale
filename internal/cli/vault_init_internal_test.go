package cli

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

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
		made, err := service.NewKeys{Directory: filepath.Join(GinkgoT().TempDir(), name)}.Make()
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

	BeforeEach(func() { folder = filepath.Join(GinkgoT().TempDir(), "vault") })

	It("makes the keys, the network and the settings of somebody alone", func() {
		Expect(answer("acme", "1", "", "alice", "1", "n", "1")).To(Succeed(), shown.String())
		Expect(network().Everybody()).To(Equal([]string{"acme"}))
		person, err := service.Load[service.Person](filepath.Join(folder, "vault-identity.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(*person).To(Equal(service.Person{Identity: service.Identity{
			Name: "acme/alice", Key: filepath.Join(folder, "keys", "sign.pem"),
			Network: filepath.Join(folder, "network.yaml"), Directory: filepath.Join(folder, "ledgers"),
		}, Share: filepath.Join(folder, "keys", "share.pem")}))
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
		made := keysOf("alice")
		Expect(answer("acme", "1", "", "alice", "2", made.Files[0], "n", "1")).To(Succeed(), shown.String())
		person, err := service.Load[service.Person](filepath.Join(folder, "vault-identity.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(person.Key).To(Equal(made.Files[0]))
		Expect(filepath.Join(folder, "keys")).NotTo(BeADirectory())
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
