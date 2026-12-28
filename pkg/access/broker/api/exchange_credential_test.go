package api_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

// Validate refuses the last role. A broker that has it all the same must not open it.
const pods = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: pods}
spec:
  callers: workloads
  principals: [{provider: cluster, subject: "system:serviceaccount:ai:gateway"}]
  roles:
    - {name: orders, oidc: {audience: "https://orders.example.com"}, approval: auto, access: [install]}
    - {name: buckets, aws: {role: "arn:aws:iam::123456789012:role/reader", region: eu-west-1}, approval: auto, access: [install]}
    - {name: models, openai: {credential: a, models: [b]}, approval: auto, access: [remote-proxy]}
    - {name: guarded, oidc: {audience: "https://guarded.example.com"}, approval: self, maxDuration: 1h, access: [install]}
`

var _ = Describe("the exchange of a workload's token", func() {
	var (
		now      time.Time
		exchange *api.Exchange
		log      []api.Entry
		grants   func() int
		made     credential.Issued
		failing  error
	)
	pod := &identity.Caller{Provider: "cluster", Subject: "system:serviceaccount:ai:gateway"}

	BeforeEach(func() {
		now, log, failing = time.Unix(1_800_000_000, 0), nil, nil
		made = credential.Issued{Role: "orders", Type: "oidc", Expires: now.Add(15*time.Minute - time.Millisecond), Data: []byte(`{"token":"the-credential"}`)}
		database, err := sql.Open("sqlite", "file:"+filepath.Join(GinkgoT().TempDir(), "db"))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(broker.Schema)
		Expect(err).NotTo(HaveOccurred())
		grants = func() (rows int) {
			GinkgoHelper()
			Expect(database.QueryRow(`SELECT count(*) FROM access_grants`).Scan(&rows)).To(Succeed())
			return rows
		}
		b, err := broker.New(broker.Options{
			Database: database, Now: func() time.Time { return now }, Opens: func(role *access.Role) []credential.Access { return role.Access },
			Administers: func(context.Context, *identity.Caller) (bool, error) { return false, nil },
			Policies: func(context.Context) ([]access.AccessPolicy, error) {
				policy, err := access.Decode([]byte(pods))
				if err != nil {
					return nil, err
				}
				return []access.AccessPolicy{*policy}, nil
			},
		})
		Expect(err).NotTo(HaveOccurred())
		exchange = &api.Exchange{
			Broker: b, Log: func(entry api.Entry) { log = append(log, entry) },
			Workload: func(_ context.Context, token string) (*identity.Caller, error) {
				switch token {
				case "the.pod.token":
					return pod, nil
				case "a.person.token":
					return &identity.Caller{Provider: "google", Subject: "ada", Client: "cli"}, nil
				case "the.unknown.token":
					return nil, api.Unavailable(errors.New("dial tcp 10.1.2.3:443: refused"))
				}
				return nil, errors.New("token has invalid audience")
			},
			Deliver: func(context.Context, *identity.Caller, *broker.Lease) (*credential.Issued, error) {
				return &made, failing
			},
		}
	})

	// form is all that commons-db's valueFrom.oidc sends.
	form := func(changes ...string) url.Values {
		form := url.Values{"grant_type": {oauth.GrantTypeExchange}, "audience": {"role:orders"}, "subject_token": {"the.pod.token"}, "subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"}}
		for i := 0; i < len(changes); i += 2 {
			form.Set(changes[i], changes[i+1])
		}
		return form
	}
	send := func(form url.Values, headers ...string) (int, string) {
		GinkgoHelper()
		r := httptest.NewRequest(http.MethodPost, address+"/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		Expect(r.ParseForm()).To(Succeed())
		w := httptest.NewRecorder()
		exchange.ServeHTTP(w, r)
		body, err := io.ReadAll(w.Body)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.Header().Get("Content-Type")).To(Equal("application/json"))
		return w.Code, string(body)
	}

	It("gives the credential of the role, with when it ends, and has the grant in its log", func() {
		for _, changes := range [][]string{nil, {"requested_token_type", oauth.TokenTypeAccessToken}, {"client_id", "anything", "scope", "", "something", "else"}} {
			status, body := send(form(changes...))
			Expect(status).To(Equal(200), body)
			Expect(body).To(MatchJSON(`{"access_token":"the-credential","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","token_type":"Bearer","expires_in":899}`))
		}
		Expect(grants()).To(Equal(1))
		held, err := exchange.Broker.Held(context.Background(), pod)
		Expect(err).NotTo(HaveOccurred())
		Expect(log).To(HaveEach(Equal(api.Entry{Event: "exchange", Issuer: "cluster", Sub: pod.Subject, Method: "POST", Path: "/token", Status: 200, Role: "orders", Grant: held[0].ID})))
	})

	DescribeTable("refuses in OAuth's form, without a grant", func(form url.Values, headers []string, want string) {
		status, body := send(form, headers...)
		Expect(status).To(Equal(http.StatusBadRequest), body)
		Expect(body).To(MatchJSON(want))
		Expect(body).NotTo(ContainSubstring(".token"))
		Expect(grants()).To(BeZero())
		Expect(log).To(ConsistOf(HaveField("Status", http.StatusBadRequest)))
	},
		Entry("a token for another audience", form("subject_token", "another.audience.token"), nil,
			`{"error":"invalid_request","error_description":"the subject_token is not one of a workload that this broker trusts, for this broker"}`),
		Entry("a person's", form("subject_token", "a.person.token"), nil,
			`{"error":"invalid_request","error_description":"the subject_token is a person's, and only a workload's can be exchanged"}`),
		Entry("no token", form("subject_token", ""), nil,
			`{"error":"invalid_request","error_description":"send the workload's token as subject_token, with the subject_token_type urn:ietf:params:oauth:token-type:jwt"}`),
		Entry("a token of another type", form("subject_token_type", "urn:ietf:params:oauth:token-type:saml2"), nil,
			`{"error":"invalid_request","error_description":"send the workload's token as subject_token, with the subject_token_type urn:ietf:params:oauth:token-type:jwt"}`),
		Entry("an audience that is no role", form("audience", "https://orders.example.com"), nil,
			`{"error":"invalid_target","error_description":"audience must be role: and the name of a role, such as role:orders-api"}`),
		Entry("a role that is not theirs", form("audience", "role:admin"), nil,
			`{"error":"invalid_target","error_description":"refused: role 'admin' is not offered to them"}`),
		Entry("a role of a name that would break the answer", form("audience", "role:a\"\n\\é"), nil,
			`{"error":"invalid_target","error_description":"refused: role 'a'''n'' ' is not offered to them"}`),
		Entry("a role that somebody has to agree to", form("audience", "role:guarded"), nil,
			`{"error":"invalid_target","error_description":"refused: role guarded needs somebody to agree, whom a token exchange cannot wait for"}`),
		Entry("a pass for the gateway", form("audience", "role:models"), nil,
			`{"error":"invalid_target","error_description":"refused: role models gives no credential away: a token exchange needs one with access install"}`),
		Entry("AWS, whose credential is three values", form("audience", "role:buckets"), nil,
			`{"error":"invalid_target","error_description":"refused: the credential of role buckets is not one token, as those of AWS are not: ask for it at /access in place of an exchange"}`),
		Entry("somebody else who acts", form("actor_token", "x"), nil,
			`{"error":"invalid_request","error_description":"actor_token is not supported: the role alone says what the token is for, and who has it is the subject_token's"}`),
		Entry("narrower scopes, which it would not have", form("scope", "read"), nil,
			`{"error":"invalid_request","error_description":"scope is not supported: the role alone says what the token is for, and who has it is the subject_token's"}`),
		Entry("another resource", form("resource", "https://orders.example.com"), nil,
			`{"error":"invalid_request","error_description":"resource is not supported: the role alone says what the token is for, and who has it is the subject_token's"}`),
		Entry("another kind of token", form("requested_token_type", "urn:ietf:params:oauth:token-type:jwt"), nil,
			`{"error":"invalid_request","error_description":"requested_token_type must be left out, or be urn:ietf:params:oauth:token-type:access_token"}`),
		Entry("the secret of a client", form("client_id", "c", "client_secret", "s"), nil,
			`{"error":"invalid_client","error_description":"an exchange has no client that proves itself: send the subject_token alone"}`),
		Entry("a client in the header", form(), []string{"Authorization", "Basic Yzpz"},
			`{"error":"invalid_client","error_description":"an exchange has no client that proves itself: send the subject_token alone"}`),
		Entry("a key to bind the token to", form(), []string{"DPoP", "x"},
			`{"error":"invalid_client","error_description":"an exchange has no client that proves itself: send the subject_token alone"}`),
	)

	It("does not say that a token is bad, nor where its issuer is, when it cannot find out", func() {
		status, body := send(form("subject_token", "the.unknown.token"))
		Expect(status).To(Equal(http.StatusServiceUnavailable))
		Expect(body).To(MatchJSON(`{"error":"temporarily_unavailable","error_description":"the broker cannot check the token now: try again"}`))
		Expect(log).To(ConsistOf(HaveField("Reason", ContainSubstring("10.1.2.3"))))
	})

	It("keeps why there is no credential to its log, and uses the same grant the next time", func() {
		failing = errors.New("AccessDenied: arn:aws:iam::123456789012")
		status, body := send(form())
		Expect(status).To(Equal(http.StatusBadGateway))
		Expect(body).To(MatchJSON(`{"error":"server_error","error_description":"there is no credential for the role now; the log of the broker says why"}`))
		Expect(log).To(ConsistOf(HaveField("Reason", ContainSubstring("AccessDenied"))))
		failing = nil
		status, _ = send(form())
		Expect(status).To(Equal(200))
		Expect(grants()).To(Equal(1))
	})

	DescribeTable("gives no credential that it could not say the truth about", func(change func()) {
		change()
		status, body := send(form())
		Expect(status).To(Equal(http.StatusInternalServerError))
		Expect(body).To(MatchJSON(`{"error":"server_error","error_description":"the broker failed; see its log"}`))
	},
		Entry("since it is over", func() { made.Expires = now.Add(time.Millisecond) }),
		Entry("since it has none", func() { made.Data = []byte(`{}`) }),
		Entry("since it is of a type that has several values", func() {
			made.Type, made.Data = "aws", []byte(`{"token":"x"}`)
		}),
	)
})
