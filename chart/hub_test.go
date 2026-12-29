package chart_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

var _ = Describe("the chart's hub", func() {
	const (
		genesis = "0000000000000000000000000000000000000000000000000000000000000001"
		key     = `{"gcpKMS":{"keyID":"projects/acme/locations/europe-west1/keyRings/hub/cryptoKeys/hub"}}`
	)
	keyed := []string{"--set", "vaultHub.enabled=true", "--set-json", "vaultHub.key=" + key}
	hub := slices.Concat(keyed, []string{"--set-json", `vaultHub.organizations=["` + genesis + `"]`})
	push := []string{"--set", "vaultHub.apns.secret=apns,vaultHub.apns.keyID=ABC123DEFG,vaultHub.apns.teamID=TEAM123456"}
	settings := func(args []string) string {
		GinkgoHelper()
		return as[corev1.ConfigMap](rendered(args...)["ConfigMap/telltale-vault-hub"]).Data["hub.yaml"]
	}

	It("is made without a vault", func() {
		Expect(names(rendered(hub...))).To(ConsistOf(slices.Concat(ofServer, []string{"ConfigMap/telltale-vault-hub", "Deployment/telltale-vault-hub", "PersistentVolumeClaim/telltale-vault-hub", "Service/telltale-vault-hub"})))
	})

	// The hub is a module of its own. Its tests have it read what the chart makes.
	It("gives the hub its settings", func() {
		Expect(settings(hub)).To(MatchYAML(`{internet: {listen: ":8080"}, directory: /var/lib/telltale/hub, interval: 10s, key: ` + key + `, organizations: ["` + genesis + `"]}`))
		Expect(settings(slices.Concat(hub, push, []string{"--set", "vaultHub.privateAddresses=true"}))).To(MatchYAML(`{internet: {listen: ":8080"}, directory: /var/lib/telltale/hub, interval: 10s, key: ` + key + `, organizations: ["` + genesis + `"], privateAddresses: true,
			apns: {topic: com.flanksource.telltale.vault, key: {file: /etc/telltale-apns/AuthKey.p8, keyID: ABC123DEFG, teamID: TEAM123456}}}`))
	})

	It("runs one hub from its own image, which keeps its volume and has no rights in the cluster", func() {
		made := rendered(slices.Concat(hub, push, []string{"--set", "global.image.tag=v1.2.3"})...)
		d := as[appsv1.Deployment](made["Deployment/telltale-vault-hub"])
		Expect(*d.Spec.Replicas).To(BeEquivalentTo(1))
		Expect(d.Spec.Strategy.Type).To(Equal(appsv1.RecreateDeploymentStrategyType))
		pod := d.Spec.Template.Spec
		Expect(*pod.AutomountServiceAccountToken).To(BeFalse())
		Expect(*pod.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(pod.NodeSelector).To(HaveKeyWithValue("kubernetes.io/arch", "amd64"))
		Expect(pod.Containers).To(HaveLen(1))
		container := pod.Containers[0]
		Expect(container.Image).To(Equal("ghcr.io/flanksource/telltale-vault-hub:v1.2.3"))
		Expect(container.Args).To(Equal([]string{"serve", "/etc/telltale/hub.yaml"}))
		Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		Expect(container.ReadinessProbe.HTTPGet.Path).To(Equal("/healthz"))
		Expect(pod.Volumes).To(ContainElement(HaveField("Secret", HaveField("SecretName", "apns"))))
		Expect(made["PersistentVolumeClaim/telltale-vault-hub"].GetAnnotations()).To(HaveKeyWithValue("helm.sh/resource-policy", "keep"))
	})

	It("starts again when its settings change", func() {
		sum := func(args []string) string {
			return as[appsv1.Deployment](rendered(args...)["Deployment/telltale-vault-hub"]).Spec.Template.Annotations["checksum/settings"]
		}
		Expect(sum(hub)).NotTo(BeEmpty())
		Expect(sum(slices.Concat(hub, push))).NotTo(Equal(sum(hub)))
	})

	It("has a cloud identity and an address when they are given", func() {
		made := rendered(slices.Concat(hub, []string{
			"--set-json", `vaultHub.serviceAccount.annotations={"iam.gke.io/gcp-service-account":"hub@acme.iam.gserviceaccount.com"}`,
			"--set", "vaultHub.ingress.enabled=true,vaultHub.ingress.host=hub.example.com,vaultHub.ingress.tlsSecret=hub-tls",
		})...)
		Expect(made["ServiceAccount/telltale-vault-hub"].GetAnnotations()).To(Equal(map[string]string{"iam.gke.io/gcp-service-account": "hub@acme.iam.gserviceaccount.com"}))
		Expect(as[appsv1.Deployment](made["Deployment/telltale-vault-hub"]).Spec.Template.Spec.ServiceAccountName).To(Equal("telltale-vault-hub"))
		Expect(as[networkingv1.Ingress](made["Ingress/telltale-vault-hub"]).Spec.TLS).To(Equal([]networkingv1.IngressTLS{{Hosts: []string{"hub.example.com"}, SecretName: "hub-tls"}}))
	})

	DescribeTable("says what is wrong", func(want string, args []string) {
		_, err := render(args...)
		Expect(err).To(MatchError(ContainSubstring(want)))
	},
		Entry("without a key", "vaultHub.key is required", []string{"--set", "vaultHub.enabled=true", "--set-json", `vaultHub.organizations=["` + genesis + `"]`}),
		Entry("without an organization", "vaultHub.organizations is required", keyed),
		Entry("with a key in a file", "insecure", []string{"--set", "vaultHub.enabled=true", "--set-json", `vaultHub.key={"insecure":{"file":"k"}}`}),
		Entry("with half of Apple's key", "vaultHub.apns.keyID is required", slices.Concat(hub, []string{"--set", "vaultHub.apns.secret=apns"})),
		Entry("with Apple's key in no Secret", "vaultHub.apns.secret is required", slices.Concat(hub, []string{"--set", "vaultHub.apns.keyID=ABC123DEFG"})),
		Entry("with an Ingress in the clear", "vaultHub.ingress.tlsSecret is required", slices.Concat(hub, []string{"--set", "vaultHub.ingress.enabled=true,vaultHub.ingress.host=hub.example.com"})),
	)
})
