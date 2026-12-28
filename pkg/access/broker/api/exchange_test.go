package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

const exchangeable = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: ci}
spec:
  callers: workloads
  principals: [{provider: github, subject: "repo:acme/app:*"}]
  roles:
    - {name: models, openai: {credential: a, models: [b]}, approval: auto, access: [remote-proxy]}
    - {name: brief, openai: {credential: a, models: [b]}, approval: auto, maxDuration: 5m, access: [remote-proxy]}
    - {name: cluster, kubernetes: {cluster: staging, clusterRole: view}, approval: auto, access: [install]}
    - {name: ruled, openai: {credential: a, models: [b]}, approval: auto, access: [remote-proxy], policy: '@id("never") forbid (principal, action == Action::"access:request", resource);'}
`

var _ = Describe("exchanging a workload's token", func() {
	var (
		handler http.Handler
		log     []api.Entry
		leases  []broker.Lease
		unknown error
		grants  *broker.Broker
	)
	callers := map[string]*identity.Caller{
		"job":   {Provider: "github", Subject: "repo:acme/app:ref"},
		"other": {Provider: "github", Subject: "repo:acme/other:ref"},
		"ada":   {Provider: "google", Subject: "ada", Client: "cli"},
	}

	BeforeEach(func() {
		database, err := sql.Open("sqlite", "file:"+filepath.Join(GinkgoT().TempDir(), "db")+"?_pragma=busy_timeout(5000)")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(broker.Schema)
		Expect(err).NotTo(HaveOccurred())
		log, leases, unknown = nil, nil, nil
		policy, err := access.Decode([]byte(exchangeable))
		Expect(err).NotTo(HaveOccurred())
		grants, err = broker.New(broker.Options{
			Database: database, Opens: func(role *access.Role) []credential.Access { return slices.Clone(role.Access) },
			Administers: func(context.Context, *identity.Caller) (bool, error) { return false, nil },
			Policies:    func(context.Context) ([]access.AccessPolicy, error) { return []access.AccessPolicy{*policy}, nil },
		})
		Expect(err).NotTo(HaveOccurred())
		handler, err = api.New(api.Options{
			Broker: grants, Address: address, Challenge: "x", Log: func(entry api.Entry) { log = append(log, entry) },
			Deliver: func(_ context.Context, _ *identity.Caller, lease *broker.Lease) (*credential.Issued, error) {
				leases = append(leases, *lease)
				return &credential.Issued{Role: lease.Role.Name, Type: "openai", Expires: lease.Until, Data: []byte(`{"address":"https://gateway.example.com/models","token":"pass"}`)}, nil
			},
			Verify: func(_ context.Context, token string) (*identity.Caller, string, error) {
				if caller := callers[token]; caller != nil && unknown == nil {
					return caller, "", nil
				}
				return nil, "", errors.Join(unknown, errors.New("it has expired"))
			},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	exchange := func(change func(url.Values)) (int, map[string]any) {
		GinkgoHelper()
		form := url.Values{"grant_type": {oauth.GrantTypeExchange}, "subject_token": {"job"}, "subject_token_type": {oauth.TokenTypeJWT}, "audience": {"models"}}
		if change != nil {
			change(form)
		}
		r := httptest.NewRequest(http.MethodPost, address+"/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		answer := map[string]any{}
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return recorder.Code, answer
	}
	set := func(name string, values ...string) func(url.Values) {
		return func(form url.Values) { form[name] = values }
	}

	It("gives a token for the role on the gateway, which ends with its grant", func() {
		status, answer := exchange(nil)
		Expect(status).To(Equal(http.StatusOK))
		Expect(answer).To(MatchAllKeys(Keys{
			"access_token": Equal("pass"), "token_type": Equal("Bearer"), "issued_token_type": Equal(oauth.TokenTypeAccessToken), "expires_in": BeNumerically("~", 900, 2),
		}))
		Expect(leases).To(ConsistOf(HaveField("Grant.Access", credential.RemoteProxy)))
		Expect(grants.Held(context.Background(), callers["job"])).To(ConsistOf(HaveField("Ends", BeTemporally("~", time.Now().Add(15*time.Minute), 3*time.Second))))
		Expect(log).To(ConsistOf(MatchFields(IgnoreExtras, Fields{"Event": Equal("exchange"), "Issuer": Equal("github"), "Sub": Equal("repo:acme/app:ref"), "Status": Equal(200)})))
	})

	It("lasts no longer than the role allows", func() {
		_, answer := exchange(set("audience", "brief"))
		Expect(answer).To(HaveKeyWithValue("expires_in", BeNumerically("~", 300, 2)))
	})

	DescribeTable("refuses", func(change func(url.Values), code, why string) {
		status, answer := exchange(change)
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(answer).To(MatchAllKeys(Keys{"error": Equal(code), "error_description": ContainSubstring(why)}))
		Expect(leases).To(BeEmpty())
		Expect(log).To(ConsistOf(HaveField("Status", http.StatusBadRequest)))
	},
		Entry("a token that is not accepted", set("subject_token", "stale"), "invalid_request", "not accepted"),
		Entry("no token", set("subject_token", ""), "invalid_request", "subject_token is missing"),
		Entry("another type of token", set("subject_token_type", oauth.TokenTypeAccessToken), "invalid_request", "subject_token_type"),
		Entry("a person", set("subject_token", "ada"), "invalid_request", "sign in"),
		Entry("a workload that no policy names", set("subject_token", "other"), "invalid_target", "no such role"),
		Entry("a role that there is not", set("audience", "admin"), "invalid_target", "no such role"),
		Entry("no role", set("audience", ""), "invalid_request", "name of the role"),
		Entry("two roles", set("audience", "models", "brief"), "invalid_request", "more than once"),
		Entry("a role that gives its credential away", set("audience", "cluster"), "invalid_target", "access gateway"),
		Entry("what the rules forbid", set("audience", "ruled"), "invalid_target", "never"),
		Entry("a scope, which it would not limit", set("scope", "read"), "invalid_request", "scope"),
		Entry("another token to be made", set("requested_token_type", oauth.TokenTypeJWT), "invalid_request", "requested_token_type"),
	)

	It("says that it cannot check a token now, and not that the token is bad", func() {
		unknown = api.ErrUnavailable
		status, answer := exchange(nil)
		Expect(status).To(Equal(http.StatusServiceUnavailable))
		Expect(answer).To(HaveKeyWithValue("error", "temporarily_unavailable"))
	})
})
