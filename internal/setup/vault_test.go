package setup_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

var _ = Describe("setting up a vault's ledger", func() {
	var (
		w     *world
		token string
		input setup.VaultInput
		alice string
	)
	BeforeEach(func() {
		w = open(&cluster{})
		token = w.signedIn()
		var keys []string
		for _, name := range []string{"alice", "bob"} {
			made, err := service.NewKeys{In: service.InFiles, Directory: filepath.Join(GinkgoT().TempDir(), name)}.Make()
			Expect(err).NotTo(HaveOccurred())
			keys = append(keys, base64.StdEncoding.EncodeToString(made.SignKey))
		}
		alice = keys[0]
		input = setup.VaultInput{
			Organization: "acme", Environment: "test", Need: 2, LedgerURL: "https://ledger.example.com",
			Administrators: []setup.VaultAdmin{{Name: "alice", Key: keys[0]}, {Name: "bob", Key: keys[1] + "\n"}},
		}
	})

	It("begins one that the ledger can serve, and keeps its seed out of sight", func() {
		plan, err := w.PlanVault(context.Background(), token, input)
		Expect(err).NotTo(HaveOccurred())
		Expect(plan.Manifests).To(HaveExactElements(
			And(HaveField("Kind", "Secret"), HaveField("Name", "telltale-vault-seed"), HaveField("YAML", ContainSubstring("ledger.seed: <hidden>"))),
			And(HaveField("Kind", "ConfigMap"), HaveField("Name", "telltale-vault-setup"), HaveField("YAML", ContainSubstring("network.yaml:"))),
		))
		id, err := w.Apply(context.Background(), token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		run := w.ended(token, id)
		Expect(run.State).To(Equal("done"), run.Error)

		seedText := w.cluster.has("Secret/telltale-vault-seed").Object["stringData"].(map[string]any)["ledger.seed"].(string)
		Expect(text(run) + text(plan)).NotTo(ContainSubstring(seedText[:20]))
		folder := GinkgoT().TempDir()
		files := w.cluster.has("ConfigMap/telltale-vault-setup").Object["data"].(map[string]any)
		Expect(files).To(HaveLen(2))
		for name, content := range map[string]string{"network.yaml": files["network.yaml"].(string), "ledger.seed": seedText} {
			Expect(os.WriteFile(filepath.Join(folder, name), []byte(content), 0o600)).To(Succeed())
		}
		network, err := vault.LoadNetwork(filepath.Join(folder, "network.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(network.Environment()).To(Equal(ledger.Test))
		seed, err := service.ReadSeed(filepath.Join(folder, "ledger.seed"))
		Expect(err).NotTo(HaveOccurred())
		key, err := ledger.Key(network.Organizations[0].Ledger.Origin, seed)
		Expect(err).NotTo(HaveOccurred())
		Expect(key).To(Equal(network.Organizations[0].Ledger.Key))

		var settings service.Ledger
		Expect(yaml.UnmarshalStrict([]byte(files["ledger.yaml"].(string)), &settings)).To(Succeed())
		Expect(settings).To(Equal(service.Ledger{Organization: "acme", Network: "/etc/telltale-network/network.yaml", Seed: "/etc/telltale-secret/ledger.seed", Directory: "/var/lib/telltale-vault/ledger", Refresh: "30s", Listener: service.Listener{Listen: ":8181"}}))

		Expect(run.Result.Files).To(ContainElement(setup.File{Name: "network.yaml", Text: files["network.yaml"].(string)}))
	})

	DescribeTable("says how to go on with the level of a vault", func(level, want, other string) {
		input.Level = level
		plan, err := w.PlanVault(context.Background(), token, input)
		Expect(err).NotTo(HaveOccurred())
		id, err := w.Apply(context.Background(), token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		run := w.ended(token, id)
		Expect(text(run.Result)).NotTo(ContainSubstring(`"ready"`))
		Expect(text(run.Result.Next)).To(And(ContainSubstring(want), ContainSubstring("telltale vault enrol"), Not(ContainSubstring(other))))
	},
		Entry("a pod when nothing is said", "", "vault.pod.enabled=true,vault.pod.name=acme/pod --set vault.pod.url=https://", "aws init"),
		Entry("a pod", "kubernetes", "whoever administers the cluster", "aws init"),
		Entry("a pod, whose member the pod prints", "kubernetes", "telltale vault enrol pod.yaml", "member.yaml"),
		Entry("AWS", "aws-nitro", "telltale vault aws init", "vault.pod"),
	)

	DescribeTable("says which field is wrong", func(change func(*setup.VaultInput), field, want string) {
		change(&input)
		_, err := w.PlanVault(context.Background(), token, input)
		Expect(err).To(problem(http.StatusBadRequest, field, want))
		Expect(err.Error()).NotTo(ContainSubstring("MIGH"))
	},
		Entry("an organization", func(in *setup.VaultInput) { in.Organization = "ac me" }, "organization", "name"),
		Entry("an organization that a shell would run", func(in *setup.VaultInput) { in.Organization = "$(id)" }, "organization", "letters"),
		Entry("a level", func(in *setup.VaultInput) { in.Level = "azure" }, "level", "aws-nitro or kubernetes"),
		Entry("an environment", func(in *setup.VaultInput) { in.Environment = "staging" }, "environment", "test or production"),
		Entry("too many to agree", func(in *setup.VaultInput) { in.Need = 3 }, "need", "administrators"),
		Entry("nobody", func(in *setup.VaultInput) { in.Administrators = nil }, "administrators", "administrator"),
		Entry("a name twice", func(in *setup.VaultInput) { in.Administrators[1].Name = "alice" }, "administrators[1].name", "twice"),
		Entry("a key twice", func(in *setup.VaultInput) { in.Administrators[1].Key = alice }, "administrators[1].key", "same key"),
		Entry("a private key", func(in *setup.VaultInput) { in.Administrators[0].Key = "-----BEGIN PRIVATE KEY-----\nMIGHAgEA" }, "administrators[0].key", "private key"),
		Entry("something else as a key", func(in *setup.VaultInput) { in.Administrators[1].Key = "MIGHAgEA" }, "administrators[1].key", "signKey"),
		Entry("production in the clear", func(in *setup.VaultInput) { in.Environment, in.LedgerURL = "production", "http://ledger.example.com" }, "ledgerUrl", "https"),
		Entry("an address with a password", func(in *setup.VaultInput) { in.LedgerURL = "https://a:MIGH@ledger.example.com" }, "ledgerUrl", "address"),
	)
})
