package secrets

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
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

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/operation"
)

func TestSecrets(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Secrets of an offline hub")
}

const rules = `
@id("admins") permit (principal, action in [Action::"list", Action::"info", Action::"put", Action::"activate", Action::"delete"], resource)
when { principal.subject == "alice@acme.com" };
@id("database") permit (principal, action == Action::"get", resource == Secret::"acme/database")
when { principal.subject == "alice@acme.com" || principal.groups.contains("tag:app") };
@id("push") permit (principal, action == Action::"issue", resource == Secret::"telltale/apns")
when { principal.groups.contains("tag:public-hub") };
@id("payments") permit (principal, action == Action::"call", resource == Secret::"acme/payments")
when { context has path && context.path like "/read/*" };
`

func person(login string) *identity.Caller {
	return &identity.Caller{Provider: "tailnet", Subject: login, Claims: jwt.MapClaims{"node": "mac.acme.ts.net", "login": login, "groups": []any{}}}
}

func machine(tag string) *identity.Caller {
	return &identity.Caller{Provider: "tailnet", Subject: "server.acme.ts.net", Claims: jwt.MapClaims{"node": "server.acme.ts.net", "groups": []any{tag}}}
}

func write(path, text string) string {
	ExpectWithOffset(1, os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
	return path
}

func newKey(path string) json.RawMessage {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	write(path, base64.URLEncoding.EncodeToString(key))
	return json.RawMessage(`{"insecure":{"file":"` + path + `"}}`)
}

func applePEM() []byte {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	der, err := x509.MarshalPKCS8PrivateKey(key)
	Expect(err).NotTo(HaveOccurred())
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

var _ = Describe("an offline hub's secrets", func() {
	var (
		ctx       context.Context
		directory string
		settings  *Settings
		service   *Service
		alice     *identity.Caller
	)
	open := func() {
		var err error
		service, err = settings.Open(ctx)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
	}
	do := func(caller *identity.Caller, action Action, ask Ask) (any, error) {
		return service.Do(ctx, caller, action, ask)
	}
	put := func(name, value string) int {
		changed, err := do(alice, Put, Ask{Name: name, Value: []byte(value)})
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		return changed.(*Changed).Version
	}
	entries := func() (found []Attempt) {
		text, err := os.ReadFile(settings.Log)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		for line := range strings.Lines(string(text)) {
			var e Attempt
			ExpectWithOffset(1, json.Unmarshal([]byte(line), &e)).To(Succeed(), line)
			found = append(found, e)
		}
		return found
	}

	BeforeEach(func(spec SpecContext) {
		ctx, directory, alice = context.Background(), GinkgoT().TempDir(), person("alice@acme.com")
		settings = &Settings{
			File: filepath.Join(directory, "secrets"), Key: newKey(filepath.Join(directory, "key")),
			Rules: write(filepath.Join(directory, "rules.cedar"), rules), Log: filepath.Join(directory, "log"),
			Operations: map[string]map[string]json.RawMessage{"telltale/apns": {"apns": json.RawMessage(`{"keyId":"ABC123DEFG","teamId":"TEAM123456"}`)}},
		}
		open()
		DeferCleanup(func() { _ = service.Close() })
	})

	It("keeps versions, of which one is active, and never uses a number again", func() {
		Expect(put("acme/database", "one")).To(Equal(1))
		Expect(put("acme/database", "two")).To(Equal(2))
		Expect(do(alice, Get, Ask{Name: "acme/database"})).To(Equal(&Value{Version: 1, Value: []byte("one")}))
		Expect(do(alice, Activate, Ask{Name: "acme/database", Version: 2})).To(Equal(&Changed{Version: 2}))
		Expect(do(alice, Get, Ask{Name: "acme/database", Have: 1})).To(Equal(&Value{Version: 2, Value: []byte("two")}))
		Expect(do(alice, Get, Ask{Name: "acme/database", Have: 2})).To(Equal(&Value{Version: 2}))
		_, err := do(alice, Delete, Ask{Name: "acme/database", Version: 2})
		Expect(err).To(MatchError(ContainSubstring("is active")))
		Expect(put("acme/database", "three")).To(Equal(3))
		Expect(do(alice, Delete, Ask{Name: "acme/database", Version: 3})).To(Equal(&Changed{Version: 3}))

		Expect(service.Close()).To(Succeed())
		open()
		Expect(put("acme/database", "four")).To(Equal(4))
		Expect(do(alice, Get, Ask{Name: "acme/database"})).To(Equal(&Value{Version: 2, Value: []byte("two")}))
		info, err := do(alice, Show, Ask{Name: "acme/database"})
		Expect(err).NotTo(HaveOccurred())
		Expect(info).To(And(HaveField("Active", 2), HaveField("Versions", HaveExactElements(HaveField("Version", 1), HaveField("Version", 2), HaveField("Version", 4)))))
		for _, version := range []int{0, 3, 9} {
			_, err := do(alice, Activate, Ask{Name: "acme/database", Version: version})
			Expect(err).To(MatchError(ErrNotFound))
		}
	})

	It("has no name or value on disk that can be read, and notices a change to it", func() {
		put("acme/database", "correct horse")
		text, err := os.ReadFile(settings.File)
		Expect(err).NotTo(HaveOccurred())
		for _, plain := range []string{"acme/database", "correct horse", "alice"} {
			Expect(operation.Reveals(text, []byte(plain))).To(BeFalse(), plain)
		}
		Expect(service.Close()).To(Succeed())

		var kept map[string]any
		Expect(json.Unmarshal(text, &kept)).To(Succeed())
		sealed, err := base64.StdEncoding.DecodeString(kept["ciphertext"].(string))
		Expect(err).NotTo(HaveOccurred())
		sealed[0] ^= 1
		kept["ciphertext"] = sealed
		changed, err := json.Marshal(kept)
		Expect(err).NotTo(HaveOccurred())
		write(settings.File, string(changed))
		_, err = settings.Open(ctx)
		Expect(err).To(MatchError(ContainSubstring("it was changed")))

		write(settings.File, string(text))
		right := settings.Key
		settings.Key = newKey(filepath.Join(directory, "another"))
		_, err = settings.Open(ctx)
		Expect(err).To(MatchError(ContainSubstring("key does not open it")))
		settings.Key = right
		open()
		Expect(do(alice, Get, Ask{Name: "acme/database"})).To(HaveField("Value", []byte("correct horse")))
	})

	It("is open in one process at a time", func() {
		_, err := settings.Open(ctx)
		Expect(err).To(MatchError(ContainSubstring("another hub has")))
	})

	DescribeTable("does only what a rule permits", func(caller *identity.Caller, action Action, name string, allowed bool) {
		put("acme/database", "one")
		put("telltale/apns", string(applePEM()))
		before := len(entries())
		_, err := do(caller, action, Ask{Name: name, Version: 1, Value: []byte("x")})
		if allowed {
			Expect(err).NotTo(HaveOccurred())
		} else {
			Expect(err).To(MatchError(ErrRefused))
		}
		Expect(entries()[before:]).To(HaveExactElements(And(HaveField("Who", "tailnet/"+caller.Subject), HaveField("Action", action), HaveField("Secret", name), HaveField("Allowed", allowed))))
	},
		Entry("an administrator describes one", person("alice@acme.com"), Show, "telltale/apns", true),
		Entry("an administrator does not read what no rule lets them", person("alice@acme.com"), Get, "telltale/apns", false),
		Entry("somebody else", person("mallory@acme.com"), Get, "acme/database", false),
		Entry("somebody else, for a secret that is not there", person("mallory@acme.com"), Get, "acme/nothing", false),
		Entry("the app", machine("tag:app"), Get, "acme/database", true),
		Entry("the app does not change it", machine("tag:app"), Put, "acme/database", false),
		Entry("the public hub gets a token", machine("tag:public-hub"), Issue, "telltale/apns", true),
		Entry("the public hub does not get the key", machine("tag:public-hub"), Get, "telltale/apns", false),
		Entry("the app does not get a token", machine("tag:app"), Issue, "telltale/apns", false),
	)

	It("lists what the caller may see, and refuses whoever is nobody", func() {
		put("acme/database", "one")
		put("acme/other", "one")
		Expect(do(alice, List, Ask{})).To(HaveExactElements(HaveField("Name", "acme/database"), HaveField("Name", "acme/other")))
		Expect(do(person("mallory@acme.com"), List, Ask{})).To(BeEmpty())
		_, err := do(nil, List, Ask{})
		Expect(err).To(MatchError(ErrRefused))
	})

	It("has rules decide on what is asked for", func() {
		put("acme/payments", "one")
		_, err := do(alice, Call, Ask{Name: "acme/payments", Input: map[string]any{"method": "GET", "path": "/write/1"}})
		Expect(err).To(MatchError(ErrRefused))
		_, err = do(alice, Call, Ask{Name: "acme/payments", Input: map[string]any{"method": "GET", "path": "/read/1"}})
		Expect(err).To(MatchError(ErrNotFound))
		Expect(err).To(MatchError(ContainSubstring("no operation of kind call")))
	})

	It("does not take a rule for one signature as one for a list", func() {
		both, err := ParseRules("rules", []byte(`@id("one") permit (principal, action == Action::"sign", resource);`))
		Expect(err).NotTo(HaveOccurred())
		list := map[string]any{"digests": strings.Repeat("ab", 32) + "  app.zip"}
		Expect(both.decide(alice, SignBatch, "acme/release", list).Allow).To(BeFalse())
		files, err := ParseRules("rules", []byte(`@id("files") permit (principal, action == Action::"sign-batch", resource) when { context has digests && context.digests like "*  app.zip" };`))
		Expect(err).NotTo(HaveOccurred())
		Expect(files.decide(alice, SignBatch, "acme/release", list).Allow).To(BeTrue())
		Expect(files.decide(alice, SignBatch, "acme/release", map[string]any{"digests": "x"}).Allow).To(BeFalse())
		Expect(files.decide(alice, Sign, "acme/release", list).Allow).To(BeFalse())
	})

	It("does nothing that the log does not have", func() {
		put("acme/database", "one")
		Expect(service.journal.file.Close()).To(Succeed())
		broken, err := os.Open(settings.Log)
		Expect(err).NotTo(HaveOccurred())
		service.journal.file = broken // It can only be read, as if the disk were full.
		for action, ask := range map[Action]Ask{
			Get: {Name: "acme/database"}, Put: {Name: "acme/database", Value: []byte("two")}, List: {}, Show: {Name: "acme/database"},
			Activate: {Name: "acme/database", Version: 1}, Issue: {Name: "acme/database"},
		} {
			answer, err := do(alice, action, ask)
			Expect(err).To(HaveOccurred(), string(action))
			if action != List {
				Expect(answer).To(BeNil(), string(action))
			}
		}
		Expect(service.store.Info("acme/database")).To(HaveField("Versions", HaveLen(1)))
	})

	It("starts a new line after one that a crash cut off", func() {
		put("acme/database", "one")
		Expect(service.Close()).To(Succeed())
		file, err := os.OpenFile(settings.Log, os.O_APPEND|os.O_WRONLY, 0)
		Expect(err).NotTo(HaveOccurred())
		_, err = file.WriteString(`{"time":`)
		Expect(err).NotTo(HaveOccurred())
		Expect(file.Close()).To(Succeed())
		open()
		put("acme/database", "two")
		text, err := os.ReadFile(settings.Log)
		Expect(err).NotTo(HaveOccurred())
		lines := strings.Split(strings.TrimSpace(string(text)), "\n")
		Expect(lines).To(HaveLen(3))
		Expect(json.Valid([]byte(lines[2]))).To(BeTrue())
	})

	Describe("moving to another machine", func() {
		var people map[string]*ecdh.PrivateKey
		BeforeEach(func() {
			people = map[string]*ecdh.PrivateKey{}
			settings.Recovery = &Administrators{Need: 2, Keys: map[string][]byte{}}
			for _, name := range []string{"alice", "bob", "carol"} {
				key, err := ecdh.P256().GenerateKey(rand.Reader)
				Expect(err).NotTo(HaveOccurred())
				people[name], settings.Recovery.Keys[name] = key, key.PublicKey().Bytes()
			}
			// The file was made without administrators, and gets them now.
			put("acme/database", "one")
			Expect(service.Close()).To(Succeed())
			open()
			Expect(service.Close()).To(Succeed())
			settings.Key = newKey(filepath.Join(directory, "new machine"))
		})

		It("takes two of three administrators", func() {
			key, err := settings.OpenKey(ctx)
			Expect(err).NotTo(HaveOccurred())
			r, err := Recover(settings.File)
			Expect(err).NotTo(HaveOccurred())
			answer := func(name string) string {
				given, err := Give(r.Request(), " "+strings.ToUpper(r.Code())+"\n", name, people[name])
				ExpectWithOffset(1, err).NotTo(HaveOccurred())
				return given
			}
			Expect(r.Finish(ctx, key, []string{answer("alice")})).To(MatchError(ContainSubstring("1 of the 2 shares")))
			Expect(r.Finish(ctx, key, []string{answer("alice"), answer("alice")})).To(MatchError(ContainSubstring("twice")))
			_, err = settings.Open(ctx)
			Expect(err).To(HaveOccurred())
			Expect(r.Finish(ctx, key, []string{answer("alice"), answer("carol")})).To(Succeed())
			open()
			Expect(do(alice, Get, Ask{Name: "acme/database"})).To(HaveField("Value", []byte("one")))
		})

		It("does not take an answer for somebody else's request", func() {
			ours, err := Recover(settings.File)
			Expect(err).NotTo(HaveOccurred())
			theirs, err := Recover(settings.File)
			Expect(err).NotTo(HaveOccurred())
			_, err = Give(theirs.Request(), ours.Code(), "alice", people["alice"])
			Expect(err).To(MatchError(ContainSubstring("another code")))
			_, err = Give(ours.Request(), ours.Code(), "alice", people["bob"])
			Expect(err).To(HaveOccurred())
			given, err := Give(ours.Request(), ours.Code(), "alice", people["alice"])
			Expect(err).NotTo(HaveOccurred())
			key, err := settings.OpenKey(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(theirs.Finish(ctx, key, []string{given, given})).NotTo(Succeed())
		})

		It("leaves out an administrator who was taken away", func() {
			settings.Key = json.RawMessage(`{"insecure":{"file":"` + filepath.Join(directory, "key") + `"}}`)
			dave, err := ecdh.P256().GenerateKey(rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			delete(settings.Recovery.Keys, "carol")
			settings.Recovery.Keys["dave"] = dave.PublicKey().Bytes()
			open()
			r, err := Recover(settings.File)
			Expect(err).NotTo(HaveOccurred())
			_, err = Give(r.Request(), r.Code(), "carol", people["carol"])
			Expect(err).To(MatchError(ContainSubstring("carol holds no share")))
			_, err = Give(r.Request(), r.Code(), "dave", dave)
			Expect(err).NotTo(HaveOccurred())
		})
	})

	It("answers over HTTP only with its header, and by POST", func() {
		send := func(method, path, header, body string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
			if header != "" {
				r.Header.Set(Header, header)
			}
			w := httptest.NewRecorder()
			service.ServeHTTP(w, r)
			return w
		}
		Expect(send("POST", "/v1/secrets/list", "", "{}").Code).To(Equal(http.StatusForbidden))
		Expect(send("GET", "/v1/secrets/list", HeaderValue, "{}").Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(send("POST", "/v1/secrets/reveal", HeaderValue, "{}").Code).To(Equal(http.StatusNotFound))
		Expect(send("POST", "/v1/secrets/get", HeaderValue, `{"nam":"a"}`).Code).To(Equal(http.StatusBadRequest))
		// No door says who this is.
		Expect(send("POST", "/v1/secrets/list", HeaderValue, "{}").Code).To(Equal(http.StatusForbidden))
	})

	Describe("with the workloads of a broker beside a tailnet", func() {
		reader := func(role, issuer, subject string) *identity.Caller {
			return &identity.Caller{Provider: Broker, Subject: "workload:" + role + ":" + issuer + "/" + subject, Claims: jwt.MapClaims{"role": role, "issuer": issuer, "subject": subject}}
		}
		gateway := "system:serviceaccount:ai:gateway"
		use := func(document string) {
			GinkgoHelper()
			Expect(service.Close()).To(Succeed())
			write(settings.Rules, document)
			open()
		}

		It("does not start with rules that let both in alike", func() {
			Expect(service.ForBroker()).To(MatchError(ContainSubstring("callers on the tailnet and to those of the broker alike")))
			use(`@id("a") permit (principal is Workload, action == Action::"get", resource);
@id("b") permit (principal is BrokerWorkload, action == Action::"get", resource);
@id("c") forbid (principal, action == Action::"delete", resource);`)
			Expect(service.ForBroker()).To(Succeed())
		})

		It("tells one from the other whatever its name is, in rules and in the log", func() {
			put("acme/database", "one")
			use(`@id("tailnet") permit (principal is Workload, action == Action::"get", resource) when { principal.subject == "` + gateway + `" || principal.groups.contains("tag:app") };
@id("broker") permit (principal is BrokerWorkload, action == Action::"list", resource)
when { principal.role == "reader" && principal.issuer == "cluster" && principal.subject == "` + gateway + `" };`)
			before := len(entries())
			ofBroker := reader("reader", "cluster", gateway)
			ofBroker.Claims["groups"] = []any{"tag:app"}
			_, err := do(ofBroker, Get, Ask{Name: "acme/database"})
			Expect(err).To(MatchError(ErrRefused))
			Expect(do(ofBroker, List, Ask{})).To(HaveLen(1))
			for _, other := range []*identity.Caller{reader("other", "cluster", gateway), reader("reader", "elsewhere", gateway), reader("reader", "cluster", "system:serviceaccount:ai:other"), person(gateway)} {
				Expect(do(other, List, Ask{})).To(BeEmpty())
			}
			Expect(do(person(gateway), Get, Ask{Name: "acme/database"})).To(HaveField("Value", []byte("one")))
			Expect(entries()[before]).To(And(HaveField("Who", "broker/workload:reader:cluster/"+gateway), HaveField("Allowed", false)))
			Expect(entries()[len(entries())-1]).To(And(HaveField("Who", "tailnet/"+gateway), HaveField("Allowed", true)))
		})

		It("refuses a token over plain HTTP, whoever the caller is", func() {
			r := httptest.NewRequest("POST", "/v1/secrets/list", strings.NewReader("{}"))
			r.Header.Set(Header, HeaderValue)
			r.Header.Set("Authorization", "Bearer x")
			w := httptest.NewRecorder()
			service.ServeHTTP(w, r)
			Expect(w.Code).To(Equal(http.StatusBadRequest))
			Expect(w.Body.String()).To(ContainSubstring("must not go over plain HTTP"))
		})
	})

	DescribeTable("refuses rules that cannot be meant", func(document, why string) {
		_, err := ParseRules("rules", []byte(document))
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("none", ``, "no policies"),
		Entry("one without a name", `permit (principal, action == Action::"get", resource);`, "no @id"),
		Entry("an action that is not there", `@id("a") permit (principal, action == Action::"read", resource);`, "read"),
		Entry("something that no caller has", `@id("a") permit (principal, action == Action::"get", resource) when { principal.tags.contains("tag:app") };`, "tags"),
		Entry("every action", `@id("a") permit (principal, action, resource);`, "permits every action"),
		Entry("only refusals", `@id("a") forbid (principal, action, resource);`, "no rule permits anything"),
	)

	DescribeTable("refuses settings that cannot work", func(change func(*Settings), why string) {
		change(settings)
		Expect(settings.Validate()).To(MatchError(ContainSubstring(why)))
	},
		Entry("no rules", func(s *Settings) { s.Rules = "" }, "it needs a file, a key, rules and a log"),
		Entry("one file for both", func(s *Settings) { s.Log = s.File }, "are the same"),
		Entry("a key nowhere", func(s *Settings) { s.Key = json.RawMessage(`{"paper":{}}`) }, `cannot be in "paper"`),
		Entry("an enclave alone", func(s *Settings) { s.Key = json.RawMessage(`{"enclave":{"file":"a"}}`) }, "needs recovery"),
		Entry("an administrator alone", func(s *Settings) { s.Recovery = &Administrators{Need: 1, Keys: map[string][]byte{"a": nil, "b": nil}} }, "at least 2"),
		Entry("nobody to spare", func(s *Settings) { s.Recovery = &Administrators{Need: 2, Keys: map[string][]byte{"a": nil, "b": nil}} }, "one more"),
		Entry("an operation that is not there", func(s *Settings) { s.Operations["a"] = map[string]json.RawMessage{"reveal": nil} }, `no operation "reveal"`),
	)
})
