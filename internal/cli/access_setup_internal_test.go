package cli

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash/crc32"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	cloudgcp "github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/internal/accesssetup"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

const (
	testRing    = "projects/acme/locations/europe-west1/keyRings/access"
	testVersion = testRing + "/cryptoKeys/runners/cryptoKeyVersions/1"
)

func publicPEM(key *rsa.PrivateKey) string {
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	Expect(err).NotTo(HaveOccurred())
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func answerJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// bech32 is how age writes its keys.
func bech32(prefix string, data []byte) string {
	const letters = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	var values []byte
	bits, held := 0, 0
	for _, b := range data {
		for bits, held = bits+8, held<<8|int(b); bits >= 5; bits -= 5 {
			values = append(values, byte(held>>(bits-5))&31)
		}
	}
	values = append(values, byte(held<<(5-bits))&31)
	var checked []byte
	for _, c := range []byte(prefix) {
		checked = append(checked, c>>5)
	}
	checked = append(checked, 0)
	for _, c := range []byte(prefix) {
		checked = append(checked, c&31)
	}
	sum := 1
	for _, value := range append(append(checked, values...), 0, 0, 0, 0, 0, 0) {
		top := sum >> 25
		sum = (sum&0x1ffffff)<<5 ^ int(value)
		for i, generator := range []int{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3} {
			if top>>i&1 == 1 {
				sum ^= generator
			}
		}
	}
	text := []byte(prefix + "1")
	for _, value := range values {
		text = append(text, letters[value])
	}
	for i := range 6 {
		text = append(text, letters[(sum^1)>>(5*(5-i))&31])
	}
	return string(text)
}

var _ = Describe("setting up an access broker", func() {
	var (
		app, wrapping *rsa.PrivateKey
		text          string // the App's key as GitHub gives it
		kms, hub      *httptest.Server
		calls         []string
		manifest      map[string]any
		covers        []string
		setup         accessSetup
		out, said     bytes.Buffer
		lost          bool // whether the answer to the import is
		asked         int  // how often for the repositories
	)
	BeforeEach(func() {
		var err error
		app, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		wrapping, err = rsa.GenerateKey(rand.Reader, 3072)
		Expect(err).NotTo(HaveOccurred())
		text = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(app)}))
		calls, manifest, covers, lost, asked = nil, nil, []string{"one", "two"}, false, 0
		out.Reset()
		said.Reset()

		kms = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/v1/")
			calls = append(calls, r.Method+" "+path)
			switch {
			case r.Method == "GET" && strings.HasSuffix(path, "/cryptoKeys/runners"):
				answerJSON(w, 404, map[string]any{"error": map[string]any{"code": 404, "status": "NOT_FOUND"}})
			case strings.HasSuffix(path, "/importJobs"):
				answerJSON(w, 200, map[string]any{"name": testRing + "/importJobs/job", "state": "PENDING_GENERATION"})
			case strings.HasSuffix(path, "/importJobs/job"):
				answerJSON(w, 200, map[string]any{"name": testRing + "/importJobs/job", "state": "ACTIVE", "importMethod": "RSA_OAEP_3072_SHA256_AES_256", "publicKey": map[string]string{"pem": publicPEM(wrapping)}})
			case strings.HasSuffix(path, ":import") && lost:
				answerJSON(w, 400, map[string]any{"error": map[string]any{"code": 400, "message": "cut off"}})
			case strings.HasSuffix(path, ":import"):
				answerJSON(w, 200, map[string]any{"name": testVersion, "state": "PENDING_IMPORT"})
			case strings.HasSuffix(path, "/cryptoKeyVersions"):
				answerJSON(w, 200, map[string]any{"cryptoKeyVersions": []any{map[string]any{"name": testVersion, "state": "ENABLED"}}})
			case strings.HasSuffix(path, "/publicKey"):
				answerJSON(w, 200, map[string]any{"pem": publicPEM(app)})
			case strings.HasSuffix(path, ":asymmetricSign"):
				var asked struct {
					Digest struct {
						SHA256 []byte `json:"sha256"`
					} `json:"digest"`
				}
				Expect(json.NewDecoder(r.Body).Decode(&asked)).To(Succeed())
				signature, err := rsa.SignPKCS1v15(nil, app, crypto.SHA256, asked.Digest.SHA256)
				Expect(err).NotTo(HaveOccurred())
				answerJSON(w, 200, map[string]any{"signature": signature, "verifiedDigestCrc32c": true, "signatureCrc32c": fmt.Sprint(crc32.Checksum(signature, crc32.MakeTable(crc32.Castagnoli)))})
			case strings.HasSuffix(path, ":getIamPolicy"):
				answerJSON(w, 200, map[string]any{"etag": "BwX"})
			case path == testVersion:
				answerJSON(w, 200, map[string]any{"name": testVersion, "state": "ENABLED"})
			default:
				answerJSON(w, 200, map[string]any{})
			}
		}))
		DeferCleanup(kms.Close)

		hub = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.Method+" "+r.URL.Path)
			signed := func() {
				GinkgoHelper()
				proof := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
				Expect(proof).To(HaveLen(3))
				signature, err := base64.RawURLEncoding.DecodeString(proof[2])
				Expect(err).NotTo(HaveOccurred())
				digest := sha256.Sum256([]byte(proof[0] + "." + proof[1]))
				Expect(rsa.VerifyPKCS1v15(&app.PublicKey, crypto.SHA256, digest[:], signature)).To(Succeed())
			}
			switch r.URL.Path {
			case "/organizations/acme/settings/apps/new":
				Expect(json.Unmarshal([]byte(r.PostFormValue("manifest")), &manifest)).To(Succeed())
				http.Redirect(w, r, manifest["redirect_url"].(string)+"?code=the-code&state="+r.URL.Query().Get("state"), http.StatusFound)
			case "/app-manifests/the-code/conversions":
				answerJSON(w, 201, map[string]any{"id": 12, "slug": "acme-runners", "client_id": "Iv1.x", "client_secret": "the-client-secret", "pem": text})
			case "/app/installations":
				signed()
				answerJSON(w, 200, []any{map[string]any{"id": 34, "repository_selection": "selected", "account": map[string]any{"login": "Acme"}}})
			case "/app/installations/34/access_tokens":
				signed()
				answerJSON(w, 201, map[string]any{"token": "ghs_the-token"})
			case "/installation/repositories":
				list := []any{}
				for _, name := range covers {
					list = append(list, map[string]string{"name": name})
				}
				if asked++; asked == 2 {
					covers = []string{"one", "two"}
				}
				answerJSON(w, 200, map[string]any{"total_count": len(list), "repositories": list})
			case "/installation/token":
				w.WriteHeader(204)
			default:
				http.NotFound(w, r)
			}
		}))
		DeferCleanup(hub.Close)

		setup = accessSetup{
			poll: time.Millisecond,
			kms: func(context.Context) (*cloudgcp.KMSClient, error) {
				return cloudgcp.NewKMSClient(cloudgcp.Options{Endpoint: kms.URL})
			},
			github: accesssetup.GitHub{Web: hub.URL, API: hub.URL, Transport: http.DefaultTransport, Poll: time.Millisecond, Browse: func(page string) error {
				if strings.HasPrefix(page, hub.URL) {
					return nil
				}
				go func() {
					defer GinkgoRecover()
					// As a browser does with the page that sends itself.
					response, err := http.Get(page)
					Expect(err).NotTo(HaveOccurred())
					body, err := io.ReadAll(response.Body)
					Expect(err).NotTo(HaveOccurred())
					part := func(name string) string {
						return html.UnescapeString(regexp.MustCompile(name + `="([^"]*)"`).FindStringSubmatch(string(body))[1])
					}
					_, err = http.PostForm(part("action"), map[string][]string{"manifest": {part("value")}})
					Expect(err).NotTo(HaveOccurred())
				}()
				return nil
			}},
		}
	})

	run := func(args ...string) error {
		root := newAccessCommand(accessSignIn{})
		for _, command := range root.Commands() {
			if command.Name() == "github-app" || command.Name() == "oauth-client" || command.Name() == "signing-key" {
				root.RemoveCommand(command)
			}
		}
		root.AddCommand(setup.commands()...)
		root.SetContext(context.Background())
		root.SetOut(&out)
		root.SetErr(&said)
		root.SilenceUsage, root.SilenceErrors = true, true
		root.SetArgs(args)
		return root.Execute()
	}
	create := []string{"github-app", "create", "--organization", "acme", "--name", "acme-runners", "--secret", "runners", "--homepage", "https://acme.example.com",
		"--repository", "one,two", "--permission", "administration=write,metadata=read", "--key-ring", testRing, "--signer", "serviceAccount:broker@acme.iam.gserviceaccount.com", "--namespace", "access"}

	It("changes nothing before it is told to", func() {
		Expect(run(create...)).To(Succeed())
		Expect(said.String()).To(And(ContainSubstring("Let serviceAccount:broker@acme.iam.gserviceaccount.com sign"), ContainSubstring("Nothing was changed")))
		Expect(calls).To(Equal([]string{"GET " + testRing + "/cryptoKeys/runners"}))
		Expect(out.String()).To(BeEmpty())
	})

	DescribeTable("makes a GitHub App whose key only the KMS has, and gives its policy", func(change func()) {
		change()
		Expect(run(append(create, "--apply")...)).To(Succeed(), "%s", &said)
		Expect(manifest).To(And(HaveKeyWithValue("public", false), HaveKeyWithValue("default_permissions", map[string]any{"administration": "write", "metadata": "read"})))
		made, err := vaultpolicy.Decode(out.Bytes())
		Expect(err).NotTo(HaveOccurred())
		Expect(made.Validate()).To(Succeed())
		Expect(made.Namespace).To(Equal("access"))
		address, _ := made.KeyOf("runners")
		Expect(address).To(Equal("gcpkms://" + testVersion))
		Expect(made.Spec.Operations[0].GitHub).To(HaveValue(And(HaveField("AppID", "12"), HaveField("InstallationID", "34"))))
		Expect(calls).To(ContainElement("DELETE /installation/token"))
		for _, secret := range []string{"PRIVATE KEY", strings.Split(text, "\n")[1], "the-client-secret", "ghs_", "the-code"} {
			Expect(out.String() + said.String()).NotTo(ContainSubstring(secret))
		}
	},
		Entry("at once", func() {}),
		Entry("after the answer to the import was lost", func() { lost = true }),
	)

	It("waits until the App is on the repositories that it is for, and no others", func() {
		covers = []string{"one", "secret"}
		Expect(run(append(create, "--apply")...)).To(Succeed())
		Expect(said.String()).To(ContainSubstring("The App is on one, secret, and should be on one, two"))
	})

	Describe("with secrets in a file", func() {
		var directory, file string
		BeforeEach(func() {
			if _, err := exec.LookPath("sops"); err != nil {
				Skip("sops is not installed")
			}
			directory = GinkgoT().TempDir()
			file = filepath.Join(directory, "secrets.enc.yaml")
			key, err := ecdh.X25519().GenerateKey(rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			GinkgoT().Setenv("SOPS_AGE_KEY", strings.ToUpper(bech32("age-secret-key-", key.Bytes())))
			Expect(os.WriteFile(filepath.Join(directory, ".sops.yaml"), []byte("creation_rules:\n  - encrypted_regex: ^(data|stringData)$\n    age: "+bech32("age", key.PublicKey().Bytes())+"\n"), 0o600)).To(Succeed())
		})
		clear := func() string {
			GinkgoHelper()
			data, err := exec.Command("sops", "decrypt", file).Output()
			Expect(err).NotTo(HaveOccurred())
			return string(data)
		}

		It("adds each to the same Secret, encrypted", func() {
			Expect(run("signing-key", "create", "--secret-file", file, "--secret-name", "access", "--secret-namespace", "telltale-access")).To(Succeed())
			Expect(run("oauth-client", "create", "github", "--organization", "acme", "--name", "Acme", "--homepage", "https://acme.example.com", "--callback", "https://acme.example.com/callback", "--secret-file", file)).To(Succeed())
			Expect(manifest).To(And(HaveKeyWithValue("callback_urls", []any{"https://acme.example.com/callback"}), Not(HaveKey("default_permissions"))))
			Expect(clear()).To(And(ContainSubstring("BEGIN PRIVATE KEY"), ContainSubstring("GITHUB_CLIENT_SECRET: the-client-secret"), ContainSubstring("namespace: telltale-access")))
			raw, err := os.ReadFile(file)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw) + out.String() + said.String()).NotTo(Or(ContainSubstring("PRIVATE KEY"), ContainSubstring("the-client-secret")))
			Expect(out.String()).To(ContainSubstring("Iv1.x"))
		})

		It("makes nothing on GitHub that it could not keep", func() {
			Expect(os.Remove(filepath.Join(directory, ".sops.yaml"))).To(Succeed())
			Expect(run("oauth-client", "create", "github", "--organization", "acme", "--name", "Acme", "--homepage", "https://acme.example.com", "--callback", "https://acme.example.com/callback", "--secret-file", file, "--secret-name", "a", "--secret-namespace", "b")).NotTo(Succeed())
			Expect(calls).To(BeEmpty())
		})
	})

	DescribeTable("makes a Google client in a browser", func(page string, notes ...string) {
		chrome, err := exec.LookPath("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
		if err != nil {
			chrome, err = exec.LookPath("google-chrome")
			if err != nil {
				Skip("Chrome is not installed")
			}
		}
		document, err := os.ReadFile(filepath.Join("testdata", page))
		Expect(err).NotTo(HaveOccurred())
		var asked string
		cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/auth/clients/create" {
				asked = r.URL.Query().Get("project")
				_, _ = w.Write(document)
			}
		}))
		DeferCleanup(cloud.Close)
		google := accesssetup.Google{Console: cloud.URL, HeadlessChrome: chrome, Poll: 20 * time.Millisecond, Patience: 2 * time.Second, Tell: func(format string, args ...any) { _, _ = fmt.Fprintf(&said, format+"\n", args...) }}
		ctx, stop := context.WithTimeout(context.Background(), 50*time.Second)
		defer stop()
		made, err := google.Create(ctx, accesssetup.Client{Project: "acme", Name: "Access broker", Redirect: "https://access.example.com/callback"})
		Expect(err).NotTo(HaveOccurred())
		// The page puts what it was given into the ID.
		Expect(made.ID).To(And(ContainSubstring("webapplication0accessbroker0httpsaccessexamplecomcallback"), HaveSuffix(".apps.googleusercontent.com")))
		Expect(made.Secret).To(Equal("GOCSPX-fake-secret-of-a-test"))
		Expect(asked).To(Equal("acme"))
		for _, note := range notes {
			Expect(said.String()).To(ContainSubstring(note))
		}
		Expect(said.String()).NotTo(ContainSubstring("GOCSPX"))
	},
		Entry("where the form is as expected", "google-client.html", "Sign in to Google"),
		Entry("with the person's help where it is not", "google-client-changed.html", "The page is not as expected", "https://access.example.com/callback"),
	)
})
