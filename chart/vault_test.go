package chart_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/service"
)

var _ = Describe("the chart's vault", func() {
	pod := []string{"--set", "vault.pod.enabled=true,vault.pod.name=acme/pod,vault.pod.url=https://vault.example.com"}
	watcher := []string{"--set", "vault.observer.enabled=true,vault.observer.name=acme/watcher,vault.observer.secret=watcher"}
	setUp := []string{"--set", "vault.enabled=true"}
	from := func(d *appsv1.Deployment, volume string) string {
		GinkgoHelper()
		for _, v := range d.Spec.Template.Spec.Volumes {
			if v.Name == volume && v.ConfigMap != nil {
				return v.ConfigMap.Name
			} else if v.Name == volume && v.Secret != nil {
				return v.Secret.SecretName
			}
		}
		return ""
	}

	It("waits for what setup makes when it has no network, and makes none of it", func() {
		made := rendered(setUp...)
		Expect(made).NotTo(Or(HaveKey("ConfigMap/telltale-vault-network"), HaveKey("ConfigMap/telltale-vault-setup"), HaveKey("Secret/telltale-vault-seed"), HaveKey("ConfigMap/telltale-ledger")))
		ledger := as[appsv1.Deployment](made["Deployment/telltale-ledger"])
		Expect(ledger.Spec.Template.Spec.Containers[0].Args).To(Equal([]string{"ledger", "/etc/telltale-vault/ledger.yaml"}))
		Expect([]string{from(ledger, "settings"), from(ledger, "network"), from(ledger, "secret")}).To(Equal([]string{"telltale-vault-setup", "telltale-vault-setup", "telltale-vault-seed"}))
		for _, volume := range ledger.Spec.Template.Spec.Volumes {
			Expect(volume.ConfigMap == nil || volume.ConfigMap.Optional == nil).To(BeTrue(), "the pod has to wait")
		}
	})

	It("adds a pod vault to a ledger that setup made, without a network of its own", func() {
		before, after := rendered(setUp...), rendered(slices.Concat(setUp, pod)...)
		Expect(after["Deployment/telltale-ledger"]).To(Equal(before["Deployment/telltale-ledger"]), "the ledger goes on as it is")
		Expect(from(as[appsv1.Deployment](after["Deployment/telltale-vault"]), "network")).To(Equal("telltale-vault-setup"))
	})

	It("runs a pod vault that keeps its volume, and may only ask for tokens of its own", func() {
		made := rendered(slices.Concat(vault, pod)...)
		var settings service.Vault
		Expect(sigsyaml.UnmarshalStrict([]byte(as[corev1.ConfigMap](made["ConfigMap/telltale-vault"]).Data["settings.yaml"]), &settings)).To(Succeed())
		Expect(settings).To(Equal(service.Vault{Identity: service.Identity{Name: "acme/pod", Network: "/etc/telltale-network/network.yaml", Directory: "/var/lib/telltale-vault/vault"}, Listener: service.Listener{Listen: ":8182"}, Interval: "5s",
			Pod: &service.Pod{URL: "https://vault.example.com", Keys: "/var/lib/telltale-vault/keys"}}))

		d := as[appsv1.Deployment](made["Deployment/telltale-vault"])
		Expect(*d.Spec.Replicas).To(BeEquivalentTo(1))
		Expect(d.Spec.Strategy.Type).To(Equal(appsv1.RecreateDeploymentStrategyType))
		spec := d.Spec.Template.Spec
		Expect(spec.ServiceAccountName).To(Equal("telltale-vault"))
		Expect(*spec.AutomountServiceAccountToken).To(BeTrue())
		Expect(*spec.SecurityContext.FSGroupChangePolicy).To(Equal(corev1.FSGroupChangeOnRootMismatch), "or its keys would lose their mode")
		Expect(made["PersistentVolumeClaim/telltale-vault"].GetAnnotations()).To(HaveKeyWithValue("helm.sh/resource-policy", "keep"))
		Expect(made).To(HaveKey("Service/telltale-vault"))
		Expect(as[rbacv1.Role](made["Role/telltale-vault"]).Rules).To(Equal([]rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"serviceaccounts/token"}, ResourceNames: []string{"telltale-vault"}, Verbs: []string{"create"}}}))
	})

	It("gives each service its keys in a cloud, and an identity that may use them", func() {
		aws := func(id string) string { return `{"awsKMS":{"keyID":"` + id + `"}}` }
		role := func(name string) string { return `{"eks.amazonaws.com/role-arn":"` + name + `"}` }
		made := rendered(slices.Concat(vault, pod, watcher, []string{
			"--set-json", "vault.ledger.seedKey=" + aws("seed"), "--set-json", "vault.ledger.serviceAccount.annotations=" + role("ledger"),
			"--set-json", "vault.pod.key=" + aws("sign"), "--set-json", "vault.pod.storage=" + aws("store"), "--set-json", "vault.pod.serviceAccount.annotations=" + role("pod"),
			"--set-json", "vault.observer.key=" + aws("watch"), "--set-json", "vault.observer.serviceAccount.annotations=" + role("observer"),
		})...)
		settings := func(component string, into any) {
			GinkgoHelper()
			Expect(sigsyaml.UnmarshalStrict([]byte(as[corev1.ConfigMap](made["ConfigMap/telltale-"+component]).Data["settings.yaml"]), into)).To(Succeed())
		}
		var ledger service.Ledger
		settings("ledger", &ledger)
		Expect([]byte(ledger.SeedKey)).To(MatchJSON(aws("seed")))
		var inPod service.Vault
		settings("vault", &inPod)
		Expect(inPod.Key.AWSKMS.KeyID).To(Equal("sign"))
		Expect([]byte(inPod.Pod.Storage)).To(MatchJSON(aws("store")))
		var observer service.Observer
		settings("observer", &observer)
		Expect(observer.Key.AWSKMS.KeyID).To(Equal("watch"))
		for component, name := range map[string]string{"ledger": "ledger", "vault": "pod", "observer": "observer"} {
			Expect(made["ServiceAccount/telltale-"+component].GetAnnotations()).To(Equal(map[string]string{"eks.amazonaws.com/role-arn": name}))
			Expect(as[appsv1.Deployment](made["Deployment/telltale-"+component]).Spec.Template.Spec.ServiceAccountName).To(Equal("telltale-" + component))
		}
		Expect(made).NotTo(HaveKey("Role/telltale-ledger"), "it may do nothing in the cluster")
		Expect(*as[appsv1.Deployment](made["Deployment/telltale-ledger"]).Spec.Template.Spec.AutomountServiceAccountToken).To(BeFalse())
	})

	It("gives a cloud identity to setup, and not to the server beside it", func() {
		role := map[string]string{"eks.amazonaws.com/role-arn": "setup"}
		annotated := []string{"--set-json", `setup.serviceAccount.annotations={"eks.amazonaws.com/role-arn":"setup"}`, "--set-json", `server.podAnnotations={"a":"b"}`}
		made := rendered(slices.Concat([]string{"--set", "setup.enabled=true"}, annotated)...)
		Expect(made["ServiceAccount/telltale-server"].GetAnnotations()).To(Equal(role))
		Expect(as[appsv1.Deployment](made["Deployment/telltale-server"]).Spec.Template.Annotations).To(Equal(map[string]string{"a": "b", "eks.amazonaws.com/skip-containers": "telltale"}))
		Expect(as[appsv1.Deployment](rendered(annotated...)["Deployment/telltale-server"]).Spec.Template.Annotations).To(Equal(map[string]string{"a": "b"}))
	})

	It("lets an observer read the pods only when there is a pod vault to observe", func() {
		alone := rendered(slices.Concat(vault, watcher)...)
		Expect(alone).NotTo(HaveKey("Role/telltale-observer"))
		Expect(*as[appsv1.Deployment](alone["Deployment/telltale-observer"]).Spec.Template.Spec.AutomountServiceAccountToken).To(BeFalse())

		both := rendered(slices.Concat(vault, pod, watcher)...)
		Expect(as[rbacv1.Role](both["Role/telltale-observer"]).Rules).To(Equal([]rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}}))
		Expect(as[appsv1.Deployment](both["Deployment/telltale-observer"]).Spec.Template.Spec.ServiceAccountName).To(Equal("telltale-observer"))
		var settings service.Observer
		Expect(sigsyaml.UnmarshalStrict([]byte(as[corev1.ConfigMap](both["ConfigMap/telltale-observer"]).Data["settings.yaml"]), &settings)).To(Succeed())
		Expect(settings.Clusters).To(Equal(map[string]cluster.API{"acme/pod": {}}))
	})

	DescribeTable("says what is wrong", func(want string, args []string) {
		_, err := render(args...)
		Expect(err).To(MatchError(ContainSubstring(want)))
	},
		Entry("with half of what setup gives", "vault.network is required", slices.Concat(setUp, []string{"--set", "vault.ledger.seedSecret=seed"})),
		Entry("with a certificate that setup does not know of", "vault.ledger.tlsSecret needs vault.network", slices.Concat(setUp, []string{"--set", "vault.ledger.tlsSecret=tls"})),
		Entry("without a name for the pod", "vault.pod.name is required", slices.Concat(vault, []string{"--set", "vault.pod.enabled=true,vault.pod.url=https://vault.example.com"})),
		Entry("without the address of the pod", "vault.pod.url is required", slices.Concat(vault, []string{"--set", "vault.pod.enabled=true,vault.pod.name=acme/pod"})),
		Entry("with none of its services", "vault.ledger.enabled, vault.pod.enabled or vault.observer.enabled", slices.Concat(vault, []string{"--set", "vault.ledger.enabled=false"})),
	)
})
