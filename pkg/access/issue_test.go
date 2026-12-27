package access_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json/v2"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
)

// opener takes every role but those that it was given an error for.
type opener struct {
	refuses error
	lease   *credential.Lease
}

func (o opener) Check(credential.Role) error { return o.refuses }

func (o opener) Issue(_ context.Context, lease credential.Lease) (*credential.Issued, error) {
	*o.lease = lease
	return credential.New(lease, "aws", map[string]string{"a": "b"})
}

var _ = Describe("the credentials of a broker", func() {
	var lease credential.Lease
	issuers := access.Issuers{Install: map[string]credential.Issuer{"aws": opener{lease: &lease}, "k8s": opener{refuses: errors.New("an unknown cluster")}}}
	policy := func(sampled, more string) *access.AccessPolicy {
		return decode(one(sample[sampled].target+", approval: self, maxDuration: 20m, "+more, ""))
	}

	It("open a role by install alone, and only of a type that it can make them for", func() {
		opens := func(sampled, more string) []credential.Access {
			return issuers.Opens(&policy(sampled, more).Spec.Roles[0])
		}
		Expect(opens("aws", "access: [local-proxy, install]")).To(Equal([]credential.Access{credential.Install}))
		Expect(opens("aws", "access: [local-proxy]")).To(BeEmpty())
		Expect(opens("github.app", "access: [install]")).To(BeEmpty())
		Expect(opens("github.team", "")).To(BeEmpty())
	})

	It("are checked as it starts, for the roles that give them away", func() {
		Expect(issuers.Check([]access.AccessPolicy{*policy("aws", "access: [install]"), *policy("kubernetes", "access: [local-proxy]"), *policy("github.app", "access: [install]")})).To(Succeed())
		Expect(issuers.Check([]access.AccessPolicy{*policy("kubernetes", "access: [local-proxy, install]")})).To(MatchError("role r: an unknown cluster"))
	})

	It("are never a token that the gateway takes, but for its own roles", func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err := issuer.New(issuer.Options{Address: "https://access.example.com", Keys: []*rsa.PrivateKey{key}})
		Expect(err).NotTo(HaveOccurred())
		for _, address := range []string{"http://gateway.example.com", "https://gateway.example.com/", "https://gateway.example.com/x", "https://user@gateway.example.com", ""} {
			Expect(access.NewGateway(signer, address)).Error().To(HaveOccurred(), address)
		}
		gateway, err := access.NewGateway(signer, "https://gateway.example.com")
		Expect(err).NotTo(HaveOccurred())
		with := access.Issuers{Install: map[string]credential.Issuer{"oidc": opener{}}, Gateway: gateway}
		aimed := *policy("oidc", "access: [install]")
		Expect(with.Check([]access.AccessPolicy{aimed})).To(Succeed())
		aimed.Spec.Roles[0].OIDC.Audience = gateway.Address
		Expect(with.Check([]access.AccessPolicy{aimed})).To(MatchError(ContainSubstring("its audience is the access gateway")))
		Expect(with.Opens(&policy("anthropic", "access: [remote-proxy]").Spec.Roles[0])).To(Equal([]credential.Access{credential.RemoteProxy}))
		Expect(issuers.Opens(&policy("anthropic", "access: [remote-proxy]").Spec.Roles[0])).To(BeEmpty())
	})

	It("are made of the role as it is, for its holder", func() {
		role, until := &policy("aws", "access: [install]").Spec.Roles[0], time.Now()
		ada := person("ada")
		made, err := issuers.Issue(context.Background(), access.Wanted{Role: role, Access: credential.Install, Holder: ada, Until: until})
		Expect(err).NotTo(HaveOccurred())
		Expect(*made).To(Equal(credential.Issued{Role: "r", Type: "aws", Expires: until, Data: []byte(`{"a":"b"}`)}))
		Expect(lease).To(Equal(credential.Lease{Name: "r", Role: role.AWS, Caller: ada, Until: until, Longest: 20 * time.Minute}))
		Expect(issuers.Issue(context.Background(), access.Wanted{Role: role, Access: credential.LocalProxy, Holder: ada, Until: until})).Error().To(MatchError(ContainSubstring(`cannot open role r by access "local-proxy"`)))
	})
})

var _ = Describe("every type of target", func() {
	It("says which ways it supports, as its samples have them", func() {
		for name, sampled := range sample {
			_, role, err := decode(one(sampled.target, "")).Spec.Roles[0].Chosen()
			Expect(err).NotTo(HaveOccurred(), name)
			Expect(role.Validate()).To(Succeed(), name)
			Expect(role.Supports().Access).To(Equal(sampled.possible), name)
		}
	})

	It("is opened by the gateway if that knows how, or by the broker, in a way that it supports", func() {
		opened := map[string]credential.Access{}
		for _, one := range access.Types() {
			Expect(one.Gives).NotTo(BeEmpty(), one.Name)
			Expect(one.Several).NotTo(BeEmpty(), one.Name)
			opened[one.Name] = one.Access
		}
		seen := map[string]bool{}
		for sampleName, sampled := range sample {
			name, role, err := decode(one(sampled.target, "")).Spec.Roles[0].Chosen()
			Expect(err).NotTo(HaveOccurred(), sampleName)
			seen[name] = true
			_, gated := role.(credential.Gated)
			Expect(opened[name] == credential.RemoteProxy).To(Equal(gated), name)
			if len(sampled.possible) > 0 {
				Expect(sampled.possible).To(ContainElement(opened[name]), sampleName)
			}
		}
		Expect(seen).To(HaveLen(len(opened)), "a type has no sample")
	})

	It("has its credential under its name in a policy, as v0.0.41 reads it", func() {
		until := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		for name, data := range map[string]string{"aws": `{"accessKeyId":"ASIA"}`, "kubernetes": `{"token":"t"}`, "github": `{"token":"t"}`, "oidc": `{"token":"t"}`} {
			issued := credential.Issued{Role: "r", Type: name, Expires: until, Data: []byte(data)}
			text, err := json.Marshal(issued)
			Expect(err).NotTo(HaveOccurred())
			Expect(text).To(MatchJSON(`{"role":"r","expires":"2030-01-01T00:00:00Z","` + name + `":` + data + `}`))
			var read credential.Issued
			Expect(json.Unmarshal(text, &read)).To(Succeed())
			Expect(read).To(Equal(issued))
		}
		for _, text := range []string{`{"role":"r"}`, `{"role":"r","aws":{"a":"the-secret"},"github":{}}`, `["the-secret"]`} {
			Expect(json.Unmarshal([]byte(text), &credential.Issued{})).To(MatchError(Not(ContainSubstring("the-secret"))), text)
		}
	})

	It("tells a telltale that is too old to update, and not what the credential has", func() {
		for _, name := range []string{"aws", "kubernetes", "github", "gcp", "oidc", "anthropic", "openai", "cloudflare", "mcp", "http"} {
			installer, err := access.Installer(name)
			Expect(err).NotTo(HaveOccurred())
			_, err = installer.Install([]credential.Issued{{Role: "r", Type: name, Data: []byte(`["the-secret"]`)}}, credential.Options{Variables: map[string]string{"r": "X"}})
			Expect(err).To(MatchError(And(ContainSubstring("update it"), Not(ContainSubstring("the-secret")))), name)
		}
		_, err := access.Installer("new")
		Expect(err).To(MatchError(ContainSubstring("update it")))
	})
})
