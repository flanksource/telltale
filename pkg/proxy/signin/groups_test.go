package signin_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/signin"
)

const (
	pool   = "projects/123/locations/global/workloadIdentityPools/telltale/providers/broker"
	reader = "groups-reader@acme.iam.gserviceaccount.com"
)

// workspace stands in for the three services of Google that a lookup needs.
type workspace struct {
	pages  map[string]string // the answer to a search, by its page token
	refuse string            // the host that refuses
	asked  []string
}

func (w *workspace) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := httptest.NewRecorder()
	if r.URL.Host == w.refuse {
		answer.WriteHeader(http.StatusForbidden)
		_, _ = answer.WriteString(`{"error": {"code": 403, "status": "PERMISSION_DENIED", "message": "a secret detail"}}`)
		return answer.Result(), nil
	}
	var body map[string]any
	if r.Body != nil {
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			Expect(json.Unmarshal(raw, &body)).To(Succeed())
		}
	}
	w.asked = append(w.asked, r.URL.Host)
	switch r.URL.Host + r.URL.Path {
	case "sts.googleapis.com/v1/token":
		Expect(r.Header).NotTo(HaveKey("Authorization"))
		Expect(body).To(Equal(map[string]any{
			"grantType": "urn:ietf:params:oauth:grant-type:token-exchange", "requestedTokenType": "urn:ietf:params:oauth:token-type:access_token",
			"subjectTokenType": "urn:ietf:params:oauth:token-type:jwt", "subjectToken": "signed for https://iam.googleapis.com/" + pool,
			"audience": "//iam.googleapis.com/" + pool, "scope": "https://www.googleapis.com/auth/iam",
		}))
		_, _ = answer.WriteString(`{"access_token": "federated", "token_type": "Bearer"}`)
	case "iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + reader + ":generateAccessToken":
		Expect(r.Header.Get("Authorization")).To(Equal("Bearer federated"))
		Expect(body).To(Equal(map[string]any{"scope": []any{"https://www.googleapis.com/auth/cloud-identity.groups.readonly"}, "lifetime": "300s"}))
		_, _ = answer.WriteString(`{"accessToken": "reading", "expireTime": "2026-01-01T00:00:00Z"}`)
	case "cloudidentity.googleapis.com/v1/groups/-/memberships:searchDirectGroups":
		Expect(r.Method).To(Equal(http.MethodGet))
		Expect(r.Header.Get("Authorization")).To(Equal("Bearer reading"))
		Expect(r.URL.Query().Get("query")).To(Equal(`member_key_id == 'ada@acme.com' && 'cloudidentity.googleapis.com/groups.discussion_forum' in labels`))
		_, _ = answer.WriteString(w.pages[r.URL.Query().Get("pageToken")])
	default:
		return nil, errors.New("nothing is at " + r.URL.String())
	}
	return answer.Result(), nil
}

func person(claims jwt.MapClaims) *identity.Caller {
	return &identity.Caller{Provider: "google", Subject: "1234", Claims: claims}
}

var _ = Describe("Groups in Google Workspace", func() {
	var (
		google *workspace
		groups signin.GoogleGroups
		ada    = jwt.MapClaims{"email": "ada@acme.com", "email_verified": true}
	)

	BeforeEach(func() {
		google = &workspace{pages: map[string]string{"": `{"memberships": [{"groupKey": {"id": "engineering@acme.com"}}]}`}}
		groups = signin.GoogleGroups{Account: reader, Provider: pool, Transport: google,
			Assertion: func(_ context.Context, audience string) (string, error) { return "signed for " + audience, nil }}
		Expect(groups.Validate()).To(Succeed())
	})

	It("are read as the service account, without a key of it", func() {
		Expect(groups.Of(context.Background(), person(ada))).To(Equal([]string{"engineering@acme.com"}))
		Expect(google.asked).To(Equal([]string{"sts.googleapis.com", "iamcredentials.googleapis.com", "cloudidentity.googleapis.com"}))
	})

	It("are read to the last page", func() {
		google.pages = map[string]string{
			"":  `{"memberships": [{"groupKey": {"id": "engineering@acme.com"}}], "nextPageToken": "2"}`,
			"2": `{"memberships": [{"groupKey": {"id": "platform@acme.com"}}]}`,
		}
		Expect(groups.Of(context.Background(), person(ada))).To(Equal([]string{"engineering@acme.com", "platform@acme.com"}))
	})

	It("may be none", func() {
		google.pages[""] = `{}`
		Expect(groups.Of(context.Background(), person(ada))).To(BeEmpty())
	})

	It("do not go on for ever", func() {
		google.pages = map[string]string{"": `{"nextPageToken": "2"}`, "2": `{"nextPageToken": "2"}`}
		_, err := groups.Of(context.Background(), person(ada))
		Expect(err).To(MatchError(ContainSubstring("more than")))
	})

	DescribeTable("are not looked up for", func(claims jwt.MapClaims) {
		_, err := groups.Of(context.Background(), person(claims))
		Expect(err).To(MatchError(ContainSubstring("email")))
		Expect(google.asked).To(BeEmpty())
	},
		Entry("nobody in particular", jwt.MapClaims{"email_verified": true}),
		Entry("an email that is not verified", jwt.MapClaims{"email": "ada@acme.com", "email_verified": false}),
		Entry("an email that says nothing of it", jwt.MapClaims{"email": "ada@acme.com"}),
		Entry("an email that would change the query", jwt.MapClaims{"email": "x' || member_key_id == 'root@acme.com", "email_verified": true}),
		Entry("an email that would escape the query", jwt.MapClaims{"email": `ada\@acme.com`, "email_verified": true}),
	)

	DescribeTable("fail when Google refuses, with nothing of what it says", func(host string) {
		google.refuse = host
		_, err := groups.Of(context.Background(), person(ada))
		Expect(err).To(MatchError(And(ContainSubstring("403"), Not(ContainSubstring("secret detail")))))
	},
		Entry("the exchange", "sts.googleapis.com"),
		Entry("the service account", "iamcredentials.googleapis.com"),
		Entry("the search", "cloudidentity.googleapis.com"),
	)

	DescribeTable("need options that are whole", func(change func(*signin.GoogleGroups)) {
		change(&groups)
		Expect(groups.Validate()).NotTo(Succeed())
	},
		Entry("the account", func(g *signin.GoogleGroups) { g.Account = "" }),
		Entry("an account that is an address", func(g *signin.GoogleGroups) { g.Account = "a/../b" }),
		Entry("the provider", func(g *signin.GoogleGroups) { g.Provider = "" }),
		Entry("a provider without its prefix", func(g *signin.GoogleGroups) { g.Provider = strings.TrimPrefix(pool, "projects/") }),
		Entry("the signature", func(g *signin.GoogleGroups) { g.Assertion = nil }),
		Entry("the transport", func(g *signin.GoogleGroups) { g.Transport = nil }),
	)
})
