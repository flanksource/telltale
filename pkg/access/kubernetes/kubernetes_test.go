package kubernetes_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/access/kubernetes"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestKubernetes(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access to Kubernetes")
}

var _ = Describe("a token for a cluster", func() {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	ada := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "Ada@example.com", "email_verified": true}}
	lease := func(cluster string) credential.Lease {
		return credential.Lease{Name: "inventory", Role: &kubernetes.Role{Cluster: cluster, ClusterRole: "view"}, Caller: ada, Until: now.Add(4 * time.Minute)}
	}
	var (
		key    *rsa.PrivateKey
		issues *kubernetes.Issuer
	)

	BeforeEach(func() {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err := issuer.New(issuer.Options{Address: "https://access.example.com", Keys: []*rsa.PrivateKey{key}, Now: func() time.Time { return now }})
		Expect(err).NotTo(HaveOccurred())
		issues, err = kubernetes.NewIssuer(signer, map[string]kubernetes.Cluster{"staging": {Server: "https://staging.example.com:6443"}})
		Expect(err).NotTo(HaveOccurred())
	})

	It("is for that one alone, in the group of the role", func() {
		made, err := issues.Issue(context.Background(), lease("staging"))
		Expect(err).NotTo(HaveOccurred())
		Expect(made).To(And(HaveField("Role", "inventory"), HaveField("Type", "kubernetes"), HaveField("Expires", now.Add(4*time.Minute))))
		var data map[string]string
		Expect(json.Unmarshal(made.Data, &data)).To(Succeed())
		read := jwt.MapClaims{}
		_, err = jwt.ParseWithClaims(data["token"], read, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithTimeFunc(func() time.Time { return now }))
		Expect(err).NotTo(HaveOccurred())
		Expect(read).To(And(HaveKeyWithValue("aud", "telltale:staging"), HaveKeyWithValue("sub", "role:inventory:ada@example.com"), HaveKeyWithValue("groups", []any{"telltale:inventory"}), HaveKeyWithValue("exp", BeEquivalentTo(now.Add(4*time.Minute).Unix()))))
		delete(data, "token")
		Expect(data).To(Equal(map[string]string{"cluster": "staging", "server": "https://staging.example.com:6443"}))
	})

	It("is not made for one that nobody described", func() {
		Expect(issues.Check(&kubernetes.Role{Cluster: "staging"})).To(Succeed())
		Expect(issues.Check(&kubernetes.Role{Cluster: "production"})).To(MatchError(ContainSubstring(`cluster "production"`)))
		Expect(issues.Issue(context.Background(), lease("production"))).Error().To(MatchError(ContainSubstring(`cluster "production"`)))
	})

	DescribeTable("goes to an https address, with a certificate that can be read", func(cluster kubernetes.Cluster) {
		Expect(kubernetes.NewIssuer(nil, map[string]kubernetes.Cluster{"staging": cluster})).Error().To(MatchError(ContainSubstring(`cluster "staging"`)))
	},
		Entry("in the clear", kubernetes.Cluster{Server: "http://staging.example.com"}),
		Entry("no host", kubernetes.Cluster{Server: "https:///x"}),
		Entry("a user", kubernetes.Cluster{Server: "https://a:b@staging.example.com"}),
		Entry("no certificate", kubernetes.Cluster{Server: "https://staging.example.com", CA: "x"}),
	)
})
