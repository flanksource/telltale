package session_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/access/session"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

func TestSession(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access session")
}

const address = "https://broker.example.com"

// signIns is a broker's sign-in server, as strict as the real one: PKCE, a
// device key that every token needs, and refresh tokens that work once.
type signIns struct {
	sync.Mutex
	asked     url.Values
	code      string
	refresh   string
	issued    int
	seconds   int
	tokenType string
	ended     bool
	away      int // the status that every token is refused with, for a while
	last      *http.Request
}

func (s *signIns) RoundTrip(r *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, r)
	return recorder.Result(), nil
}

func (s *signIns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Lock()
	defer s.Unlock()
	s.last = r.Clone(context.Background())
	if r.URL.Path != oauth.TokenPath {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "[]")
		return
	}
	if s.away != 0 {
		http.Error(w, `{"error": "wait 10 seconds"}`, s.away)
		return
	}
	refuse := func(code string) { oauth.WriteError(w, http.StatusBadRequest, code, "no") }
	if err := r.ParseForm(); err != nil {
		refuse("invalid_request")
		return
	}
	proven, err := proof.Check(r.Header.Values(proof.Header), proof.Request{Method: r.Method, URL: address + r.URL.Path}, time.Now())
	if err != nil || proven.Device != s.asked.Get("dpop_jkt") {
		refuse("invalid_dpop_proof")
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	fits := r.PostForm.Get("client_id") == s.asked.Get("client_id")
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		fits = fits && s.code != "" && r.PostForm.Get("code") == s.code && r.PostForm.Get("redirect_uri") == s.asked.Get("redirect_uri") &&
			base64.RawURLEncoding.EncodeToString(sum[:]) == s.asked.Get("code_challenge")
		s.code = ""
	case "refresh_token":
		fits = fits && !s.ended && r.PostForm.Get("refresh_token") == s.refresh
		s.ended = !fits
	default:
		fits = false
	}
	if !fits {
		refuse("invalid_grant")
		return
	}
	s.issued++
	s.refresh = fmt.Sprint("refresh-", s.issued)
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fmt.Sprint("access-", s.issued), "token_type": s.tokenType, "expires_in": s.seconds, "refresh_token": s.refresh})
}

var _ = Describe("a session", func() {
	var (
		ctx     context.Context
		server  *signIns
		dir     string
		signing *session.Session
	)
	// browse is a person who agrees: the answer goes to where the client waits.
	answer := func(change func(url.Values)) func(string) error {
		return func(page string) error {
			asked, err := url.Parse(page)
			if err != nil {
				return err
			}
			server.Lock()
			server.asked, server.code = asked.Query(), "code"
			server.Unlock()
			query := url.Values{"code": {"code"}, "state": {asked.Query().Get("state")}, "iss": {address}}
			change(query)
			go func() {
				defer GinkgoRecover()
				got, err := http.Get(asked.Query().Get("redirect_uri") + "?" + query.Encode())
				if err == nil {
					_ = got.Body.Close()
				}
			}()
			return nil
		}
	}
	agree := answer(func(url.Values) {})
	open := func() *session.Session {
		return session.New(session.Options{Secrets: session.File(filepath.Join(dir, "session.json")), Lock: filepath.Join(dir, "session.lock"), Transport: server})
	}

	BeforeEach(func() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		DeferCleanup(cancel)
		server, dir = &signIns{seconds: 900, tokenType: "DPoP"}, GinkgoT().TempDir()
		signing = open()
	})

	It("signs in through the browser as the command line, with a key of this device", func() {
		var page string
		Expect(signing.Login(ctx, address, func(at string) error { page = at; return agree(at) })).To(Succeed())
		asked, err := url.Parse(page)
		Expect(err).NotTo(HaveOccurred())
		client := api.CommandLine(address)
		Expect(asked.Scheme + "://" + asked.Host + asked.Path).To(Equal(address + "/authorize"))
		Expect(asked.Query()).To(And(HaveKeyWithValue("client_id", []string{client.ID}), HaveKeyWithValue("resource", []string{address + "/access"}), HaveKeyWithValue("code_challenge_method", []string{"S256"})))
		Expect(client.Redirects(asked.Query().Get("redirect_uri"))).To(BeTrue())
		Expect(client.MayRefresh()).To(BeTrue())

		broker, err := open().Client(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(broker.Grants(ctx)).To(BeEmpty())
		Expect(server.last.Header.Get("Authorization")).To(Equal("DPoP access-1"))
		device, err := proof.Device(&broker.Key.PublicKey)
		Expect(err).NotTo(HaveOccurred())
		Expect(asked.Query().Get("dpop_jkt")).To(Equal(device))
	})

	It("keeps the device's key when somebody signs in again", func() {
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		first := server.asked.Get("dpop_jkt")
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		Expect(server.asked.Get("dpop_jkt")).To(Equal(first))
	})

	It("keeps its secrets where only this person can read them", func() {
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		info, err := os.Stat(filepath.Join(dir, "session.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
	})

	DescribeTable("does not take an answer that is not from its broker",
		func(change func(url.Values), problem string) {
			Expect(signing.Login(ctx, address, answer(change))).To(MatchError(ContainSubstring(problem)))
			Expect(filepath.Join(dir, "session.json")).NotTo(BeAnExistingFile())
		},
		Entry("another issuer", func(q url.Values) { q.Set("iss", "https://evil.example.com") }, "another server"),
		Entry("no issuer", func(q url.Values) { q.Del("iss") }, "another server"),
		Entry("a refusal", func(q url.Values) {
			q.Del("code")
			q.Set("error", "access_denied")
			q.Set("error_description", "no\x1b[2J")
		}, `"no\x1b[2J"`),
		Entry("no code", func(q url.Values) { q.Del("code") }, "without a code"),
		Entry("a code that the broker did not give", func(q url.Values) { q.Set("code", "stolen") }, "invalid_grant"),
	)

	It("goes on waiting when another page calls in with a wrong state", func() {
		Expect(signing.Login(ctx, address, func(page string) error {
			asked, err := url.Parse(page)
			Expect(err).NotTo(HaveOccurred())
			got, err := http.Get(asked.Query().Get("redirect_uri") + "?error=access_denied&state=guess")
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Body.Close()).To(Succeed())
			Expect(got.StatusCode).To(Equal(http.StatusBadRequest))
			return agree(page)
		})).To(Succeed())
	})

	It("does not take tokens that work without the device's key", func() {
		server.tokenType = "Bearer"
		Expect(signing.Login(ctx, address, agree)).To(MatchError(ContainSubstring("not bound to this device")))
	})

	It("stops waiting when it is told to", func() {
		ctx, cancel := context.WithCancel(ctx)
		Expect(signing.Login(ctx, address, func(string) error { cancel(); return nil })).To(MatchError(context.Canceled))
	})

	DescribeTable("signs in only to a whole https address", func(at string) {
		Expect(signing.Login(ctx, at, agree)).To(MatchError(ContainSubstring("https")))
	},
		Entry(nil, "http://broker.example.com"), Entry(nil, "https://broker.example.com/"), Entry(nil, "https://me@broker.example.com"), Entry(nil, "broker.example.com"), Entry(nil, ""))

	It("needs a sign-in first", func() {
		_, err := signing.Client(ctx)
		Expect(err).To(MatchError(api.ErrSignIn))
		Expect(signing.Broker(ctx)).To(BeEmpty())
	})

	It("knows its broker", func() {
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		Expect(open().Broker(ctx)).To(Equal(address))
	})

	It("refreshes a token that is about to end once, however many commands need it", func() {
		server.seconds = 30
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		server.seconds = 900
		var group sync.WaitGroup
		tokens := make([]string, 8)
		for i := range tokens {
			group.Go(func() {
				defer GinkgoRecover()
				broker, err := open().Client(ctx)
				Expect(err).NotTo(HaveOccurred())
				tokens[i], err = broker.Token(ctx)
				Expect(err).NotTo(HaveOccurred())
			})
		}
		group.Wait()
		Expect(tokens).To(HaveEach("access-2"))
		Expect(server.issued).To(Equal(2))
	})

	It("keeps the sign-in while the broker cannot renew it, and can be asked again", func() {
		server.seconds = 30
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		client, err := signing.Client(ctx)
		Expect(err).NotTo(HaveOccurred())
		for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
			server.away = status
			Expect(client.Grants(ctx)).Error().To(And(MatchError(api.ErrUnavailable), Not(MatchError(api.ErrSignIn))))
		}
		server.away = 0
		Expect(client.Grants(ctx)).Error().NotTo(HaveOccurred())
	})

	It("asks for a new sign-in once the broker ends this one", func() {
		server.seconds = 30
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		server.ended = true
		broker, err := signing.Client(ctx)
		Expect(err).NotTo(HaveOccurred())
		_, err = broker.Token(ctx)
		Expect(err).To(MatchError(api.ErrSignIn))
	})

	It("sends no token of one broker to another", func() {
		Expect(signing.Login(ctx, address, agree)).To(Succeed())
		broker, err := signing.Client(ctx)
		Expect(err).NotTo(HaveOccurred())
		var kept map[string]any
		file := filepath.Join(dir, "session.json")
		data, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(json.Unmarshal(data, &kept)).To(Succeed())
		kept["broker"] = "https://other.example.com"
		data, err = json.Marshal(kept)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(file, data, 0o600)).To(Succeed())
		_, err = broker.Token(ctx)
		Expect(err).To(MatchError(ContainSubstring("changed")))
	})

	It("does not follow a redirect with its tokens", func() {
		redirecting := session.New(session.Options{Secrets: session.File(filepath.Join(dir, "s")), Lock: filepath.Join(dir, "l"), Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "broker.example.com" {
				return nil, errors.New("it went elsewhere")
			}
			return &http.Response{StatusCode: http.StatusTemporaryRedirect, Status: "307 Temporary Redirect", Header: http.Header{"Location": {"https://evil.example.com"}}, Body: http.NoBody}, nil
		})})
		Expect(redirecting.Login(ctx, address, agree)).To(MatchError(ContainSubstring("307")))
	})
})

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }
