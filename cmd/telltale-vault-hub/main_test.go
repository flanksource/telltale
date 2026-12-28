package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a hub that organizations connect to", func() {
	var directory, listen string
	BeforeEach(func() {
		directory = GinkgoT().TempDir()
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		Expect(os.WriteFile(filepath.Join(directory, "key"), []byte(base64.URLEncoding.EncodeToString(key)), 0o600)).To(Succeed())
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		listen = listener.Addr().String()
		Expect(listener.Close()).To(Succeed())
	})
	serve := func(ctx context.Context, settings string) error {
		GinkgoHelper()
		path := filepath.Join(directory, "hub.yaml")
		text := strings.NewReplacer("LISTEN", listen, "DIR", directory).Replace(settings)
		Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
		cmd := newCommand()
		cmd.SetArgs([]string{"serve", path})
		return cmd.ExecuteContext(ctx)
	}

	It("answers by its settings, and ends when it is told to", func(spec SpecContext) {
		ctx, end := context.WithCancel(spec)
		defer end()
		ended := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			ended <- serve(ctx, "internet: {listen: LISTEN}\ndirectory: DIR/data\nkey: {insecure: {file: DIR/key}}\norganizations: [abc]\n")
		}()
		status := func(method, path string) (int, error) {
			request, err := http.NewRequestWithContext(ctx, method, "http://"+listen+path, strings.NewReader("{}"))
			if err != nil {
				return 0, err
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				return 0, err
			}
			return response.StatusCode, response.Body.Close()
		}
		Eventually(func() (int, error) { return status(http.MethodGet, "/healthz") }, "10s", "50ms").Should(Equal(http.StatusNoContent))
		Expect(status(http.MethodPost, "/v1/statements")).To(Equal(http.StatusBadRequest))
		Expect(filepath.Join(directory, "data", "hub.db")).To(BeAnExistingFile())
		end()
		Eventually(ended, "10s").Should(Receive(BeNil()))
	})

	DescribeTable("refuses settings that cannot work", func(ctx SpecContext, settings, why string) {
		Expect(serve(ctx, "internet: {listen: LISTEN}\norganizations: [abc]\n"+settings)).To(MatchError(ContainSubstring(why)))
	},
		Entry("no key", "directory: DIR/data\n", "needs directory and key"),
		Entry("a key that is nowhere", "directory: DIR/data\nkey: {drawer: {}}\n", `a key cannot be in "drawer"`),
		Entry("half of Apple's key", "directory: DIR/data\nkey: {insecure: {file: DIR/key}}\napns: {topic: com.example.vault, key: {file: a}}\n", "needs file, keyID and teamID"),
		Entry("no app for Apple", "directory: DIR/data\nkey: {insecure: {file: DIR/key}}\napns: {key: {file: a, keyID: b, teamID: c}}\n", "bundle ID as topic"),
	)
})
