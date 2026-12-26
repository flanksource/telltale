package api_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	_ "modernc.org/sqlite"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestAPI(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access API")
}

const address = "https://broker.example.com"

const people = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: staging}
spec:
  principals: [{provider: google, claims: {groups: engineering}}]
  roles:
    - {name: logs, kubernetes: {cluster: staging, clusterRole: view}, approval: self, maxDuration: 1h, access: [local-proxy, install]}
    - {name: admin, kubernetes: {cluster: staging, clusterRole: cluster-admin}, privileged: true, approval: two-man, approvers: [{claims: {groups: platform}}], maxDuration: 1h, access: [local-proxy]}
`

const jobs = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: ci}
spec:
  callers: workloads
  principals: [{provider: github, subject: "repo:acme/app:*"}]
  roles: [{name: models, openai: {credential: a, models: [b]}, approval: auto, access: [remote-proxy]}]
`

// wire takes requests to a handler without a network.
type wire struct {
	http.Handler
	last *http.Request
}

func (w *wire) RoundTrip(r *http.Request) (*http.Response, error) {
	w.last = r.Clone(r.Context())
	recorder := httptest.NewRecorder()
	w.ServeHTTP(recorder, r)
	return recorder.Result(), nil
}

var _ = Describe("the access API", func() {
	var (
		ctx      = context.Background()
		database *sql.DB
		network  *wire
		log      []api.Entry
		failing  error
		signedIn map[string]string // the device of each token
		leases   []broker.Lease
		// meanwhile happens once, as the policies are read.
		meanwhile func()
		deliver   func(*identity.Caller) (*api.Credential, error)
	)
	callers := map[string]*identity.Caller{
		"ada":  {Provider: "google", Subject: "ada", Client: "cli", Claims: jwt.MapClaims{"groups": []any{"engineering"}}},
		"alan": {Provider: "google", Subject: "alan", Client: "cli", Claims: jwt.MapClaims{"groups": []any{"engineering"}}},
		"eve":  {Provider: "google", Subject: "eve", Client: "cli", Claims: jwt.MapClaims{}},
		"job":  {Provider: "github", Subject: "repo:acme/app:ref"},
	}

	BeforeEach(func() {
		var err error
		database, err = sql.Open("sqlite", "file:"+filepath.Join(GinkgoT().TempDir(), "db")+"?_pragma=busy_timeout(5000)")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(broker.Schema)
		Expect(err).NotTo(HaveOccurred())
		log, failing, signedIn, leases, meanwhile = nil, nil, map[string]string{}, nil, nil
		deliver = func(by *identity.Caller) (*api.Credential, error) {
			return &api.Credential{Role: by.Subject, Kubernetes: &api.Kubernetes{Token: "t"}}, nil
		}
		grants, err := broker.New(broker.Options{
			Database: database, Administers: func(context.Context, *identity.Caller) (bool, error) { return false, nil },
			Policies: func(context.Context) (policies []access.AccessPolicy, err error) {
				if happens := meanwhile; happens != nil {
					meanwhile = nil
					happens()
				}
				for _, document := range []string{people, jobs} {
					policy, err := access.Decode([]byte(document))
					if err != nil {
						return nil, err
					}
					policies = append(policies, *policy)
				}
				return policies, failing
			},
		})
		Expect(err).NotTo(HaveOccurred())
		handler, err := api.New(api.Options{
			Broker: grants, Address: address, Challenge: `Bearer resource_metadata="x"`, Log: func(entry api.Entry) { log = append(log, entry) },
			Deliver: func(_ context.Context, by *identity.Caller, lease *broker.Lease) (*api.Credential, error) {
				leases = append(leases, *lease)
				return deliver(by)
			},
			Verify: func(_ context.Context, token string) (*identity.Caller, string, error) {
				if caller := callers[token]; caller != nil {
					return caller, signedIn[token], nil
				}
				return nil, "", errors.New("it is unknown or has expired")
			},
		})
		Expect(err).NotTo(HaveOccurred())
		network = &wire{Handler: handler}
	})

	client := func(token string) *api.Client {
		GinkgoHelper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		signedIn[token], err = proof.Device(&key.PublicKey)
		Expect(err).NotTo(HaveOccurred())
		return &api.Client{Address: address, Key: key, HTTP: &http.Client{Transport: network}, Token: func(context.Context) (string, error) { return token, nil }}
	}
	wish := api.Wish{Policy: "staging", Role: "logs", Reason: "OPS-1", Minutes: 30}
	// send is a request as it is, whoever made it.
	send := func(r *http.Request) (int, string) {
		GinkgoHelper()
		answer, err := network.RoundTrip(r)
		Expect(err).NotTo(HaveOccurred())
		body, err := io.ReadAll(answer.Body)
		Expect(err).NotTo(HaveOccurred())
		if answer.StatusCode == http.StatusUnauthorized {
			Expect(answer.Header.Get("WWW-Authenticate")).To(Equal(`Bearer resource_metadata="x"`))
		}
		return answer.StatusCode, string(body)
	}

	It("takes a person from what they can have to giving it back", func() {
		ada := client("ada")
		roles, err := ada.Roles(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(roles).To(HaveExactElements(
			MatchFields(IgnoreExtras, Fields{"Policy": Equal("staging"), "Role": Equal("logs"), "Approval": Equal(access.Self), "MaxDuration": Equal("1h")}),
			HaveField("Role", "admin")))
		grant, err := ada.Request(ctx, wish)
		Expect(err).NotTo(HaveOccurred())
		Expect(grant).To(MatchFields(IgnoreExtras, Fields{"State": Equal(broker.Approved), "Minutes": BeEquivalentTo(30), "Access": Equal(access.LocalProxy), "Ends": BeTemporally("~", time.Now().Add(30*time.Minute), 5*time.Second)}))
		Expect(ada.Grants(ctx)).To(ConsistOf(grant))
		Expect(ada.Revoke(ctx, grant.ID)).To(Succeed())
		Expect(ada.Grants(ctx)).To(BeEmpty())
		Expect(ada.Grant(ctx, grant.ID)).To(HaveField("State", broker.Revoked))
		Expect(log).To(HaveEach(MatchFields(IgnoreExtras, Fields{"Issuer": Equal("google"), "Sub": Equal("ada"), "Status": Equal(200)})))
	})

	It("says what a request still waits for", func() {
		admin := wish
		admin.Role = "admin"
		Expect(client("ada").Request(ctx, admin)).To(MatchFields(IgnoreExtras, Fields{"State": Equal(broker.Requested), "Confirms": BeTrue(), "Approves": BeTrue()}))
	})

	It("binds the grant to the device that asked", func() {
		ada := client("ada")
		_, err := ada.Request(ctx, wish)
		Expect(err).NotTo(HaveOccurred())
		var device string
		Expect(database.QueryRow(`SELECT device FROM access_grants`).Scan(&device)).To(Succeed())
		Expect(proof.Device(&ada.Key.PublicKey)).To(Equal(device))
	})

	It("keeps one person's grants from another", func() {
		grant, err := client("ada").Request(ctx, wish)
		Expect(err).NotTo(HaveOccurred())
		alan := client("alan")
		Expect(alan.Grants(ctx)).To(BeEmpty())
		Expect(alan.Grant(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("no such grant")))
		Expect(alan.Revoke(ctx, grant.ID)).To(MatchError(ContainSubstring("no such grant")))
		Expect(client("eve").Roles(ctx)).To(BeEmpty())
		Expect(client("eve").Request(ctx, wish)).Error().To(MatchError(ContainSubstring("not offered")))
	})

	It("asks who does not say who they are, or cannot prove their device, to sign in", func() {
		Expect(client("nobody").Roles(ctx)).Error().To(And(MatchError(api.ErrSignIn), MatchError(Not(ContainSubstring("unknown or has expired")))))
		Expect(log[0].Reason).To(ContainSubstring("unknown or has expired"), "the log says why")
		without := client("ada")
		without.Key = nil
		Expect(without.Roles(ctx)).Error().To(And(MatchError(api.ErrSignIn), MatchError(ContainSubstring("proof of its device"))))
		status, _ := send(httptest.NewRequest(http.MethodGet, address+"/access/roles", nil))
		Expect(status).To(Equal(http.StatusUnauthorized))
	})

	It("accepts a token only from the device that signed in", func() {
		thief := client("ada")
		_ = client("ada") // signs in after, on another device
		Expect(thief.Roles(ctx)).Error().To(And(MatchError(api.ErrSignIn), MatchError(ContainSubstring("another device"))))
		ada := client("ada")
		signedIn["ada"] = ""
		Expect(ada.Roles(ctx)).Error().To(MatchError(ContainSubstring("another device")), "a token that names no device")
	})

	DescribeTable("checks the device on every route", func(ask func(*api.Client) error) {
		ada := client("ada")
		for _, device := range []string{"", "another"} {
			signedIn["ada"] = device
			Expect(ask(ada)).To(And(MatchError(api.ErrSignIn), MatchError(ContainSubstring("another device"))))
		}
	},
		Entry("roles", func(c *api.Client) error { _, err := c.Roles(context.Background()); return err }),
		Entry("grants", func(c *api.Client) error { _, err := c.Grants(context.Background()); return err }),
		Entry("one grant", func(c *api.Client) error { _, err := c.Grant(context.Background(), "x"); return err }),
		Entry("request", func(c *api.Client) error { _, err := c.Request(context.Background(), wish); return err }),
		Entry("credential", func(c *api.Client) error { _, err := c.Credential(context.Background(), "x"); return err }),
		Entry("revoke", func(c *api.Client) error { return c.Revoke(context.Background(), "x") }),
	)

	It("accepts a proof once, and for its own request alone", func() {
		_, err := client("ada").Grants(ctx)
		Expect(err).NotTo(HaveOccurred())
		taken := network.last
		status, body := send(taken.Clone(ctx))
		Expect(status).To(Equal(http.StatusUnauthorized))
		Expect(body).To(ContainSubstring("has been used"))
		other := httptest.NewRequest(http.MethodGet, address+"/access/roles", nil)
		other.Header = taken.Header.Clone()
		status, body = send(other)
		Expect(status).To(Equal(http.StatusUnauthorized))
		Expect(body).To(ContainSubstring("another request"))
	})

	It("needs no device of a workload", func() {
		job := client("job")
		job.Key = nil
		Expect(job.Roles(ctx)).To(ConsistOf(HaveField("Role", "models")))
		Expect(job.Request(ctx, api.Wish{Policy: "ci", Role: "models", Minutes: 10})).To(HaveField("State", broker.Approved))
	})

	DescribeTable("refuses a request that is malformed", func(kind, body, why string) {
		r := httptest.NewRequest(http.MethodPost, address+"/access/grants", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer job")
		r.Header.Set("Content-Type", kind)
		status, answer := send(r)
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(answer).To(ContainSubstring(why))
	},
		Entry("as a form", "text/plain", `{}`, "must be JSON"),
		Entry("with a field there is not", "application/json", `{"device":"x","minutes":1}`, "not a wish"),
		Entry("without a duration", "application/json", `{"policy":"ci","role":"models"}`, "how many minutes"),
		Entry("with one that overflows", "application/json", `{"policy":"ci","role":"models","minutes":307445734561825861}`, "how many minutes"),
		Entry("that is too long", "application/json", strings.Repeat(" ", 17<<10), "too long"),
	)

	It("keeps the cause of a failure to its log", func() {
		failing = errors.New("secret detail")
		Expect(client("ada").Roles(ctx)).Error().To(MatchError(And(ContainSubstring("the broker failed"), Not(ContainSubstring("secret detail")))))
		Expect(log).To(ConsistOf(MatchFields(IgnoreExtras, Fields{"Status": Equal(500), "Reason": ContainSubstring("secret detail")})))
	})

	Describe("the credential of a grant", func() {
		install := wish
		install.Access = access.Install
		used := func() (names []string) {
			GinkgoHelper()
			rows, err := database.Query("SELECT event FROM access_events ORDER BY id")
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var name string
				Expect(rows.Scan(&name)).To(Succeed())
				names = append(names, name)
			}
			return names
		}

		It("starts to use the grant, and then renews it", func() {
			ada := client("ada")
			grant, err := ada.Request(ctx, install)
			Expect(err).NotTo(HaveOccurred())
			for range 2 {
				Expect(ada.Credential(ctx, grant.ID)).To(Equal(api.Credential{Role: "ada", Kubernetes: &api.Kubernetes{Token: "t"}}))
			}
			Expect(used()).To(Equal([]string{"requested", "redeemed", "renewed"}))
			Expect(leases).To(HaveEach(And(HaveField("Target.Kubernetes.Cluster", "staging"), HaveField("Until", BeTemporally("~", time.Now().Add(15*time.Minute), 5*time.Second)))))
			Expect(ada.Revoke(ctx, grant.ID)).To(Succeed())
			Expect(ada.Credential(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("revoked")))
			Expect(leases).To(HaveLen(2))
		})

		It("stays with a proxy where the grant is for one", func() {
			ada := client("ada")
			grant, err := ada.Request(ctx, wish)
			Expect(err).NotTo(HaveOccurred())
			Expect(ada.Credential(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("access install")))
			Expect(used()).To(Equal([]string{"requested"}))
			Expect(leases).To(BeEmpty())
		})

		It("is for nobody else, nor for another device", func() {
			grant, err := client("ada").Request(ctx, install)
			Expect(err).NotTo(HaveOccurred())
			Expect(client("alan").Credential(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("no such grant")))
			Expect(client("ada").Credential(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("another device")))
			Expect(leases).To(BeEmpty())
		})

		It("can be asked for again where none was made", func() {
			ada := client("ada")
			grant, err := ada.Request(ctx, install)
			Expect(err).NotTo(HaveOccurred())
			works := deliver
			deliver = func(*identity.Caller) (*api.Credential, error) { return nil, errors.New("AccessDenied") }
			Expect(ada.Credential(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("there is no credential: AccessDenied")))
			Expect(log[len(log)-1]).To(And(HaveField("Status", http.StatusBadGateway), HaveField("Reason", ContainSubstring("AccessDenied"))))
			deliver = works
			Expect(ada.Credential(ctx, grant.ID)).Error().NotTo(HaveOccurred())
		})

		It("goes to a command that another was faster than", func() {
			ada := client("ada")
			grant, err := ada.Request(ctx, install)
			Expect(err).NotTo(HaveOccurred())
			meanwhile = func() { Expect(ada.Credential(ctx, grant.ID)).Error().NotTo(HaveOccurred()) }
			Expect(ada.Credential(ctx, grant.ID)).Error().NotTo(HaveOccurred())
			Expect(meanwhile).To(BeNil())
			Expect(used()).To(Equal([]string{"requested", "redeemed", "renewed"}))
		})
	})

	It("does not start half set up", func() {
		Expect(api.New(api.Options{})).Error().To(HaveOccurred())
	})
})
