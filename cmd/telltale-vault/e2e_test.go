package main

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/operation"
)

func checkAssertion(raw string, key *rsa.PublicKey) error {
	_, err := jwt.Parse(raw, func(*jwt.Token) (any, error) { return key, nil }, jwt.WithIssuer("1234"), jwt.WithExpirationRequired(), jwt.WithValidMethods([]string{"RS256"}))
	return err
}

var _ = Describe("two organizations with one secret", Ordered, ContinueOnFailure, func() {
	ctx := context.Background()
	var w *world
	BeforeAll(func() { w = newWorld(ctx) })

	token := client.Wish{Secret: "github-app-key", Operation: "github-token", Input: map[string]any{"repository": "deploy"}, Reason: "deploy v1.4.0"}
	ask := func(who string, wish client.Wish) *client.Asked {
		GinkgoHelper()
		return must(client.Ask(ctx, w.people[who].node, wish))
	}
	approve := func(who, id string) error {
		p := w.people[who]
		return client.Approve(ctx, p.node, http.DefaultClient, p.share, id)
	}
	result := func(who string, asked *client.Asked) func() (string, error) {
		return func() (string, error) {
			text, err := client.Result(ctx, w.people[who].node, asked)
			return string(text), err
		}
	}

	It("does an operation that people and vaults of both agreed to, and shows the secret to nobody", func() {
		asked := ask("acme/deploy-job", token)
		Eventually(func() error { return approve("acme/alice-iphone", asked.ID) }, patience, "500ms").Should(Succeed())
		Consistently(func() error { _, err := result("acme/deploy-job", asked)(); return err }, "3s", "500ms").Should(MatchError(client.ErrNoResult))
		Eventually(func() error { return approve("partner/carol-iphone", asked.ID) }, patience, "500ms").Should(Succeed())
		var text string
		Eventually(func() (err error) { text, err = result("acme/deploy-job", asked)(); return err }, patience, "500ms").Should(Succeed())
		var given operation.Token
		Expect(json.Unmarshal([]byte(text), &given)).To(Succeed())
		Expect(given.Token).To(Equal("ghs_for_the_job"))
		Expect(w.requests).To(Equal([]string{`/app/installations/5678/access_tokens {"permissions":{"contents":"read"},"repositories":["deploy"]}`}))

		// Neither the key nor the token is in anything that was written or said.
		key := bytes.Split(w.app, []byte("\n"))[5]
		Expect(filepath.WalkDir(w.directory, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			data, err := os.ReadFile(path)
			Expect(bytes.Contains(data, key)).To(BeFalse(), path)
			Expect(bytes.Contains(data, []byte("ghs_for_the_job"))).To(BeFalse(), path)
			return err
		})).To(Succeed())
		for name, p := range w.processes {
			Expect(strings.Contains(p.output.String(), string(key))).To(BeFalse(), name)
		}
	})

	It("counts the approval of a Mac without evidence from Apple, since the policy needs none", func() {
		Expect(w.people["partner/dan-mac"].member.Device.Attested()).To(BeFalse())
		asked := ask("acme/deploy-job", token)
		Eventually(func() error { return approve("acme/alice-iphone", asked.ID) }, patience, "500ms").Should(Succeed())
		Eventually(func() error { return approve("partner/dan-mac", asked.ID) }, patience, "500ms").Should(Succeed())
		Eventually(func() error { _, err := result("acme/deploy-job", asked)(); return err }, patience, "500ms").Should(Succeed())
	})

	attackSpecs(ctx, func() *world { return w })
	Describe("a vault that lies", func() { liarSpecs(ctx, func() *world { return w }) })
	Describe("a hub", Ordered, func() { hubSpecs(ctx, func() *world { return w }) })
	upgradeSpecs(ctx, func() *world { return w })
})
