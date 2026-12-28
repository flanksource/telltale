package setup_test

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/accessoperator"
	"github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

func text(value any) string {
	GinkgoHelper()
	data, err := json.Marshal(value)
	Expect(err).NotTo(HaveOccurred())
	return string(data)
}

var _ = Describe("setting up an access broker", func() {
	var (
		w     *world
		token string
	)
	BeforeEach(func() {
		w = open(&cluster{})
		token = w.signedIn()
	})
	apply := func(in setup.AccessInput) string {
		GinkgoHelper()
		plan, err := w.PlanAccess(token, in)
		Expect(err).NotTo(HaveOccurred())
		run, err := w.Apply(context.Background(), token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		return run
	}

	It("shows what it would make without its secrets, and makes nothing", func() {
		in := accessInput()
		in.Route = &setup.Route{GatewayClassName: "envoy", Annotations: map[string]string{"cert-manager.io/cluster-issuer": "x\nkind: Pod"}}
		plan, err := w.PlanAccess(token, in)
		Expect(err).NotTo(HaveOccurred())
		Expect(plan.Manifests).To(HaveLen(2))
		Expect(plan.Manifests[0]).To(And(HaveField("Kind", "Secret"), HaveField("Name", "telltale-access"), HaveField("Namespace", "shop"),
			HaveField("YAML", And(ContainSubstring("GOOGLE_CLIENT_SECRET: <hidden>"), ContainSubstring("SIGNING_KEY: <hidden>")))))
		Expect(plan.Manifests[1]).To(And(HaveField("Kind", "AccessBroker"), HaveField("YAML", ContainSubstring("hd: example.com"))))
		var shown accessoperator.AccessBroker
		Expect(yaml.UnmarshalStrict([]byte(plan.Manifests[1].YAML), &shown)).To(Succeed())
		Expect(shown.Spec.Route.Annotations).To(Equal(in.Route.Annotations))
		Expect(text(plan)).NotTo(Or(ContainSubstring(secret), ContainSubstring("PRIVATE KEY")))
		Expect(strings.Join(plan.Warnings, "\n")).To(ContainSubstring("https://access.example.com/callback"))
		Expect(w.cluster.made).To(BeEmpty())
	})

	It("makes the Secret and the broker, and is done once that is Ready", func() {
		id := apply(accessInput())
		Eventually(func() any { return w.cluster.has("AccessBroker/telltale-access") }).ShouldNot(BeNil())
		run, err := w.Run(token, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(run.State).To(Equal("running"))
		w.cluster.says("True", "Running", "The broker is running")
		run = w.ended(token, id)
		Expect(run.State).To(Equal("done"), run.Error)
		Expect(run.Result.Address).To(Equal("https://access.example.com"))
		Expect(run.Result.Ready).To(HaveValue(BeTrue()))
		Expect(run.Result.Next).To(ContainElement(setup.Next{Title: "Sign in", Command: "telltale access login --broker https://access.example.com"}))
		Expect(run.Events[0]).To(And(HaveField("Call", "Kubernetes create Secret"), HaveField("Options", ContainElement(setup.Option{Name: "name", Value: "telltale-access"}))))
		Expect(text(run)).NotTo(Or(ContainSubstring(secret), ContainSubstring("PRIVATE KEY")))

		made := w.cluster.has("Secret/telltale-access").Object["stringData"].(map[string]any)
		Expect(made).To(HaveKeyWithValue("GOOGLE_CLIENT_SECRET", secret))
		block, _ := pem.Decode([]byte(made["SIGNING_KEY"].(string)))
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		Expect(err).NotTo(HaveOccurred())
		Expect(key.(*rsa.PrivateKey).N.BitLen()).To(Equal(2048))

		var broker accessoperator.AccessBroker
		Expect(runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(w.cluster.has("AccessBroker/telltale-access").Object, &broker, true)).To(Succeed())
		Expect(broker.Validate()).To(Succeed())
		Expect(broker.Spec.SignIn).To(Equal(&accessoperator.SignIn{Name: "google", Issuer: "https://accounts.google.com", ClientID: "1234.apps.googleusercontent.com", ClientSecret: "GOOGLE_CLIENT_SECRET", Require: map[string]string{"hd": "example.com"}}))
		Expect(broker.Spec.Administrators).To(Equal([]policy.Principal{{Provider: "google", Claims: map[string]string{"email": "ada@example.com"}}}))
		Expect(broker.Spec.SecretName).To(Equal("telltale-access"))
	})

	It("overwrites nothing, and leaves the plan for when the other is gone", func() {
		w.cluster.made["AccessBroker/telltale-access"] = &unstructured.Unstructured{}
		plan, err := w.PlanAccess(token, accessInput())
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Apply(context.Background(), token, plan.ID)
		Expect(err).To(problem(http.StatusConflict, "", "AccessBroker telltale-access is there already"))
		Expect(w.cluster.has("Secret/telltale-access")).To(BeNil())
		delete(w.cluster.made, "AccessBroker/telltale-access")
		_, err = w.Apply(context.Background(), token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
	})

	It("says what is there when only half of it could be made, without what is secret", func() {
		w.cluster.failing = "AccessBroker"
		run := w.ended(token, apply(accessInput()))
		Expect(run.State).To(Equal("failed"))
		Expect(run.Error).To(And(ContainSubstring("The Secret telltale-access is there"), ContainSubstring("kubectl delete secret telltale-access -n shop"), ContainSubstring("<hidden>")))
		Expect(text(run)).NotTo(Or(ContainSubstring(secret), ContainSubstring("BEGIN PRIVATE KEY")))
	})

	It("fails for a broker that the operator refuses", func() {
		w.cluster.says("False", "Refused", "spec.address is wrong")
		run := w.ended(token, apply(accessInput()))
		Expect(run.State).To(Equal("failed"))
		Expect(run.Error).To(ContainSubstring("spec.address is wrong"))
	})

	It("says what it waits for when that takes too long", func() {
		w.cluster.says("False", "Starting", "The broker is starting")
		id := apply(accessInput())
		Eventually(func() any { return w.cluster.has("AccessBroker/telltale-access") }).ShouldNot(BeNil())
		w.later(time.Minute)
		run := w.ended(token, id)
		Expect(run.State).To(Equal("done"))
		Expect(run.Result.Ready).To(HaveValue(BeFalse()))
		Expect(run.Result.Next[0]).To(And(HaveField("Title", ContainSubstring("The broker is starting")), HaveField("Command", "kubectl describe accessbroker telltale-access -n shop")))
	})

	DescribeTable("says which field is wrong", func(change func(*setup.AccessInput), field, want string) {
		in := accessInput()
		change(&in)
		_, err := w.PlanAccess(token, in)
		Expect(err).To(problem(http.StatusBadRequest, field, want))
		Expect(err.Error()).NotTo(ContainSubstring(secret))
	},
		Entry("a name", func(in *setup.AccessInput) { in.Name = "x\nkind: Pod" }, "name", "name"),
		Entry("an address without https", func(in *setup.AccessInput) { in.Address = "http://access.example.com" }, "address", "https"),
		Entry("an address that a shell would run", func(in *setup.AccessInput) { in.Address = "https://a$(id).example.com" }, "address", "host"),
		Entry("a port with a route", func(in *setup.AccessInput) {
			in.Address, in.Route = "https://access.example.com:8443", &setup.Route{GatewayClassName: "envoy"}
		}, "address", "443"),
		Entry("GitHub", func(in *setup.AccessInput) { in.SignIn.Provider = "github" }, "signIn.provider", "OpenID Connect"),
		Entry("another provider", func(in *setup.AccessInput) { in.SignIn.Provider = "x" }, "signIn.provider", "google"),
		Entry("no client", func(in *setup.AccessInput) { in.SignIn.ClientID = " " }, "signIn.clientId", "client ID"),
		Entry("no secret", func(in *setup.AccessInput) { in.SignIn.ClientSecret = "" }, "signIn.clientSecret", "client secret"),
		Entry("a secret of two lines", func(in *setup.AccessInput) { in.SignIn.ClientSecret = secret + "\nx" }, "signIn.clientSecret", "one line"),
		Entry("everybody at Google", func(in *setup.AccessInput) { in.SignIn.Domain = "" }, "signIn.domain", "every Google account"),
		Entry("an address as domain", func(in *setup.AccessInput) { in.SignIn.Domain = "https://example.com" }, "signIn.domain", "domain"),
		Entry("an issuer without https", func(in *setup.AccessInput) {
			in.SignIn.Provider, in.SignIn.Issuer = "oidc", "http://id.example.com"
		}, "signIn.issuer", "https"),
		Entry("everybody at another provider", func(in *setup.AccessInput) {
			in.SignIn.Provider, in.SignIn.Issuer, in.SignIn.Domain = "oidc", "https://id.example.com", ""
		}, "signIn.require", "whose people"),
		Entry("no administrator", func(in *setup.AccessInput) { in.Administrators = nil }, "administrators", "administrator"),
		Entry("everybody as administrator", func(in *setup.AccessInput) { in.Administrators = []string{"ada@example.com", "*@example.com"} }, "administrators", `"*@example.com" is not one email`),
		Entry("a gateway class", func(in *setup.AccessInput) { in.Route = &setup.Route{GatewayClassName: "a b"} }, "route.gatewayClassName", "class"),
		Entry("an annotation", func(in *setup.AccessInput) {
			in.Route = &setup.Route{GatewayClassName: "envoy", Annotations: map[string]string{"a: b\nc": "d"}}
		}, "route.annotations", "annotation"),
	)

	It("requires the claims of another provider that are given, and says what they are", func() {
		in := accessInput()
		in.SignIn.Provider, in.SignIn.Issuer, in.SignIn.Domain = "oidc", "https://id.example.com/", ""
		in.SignIn.Require = map[string]string{"tid": "42"}
		plan, err := w.PlanAccess(token, in)
		Expect(err).NotTo(HaveOccurred())
		Expect(plan.Manifests[0].YAML).To(ContainSubstring("OIDC_CLIENT_SECRET: <hidden>"))
		Expect(plan.Manifests[1].YAML).To(And(ContainSubstring(`tid: "42"`), ContainSubstring("issuer: https://id.example.com/")))
		Expect(strings.Join(plan.Warnings, "\n")).To(ContainSubstring("tid"))
	})
})
