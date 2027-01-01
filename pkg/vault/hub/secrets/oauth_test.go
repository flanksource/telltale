package secrets

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/operation"
)

// signIn is a service that takes each refresh token once, and ends the login when it
// sees one again.
type signIn struct {
	*httptest.Server
	mu      sync.Mutex
	refresh string
	ended   bool
	asked   int
	// during is called while a request waits for its answer.
	during func()
}

func newSignIn() *signIn {
	s := &signIn{refresh: "refresh-0"}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked++
		if s.during != nil {
			s.during()
		}
		if s.ended || r.PostFormValue("refresh_token") != s.refresh {
			s.ended = true
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		s.refresh = fmt.Sprintf("refresh-%d", s.asked)
		_, _ = fmt.Fprintf(w, `{"access_token":"access-%d","token_type":"Bearer","expires_in":3600,"refresh_token":%q}`, s.asked, s.refresh)
	}))
	return s
}

var _ = Describe("a login that an offline hub keeps", func() {
	const name = "acme/mail"
	var (
		ctx      context.Context
		settings *Settings
		service  *Service
		server   *signIn
		now      time.Time
	)
	alice, gateway := person("alice@acme.com"), machine("tag:gateway")
	open := func() {
		GinkgoHelper()
		var err error
		service, err = settings.Open(ctx)
		Expect(err).NotTo(HaveOccurred())
		service.http = server.Client()
		service.now = func() time.Time { return now }
	}
	login := func(refresh string) []byte {
		return fmt.Appendf(nil, `{"tokenUrl":%q,"client":{"id":"hub","secret":"s3cret"},"refreshToken":%q}`, server.URL+"/token", refresh)
	}
	issue := func(ctx context.Context) (string, error) {
		given, err := service.Do(ctx, gateway, Issue, Ask{Name: name})
		if err != nil {
			return "", err
		}
		return given.(*operation.Token).Token, nil
	}
	log := func() string {
		GinkgoHelper()
		text, err := os.ReadFile(settings.Log)
		Expect(err).NotTo(HaveOccurred())
		return string(text)
	}

	BeforeEach(func() {
		ctx, now = context.Background(), time.Now()
		server = newSignIn()
		DeferCleanup(server.Close)
		directory := GinkgoT().TempDir()
		settings = &Settings{
			File: filepath.Join(directory, "secrets"), Key: newKey(filepath.Join(directory, "key")), Log: filepath.Join(directory, "log"),
			Rules: write(filepath.Join(directory, "rules.cedar"), rules+`
@id("mail") permit (principal, action == Action::"issue", resource == Secret::"acme/mail") when { principal.groups.contains("tag:gateway") };`),
			Operations: map[string]map[string]json.RawMessage{name: {"oauth": json.RawMessage(`{}`)}},
		}
		open()
		DeferCleanup(func() { _ = service.Close() })
		Expect(service.Do(ctx, alice, Put, Ask{Name: name, Value: login("refresh-0")})).To(Equal(&Changed{Version: 1}))
	})

	It("keeps a replaced refresh token in place of the old one, also after a restart", func() {
		Expect(issue(ctx)).To(Equal("access-1"))
		Expect(service.Do(ctx, alice, Show, Ask{Name: name})).To(And(HaveField("Active", 2), HaveField("Versions", HaveExactElements(HaveField("Version", 2)))))
		Expect(service.Close()).To(Succeed())
		open()
		Expect(issue(ctx)).To(Equal("access-2"))
		now = now.Add(time.Hour)
		Expect(issue(ctx)).To(Equal("access-3"))
		Expect(server.ended).To(BeFalse())
	})

	It("has each renewal in the log, and no token", func() {
		Expect(issue(ctx)).To(Equal("access-1"))
		lines := strings.Split(strings.TrimSpace(log()), "\n")
		Expect(lines[len(lines)-2]).To(And(ContainSubstring(`"action":"issue"`), ContainSubstring(`"version":1`)))
		Expect(lines[len(lines)-1]).To(And(ContainSubstring(`"action":"renew"`), ContainSubstring(`"version":2`)))
		Expect(log()).NotTo(Or(ContainSubstring("access-"), ContainSubstring("refresh-"), ContainSubstring("s3cret")))
	})

	It("renews once for everybody who asks at the same time", func() {
		var all sync.WaitGroup
		given := make([]string, 10)
		for i := range given {
			all.Go(func() {
				defer GinkgoRecover()
				var err error
				given[i], err = issue(ctx)
				Expect(err).NotTo(HaveOccurred())
			})
		}
		all.Wait()
		Expect(given).To(HaveEach("access-1"))
		Expect(server.asked).To(Equal(1))
	})

	It("keeps the new refresh token when whoever asked has left", func() {
		leaving, leave := context.WithCancel(ctx)
		server.during = leave
		_, _ = issue(leaving)
		server.during = nil
		now = now.Add(time.Hour)
		Expect(issue(ctx)).To(Equal("access-2"))
	})

	It("leaves a login alone that somebody activated during a renewal", func() {
		server.during = func() {
			server.during = nil
			Expect(service.Do(ctx, alice, Put, Ask{Name: name, Value: login("another")})).To(Equal(&Changed{Version: 2}))
			Expect(service.Do(ctx, alice, Activate, Ask{Name: name, Version: 2})).To(Equal(&Changed{Version: 2}))
		}
		Expect(issue(ctx)).To(Equal("access-1"))
		Expect(service.Do(ctx, alice, Show, Ask{Name: name})).To(And(HaveField("Active", 2), HaveField("Versions", HaveExactElements(HaveField("Version", 2), HaveField("Version", 3)))))
	})

	It("says to sign in again once the service ended the login, and works after that", func() {
		server.ended = true
		_, err := issue(ctx)
		Expect(err).To(MatchError(ContainSubstring("sign in again")))
		Expect(server.asked).To(Equal(1))

		server.ended, server.refresh = false, "fresh"
		Expect(service.Do(ctx, alice, Put, Ask{Name: name, Value: login("fresh")})).To(Equal(&Changed{Version: 2}))
		Expect(service.Do(ctx, alice, Activate, Ask{Name: name, Version: 2})).To(Equal(&Changed{Version: 2}))
		Expect(issue(ctx)).To(Equal("access-2"))
	})

	It("gives no token if the new login cannot be saved", func() {
		service.store.path = filepath.Join(filepath.Dir(settings.File), "gone", "secrets")
		_, err := issue(ctx)
		Expect(err).To(MatchError(ContainSubstring("could not be saved")))
		Expect(err.Error()).NotTo(ContainSubstring("refresh-"))
	})
})
