package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"

	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
)

var _ = Describe("the commands of an offline hub", func() {
	run := func(stdin io.Reader, stdout io.Writer, args ...string) error {
		root := newCommand(nil)
		root.SetArgs(args)
		root.SetIn(stdin)
		root.SetOut(stdout)
		return root.ExecuteContext(context.Background())
	}

	It("send what they are given, and print what comes back", func() {
		var asked []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			action := strings.TrimPrefix(r.URL.Path, secrets.Path)
			asked = append(asked, action+" "+string(body))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"list": []any{map[string]any{"name": "acme/database", "active": 1}}, "get": secrets.Value{Version: 1, Value: []byte("pass\nword")},
				"put": secrets.Changed{Version: 2}, "activate": secrets.Changed{Version: 2}, "delete": secrets.Changed{Version: 1},
				"issue": map[string]any{"token": "ghs_x", "expires_at": time.Unix(0, 0)}, "info": map[string]any{"name": "acme/database"},
			}[action])
		}))
		DeferCleanup(server.Close)
		do := func(stdin string, args ...string) string {
			var out bytes.Buffer
			ExpectWithOffset(1, run(strings.NewReader(stdin), &out, append([]string{"secrets", "--hub", server.URL}, args...)...)).To(Succeed())
			return out.String()
		}
		Expect(do("", "list")).To(ContainSubstring(`"name": "acme/database"`))
		Expect(do("", "get", "acme/database")).To(Equal("pass\nword"))
		Expect(do("new", "put", "acme/database")).To(ContainSubstring(`"version": 2`))
		do("", "activate", "acme/database", "2")
		do("", "delete", "acme/database", "1")
		do("", "info", "acme/database")
		Expect(do("", "issue", "acme/github", "--input", "repository=deploy")).To(ContainSubstring("ghs_x"))
		do("abcd  app.zip\n", "sign-batch", "acme/release")
		Expect(asked).To(Equal([]string{
			`list {}`, `get {"name":"acme/database"}`, `put {"name":"acme/database","value":"bmV3"}`, `activate {"name":"acme/database","version":2}`,
			`delete {"name":"acme/database","version":1}`, `info {"name":"acme/database"}`, `issue {"name":"acme/github","input":{"repository":"deploy"}}`,
			`sign-batch {"name":"acme/release","input":{"digests":"abcd  app.zip\n"}}`,
		}))
		Expect(run(nil, io.Discard, "secrets", "list")).To(MatchError("--hub is required"))
		Expect(run(nil, io.Discard, "secrets", "--hub", server.URL, "activate", "a", "two")).To(MatchError(ContainSubstring("is not a number")))
	})

	It("move the secrets to another machine", func() {
		directory := GinkgoT().TempDir()
		at := func(name string) string { return filepath.Join(directory, name) }
		newKey := func(name string) string {
			key := make([]byte, 32)
			_, _ = rand.Read(key)
			ExpectWithOffset(1, os.WriteFile(at(name), []byte(base64.URLEncoding.EncodeToString(key)), 0o600)).To(Succeed())
			return fmt.Sprintf(`{"insecure":{"file":%q}}`, at(name))
		}
		people, public := map[string]*ecdh.PrivateKey{}, map[string][]byte{}
		for _, name := range []string{"alice", "bob", "carol"} {
			key, err := ecdh.P256().GenerateKey(rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			people[name], public[name] = key, key.PublicKey().Bytes()
		}
		Expect(os.WriteFile(at("rules"), []byte(`@id("a") permit (principal, action == Action::"list", resource);`), 0o600)).To(Succeed())
		kept := &secrets.Settings{File: at("secrets"), Key: json.RawMessage(newKey("old")), Rules: at("rules"), Log: at("log"), Recovery: &secrets.Administrators{Need: 2, Keys: public}}
		service, err := kept.Open(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(service.Close()).To(Succeed())

		kept.Key = json.RawMessage(newKey("new"))
		// JSON is YAML too.
		text, err := json.Marshal(map[string]any{"tailnet": map[string]any{"hostname": "offline", "directory": at("tailnet")}, "secrets": kept})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(at("settings.yaml"), text, 0o600)).To(Succeed())

		answers, typed := io.Pipe()
		out, ended := gbytes.NewBuffer(), make(chan error, 1)
		go func() { ended <- run(answers, out, "recover", "start", at("settings.yaml")) }()
		Eventually(out, "10s").Should(gbytes.Say("Then paste each answer here"))
		said := regexp.MustCompile(`(?s)administrators:\n\n(\S+)\n\n.*by voice: (\S+)\n`).FindStringSubmatch(string(out.Contents()))
		Expect(said).To(HaveLen(3))
		for _, name := range []string{"bob", "carol"} {
			answer, err := secrets.Give(said[1], said[2], name, people[name])
			Expect(err).NotTo(HaveOccurred())
			_, err = fmt.Fprintln(typed, answer)
			Expect(err).NotTo(HaveOccurred())
		}
		Eventually(ended, "10s").Should(Receive(BeNil()))
		service, err = kept.Open(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(service.Close()).To(Succeed())
	})
})
