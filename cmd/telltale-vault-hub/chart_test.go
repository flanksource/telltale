package main

import (
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/internet"
	"github.com/flanksource/telltale/pkg/vault/hub/notify"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/keys/places"
	"github.com/flanksource/telltale/pkg/vault/service"
)

var _ = Describe("a hub that hosts ledgers", func() {
	It("reaches no private network, and keeps no secrets", func() {
		hosting := &hub.Hosting{URL: "https://hub.example.com"}
		Expect((&settings{Hosting: hosting}).validate()).To(Succeed())
		Expect((&settings{Hosting: hosting, PrivateAddresses: true}).validate()).To(MatchError(ContainSubstring("cannot have privateAddresses")))
		Expect((&settings{Hosting: hosting, Secrets: &secrets.Settings{}}).validate()).To(MatchError(ContainSubstring("hosts no ledgers")))
	})
})

var _ = Describe("the hub of the Helm chart", func() {
	It("reads the settings that the chart makes", func(ctx SpecContext) {
		const key = `{"gcpKMS":{"keyID":"projects/p/locations/l/keyRings/r/cryptoKeys/k"}}`
		// Only the ConfigMap: the rest of the file is for Kubernetes.
		out, err := exec.CommandContext(ctx, "helm", "template", "telltale", "../../chart", "--show-only", "charts/vaultHub/templates/settings.yaml",
			"--set", "vaultHub.enabled=true,vaultHub.apns.secret=apns,vaultHub.apns.keyID=ABC123DEFG,vaultHub.apns.teamID=TEAM123456",
			"--set-json", "vaultHub.key="+key, "--set-json", `vaultHub.organizations=["abc"]`).Output()
		Expect(err).NotTo(HaveOccurred())
		var made struct {
			Data map[string]string `json:"data"`
		}
		Expect(yaml.Unmarshal(out, &made)).To(Succeed())
		path := filepath.Join(GinkgoT().TempDir(), "hub.yaml")
		Expect(os.WriteFile(path, []byte(made.Data["hub.yaml"]), 0o600)).To(Succeed())

		s, err := service.Load[settings](path)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.validate()).To(Succeed())
		Expect(s.Key).To(MatchJSON(key))
		_, err = places.All.Read(s.Key)
		Expect(err).NotTo(HaveOccurred())
		s.Key = nil
		Expect(*s).To(Equal(settings{
			Internet: &internet.Place{Listen: ":8080"}, Directory: "/var/lib/telltale/hub", Interval: "10s", Organizations: []string{"abc"},
			APNs: &apns{Topic: "com.flanksource.telltale.vault", Key: notify.KeyFile{File: "/etc/telltale-apns/AuthKey.p8", KeyID: "ABC123DEFG", TeamID: "TEAM123456"}},
		}))
	})
})
