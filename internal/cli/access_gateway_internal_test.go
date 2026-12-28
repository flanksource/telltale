package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("access gateway", func() {
	It("does not start without all that it needs, and says what is missing", func() {
		config := filepath.Join(GinkgoT().TempDir(), "config")
		Expect(os.WriteFile(config, []byte(`{"apiVersion":"v1","kind":"Config","current-context":"c","clusters":[{"name":"c","cluster":{"server":"https://127.0.0.1:1"}}],"contexts":[{"name":"c","context":{"cluster":"c","namespace":"ai"}}]}`), 0o600)).To(Succeed())
		GinkgoT().Setenv("KUBECONFIG", config)
		GinkgoT().Setenv("KUBERNETES_SERVICE_HOST", "")
		for name, value := range map[string]string{"GATEWAY": "https://gateway.example.com", "BROKER": "https://access.example.com", "POLICIES_NAMESPACE": "access", "NAMESPACE": "ai", "NAME": "ai", "CONNECTIONS": "", "CONNECTION_PLUGINS_DIR": ""} {
			GinkgoT().Setenv(name, value)
		}
		run := func(args ...string) error {
			cmd := newAccessCommand(accessSignIn{})
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetOut(io.Discard)
			cmd.SetArgs(append([]string{"gateway"}, args...))
			return cmd.ExecuteContext(context.Background())
		}
		Expect(run()).To(Succeed(), "it shows its commands")
		Expect(run("serve", "--listen", "127.0.0.1:0")).To(MatchError(ContainSubstring("CONNECTIONS is not set")))
	})
})
