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
	"slices"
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
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/signin"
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
		unknown  error // why a token cannot be checked
		admins   map[string]bool
		edited   string            // what the policies have now
		signedIn map[string]string // the device of each token
		leases   []broker.Lease
		// meanwhile happens once, as the policies are read.
		meanwhile func()
		deliver   func(*identity.Caller) (*credential.Issued, error)
	)
	callers := map[string]*identity.Caller{
		"ada":  {Provider: "google", Subject: "ada", Client: "cli", Claims: jwt.MapClaims{"email": "ada@example.com", "groups": []any{"engineering"}}},
		"alan": {Provider: "google", Subject: "alan", Client: "cli", Claims: jwt.MapClaims{"groups": []any{"engineering"}}},
		"root": {Provider: "google", Subject: "root", Client: "cli", Claims: jwt.MapClaims{}},
		"eve":  {Provider: "google", Subject: "eve", Client: "cli", Claims: jwt.MapClaims{}},
		"job":  {Provider: "github", Subject: "repo:acme/app:ref"},
	}

	BeforeEach(func() {
		var err error
		database, err = sql.Open("sqlite", "file:"+filepath.Join(GinkgoT().TempDir(), "db")+"?_pragma=busy_timeout(5000)")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(broker.Schema + signin.Schema)
		Expect(err).NotTo(HaveOccurred())
		unknown, admins, edited = nil, map[string]bool{"root": true}, people
		log, failing, signedIn, leases, meanwhile = nil, nil, map[string]string{}, nil, nil
		deliver = func(by *identity.Caller) (*credential.Issued, error) {
			return &credential.Issued{Role: by.Subject, Type: "kubernetes", Data: []byte(`{"token":"t"}`)}, nil
		}
		grants, err := broker.New(broker.Options{
			Database: database, Opens: func(role *access.Role) []credential.Access {
				return slices.DeleteFunc(slices.Clone(role.Access), credential.Access.Proxied)
			}, Administers: func(_ context.Context, caller *identity.Caller) (bool, error) { return admins[caller.Subject], nil },
			Policies: func(context.Context) (policies []access.AccessPolicy, err error) {
				if happens := meanwhile; happens != nil {
					meanwhile = nil
					happens()
				}
				for _, document := range []string{edited, jobs} {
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
			Deliver: func(_ context.Context, by *identity.Caller, lease *broker.Lease) (*credential.Issued, error) {
				leases = append(leases, *lease)
				return deliver(by)
			},
			Verify: func(_ context.Context, token string) (*identity.Caller, string, error) {
				if unknown != nil {
					return nil, "", unknown
				}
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
		Expect(grant).To(MatchFields(IgnoreExtras, Fields{"State": Equal(broker.Approved), "Minutes": BeEquivalentTo(30), "Access": Equal(credential.LocalProxy), "Ends": BeTemporally("~", time.Now().Add(30*time.Minute), 5*time.Second)}))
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
		Entry("everybody's grants", func(c *api.Client) error { _, err := c.Everybodys(context.Background(), broker.Whose{}); return err }),
		Entry("revoke all", func(c *api.Client) error {
			_, err := c.RevokeAll(context.Background(), broker.Whose{Person: "ada"})
			return err
		}),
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

	It("answers 503 and lets nobody in where it cannot find out who asks", func() {
		ada := client("ada")
		unknown = api.Unavailable(errors.New("Google is away"))
		_, err := ada.Roles(ctx)
		Expect(err).To(And(MatchError(api.ErrUnavailable), Not(MatchError(api.ErrSignIn)), MatchError(Not(ContainSubstring("Google")))))
		Expect(log[0]).To(And(HaveField("Status", http.StatusServiceUnavailable), HaveField("Reason", ContainSubstring("Google is away"))))
		unknown = nil
		_, err = database.Exec(`DROP TABLE access_proofs`)
		Expect(err).NotTo(HaveOccurred())
		Expect(ada.Roles(ctx)).Error().To(MatchError(api.ErrUnavailable))
		Expect(log[1].Status).To(Equal(http.StatusServiceUnavailable))
	})

	It("says of each grant whether this device can use it, and whether its role changed", func() {
		first := client("ada")
		grant, err := first.Request(ctx, wish)
		Expect(err).NotTo(HaveOccurred())
		Expect(grant).To(And(HaveField("ThisDevice", true), HaveField("Changed", false)))
		second := client("ada")
		Expect(second.Grants(ctx)).To(ConsistOf(And(HaveField("ThisDevice", false), HaveField("Changed", false))))
		edited = strings.Replace(people, "clusterRole: view", "clusterRole: edit", 1)
		Expect(second.Grant(ctx, grant.ID)).To(And(HaveField("ThisDevice", false), HaveField("Changed", true)))
	})

	It("lets an administrator see and end what others have, and nobody else", func() {
		ada, root := client("ada"), client("root")
		grant, err := ada.Request(ctx, wish)
		Expect(err).NotTo(HaveOccurred())
		device, err := proof.Device(&ada.Key.PublicKey)
		Expect(err).NotTo(HaveOccurred())
		_, err = database.Exec(`INSERT INTO grants VALUES ('s', 'google', 'ada', '{}', 'cli', 'access', 1, 1, 9999999999)`)
		Expect(err).NotTo(HaveOccurred())

		everybodys := []broker.Whose{{}, {Person: "ada@example.com"}, {Device: device}, {Person: "ada", Device: device}}
		for _, whose := range everybodys {
			Expect(ada.Everybodys(ctx, whose)).Error().To(MatchError(ContainSubstring("only an administrator")))
			Expect(root.Everybodys(ctx, whose)).To(ConsistOf(MatchFields(IgnoreExtras, Fields{
				"ID": Equal(grant.ID), "Person": Equal("ada@example.com"), "Subject": Equal("ada"), "Device": Equal(device), "Role": Equal("logs"), "State": Equal(broker.Approved)})))
		}
		Expect(root.Everybodys(ctx, broker.Whose{Person: "alan"})).To(BeEmpty())
		Expect(ada.RevokeAll(ctx, everybodys[1])).Error().To(MatchError(ContainSubstring("only an administrator")))
		Expect(ada.Grants(ctx)).To(HaveLen(1))
		Expect(root.RevokeAll(ctx, broker.Whose{})).Error().To(MatchError(ContainSubstring("say whose")))

		Expect(root.RevokeAll(ctx, broker.Whose{Person: "ada"})).To(And(HaveField("SignIns", BeEquivalentTo(1)), HaveField("Grants", ConsistOf(HaveField("ID", grant.ID)))))
		Expect(ada.Grants(ctx)).To(BeEmpty())
		another, err := ada.Request(ctx, wish)
		Expect(err).NotTo(HaveOccurred())
		Expect(root.Revoke(ctx, another.ID)).To(Succeed())
		Expect(ada.Grants(ctx)).To(BeEmpty())
	})

	It("does not take a misspelled question for one about everybody", func() {
		root := client("root")
		_, err := root.Everybodys(ctx, broker.Whose{})
		Expect(err).NotTo(HaveOccurred())
		for _, query := range []string{"persn=ada", "person=", "person=ada&person=alan"} {
			token := "root"
			made, err := proof.New(root.Key, proof.Request{Method: http.MethodGet, URL: address + "/access/admin/grants", Token: token}, time.Now())
			Expect(err).NotTo(HaveOccurred())
			r := httptest.NewRequest(http.MethodGet, address+"/access/admin/grants?"+query, nil)
			r.Header.Set("Authorization", "DPoP "+token)
			r.Header.Set("DPoP", made)
			status, _ := send(r)
			Expect(status).To(Equal(http.StatusBadRequest), query)
		}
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
		install.Access = credential.Install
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
				Expect(ada.Credential(ctx, grant.ID)).To(Equal(credential.Issued{Role: "ada", Type: "kubernetes", Data: []byte(`{"token":"t"}`)}))
			}
			Expect(used()).To(Equal([]string{"requested", "redeemed", "renewed"}))
			Expect(leases).To(HaveEach(And(HaveField("Role.Kubernetes.Cluster", "staging"), HaveField("Until", BeTemporally("~", time.Now().Add(15*time.Minute), 5*time.Second)))))
			Expect(ada.Revoke(ctx, grant.ID)).To(Succeed())
			Expect(ada.Credential(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("revoked")))
			Expect(leases).To(HaveLen(2))
		})

		It("stays with a proxy where the grant is for one", func() {
			ada := client("ada")
			grant, err := ada.Request(ctx, wish)
			Expect(err).NotTo(HaveOccurred())
			Expect(ada.Credential(ctx, grant.ID)).Error().To(MatchError(ContainSubstring("nothing to use the grant with")))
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
			deliver = func(*identity.Caller) (*credential.Issued, error) { return nil, errors.New("AccessDenied") }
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
