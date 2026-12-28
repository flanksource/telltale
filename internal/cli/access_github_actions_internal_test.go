package cli

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

const jobRoles = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: ci}
spec:
  callers: workloads
  principals: [{provider: github-actions, subject: "repo:acme/app:ref:refs/heads/main"}]
  roles:
    - {name: dns, cloudflare: {credential: a, account: "0123456789abcdef0123456789abcdef", permissions: ["dns:read"]}, approval: auto, access: [remote-proxy]}
    - {name: cluster, kubernetes: {cluster: staging, clusterRole: view}, approval: auto, access: [install]}
    - {name: note, http: {url: "https://notes.example.com", credential: notes, paths: ["/*"], methods: [GET]}, approval: auto, access: [remote-proxy]}
`

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var _ = Describe("access github-actions", func() {
	var (
		grants *broker.Broker
		temp   string
		broken string
		signIn accessSignIn
	)
	ctx := context.Background()
	job := &identity.Caller{Provider: "github-actions", Subject: "repo:acme/app:ref:refs/heads/main"}
	const token, session = "job-token-of-github", "session-token-1234"

	BeforeEach(func() {
		broken, temp = "", GinkgoT().TempDir()
		for name, value := range map[string]string{
			"GITHUB_ENV": filepath.Join(temp, "env"), "GITHUB_STATE": filepath.Join(temp, "state"), "RUNNER_TEMP": filepath.Join(temp, "runner"),
			"GITHUB_REPOSITORY": "acme/app", "GITHUB_RUN_ID": "42", "ACTIONS_ID_TOKEN_REQUEST_URL": "https://github.example.com/token?api-version=2", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "ask",
			"CLOUDFLARE_API_KEY": "", "CF_API_TOKEN": "", "STATE_telltale_grants": "", "STATE_telltale_files": "",
		} {
			GinkgoT().Setenv(name, value)
		}
		Expect(os.Mkdir(filepath.Join(temp, "runner"), 0o700)).To(Succeed())
		database, err := sql.Open("sqlite", "file:"+filepath.Join(temp, "db")+"?_pragma=busy_timeout(5000)")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(broker.Schema)
		Expect(err).NotTo(HaveOccurred())
		policy, err := access.Decode([]byte(jobRoles))
		Expect(err).NotTo(HaveOccurred())
		grants, err = broker.New(broker.Options{
			Database: database, Opens: func(role *access.Role) []credential.Access { return role.Access },
			Administers: func(context.Context, *identity.Caller) (bool, error) { return false, nil },
			Policies:    func(context.Context) ([]access.AccessPolicy, error) { return []access.AccessPolicy{*policy}, nil },
		})
		Expect(err).NotTo(HaveOccurred())
		served, err := api.New(api.Options{Broker: grants, Address: accessBroker, Challenge: "Bearer", Log: func(api.Entry) {},
			Deliver: func(_ context.Context, _ *identity.Caller, lease *broker.Lease) (*credential.Issued, error) {
				made := &credential.Issued{Role: lease.Role.Name, Type: "cloudflare", Expires: lease.Until, Data: []byte(`{"address":"https://gateway.example.com/dns","token":"` + session + `","account":"0123456789abcdef0123456789abcdef"}`)}
				switch lease.Role.Name {
				case broken:
					return nil, errors.New("AccessDenied")
				case "cluster":
					made.Type, made.Data = "kubernetes", []byte(`{"cluster":"staging","server":"https://staging.example.com","token":"cluster-token-1234"}`)
				case "note":
					made.Type, made.Data = "http", []byte(`{"address":"https://gateway.example.com/note","token":"first-line\n::set-env\nNAME=x"}`)
				}
				return made, nil
			},
			Verify: func(_ context.Context, shown string) (*identity.Caller, string, error) {
				if shown != token {
					return nil, "", errors.New("unknown")
				}
				return job, "", nil
			}})
		Expect(err).NotTo(HaveOccurred())
		signIn = accessSignIn{gateway: roundTrip(func(r *http.Request) (*http.Response, error) {
			recorder := httptest.NewRecorder()
			if r.URL.Host == "github.example.com" {
				Expect(r.Header.Get("Authorization")).To(Equal("Bearer ask"))
				Expect(r.URL.Query()).To(And(HaveKeyWithValue("audience", []string{accessBroker}), HaveKeyWithValue("api-version", []string{"2"})))
				_, _ = fmt.Fprintf(recorder, `{"value":%q,"count":1}`, token)
			} else {
				served.ServeHTTP(recorder, r)
			}
			return recorder.Result(), nil
		})}
	})

	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		root := newAccessCommand(signIn)
		root.SilenceUsage, root.SilenceErrors = true, true
		root.SetOut(&out)
		root.SetErr(GinkgoWriter)
		root.SetArgs(append([]string{"github-actions", "--broker", accessBroker}, args...))
		err := root.ExecuteContext(ctx)
		return out.String(), err
	}
	// written are the variables of a file, as GitHub reads them.
	written := func(name string) map[string]string {
		GinkgoHelper()
		text, err := os.ReadFile(filepath.Join(temp, name))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		Expect(err).NotTo(HaveOccurred())
		found := map[string]string{}
		for rest := string(text); rest != ""; {
			start := regexp.MustCompile(`^(\w+)<<(\S+)\n`).FindStringSubmatch(rest)
			Expect(start).NotTo(BeNil(), rest)
			value, after, ended := strings.Cut(rest[len(start[0]):], "\n"+start[2]+"\n")
			Expect(ended).To(BeTrue())
			found[start[1]], rest = value, after
		}
		return found
	}
	held := func() []broker.Grant {
		GinkgoHelper()
		found, err := grants.Held(ctx, job)
		Expect(err).NotTo(HaveOccurred())
		return found
	}
	left := func() []string {
		GinkgoHelper()
		found, err := filepath.Glob(filepath.Join(temp, "runner", "*"))
		Expect(err).NotTo(HaveOccurred())
		return found
	}

	It("gives the later steps masked variables, and takes all back", func() {
		out, err := run("dns", "cluster", "--duration", "20m")
		Expect(err).NotTo(HaveOccurred())
		variables := written("env")
		Expect(variables).To(And(HaveLen(4), HaveKeyWithValue("CLOUDFLARE_API_TOKEN", session), HaveKeyWithValue("CLOUDFLARE_API_BASE_URL", "https://gateway.example.com/dns/client/v4"),
			HaveKeyWithValue("CLOUDFLARE_ACCOUNT_ID", "0123456789abcdef0123456789abcdef"), HaveKey("KUBECONFIG")))
		for _, hidden := range []string{token, session, "cluster-token-1234", "https://gateway.example.com/dns/client/v4", "0123456789abcdef0123456789abcdef"} {
			Expect(out).To(ContainSubstring("::add-mask::" + hidden + "\n"))
		}
		for line := range strings.Lines(out) {
			Expect(line).To(HavePrefix("::add-mask::"), "nothing is shown that is not masked first")
		}
		config, err := os.Stat(variables["KUBECONFIG"])
		Expect(err).NotTo(HaveOccurred())
		Expect(config.Mode().Perm()).To(BeEquivalentTo(0o600))
		Expect(held()).To(HaveEach(And(HaveField("Reason", "GitHub Actions: acme/app, run 42"), HaveField("Duration", 20*time.Minute))))

		for name, value := range written("state") {
			GinkgoT().Setenv("STATE_"+name, value)
		}
		Expect(held()).To(HaveLen(2))
		_, err = run("--release")
		Expect(err).NotTo(HaveOccurred())
		Expect(held()).To(BeEmpty())
		Expect(left()).To(BeEmpty())
		_, err = run("--release")
		Expect(err).NotTo(HaveOccurred(), "what is over needs no giving back")
	})

	It("masks each line of a value, which cannot set another variable", func() {
		out, err := run("note", "--variable", "NOTES")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(And(ContainSubstring("::add-mask::first-line\n"), ContainSubstring("::add-mask::::set-env\n")))
		Expect(written("env")).To(And(HaveKey("NOTES_URL"), Not(HaveKey("NAME"))))
	})

	DescribeTable("leaves nothing behind", func(prepare func(), why string, args ...string) {
		prepare()
		_, err := run(args...)
		Expect(err).To(MatchError(ContainSubstring(why)))
		Expect(held()).To(BeEmpty())
		Expect(left()).To(BeEmpty())
		Expect(written("env")).To(BeEmpty())
	},
		Entry("where one role cannot be opened", func() { broken = "cluster" }, "role cluster: the broker: there is no credential: AccessDenied", "dns", "cluster"),
		Entry("where the job sets what the tools may prefer", func() { GinkgoT().Setenv("CLOUDFLARE_API_KEY", "old") }, "the job sets CLOUDFLARE_API_KEY", "dns"),
		Entry("where there is no such role", func() {}, `no role "admin"`, "dns", "admin"),
		Entry("where the job may ask for no token", func() { GinkgoT().Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "") }, "id-token: write", "dns"),
		Entry("outside a job", func() { GinkgoT().Setenv("GITHUB_ENV", "") }, "GITHUB_ENV is not set", "dns"),
	)

	It("can be asked again before a credential ends", func() {
		for range 2 {
			_, err := run("dns")
			Expect(err).NotTo(HaveOccurred())
			GinkgoT().Setenv("CLOUDFLARE_API_TOKEN", session)
			GinkgoT().Setenv("CLOUDFLARE_ACCOUNT_ID", "0123456789abcdef0123456789abcdef")
		}
	})
})
