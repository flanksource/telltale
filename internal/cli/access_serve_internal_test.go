package cli

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("access serve", func() {
	It("does not send its requests through the transport that can log them", func() {
		before := http.DefaultTransport
		DeferCleanup(func() { http.DefaultTransport = before })
		// As the program does when it starts.
		http.DefaultTransport = newWireTransport(before, func(inner http.RoundTripper) http.RoundTripper { return inner })
		directory := GinkgoT().TempDir()
		config := filepath.Join(directory, "config")
		Expect(os.WriteFile(config, []byte(`{"apiVersion":"v1","kind":"Config","current-context":"c","clusters":[{"name":"c","cluster":{"server":"https://127.0.0.1:1"}}],"contexts":[{"name":"c","context":{"cluster":"c","namespace":"access"}}]}`), 0o600)).To(Succeed())
		GinkgoT().Setenv("KUBECONFIG", config)
		GinkgoT().Setenv("ADMINISTRATORS", "")

		cmd := newAccessCommand(accessSignIn{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetOut(io.Discard)
		cmd.SetArgs([]string{"serve", "--database", filepath.Join(directory, "access.db"), "--secrets", directory})
		Expect(cmd.ExecuteContext(context.Background())).To(MatchError(ContainSubstring("ADMINISTRATORS is not set")))
	})
})
