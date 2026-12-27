package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/pkg/access/credential"
)

// The specs of access_session_internal_test.go have the broker; these have what
// is done with its answer.
var _ = Describe("access exec", func() {
	session := func(role, region string) credential.Issued {
		return credential.Issued{Role: role, Type: "aws", Expires: time.Date(2030, 1, 1, 0, 15, 0, 0, time.UTC), Data: []byte(`{"accessKeyId":"ASIA","secretAccessKey":"it's/secret","sessionToken":"session","region":"` + region + `"}`)}
	}
	token := func(role, server string) credential.Issued {
		return credential.Issued{Role: role, Type: "kubernetes", Data: []byte(`{"cluster":"staging","server":"` + server + `","token":"of-` + role + `"}`)}
	}
	aws := []credential.Issued{session("inventory", "eu-west-1")}
	cluster := []credential.Issued{token("logs", "https://staging.example.com")}

	run := func(ctx context.Context, made []credential.Issued, script string) (string, error) {
		var out bytes.Buffer
		cmd := newAccessCommand(accessSignIn{})
		cmd.SetContext(ctx)
		cmd.SetOut(&out)
		cmd.SetErr(GinkgoWriter)
		cmd.SetIn(strings.NewReader("typed"))
		err := runWith(cmd, made, credential.Options{}, []string{"/bin/sh", "-c", script})
		return out.String(), err
	}

	It("gives a command the credential, its input, and no other way to sign in to AWS", func() {
		GinkgoT().Setenv("AWS_PROFILE", "admin")
		GinkgoT().Setenv("AWS_ACCESS_KEY_ID", "AKIA")
		GinkgoT().Setenv("AWS_CREDENTIAL_EXPIRATION", "2020-01-01T00:00:00Z")
		GinkgoT().Setenv("AWS_ACCOUNT_ID", "999999999999")
		GinkgoT().Setenv("KEPT", "kept")
		Expect(run(context.Background(), aws, `echo "$AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY $AWS_SESSION_TOKEN $AWS_REGION $AWS_DEFAULT_REGION ${AWS_PROFILE-none} $AWS_CREDENTIAL_EXPIRATION ${AWS_ACCOUNT_ID-none} $KEPT"; cat`)).
			To(Equal("ASIA it's/secret session eu-west-1 eu-west-1 none 2030-01-01T00:15:00Z none kept\ntyped"))
	})

	It("gives a command a kubeconfig that only its user can read, and removes it", func() {
		kept := filepath.Join(GinkgoT().TempDir(), "kept")
		out, err := run(context.Background(), cluster, `cp "$KUBECONFIG" "`+kept+`"; ls -l "$KUBECONFIG"; echo "$KUBECONFIG"; exit 3`)
		Expect(err).To(MatchError(&ExitError{Code: 3}))
		listed, at, _ := strings.Cut(out, "\n")
		Expect(listed).To(HavePrefix("-rw-------"))
		Expect(filepath.Dir(strings.TrimSpace(at))).NotTo(BeADirectory())
		config, err := clientcmd.LoadFromFile(kept)
		Expect(err).NotTo(HaveOccurred())
		rest, err := clientcmd.NewDefaultClientConfig(*config, nil).ClientConfig()
		Expect(err).NotTo(HaveOccurred())
		Expect(rest).To(And(HaveField("Host", "https://staging.example.com"), HaveField("BearerToken", "of-logs")))
	})

	It("gives each of several clusters a context named by its role, with the first as the current one", func() {
		kept := filepath.Join(GinkgoT().TempDir(), "kept")
		_, err := run(context.Background(), []credential.Issued{token("logs", "https://a.example.com"), token("admin", "https://b.example.com")}, `cp "$KUBECONFIG" "`+kept+`"`)
		Expect(err).NotTo(HaveOccurred())
		config, err := clientcmd.LoadFromFile(kept)
		Expect(err).NotTo(HaveOccurred())
		Expect(config.CurrentContext).To(Equal("logs"))
		for role, server := range map[string]string{"logs": "https://a.example.com", "admin": "https://b.example.com"} {
			rest, err := clientcmd.NewNonInteractiveClientConfig(*config, role, nil, nil).ClientConfig()
			Expect(err).NotTo(HaveOccurred())
			Expect(rest).To(And(HaveField("Host", server), HaveField("BearerToken", "of-"+role)))
		}
	})

	It("gives each of several AWS sessions a profile named by its role, and no default", func() {
		for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_PROFILE", "AWS_REGION"} {
			GinkgoT().Setenv(name, "other")
		}
		out, err := run(context.Background(), []credential.Issued{session("inventory", "eu-west-1"), session("billing", "us-east-1")},
			`echo "${AWS_ACCESS_KEY_ID-none} ${AWS_PROFILE-none} ${AWS_REGION-none} $AWS_EC2_METADATA_DISABLED"; cat "$AWS_CONFIG_FILE" "$AWS_SHARED_CREDENTIALS_FILE"`)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal(`none none none true
[profile inventory]
region = eu-west-1
[profile billing]
region = us-east-1
[inventory]
aws_access_key_id = ASIA
aws_secret_access_key = it's/secret
aws_session_token = session
[billing]
aws_access_key_id = ASIA
aws_secret_access_key = it's/secret
aws_session_token = session
`))
	})

	Describe("with a variable for a credential that has none of its own", func() {
		token := func(role string) credential.Issued {
			return credential.Issued{Role: role, Type: "oidc", Data: []byte(`{"token":"of-` + role + `"}`)}
		}

		It("is given to the only role, or to each by its name", func() {
			Expect(variablesOf([]string{"API_TOKEN"}, []string{"a"})).To(Equal(map[string]string{"a": "API_TOKEN"}))
			Expect(variablesOf([]string{"b=B", "a=A"}, []string{"a", "b"})).To(Equal(map[string]string{"a": "A", "b": "B"}))
		})

		DescribeTable("refuses", func(why string, given ...string) {
			Expect(variablesOf(given, []string{"a", "b"})).Error().To(MatchError(ContainSubstring(why)))
		},
			Entry("one that could be of either", "say whose", "API_TOKEN"),
			Entry("a role that is not there", "not one of the roles", "c=X"),
			Entry("a second one", "two variables", "a=X", "a=Y"),
			Entry("no name", "not the name of a variable", "a=1 X"),
			Entry("one that decides what runs", "decides what a command runs", "a=PATH"),
			Entry("one of the loader", "decides what a command runs", "a=DYLD_INSERT_LIBRARIES"),
		)

		It("refuses two types that need the same one, and a name that nothing uses", func() {
			options := credential.Options{Variables: map[string]string{"a": "AWS_REGION"}}
			Expect(install([]credential.Issued{session("inventory", "eu-west-1"), token("a")}, options)).Error().To(MatchError(ContainSubstring("aws and oidc both need the variable AWS_REGION")))
			options.Variables = map[string]string{"inventory": "X"}
			Expect(install([]credential.Issued{session("inventory", "eu-west-1")}, options)).Error().To(MatchError(ContainSubstring("has variables of its own")))
		})
	})

	It("gives a command the token of a GitHub App in place of the person's own", func() {
		GinkgoT().Setenv("GITHUB_TOKEN", "own")
		issued := credential.Issued{Role: "runners", Type: "github", Data: []byte(`{"token":"ghs_1"}`)}
		revoked := ""
		made, err := install([]credential.Issued{issued}, credential.Options{Transport: gatewayWire(func(r *http.Request) (*http.Response, error) {
			revoked = r.Method + " " + r.Header.Get("Authorization")
			return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
		})})
		Expect(err).NotTo(HaveOccurred())
		Expect(made.over(os.Environ())).To(And(ContainElements("GH_TOKEN=ghs_1", "GITHUB_TOKEN=ghs_1"), Not(ContainElement("GITHUB_TOKEN=own"))))
		Expect(made.release()).To(Succeed())
		Expect(revoked).To(Equal("DELETE Bearer ghs_1"))
	})

	It("passes on how the command ended", func() {
		_, err := run(context.Background(), aws, "exit 42")
		Expect(err).To(MatchError(&ExitError{Code: 42}))
		_, err = run(context.Background(), aws, "kill -KILL $$")
		Expect(err).To(MatchError(&ExitError{Code: 137}))
		cmd := newAccessCommand(accessSignIn{})
		cmd.SetContext(context.Background())
		err = runWith(cmd, aws, credential.Options{}, []string{"/there/is/no/such"})
		Expect(err).To(MatchError(os.ErrNotExist))
		_, ran := errors.AsType[*ExitError](err)
		Expect(ran).To(BeFalse())
	})

	It("leaves Ctrl+C and Ctrl+\\ to the command, passes on a request to end, and removes the kubeconfig", func() {
		started := filepath.Join(GinkgoT().TempDir(), "started")
		ended := make(chan error, 1)
		go func() {
			_, err := run(context.Background(), cluster, `trap 'exit 7' TERM; echo "$KUBECONFIG" > "`+started+`.new"; mv "`+started+`.new" "`+started+`"; while :; do sleep 0.05; done`)
			ended <- err
		}()
		Eventually(started, "10s").Should(BeAnExistingFile())
		for _, key := range []syscall.Signal{syscall.SIGINT, syscall.SIGQUIT} {
			Expect(syscall.Kill(os.Getpid(), key)).To(Succeed())
			Consistently(ended, "300ms").ShouldNot(Receive())
		}
		Expect(syscall.Kill(os.Getpid(), syscall.SIGTERM)).To(Succeed())
		Eventually(ended, "10s").Should(Receive(MatchError(&ExitError{Code: 7})))
		at, err := os.ReadFile(started)
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(string(at))).NotTo(BeAnExistingFile())
	})

	It("ends the command with its context", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := run(ctx, aws, "exec sleep 30")
		Expect(err).To(MatchError(&ExitError{Code: 143}))
	})

	It("knows a credential that it cannot use", func() {
		Expect(run(context.Background(), []credential.Issued{{Role: "new", Type: "new"}}, "true")).Error().To(MatchError(ContainSubstring("update it")))
	})

	DescribeTable("needs a role and a command apart", func(args ...string) {
		cmd := newAccessCommand(accessSignIn{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append([]string{"exec"}, args...))
		Expect(cmd.Execute()).To(MatchError(ContainSubstring("then -- and the command")))
	},
		Entry("nothing"), Entry("no command", "logs"), Entry("an empty command", "logs", "--"), Entry("no dashes", "logs", "kubectl"), Entry("no role", "--", "kubectl", "get"))

	DescribeTable("is for a terminal alone", func(args ...string) {
		cmd := newAccessCommand(accessSignIn{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(args)
		remote := rpc.ContextWithRequest(context.Background(), httptest.NewRequest(http.MethodPost, "/api/v1/access", nil))
		Expect(cmd.ExecuteContext(remote)).To(MatchError(ContainSubstring("run it in a terminal")))
	},
		Entry("exec", "exec", "logs", "--", "true"), Entry("env", "env", "logs"))

	It("prints variables that a shell reads as they are", func() {
		made, err := install(aws, credential.Options{})
		Expect(err).NotTo(HaveOccurred())
		command := exec.Command("/bin/sh", "-c", made.script()+"\n"+`echo "$AWS_SECRET_ACCESS_KEY ${AWS_PROFILE-none} $AWS_CREDENTIAL_EXPIRATION ${AWS_ACCOUNT_ID-none}"`)
		command.Env = []string{"AWS_PROFILE=admin", "AWS_CREDENTIAL_EXPIRATION=2020-01-01T00:00:00Z", "AWS_ACCOUNT_ID=999999999999"}
		out, err := command.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		Expect(string(out)).To(Equal("it's/secret none 2030-01-01T00:15:00Z none\n"))
	})
})
