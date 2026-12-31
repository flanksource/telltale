package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing/iotest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kubefront"
)

var _ = Describe("vault people and secrets with questions", func() {
	var folder, settings string
	vaultIn := func(args []string, turns ...turn) terminal {
		GinkgoHelper()
		return inTerminalWith(newVaultCommand(), append([]string{"--identity", settings}, args...), turns...)
	}
	begin := func() {
		GinkgoHelper()
		w := &vaultWizard{settings: settings, seed: filepath.Join(folder, "ledger.seed"), answers: vaultAnswers{Environment: ledger.Test},
			questions: questions{in: iotest.OneByteReader(strings.NewReader("acme\n1\n\nalice\n1\nn\n1\n")), out: GinkgoWriter, plain: true}}
		Expect(w.run(context.Background())).To(Succeed())
	}
	signKey := func() []byte {
		GinkgoHelper()
		made, err := service.NewKeys{In: service.InKeychain, Directory: rand.Text()}.Make()
		Expect(err).NotTo(HaveOccurred())
		return made.SignKey
	}

	BeforeEach(func() {
		folder = GinkgoT().TempDir()
		settings = filepath.Join(folder, "vault-identity.yaml")
		withKeychain()
	})

	It("makes keys in the keychain, and never over others", func() {
		shown := vaultIn([]string{"keys"}, turn{"Where are your keys kept?", "1"})
		Expect(shown.err).NotTo(HaveOccurred(), shown.text)
		item := filepath.Join(folder, "keys")
		Expect(shown.stdout).To(And(ContainSubstring("signKey:"), ContainSubstring("keychain:\n    item: "+item)))
		Expect(shown.text).To(And(ContainSubstring("vault-identity.yaml --in keychain"), ContainSubstring("the Secure Enclave can't be used"), ContainSubstring("Any program that runs as you"), Not(ContainSubstring("Enter a number between 1 and 2"))))
		Expect(vaultIn([]string{"keys"}, turn{"Where are your keys kept?", "1"}).err).To(MatchError(ContainSubstring("has keys for " + item + " already")))
		Expect(item).NotTo(BeAnExistingFile())
	})

	It("offers the Secure Enclave first, with what ends its keys", func() {
		helper := filepath.Join(folder, "helper")
		public := base64.StdEncoding.EncodeToString(signKey())
		Expect(os.WriteFile(helper, []byte("#!/bin/sh\nprintf '%s' '{\"key\":\"YmxvYg==\",\"publicKey\":\""+public+"\"}'\n"), 0o700)).To(Succeed())
		GinkgoT().Setenv("TELLTALE_ENCLAVE", helper)
		shown := vaultIn([]string{"keys"}, turn{"with Touch ID (recommended)", "1"})
		Expect(shown.err).NotTo(HaveOccurred(), shown.text)
		Expect(shown.text).To(And(ContainSubstring("Adding or removing a fingerprint"), ContainSubstring("vault-identity.yaml --in enclave")))
		file := filepath.Join(folder, "keys", "enclave.json")
		Expect(shown.stdout).To(ContainSubstring("enclave:\n    file: " + file))
		Expect(file).To(BeARegularFile())
	})

	It("moves keys that an earlier version made as files, and keeps the files", func() {
		plain, err := service.NewKeys{In: service.InFiles, Directory: filepath.Join(folder, "old")}.Make()
		Expect(err).NotTo(HaveOccurred())
		shown := vaultIn([]string{"keys", "--from", filepath.Join(folder, "old")})
		Expect(shown.err).NotTo(HaveOccurred(), shown.text)
		Expect(shown.stdout).To(ContainSubstring("signKey: " + base64.StdEncoding.EncodeToString(plain.SignKey)))
		Expect(plain.Key.Insecure.File).To(BeARegularFile())
	})

	DescribeTable("makes no keys from options that cannot be", func(why string, options ...string) {
		cmd := newVaultCommand()
		cmd.SetArgs(append([]string{"--identity", settings, "keys"}, options...))
		cmd.SetIn(strings.NewReader(""))
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		Expect(cmd.Execute()).To(MatchError(ContainSubstring(why)))
	},
		Entry("nowhere", "--in enclave or --in keychain"),
		Entry("in files", "enclave or keychain", "--in", "insecure"),
		Entry("in a program's path", "enclave or keychain", "--in", "/usr/local/bin/telltale-enclave"),
		Entry("a finger for the keychain", "--touch-id is for --in enclave", "--in", "keychain", "--touch-id"),
		Entry("files into the Secure Enclave", "only into the keychain", "--in", "enclave", "--from", "old"),
	)

	enrolled := func(shown terminal) vault.Member {
		GinkgoHelper()
		Expect(shown.err).NotTo(HaveOccurred(), shown.text)
		var draft client.Draft
		Expect(json.Unmarshal([]byte(shown.stdout), &draft)).To(Succeed())
		statement, err := draft.Signed.Statement()
		Expect(err).NotTo(HaveOccurred())
		var member vault.Member
		Expect(statement.Read(vault.KindMember, &member)).To(Succeed())
		return member
	}

	It("drafts a requester from answers", func() {
		begin()
		key := signKey()
		shown := vaultIn([]string{"enrol"}, turn{"What joins acme?", "1"}, turn{"Its name", "de ploy"}, turn{"a name is needed", "deploy"}, turn{"Its signKey", "nonsense"}, turn{"not a signKey", base64.StdEncoding.EncodeToString(key)}, turn{"Draft this member?", "y"})
		Expect(enrolled(shown)).To(Equal(vault.Member{Organization: "acme", Name: "deploy", Role: vault.RoleRequester, SignKey: key}))
		Expect(shown.text).NotTo(Or(ContainSubstring("without questions:"), ContainSubstring("at your hub")))
	})

	It("adds to a cloud vault only what its file lacks", func() {
		begin()
		file := filepath.Join(folder, "member.yaml")
		Expect(os.WriteFile(file, []byte("organization: acme\nname: acme-aws-1\nrole: vault\nsignKey: null\naws: {account: '1'}\n"), 0o600)).To(Succeed())
		key := signKey()
		shown := vaultIn([]string{"enrol"}, turn{"What joins acme?", "3"}, turn{"File that telltale vault aws init printed", file}, turn{"Its signKey", base64.StdEncoding.EncodeToString(key)}, turn{"Its address", "https://vault.example.com"}, turn{"Draft this member?", "y"})
		member := enrolled(shown)
		Expect(member.AWS).To(HaveField("Account", "1"))
		Expect(member).To(And(HaveField("URL", "https://vault.example.com"), HaveField("SignKey", key), HaveField("Name", "acme-aws-1")))
		Expect(shown.text).NotTo(ContainSubstring("Its name"))
	})

	It("enrols a pod by what it printed, and nothing else by that", func() {
		begin()
		aws, pod := filepath.Join(folder, "member.yaml"), filepath.Join(folder, "pod.yaml")
		key := base64.StdEncoding.EncodeToString(signKey())
		Expect(os.WriteFile(aws, []byte("organization: acme\nname: acme-aws-1\nrole: vault\naws: {account: '1'}\n"), 0o600)).To(Succeed())
		front, err := kubefront.New()
		Expect(err).NotTo(HaveOccurred())
		cluster, err := json.Marshal(vault.Kubernetes{Cluster: front.Cluster(), Namespace: "vault", ServiceAccount: "vault"})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(pod, []byte("organization: acme\nname: pod\nrole: vault\nurl: https://vault.example.com\nsignKey: "+key+"\nkubernetes: "+string(cluster)+"\n"), 0o600)).To(Succeed())
		shown := vaultIn([]string{"enrol"}, turn{"What joins acme?", "4"}, turn{"printed in the pod", aws}, turn{"does not describe a vault in a pod", pod}, turn{"Draft this member?", "y"})
		Expect(enrolled(shown).Kubernetes).To(HaveField("Issuer", front.Cluster().Issuer))
		Expect(shown.text).To(ContainSubstring("Whoever administers that cluster"))
	})

	It("drafts nothing that somebody does not agree to", func() {
		begin()
		shown := vaultIn([]string{"enrol"}, turn{"What joins acme?", "2"}, turn{"Its name", "watcher"}, turn{"Its signKey", base64.StdEncoding.EncodeToString(signKey())}, turn{"Draft this member?", ""})
		Expect(shown.err).To(MatchError(errStopped))
		Expect(shown.stdout).To(BeEmpty())
	})

	Describe("a secret", func() {
		var got string
		take := func(args []string, turns ...turn) terminal {
			GinkgoHelper()
			begin()
			v := &vaultCommands{settings: settings}
			var secret []byte
			cmd := v.sharing(&cobra.Command{Use: "put", Args: cobra.ExactArgs(1), RunE: func(*cobra.Command, []string) error { got = string(secret); return nil }})
			return inTerminalWith(asking(cmd, func(q *questions, cmd *cobra.Command, args []string) (_ []string, err error) {
				args, secret, err = v.askSecret(q, cmd, args)
				return args, err
			}), args, turns...)
		}

		It("is typed twice, and shown nowhere", func() {
			shown := take(nil, turn{"Name of the secret", "api"}, turn{"Where is the secret?", "1"},
				turn{"The secret", "hunter-2"}, turn{"The same again", "hunter-3"}, turn{"Those are not the same", ""}, turn{"an answer is needed", "hunter-2"}, turn{"The same again", "hunter-2"})
			Expect(shown.err).NotTo(HaveOccurred(), shown.text)
			Expect(got).To(Equal("hunter-2"))
			Expect(shown.text).To(And(HaveSuffix("put api\n"), Not(ContainSubstring("hunter"))))
		})

		It("is all of a file, as it is", func() {
			file := filepath.Join(folder, "key.pem")
			Expect(os.WriteFile(file, []byte("one\ntwo\n"), 0o600)).To(Succeed())
			shown := take([]string{"api"}, turn{"Where is the secret?", "2"}, turn{"File with the secret", file})
			Expect(shown.err).NotTo(HaveOccurred(), shown.text)
			Expect(got).To(Equal("one\ntwo\n"))
			Expect(shown.text).NotTo(ContainSubstring("two"))
		})
	})

	It("asks for an invite only where the device can join", func() {
		Expect((&vaultCommands{settings: filepath.Join(folder, "settings.yaml"), platform: "linux"}).canJoin(joinOptions{})).To(MatchError(ContainSubstring("--attest")))
		Expect((&vaultCommands{settings: filepath.Join(folder, "settings.yaml"), platform: "darwin"}).canJoin(joinOptions{})).To(Succeed())
		shown := vaultIn([]string{"join", "--attest", "true"}, turn{"Domain of the vault", "http://127.0.0.1:1"}, turn{"The three words", "one two"}, turn{"an invite has 3 words", "zzz zzz zzz"}, turn{"is not a word of any invite", "harbor violin copper"}, turn{"Where are your keys kept?", "1"})
		Expect(shown.err).To(MatchError(ContainSubstring("connection refused")))
		Expect(shown.text).NotTo(ContainSubstring("without questions"))
	})
})
