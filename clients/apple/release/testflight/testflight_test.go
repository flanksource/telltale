package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestTestFlight(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "TestFlight") }

type upload struct{ number, state string }

// apple answers as App Store Connect does, to the key that it knows.
type apple struct {
	key     *ecdsa.PrivateKey
	apps    map[string]string
	uploads map[string][]upload
	drops   int
	refuses bool
}

func (a *apple) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer GinkgoRecover()
	if a.drops > 0 {
		a.drops--
		connection, _, err := w.(http.Hijacker).Hijack()
		Expect(err).NotTo(HaveOccurred())
		Expect(connection.Close()).To(Succeed())
		return
	}
	token, err := jwt.Parse(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), func(*jwt.Token) (any, error) { return &a.key.PublicKey, nil },
		jwt.WithAudience("appstoreconnect-v1"), jwt.WithIssuer("issuer"), jwt.WithExpirationRequired(), jwt.WithValidMethods([]string{"ES256"}))
	Expect(err).NotTo(HaveOccurred())
	Expect(token.Header).To(HaveKeyWithValue("kid", "KEYID12345"))
	data := []any{}
	switch {
	case a.refuses:
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errors":[{"code":"FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED","detail":"A required agreement is missing or has expired."}]}`))
		return
	case r.URL.Path == "/v1/apps":
		for id, app := range a.apps {
			if strings.HasPrefix(app, r.FormValue("filter[bundleId]")) {
				data = append(data, map[string]any{"id": id, "attributes": map[string]any{"bundleId": app}})
			}
		}
	case r.URL.Path == "/v1/apps/42/buildUploads" && r.FormValue("filter[platform]") == "IOS":
		for _, u := range a.uploads[r.FormValue("filter[cfBundleShortVersionString]")] {
			data = append(data, map[string]any{"attributes": map[string]any{"cfBundleVersion": u.number, "state": map[string]any{"state": u.state}}})
		}
	default:
		http.NotFound(w, r)
		return
	}
	Expect(json.NewEncoder(w).Encode(map[string]any{"data": data})).To(Succeed())
}

var _ = Describe("the build for TestFlight", func() {
	var (
		at  *apple
		it  build
		ctx = context.Background()
	)

	BeforeEach(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		at = &apple{key: key, apps: map[string]string{"42": bundle, "43": bundle + ".beta"}, uploads: map[string][]upload{}}
		server := httptest.NewServer(at)
		DeferCleanup(server.Close)
		der, err := x509.MarshalPKCS8PrivateKey(key)
		Expect(err).NotTo(HaveOccurred())
		file := filepath.Join(GinkgoT().TempDir(), "notary.p8")
		Expect(os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)).To(Succeed())
		it, err = read(func(name string) string {
			return map[string]string{"NOTARY_KEY_FILE": file, "NOTARY_KEY_ID": "KEYID12345", "NOTARY_ISSUER_ID": "issuer", "VERSION": "1.2.3-rc.4", "BUILD_NUMBER": "12.1"}[name]
		})
		Expect(err).NotTo(HaveOccurred())
		it.url, it.pause = server.URL, 0
	})

	DescribeTable("is taken", func(before ...upload) {
		at.uploads = map[string][]upload{"1.2.3": before, "1.2.2": {{"99.1", "COMPLETE"}}}
		Expect(it.check(ctx)).To(Succeed())
	},
		Entry("as the first of its version"),
		Entry("after lower ones, which are compared as numbers", upload{"9.3", "COMPLETE"}, upload{"12", "COMPLETE"}),
		Entry("with a number whose upload failed", upload{"12.1", "FAILED"}),
		Entry("with a number whose upload broke off", upload{"12.1", "AWAITING_UPLOAD"}),
	)

	DescribeTable("is refused", func(before upload) {
		at.uploads["1.2.3"] = []upload{before}
		Expect(it.check(ctx)).To(MatchError(And(ContainSubstring("build 12.1 of version 1.2.3"), ContainSubstring("build "+before.number+" already"))))
	},
		Entry("with a number that Apple has", upload{"12.1", "COMPLETE"}),
		Entry("with a number that Apple is looking at", upload{"12.1", "PROCESSING"}),
		Entry("with a lower number", upload{"12.2", "COMPLETE"}),
		Entry("with a lower number of fewer parts", upload{"13", "COMPLETE"}),
	)

	It("says how to create an app that Apple doesn't have", func() {
		delete(at.apps, "42")
		Expect(it.check(ctx)).To(MatchError(And(ContainSubstring("no app "+bundle+" "), ContainSubstring("clients/apple/TESTFLIGHT.md"))))
	})

	It("says why Apple refuses the key", func() {
		at.refuses = true
		Expect(it.check(ctx)).To(MatchError(ContainSubstring("A required agreement is missing or has expired")))
	})

	It("asks again when the network drops", func() {
		at.drops = 2
		Expect(it.check(ctx)).To(Succeed())
	})

	It("needs all of its settings", func() {
		_, err := read(func(string) string { return "" })
		Expect(err).To(MatchError(ContainSubstring("NOTARY_KEY_FILE")))
	})

	Describe("when it is sent", func() {
		// The command succeeds only on the run that succeeds names, and later.
		send := func(succeeds string) (int, error) {
			log := filepath.Join(GinkgoT().TempDir(), "runs")
			err := it.send(ctx, []string{"sh", "-c", `echo run >> "$0"; [ "$(wc -l < "$0")" -ge "$1" ]`, log, succeeds})
			runs, readErr := os.ReadFile(log)
			Expect(readErr).NotTo(HaveOccurred())
			return strings.Count(string(runs), "run"), err
		}

		It("is sent once", func() {
			runs, err := send("1")
			Expect(err).NotTo(HaveOccurred())
			Expect(runs).To(Equal(1))
		})

		It("is sent again after a failure", func() {
			at.drops = 1
			runs, err := send("3")
			Expect(err).NotTo(HaveOccurred())
			Expect(runs).To(Equal(3))
		})

		It("is not sent again if Apple has it all the same", func() {
			at.uploads["1.2.3"] = []upload{{"12.1", "PROCESSING"}}
			runs, err := send("9")
			Expect(err).NotTo(HaveOccurred())
			Expect(runs).To(Equal(1))
		})

		It("fails after three times", func() {
			at.uploads["1.2.3"] = []upload{{"12", "COMPLETE"}}
			runs, err := send("9")
			Expect(err).To(MatchError(ContainSubstring("3 times")))
			Expect(runs).To(Equal(3))
		})
	})
})
