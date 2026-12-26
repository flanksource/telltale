package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/rpc"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	_ "modernc.org/sqlite"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/access/session"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

const accessBroker = "https://broker.example.com"

const accessRoles = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: %s}
spec:
  principals: [{provider: google, claims: {groups: engineering}}]
  roles:
    - {name: %s, kubernetes: {cluster: staging, clusterRole: view}, approval: self, maxDuration: 1h, access: [local-proxy, install]}
    - {name: %s, kubernetes: {cluster: staging, clusterRole: cluster-admin}, privileged: true, approval: two-man, approvers: [{claims: {groups: platform}}], maxDuration: 1h, access: [local-proxy]}
`

// brokerWire is a broker on a database, with a sign-in that takes everybody for Ada.
type brokerWire struct {
	api    http.Handler
	device string
}

func (b *brokerWire) RoundTrip(r *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	if r.URL.Path == "/token" {
		proven, err := proof.Check(r.Header.Values(proof.Header), proof.Request{Method: r.Method, URL: accessBroker + "/token"}, time.Now())
		if err != nil {
			return nil, err
		}
		b.device = proven.Device
		_ = json.NewEncoder(recorder).Encode(map[string]any{"access_token": "ada", "refresh_token": "r", "token_type": "DPoP", "expires_in": 900})
	} else {
		b.api.ServeHTTP(recorder, r)
	}
	return recorder.Result(), nil
}

var _ = Describe("access commands", func() {
	var (
		grants   *broker.Broker
		wire     *brokerWire
		signIn   accessSignIn
		page     string
		database *sql.DB
	)
	ada := &identity.Caller{Provider: "google", Subject: "ada", Client: "cli", Claims: jwt.MapClaims{"groups": []any{"engineering"}}}
	grace := &identity.Caller{Provider: "google", Subject: "grace", Client: "phone", Claims: jwt.MapClaims{"groups": []any{"platform"}}}

	run := func(ctx context.Context, args ...string) (string, string, error) {
		var out, notes bytes.Buffer
		root := newAccessCommand(signIn)
		root.SilenceUsage, root.SilenceErrors = true, true
		root.SetOut(&out)
		root.SetErr(&notes)
		root.SetArgs(args)
		err := root.ExecuteContext(ctx)
		return out.String(), notes.String(), err
	}
	ctx := context.Background()
	held := func() []broker.Grant {
		GinkgoHelper()
		found, err := grants.Held(ctx, ada)
		Expect(err).NotTo(HaveOccurred())
		return found
	}

	BeforeEach(func() {
		DeferCleanup(func(previous *time.Location) { time.Local = previous }, time.Local)
		time.Local = time.FixedZone("here", 5*3600)
		saved := *clicky.Flags
		DeferCleanup(func() { *clicky.Flags = saved; clicky.UseFormatter(saved.FormatOptions) })
		clicky.UseFormatter(clicky.FormatOptions{Format: "json"})
		GinkgoT().Setenv(brokerVariable, "")
		dir := GinkgoT().TempDir()
		var err error
		database, err = sql.Open("sqlite", "file:"+filepath.Join(dir, "db")+"?_pragma=busy_timeout(5000)")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(broker.Schema)
		Expect(err).NotTo(HaveOccurred())
		grants, err = broker.New(broker.Options{
			Database: database, Administers: func(context.Context, *identity.Caller) (bool, error) { return false, nil },
			Verify: func(context.Context, broker.Step) error { return nil },
			Policies: func(context.Context) (policies []access.AccessPolicy, err error) {
				for _, names := range [][]any{{"staging", "logs", "admin"}, {"qa", "traces", "other"}} {
					policy, err := access.Decode(fmt.Appendf(nil, accessRoles, names...))
					if err != nil {
						return nil, err
					}
					policies = append(policies, *policy)
				}
				return policies, nil
			},
		})
		Expect(err).NotTo(HaveOccurred())
		wire = &brokerWire{}
		wire.api, err = api.New(api.Options{Broker: grants, Address: accessBroker, Challenge: "Bearer", Log: func(entry api.Entry) { GinkgoWriter.Printf("%+v\n", entry) },
			Deliver: func(_ context.Context, _ *identity.Caller, lease *broker.Lease) (*api.Credential, error) {
				made := &api.Credential{Role: lease.Grant.Role, Expires: lease.Until, Kubernetes: &api.Kubernetes{Cluster: "staging", Server: "https://staging.example.com", Token: "of-" + lease.Grant.ID}}
				if lease.Grant.Role == "traces" {
					made.AWS, made.Kubernetes = &api.AWS{AccessKeyID: "ASIA", SecretAccessKey: "s", SessionToken: "t", Region: "eu-west-1"}, nil
				}
				return made, nil
			},
			Verify: func(context.Context, string) (*identity.Caller, string, error) { return ada, wire.device, nil }})
		Expect(err).NotTo(HaveOccurred())
		signIn = accessSignIn{poll: time.Millisecond, session: func() (*session.Session, error) {
			return session.New(session.Options{Secrets: session.File(filepath.Join(dir, "session")), Lock: filepath.Join(dir, "lock"), Transport: wire}), nil
		}, browse: func(at string) error {
			page = at
			asked, err := url.Parse(at)
			if err != nil {
				return err
			}
			go func() {
				answer, err := http.Get(asked.Query().Get("redirect_uri") + "?" + url.Values{"code": {"c"}, "state": {asked.Query().Get("state")}, "iss": {accessBroker}}.Encode())
				if err == nil {
					_, _ = io.Copy(io.Discard, answer.Body)
					_ = answer.Body.Close()
				}
			}()
			return nil
		}}
	})
	login := func() {
		GinkgoHelper()
		_, _, err := run(ctx, "login", "--broker", accessBroker)
		Expect(err).NotTo(HaveOccurred())
	}

	It("sign in to a named broker, and then to the same one", func() {
		_, _, err := run(ctx, "login")
		Expect(err).To(MatchError(ContainSubstring("--broker or " + brokerVariable)))
		_, notes, err := run(ctx, "login", "--broker", accessBroker+"/")
		Expect(err).NotTo(HaveOccurred())
		Expect(notes).To(And(ContainSubstring(page), ContainSubstring("Signed in to "+accessBroker+"\n")))
		_, notes, err = run(ctx, "login")
		Expect(err).NotTo(HaveOccurred())
		Expect(notes).To(ContainSubstring("Signed in to " + accessBroker))
	})

	DescribeTable("need a sign-in", func(args ...string) {
		_, _, err := run(ctx, args...)
		Expect(err).To(MatchError(api.ErrSignIn))
	},
		Entry(nil, "list"), Entry(nil, "status"), Entry(nil, "revoke", "logs"), Entry(nil, "request", "admin", "--duration", "5m"), Entry(nil, "exec", "logs", "--", "true"), Entry(nil, "env", "logs"))

	DescribeTable("refuse to run for a request over HTTP", func(args ...string) {
		login()
		page = ""
		_, _, err := run(rpc.ContextWithRequest(ctx, httptest.NewRequest(http.MethodPost, "/api/v1/access", nil)), args...)
		Expect(err).To(MatchError(ContainSubstring("run it in a terminal")))
		Expect(page).To(BeEmpty())
		Expect(held()).To(BeEmpty())
	},
		Entry(nil, "login"), Entry(nil, "list"), Entry(nil, "status"), Entry(nil, "revoke", "admin"), Entry(nil, "request", "admin", "--duration", "5m", "--reason", "x"))

	It("list the roles, ask for one, show it and end it", func() {
		login()
		out, _, err := run(ctx, "list")
		Expect(err).NotTo(HaveOccurred())
		var roles []access.Explanation
		Expect(json.Unmarshal([]byte(out), &roles)).To(Succeed())
		Expect(roles).To(HaveLen(4))

		out, notes, err := run(ctx, "request", "logs", "--duration", "20m", "--reason", "Trace order 1042", "--access", "install")
		Expect(err).NotTo(HaveOccurred())
		Expect(notes).To(BeEmpty())
		var made []api.Grant
		Expect(json.Unmarshal([]byte(out), &made)).To(Succeed())
		Expect(made).To(HaveLen(1))
		grant := made[0]
		Expect(grant).To(And(HaveField("State", broker.Approved), HaveField("Policy", "staging"), HaveField("Minutes", int64(20)), HaveField("Access", access.Access("install")), HaveField("Reason", "Trace order 1042")))

		out, _, err = run(ctx, "status")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring(grant.ID))
		clicky.UseFormatter(clicky.FormatOptions{Format: "pretty", NoColor: true})
		for _, command := range []string{"list", "status"} {
			out, _, err = run(ctx, command)
			Expect(err).NotTo(HaveOccurred())
			Expect(out).NotTo(ContainSubstring("Confirms"))
		}
		Expect(out).To(ContainSubstring(grant.Ends.In(time.Local).Format(time.RFC3339)))
		_, notes, err = run(ctx, "revoke", "logs")
		Expect(err).NotTo(HaveOccurred())
		Expect(notes).To(ContainSubstring("Ended logs"))
		Expect(held()).To(BeEmpty())
	})

	It("validate no directory in which two policies have a role of one name", func() {
		dir := GinkgoT().TempDir()
		for file, names := range map[string][]any{"a.yaml": {"staging", "logs", "admin"}, "b.yaml": {"qa", "traces", "admin"}} {
			Expect(os.WriteFile(filepath.Join(dir, file), fmt.Appendf(nil, accessRoles, names...), 0o600)).To(Succeed())
		}
		_, _, err := run(ctx, "policies", "validate", dir)
		Expect(err).To(MatchError(ContainSubstring(`role "admin" is in the policies staging and qa`)))
		_, _, err = run(ctx, "policies", "validate", filepath.Join(dir, "a.yaml"))
		Expect(err).NotTo(HaveOccurred())
	})

	It("wait until everybody agreed", func() {
		login()
		go func() {
			defer GinkgoRecover()
			Eventually(func() ([]broker.Grant, error) { return grants.Held(ctx, ada) }).Should(HaveLen(1))
			id := held()[0].ID
			Expect(grants.Confirm(ctx, ada, id, nil)).Error().NotTo(HaveOccurred())
			Expect(grants.Approve(ctx, grace, id, 0, nil)).Error().NotTo(HaveOccurred())
		}()
		out, notes, err := run(ctx, "request", "admin", "--duration", "20m", "--reason", "OPS-1")
		Expect(err).NotTo(HaveOccurred())
		Expect(notes).To(ContainSubstring("Waiting for your passkey and somebody else's approval until "))
		Expect(out).To(ContainSubstring(`"approved"`))
	})

	DescribeTable("say how a request ended without a grant", func(end func(id string) error, state string) {
		login()
		go func() {
			defer GinkgoRecover()
			Eventually(func() ([]broker.Grant, error) { return grants.Held(ctx, ada) }).Should(HaveLen(1))
			Expect(end(held()[0].ID)).To(Succeed())
		}()
		out, _, err := run(ctx, "request", "admin", "--duration", "20m", "--reason", "OPS-1")
		Expect(err).To(MatchError("the request for admin is " + state))
		Expect(out).To(BeEmpty())
	},
		Entry("denied", func(id string) error { return grants.Deny(ctx, grace, id) }, "denied"),
		Entry("too late", func(id string) error {
			_, err := database.Exec("UPDATE access_grants SET ends = 1 WHERE id = ?", id)
			return err
		}, "expired"),
	)

	It("leave a request open when they are stopped", func() {
		login()
		ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		_, _, err := run(ctx, "request", "admin", "--duration", "20m", "--reason", "OPS-1")
		Expect(err).To(MatchError(ContainSubstring("the request stays open")))
		Expect(held()).To(HaveLen(1))
	})

	DescribeTable("refuse a request that is not clear", func(problem string, args ...string) {
		login()
		_, _, err := run(ctx, append([]string{"request"}, args...)...)
		Expect(err).To(MatchError(ContainSubstring(problem)))
		Expect(held()).To(BeEmpty())
	},
		Entry("no duration", "duration", "admin"),
		Entry("part of a minute", "whole minutes", "admin", "--duration", "90s"),
		Entry("an unknown role", `no role "root"`, "root", "--duration", "5m"),
		Entry("no reason", "reason", "admin", "--duration", "5m"),
		Entry("too long", "refused", "logs", "--duration", "2h", "--reason", "x"),
	)

	It("run a command with the grant that lasts longest, and print a credential for a shell", func() {
		login()
		ask := func(role, minutes, mode string) {
			GinkgoHelper()
			_, _, err := run(ctx, "request", role, "--duration", minutes, "--reason", "x", "--access", mode)
			Expect(err).NotTo(HaveOccurred())
		}
		_, _, err := run(ctx, "exec", "logs", "--", "true")
		Expect(err).To(MatchError(ContainSubstring("you do not have the role logs now")))
		ask("logs", "50m", "local-proxy")
		_, _, err = run(ctx, "exec", "logs", "--", "true")
		Expect(err).To(MatchError(ContainSubstring("is for local-proxy")))
		for _, minutes := range []string{"5m", "40m", "20m"} {
			ask("logs", minutes, "install")
		}
		var longest string
		for _, grant := range held() {
			if grant.Duration == 40*time.Minute {
				longest = grant.ID
			}
		}
		out, _, err := run(ctx, "exec", "logs", "--", "/bin/sh", "-c", `cat "$KUBECONFIG"; echo "$@"`, "sh", "--duration", "-h")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(And(ContainSubstring("token: of-"+longest), HaveSuffix("--duration -h\n")))
		_, notes, err := run(ctx, "exec", "logs", "--", "/bin/sh", "-c", "exit 9")
		Expect(err).To(MatchError(&ExitError{Code: 9}))
		Expect(notes).To(BeEmpty())

		out, _, err = run(ctx, "env", "logs")
		Expect(err).To(MatchError(ContainSubstring("telltale access exec logs")))
		Expect(out).To(BeEmpty())
		ask("traces", "5m", "install")
		out, notes, err = run(ctx, "env", "traces")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("export AWS_ACCESS_KEY_ID='ASIA'\n"))
		Expect(notes).To(MatchRegexp(`^The credential of traces ends at \d\d:\d\d\n$`))
	})

	It("give no credential of a request that waits", func() {
		login()
		_, err := grants.Request(ctx, ada, broker.Wish{Policy: "staging", Role: "admin", Reason: "x", Duration: time.Minute, Device: "d"})
		Expect(err).NotTo(HaveOccurred())
		_, _, err = run(ctx, "exec", "admin", "--", "true")
		Expect(err).To(MatchError(ContainSubstring("is not approved yet")))
	})

	It("end every grant of a role, or one by its ID", func() {
		login()
		for range 3 {
			_, _, err := run(ctx, "request", "logs", "--duration", "5m", "--reason", "x")
			Expect(err).NotTo(HaveOccurred())
		}
		_, _, err := run(ctx, "request", "traces", "--duration", "5m", "--reason", "x")
		Expect(err).NotTo(HaveOccurred())
		Expect(held()).To(HaveLen(4))
		of := func(role string) (ids []string) {
			for _, grant := range held() {
				if grant.Role == role {
					ids = append(ids, grant.ID)
				}
			}
			return ids
		}
		_, _, err = run(ctx, "revoke", of("logs")[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(of("logs")).To(HaveLen(2))
		_, notes, err := run(ctx, "revoke", "logs")
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.Count(notes, "Ended logs")).To(Equal(2))
		Expect(of("logs")).To(BeEmpty())
		Expect(of("traces")).To(HaveLen(1))
		_, _, err = run(ctx, "revoke", "logs")
		Expect(err).To(MatchError(ContainSubstring(`no grant or request of "logs"`)))
	})
})
