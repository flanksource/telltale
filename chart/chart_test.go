package chart_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"

	setupapi "github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/vault/service"
	sigsyaml "sigs.k8s.io/yaml"
)

func TestChart(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Helm chart")
}

// render is what the chart makes in the namespace shop, by kind/name.
func render(args ...string) (map[string]*unstructured.Unstructured, error) {
	command := exec.Command("helm", append([]string{"template", "telltale", ".", "--namespace", "shop", "--include-crds"}, args...)...)
	var out, problems bytes.Buffer
	command.Stdout, command.Stderr = &out, &problems
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, &problems)
	}
	made := map[string]*unstructured.Unstructured{}
	decoder := yaml.NewYAMLOrJSONDecoder(&out, 4096)
	for {
		one := &unstructured.Unstructured{}
		if err := decoder.Decode(one); err == io.EOF {
			return made, nil
		} else if err != nil {
			return nil, err
		}
		if len(one.Object) > 0 {
			name := one.GetName()
			if other := one.GetNamespace(); other != "" && other != "shop" {
				name = other + "/" + name
			}
			made[one.GetKind()+"/"+name] = one
		}
	}
}

func rendered(args ...string) map[string]*unstructured.Unstructured {
	GinkgoHelper()
	made, err := render(args...)
	Expect(err).NotTo(HaveOccurred())
	return made
}

func names(made map[string]*unstructured.Unstructured) (list []string) {
	for name := range made {
		list = append(list, name)
	}
	slices.Sort(list)
	return list
}

func as[T any](one *unstructured.Unstructured) *T {
	GinkgoHelper()
	Expect(one).NotTo(BeNil())
	var typed T
	Expect(runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(one.Object, &typed, true)).To(Succeed())
	return &typed
}

var (
	broker = []string{"--set", "accessBroker.enabled=true", "--set-json", `accessBroker.broker.spec={"address":"https://access.example.com","signIn":{"name":"google"},"administrators":[{"provider":"google"}],"secretName":"keys"}`}
	vault  = []string{"--set", "vault.enabled=true,vault.network=n,vault.ledger.organization=acme,vault.ledger.seedSecret=seed"}

	setup = []string{"--set", "setup.enabled=true"}

	ofServer = []string{"Deployment/telltale-server", "PersistentVolumeClaim/telltale-server", "Service/telltale-server"}
	ofSetup  = []string{"Role/telltale-server-setup", "RoleBinding/telltale-server-setup", "ServiceAccount/telltale-server"}
	ofBroker = []string{
		"AccessBroker/telltale-access",
		"CustomResourceDefinition/accessbrokers.telltale.flanksource.com", "CustomResourceDefinition/accessgateways.telltale.flanksource.com", "CustomResourceDefinition/accesspolicies.telltale.flanksource.com", "CustomResourceDefinition/vaultpolicies.telltale.flanksource.com",
		"Deployment/telltale-access-operator", "ServiceAccount/telltale-access-operator",
		"ClusterRole/shop-telltale-access-operator", "RoleBinding/shop-telltale-access-operator",
		"ClusterRole/shop-telltale-access-gateway", "ClusterRole/shop-telltale-access-gateway-policies", "ClusterRole/shop-telltale-access-broker-clusters",
	}
	ofVault = []string{"ConfigMap/telltale-ledger", "ConfigMap/telltale-vault-network", "Deployment/telltale-ledger", "PersistentVolumeClaim/telltale-ledger", "Service/telltale-ledger"}
)

var _ = Describe("the chart", func() {
	DescribeTable("makes only what is turned on", func(args, want []string) {
		Expect(names(rendered(args...))).To(ConsistOf(want))
	},
		Entry("the server alone", nil, ofServer),
		Entry("the server with setup", setup, slices.Concat(ofServer, ofSetup)),
		Entry("the access broker", broker, slices.Concat(ofServer, ofBroker)),
		Entry("the vault", vault, slices.Concat(ofServer, ofVault)),
		Entry("all of them", slices.Concat(setup, broker, vault), slices.Concat(ofServer, ofSetup, ofBroker, ofVault)),
	)

	DescribeTable("says what is wrong", func(want string, args []string) {
		_, err := render(args...)
		Expect(err).To(MatchError(ContainSubstring(want)))
	},
		Entry("without a server", "enabled", []string{"--set", "server.enabled=false"}),
		Entry("with a key that there is not", "retentoin", []string{"--set", "server.otlp.retentoin=1h"}),
		Entry("without an address", "accessBroker.broker.spec.address is required", []string{"--set", "accessBroker.enabled=true"}),
		Entry("without a network", "vault.network is required", []string{"--set", "vault.enabled=true,vault.ledger.organization=acme,vault.ledger.seedSecret=seed"}),
		Entry("without a seed", "vault.ledger.seedSecret is required", []string{"--set", "vault.enabled=true,vault.network=n,vault.ledger.organization=acme"}),
		Entry("with an Ingress in the clear", "server.ingress.tlsSecret is required", []string{"--set", "server.ingress.enabled=true,server.ingress.host=a.example.com"}),
	)

	It("runs every pod without rights, on nodes that the image is for", func() {
		observer := []string{"--set", "vault.observer.enabled=true,vault.observer.name=acme/watcher,vault.observer.secret=watcher"}
		made := rendered(slices.Concat(setup, broker, vault, observer)...)
		pods := 0
		for name, one := range made {
			if one.GetKind() != "Deployment" {
				continue
			}
			pods++
			d := as[appsv1.Deployment](one)
			pod := d.Spec.Template.Spec
			Expect(*d.Spec.Replicas).To(BeEquivalentTo(1), name)
			Expect(d.Spec.Strategy.Type).To(Equal(appsv1.RecreateDeploymentStrategyType), name)
			Expect(*pod.SecurityContext.RunAsNonRoot).To(BeTrue(), name)
			Expect(pod.NodeSelector).To(HaveKeyWithValue("kubernetes.io/arch", "amd64"), name)
			for _, container := range pod.Containers {
				Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue(), name)
				Expect(container.SecurityContext.Capabilities.Drop).To(Equal([]corev1.Capability{"ALL"}), name)
			}
			Expect(d.Spec.Template.Labels).To(HaveKeyWithValue("app.kubernetes.io/component", d.Spec.Selector.MatchLabels["app.kubernetes.io/component"]), name)
		}
		Expect(pods).To(Equal(4))
	})

	It("gives the server no rights without setup, and only a few with it", func() {
		without := as[appsv1.Deployment](rendered()["Deployment/telltale-server"]).Spec.Template.Spec
		Expect(*without.AutomountServiceAccountToken).To(BeFalse())
		Expect(without.ServiceAccountName).To(BeEmpty())
		Expect(without.Volumes).NotTo(ContainElement(HaveField("Projected", Not(BeNil()))))
		Expect(without.Containers).To(HaveLen(1))
		Expect(without.Containers[0].Args).NotTo(ContainElement(HavePrefix("--setup")))

		made := rendered(setup...)
		with := as[appsv1.Deployment](made["Deployment/telltale-server"]).Spec.Template.Spec
		Expect(*with.AutomountServiceAccountToken).To(BeFalse(), "its token is only in the container of setup")
		Expect(with.ServiceAccountName).To(Equal("telltale-server"))
		Expect(with.Containers).To(HaveLen(2))
		Expect(with.Containers[0].Args).To(ContainElement("--setup-address=http://127.0.0.1:8082"))
		Expect(with.Containers[0].VolumeMounts).NotTo(ContainElement(HaveField("Name", "setup")), "whoever has a token of the API could use it")
		Expect(with.Containers[1].Args).To(Equal([]string{"serve", "setup", "--listen=127.0.0.1:8082", "--release=telltale"}))
		Expect(with.Containers[1].VolumeMounts).To(ConsistOf(And(HaveField("Name", "setup"), HaveField("MountPath", setupapi.Folder), HaveField("ReadOnly", true))))
		Expect(*with.ShareProcessNamespace).To(BeFalse(), "it could read the other container's files through /proc")
		role := as[rbacv1.Role](made["Role/telltale-server-setup"])
		Expect(role.Rules).To(ConsistOf(
			rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"secrets", "configmaps"}, Verbs: []string{"create"}},
			rbacv1.PolicyRule{APIGroups: []string{"telltale.flanksource.com"}, Resources: []string{"accessbrokers"}, Verbs: []string{"create", "get", "list"}},
			rbacv1.PolicyRule{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, ResourceNames: []string{"telltale-access-operator", "telltale-ledger"}, Verbs: []string{"get"}},
		))
	})

	It("gives the vault's services settings that they can read", func() {
		made := rendered(append(vault, "--set", "vault.ledger.tlsSecret=tls,vault.observer.enabled=true,vault.observer.name=acme/watcher,vault.observer.secret=watcher")...)
		var ledger service.Ledger
		Expect(sigsyaml.UnmarshalStrict([]byte(as[corev1.ConfigMap](made["ConfigMap/telltale-ledger"]).Data["settings.yaml"]), &ledger)).To(Succeed())
		Expect(ledger).To(Equal(service.Ledger{Organization: "acme", Network: "/etc/telltale-network/network.yaml", Seed: "/etc/telltale-secret/ledger.seed", Directory: "/var/lib/telltale-vault/ledger", Refresh: "30s",
			Listener: service.Listener{Listen: ":8181", Certificate: "/etc/telltale-tls/tls.crt", CertificateKey: "/etc/telltale-tls/tls.key"}}))
		var observer service.Observer
		Expect(sigsyaml.UnmarshalStrict([]byte(as[corev1.ConfigMap](made["ConfigMap/telltale-observer"]).Data["settings.yaml"]), &observer)).To(Succeed())
		Expect(observer.Name).To(Equal("acme/watcher"))
	})

	It("lets an operator of every namespace see them all, and one of its own only that", func() {
		one := as[appsv1.Deployment](rendered(broker...)["Deployment/telltale-access-operator"])
		Expect(one.Spec.Template.Spec.Containers[0].Args).To(ContainElement("--namespace=shop"))
		every := rendered(append(broker, "--set", "accessBroker.operator.allNamespaces=true")...)
		Expect(every).To(And(HaveKey("ClusterRoleBinding/shop-telltale-access-operator"), Not(HaveKey("RoleBinding/shop-telltale-access-operator"))))
		Expect(as[appsv1.Deployment](every["Deployment/telltale-access-operator"]).Spec.Template.Spec.Containers[0].Args).NotTo(ContainElement(HavePrefix("--namespace")))
	})

	It("has the resource types and the operator's rules of this source", func() {
		found, err := filepath.Glob("charts/access-broker/crds/*.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(HaveLen(4))
		for _, path := range found {
			ours, err := os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(os.ReadFile(filepath.Join("../crds", filepath.Base(path)))).To(Equal(ours), `run "task generate"`)
		}
		example, err := os.ReadFile("../examples/access-operator/operator.yaml")
		Expect(err).NotTo(HaveOccurred())
		made, same := rendered(broker...), 0
		for _, document := range bytes.Split(example, []byte("\n---\n")) {
			one := &unstructured.Unstructured{}
			Expect(sigsyaml.Unmarshal(document, &one.Object)).To(Succeed())
			if one.GetKind() != "ClusterRole" {
				continue
			}
			same++
			want := as[rbacv1.ClusterRole](one).Rules
			for i := range want {
				for j, name := range want[i].ResourceNames {
					want[i].ResourceNames[j] = "shop-" + name
				}
			}
			Expect(made).To(HaveKey("ClusterRole/shop-" + one.GetName()))
			Expect(as[rbacv1.ClusterRole](made["ClusterRole/shop-"+one.GetName()]).Rules).To(ConsistOf(want), one.GetName())
		}
		Expect(same).To(Equal(4), "the operator's, and three that it can only bind")
	})

	It("lets the operator look after the namespaces of gateways", func() {
		made := rendered(append(broker, "--set", "accessBroker.operator.namespaces={ai-gateway,shop}")...)
		Expect(made).To(And(HaveKey("RoleBinding/shop-telltale-access-operator"), HaveKey("RoleBinding/ai-gateway/shop-telltale-access-operator")))
		operator := as[appsv1.Deployment](made["Deployment/telltale-access-operator"])
		Expect(operator.Spec.Template.Spec.Containers[0].Args).To(ContainElements("--namespace=shop", "--namespace=ai-gateway",
			"--gateway-role=shop-telltale-access-gateway", "--gateway-policies-role=shop-telltale-access-gateway-policies", "--broker-clusters-role=shop-telltale-access-broker-clusters"))
	})

	It("makes the type of Connections only if asked, and leaves it behind", func() {
		const name = "CustomResourceDefinition/connections.mission-control.flanksource.com"
		Expect(rendered(broker...)).NotTo(HaveKey(name))
		made := rendered("--set", "connections.installCRD=true")
		Expect(made).To(HaveKey(name))
		Expect(made[name].GetAnnotations()).To(HaveKeyWithValue("helm.sh/resource-policy", "keep"))
	})

	It("makes gateways apart from their broker", func() {
		gateway := func(namespace string) []string {
			return []string{"--set", "accessGateway.enabled=true", "--set-json", `accessGateway.gateways={"ai":{"address":"https://ai.example.com","brokerRef":{"name":"telltale-access","namespace":"` + namespace + `"},"connections":[{"matchLabels":{"gateway":"ai"}}],"kubernetes":{}}}`}
		}
		made := rendered(gateway("telltale-access")...)
		Expect(made).To(HaveKey("AccessGateway/ai"))
		Expect(made).NotTo(HaveKey("Deployment/telltale-access-operator"))
		_, err := render(gateway("shop")...)
		Expect(err).To(MatchError(ContainSubstring("a namespace of its own")))
		_, err = render(append(gateway("telltale-access"), "--kube-version", "1.29.4")...)
		Expect(err).To(MatchError(ContainSubstring("needs Kubernetes 1.30")))
		_, err = render("--set", "accessGateway.enabled=true")
		Expect(err).To(MatchError(ContainSubstring("accessGateway.gateways is required")))
	})
})
