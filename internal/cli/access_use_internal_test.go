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

	"github.com/flanksource/telltale/pkg/access/broker/api"
)

// The specs of access_session_internal_test.go have the broker; these have what
// is done with its answer.
var _ = Describe("access exec", func() {
	aws := &api.Credential{Role: "inventory", Expires: time.Date(2030, 1, 1, 0, 15, 0, 0, time.UTC), AWS: &api.AWS{AccessKeyID: "ASIA", SecretAccessKey: "it's/secret", SessionToken: "session", Region: "eu-west-1"}}
	cluster := &api.Credential{Role: "logs", Kubernetes: &api.Kubernetes{Cluster: "staging", Server: "https://staging.example.com", Token: "the-token"}}

	run := func(ctx context.Context, made *api.Credential, script string) (string, error) {
		var out bytes.Buffer
		cmd := newAccessCommand(accessSignIn{})
		cmd.SetContext(ctx)
		cmd.SetOut(&out)
		cmd.SetErr(GinkgoWriter)
		cmd.SetIn(strings.NewReader("typed"))
		err := runWith(cmd, made, []string{"/bin/sh", "-c", script})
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
		Expect(rest).To(And(HaveField("Host", "https://staging.example.com"), HaveField("BearerToken", "the-token")))
	})

	It("gives a command the token of a GitHub App in place of the person's own", func() {
		GinkgoT().Setenv("GITHUB_TOKEN", "own")
		Expect(run(context.Background(), &api.Credential{Role: "runners", GitHub: &api.GitHub{Token: "ghs_1"}}, `echo "$GH_TOKEN $GITHUB_TOKEN"`)).To(Equal("ghs_1 ghs_1\n"))
	})

	It("passes on how the command ended", func() {
		_, err := run(context.Background(), aws, "exit 42")
		Expect(err).To(MatchError(&ExitError{Code: 42}))
		_, err = run(context.Background(), aws, "kill -KILL $$")
		Expect(err).To(MatchError(&ExitError{Code: 137}))
		cmd := newAccessCommand(accessSignIn{})
		cmd.SetContext(context.Background())
		err = runWith(cmd, aws, []string{"/there/is/no/such"})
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
		Expect(run(context.Background(), &api.Credential{Role: "new"}, "true")).Error().To(MatchError(ContainSubstring("update it")))
	})

	DescribeTable("needs a role and a command apart", func(args ...string) {
		cmd := newAccessCommand(accessSignIn{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append([]string{"exec"}, args...))
		Expect(cmd.Execute()).To(MatchError(ContainSubstring("then -- and the command")))
	},
		Entry("nothing"), Entry("no command", "logs"), Entry("an empty command", "logs", "--"), Entry("no dashes", "logs", "kubectl"), Entry("two roles", "logs", "admin", "--", "kubectl"), Entry("no role", "--", "kubectl", "get"))

	DescribeTable("is for a terminal alone", func(args ...string) {
		cmd := newAccessCommand(accessSignIn{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(args)
		remote := rpc.ContextWithRequest(context.Background(), httptest.NewRequest(http.MethodPost, "/api/v1/access", nil))
		Expect(cmd.ExecuteContext(remote)).To(MatchError(ContainSubstring("run it in a terminal")))
	},
		Entry("exec", "exec", "logs", "--", "true"), Entry("env", "env", "logs"))

	It("prints variables that a shell reads as they are", func() {
		script := awsScript(aws)
		command := exec.Command("/bin/sh", "-c", script+"\n"+`echo "$AWS_SECRET_ACCESS_KEY ${AWS_PROFILE-none} $AWS_CREDENTIAL_EXPIRATION ${AWS_ACCOUNT_ID-none}"`)
		command.Env = []string{"AWS_PROFILE=admin", "AWS_CREDENTIAL_EXPIRATION=2020-01-01T00:00:00Z", "AWS_ACCOUNT_ID=999999999999"}
		out, err := command.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		Expect(string(out)).To(Equal("it's/secret none 2030-01-01T00:15:00Z none\n"))
	})
})
