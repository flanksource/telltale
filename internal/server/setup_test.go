package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/internal/server"
	"github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/credentials/apitoken"
	"github.com/flanksource/telltale/pkg/datadir"
)

var _ = Describe("setup over HTTP", func() {
	Describe("in the server", func() { describeSetup(false) })
	Describe("in a process beside it", func() { describeSetup(true) })

	DescribeTable("is only passed on within the machine", func(address string) {
		_, err := server.ForwardSetup(address)
		Expect(err).To(MatchError(ContainSubstring("address of this machine")))
	},
		Entry("not to another", "http://10.0.0.1:8082"),
		Entry("not to a name, which could lead elsewhere", "http://localhost:8082"),
		Entry("not to a path", "http://127.0.0.1:8082/x"),
		Entry("not to nothing", ""),
	)

	It("says so if the other process is away", func() {
		handler, err := server.ForwardSetup("http://127.0.0.1:1")
		Expect(err).NotTo(HaveOccurred())
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest("GET", "/api/v1/setup", nil))
		Expect(response.Code).To(Equal(http.StatusBadGateway))
		Expect(response.Body.String()).To(ContainSubstring("Setup does not answer"))
	})

	It("listens to nobody else", func() {
		Expect(server.RunSetup(context.Background(), server.SetupOptions{Listen: "0.0.0.0:0", Release: "telltale"})).To(MatchError(ContainSubstring("address of this machine")))
	})
})

func describeSetup(beside bool) {
	const mount = "/api/v1/setup"
	var (
		handler  http.Handler
		code     string
		token    string
		recorded bytes.Buffer
		printed  []string
		later    time.Duration
	)
	// started is a server that needs a token of the API, and records what it can see.
	started := func(on bool) {
		GinkgoHelper()
		dir := GinkgoT().TempDir()
		configDirs := []datadir.ConfigDir{{Name: datadir.ConfigGlobal, Dir: dir}}
		minted, err := agentclient.NewTokenStore(configDirs).Mint("api", apitoken.ScopeAPI)
		Expect(err).NotTo(HaveOccurred())
		token = minted.Secret.Value()
		recorded.Reset()
		printed, later = nil, 0
		options := server.HandlerOptions{
			Root: &cobra.Command{Use: "telltale"}, Assets: fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}},
			Traces: http.NotFoundHandler(), Top: http.NotFoundHandler(), DataDir: dir, ConfigDirs: configDirs, RequireAPIAuth: true,
			Record: func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					recorded.WriteString(r.Method + " " + r.URL.Path + "\n")
					next.ServeHTTP(w, r)
				})
			},
		}
		if on {
			var service *setup.Service
			service, code, err = setup.New(context.Background(), setup.Options{
				Release: "telltale", Now: func() time.Time { return time.Now().Add(later) },
				Print: func(code string) error { printed = append(printed, code); return nil },
			})
			Expect(err).NotTo(HaveOccurred())
			options.Setup = server.SetupHandler(service)
			if beside {
				other := httptest.NewServer(options.Setup)
				DeferCleanup(other.Close)
				options.Setup, err = server.ForwardSetup(other.URL)
				Expect(err).NotTo(HaveOccurred())
			}
		}
		handler, err = server.NewHandler(options)
		Expect(err).NotTo(HaveOccurred())
	}
	send := func(method, path, body string, change ...func(*http.Request)) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "http://telltale.example"+path, strings.NewReader(body))
		for _, one := range change {
			one(request)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	with := func(cookie *http.Cookie) func(*http.Request) {
		return func(r *http.Request) { r.AddCookie(cookie) }
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	signIn := func(change ...func(*http.Request)) *http.Cookie {
		GinkgoHelper()
		response := send("POST", mount+"/session", `{"code":"`+code+`"}`, change...)
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		Expect(response.Result().Cookies()).To(HaveLen(1))
		return response.Result().Cookies()[0]
	}
	const access = `{"name":"telltale-access","address":"https://access.example.com","signIn":{"provider":"google","issuer":"","clientId":"1234","clientSecret":"the-client-secret","domain":"example.com","organization":""},"administrators":["ada@example.com"]}`

	It("is not there when it is off, but for saying so", func() {
		started(false)
		response := send("GET", mount, "")
		Expect(response.Code).To(Equal(http.StatusOK))
		Expect(response.Body.String()).To(MatchJSON(`{"enabled":false}`))
		for _, path := range []string{"/session", "/code", "/access/plan", "/vault/plan", "/vault/key/plan", "/plans/x/apply", "/runs/x", "/", "/other"} {
			for _, method := range []string{"GET", "POST"} {
				Expect(send(method, mount+path, `{}`, bearer).Code).To(Equal(http.StatusNotFound), method+" "+path)
			}
		}
	})

	It("opens nothing else, with or without its cookie", func() {
		started(true)
		cookie := signIn()
		for _, path := range []string{"/api/v1/storage", "/api/agents", "/api/v1/connection", "/api/traces", "/api/openapi.json", "/api/v1/setups", "/api/v1/setup/../storage", "/api/v1/setup/%2e%2e/storage", "/api/v1/jvm/top"} {
			for _, change := range [][]func(*http.Request){nil, {with(cookie)}} {
				response := send("GET", path, "", change...)
				if response.Code == http.StatusTemporaryRedirect || response.Code == http.StatusMovedPermanently {
					Expect(response.Header().Get("Location")).To(Equal("/api/v1/storage"))
					continue
				}
				Expect(response.Code).To(BeElementOf(http.StatusUnauthorized, http.StatusNotFound), path)
				if !strings.HasPrefix(path, mount+"/") {
					Expect(response.Code).To(Equal(http.StatusUnauthorized), path)
				}
			}
		}
	})

	It("needs its own session, and not a token of the API", func() {
		started(true)
		for _, one := range []struct{ method, path string }{{"POST", "/access/plan"}, {"POST", "/vault/plan"}, {"POST", "/plans/x/apply"}, {"GET", "/runs/x"}} {
			for _, change := range []func(*http.Request){func(*http.Request) {}, bearer, with(&http.Cookie{Name: "telltale_setup", Value: token})} {
				response := send(one.method, mount+one.path, access, change)
				Expect(response.Code).To(Equal(http.StatusUnauthorized), one.path)
				Expect(response.Body.String()).To(ContainSubstring(`"error"`))
			}
		}
		Expect(send("GET", mount, "", bearer).Body.String()).To(MatchJSON(`{"enabled":true,"signedIn":false,"cluster":false,"namespace":"","canApply":false,"access":{"installed":false,"state":"missing"},"vault":{"installed":false,"state":"missing"}}`))
	})

	It("gives a cookie that only setup gets, and a new one each time", func() {
		started(true)
		planted := with(&http.Cookie{Name: "telltale_setup", Value: "planted"})
		cookie := signIn(planted)
		Expect(cookie).To(And(HaveField("Name", "telltale_setup"), HaveField("Path", mount), HaveField("HttpOnly", true), HaveField("Secure", false), HaveField("SameSite", http.SameSiteStrictMode), HaveField("MaxAge", 3600)))
		Expect(cookie.Value).NotTo(Equal("planted"))
		Expect(send("GET", mount, "", planted).Body.String()).To(ContainSubstring(`"signedIn":false`))
		Expect(send("GET", mount, "", planted, with(cookie)).Body.String()).To(ContainSubstring(`"signedIn":true`))
		Expect(send("POST", mount+"/session", `{"code":"`+code+`"}`).Code).To(Equal(http.StatusUnauthorized))

		started(true)
		Expect(signIn(func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }).Secure).To(BeTrue())
	})

	It("prints a new code for whoever asks, without telling them", func() {
		started(true)
		response := send("POST", mount+"/code", "")
		Expect(response.Code).To(Equal(http.StatusTooManyRequests))
		Expect(response.Body.String()).To(ContainSubstring("minute"))
		Expect(printed).To(BeEmpty())
		later = time.Minute
		response = send("POST", mount+"/code", "")
		Expect(response.Code).To(Equal(http.StatusNoContent))
		Expect(response.Body.String()).To(BeEmpty())
		Expect(printed).To(HaveLen(1))
		Expect(send("POST", mount+"/session", `{"code":"`+code+`"}`).Code).To(Equal(http.StatusUnauthorized))
		code = printed[0]
		signIn()
		Expect(recorded.String()).To(BeEmpty())
	})

	It("refuses changes from other sites", func() {
		started(true)
		cookie := signIn()
		for _, change := range []func(*http.Request){
			func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
			func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		} {
			for _, path := range []string{"/session", "/code", "/access/plan", "/vault/plan", "/vault/key/plan", "/plans/x/apply"} {
				Expect(send("POST", mount+path, access, with(cookie), change).Code).To(Equal(http.StatusForbidden), path)
			}
		}
	})

	It("plans without showing or recording a secret, and says why it can't apply", func() {
		started(true)
		cookie := signIn()
		response := send("POST", mount+"/access/plan", access, with(cookie))
		Expect(response.Code).To(Equal(http.StatusOK), response.Body.String())
		Expect(response.Header().Get("Cache-Control")).To(Equal("no-store"))
		Expect(response.Body.String()).NotTo(ContainSubstring("the-client-secret"))
		var plan setup.Plan
		Expect(json.Unmarshal(response.Body.Bytes(), &plan)).To(Succeed())
		response = send("POST", mount+"/plans/"+plan.ID+"/apply", "", with(cookie))
		Expect(response.Code).To(Equal(http.StatusConflict))
		Expect(response.Body.String()).To(ContainSubstring("setup.enabled"))
		Expect(send("GET", mount+"/runs/x", "", with(cookie)).Code).To(Equal(http.StatusNotFound))
		Expect(recorded.String()).To(BeEmpty())
		send("GET", "/api/v1/storage", "")
		Expect(recorded.String()).To(Equal("GET /api/v1/storage\n"))
	})

	DescribeTable("says what is wrong with a body, and not what was in it", func(body, field, want string) {
		started(true)
		response := send("POST", mount+"/access/plan", body, with(signIn()))
		Expect(response.Code).To(Equal(http.StatusBadRequest))
		var problem struct{ Error, Field string }
		Expect(json.NewDecoder(io.TeeReader(response.Body, GinkgoWriter)).Decode(&problem)).To(Succeed())
		Expect(problem.Field).To(Equal(field))
		Expect(problem.Error).To(And(ContainSubstring(want), Not(ContainSubstring("the-client-secret")), Not(ContainSubstring("987654321"))))
	},
		Entry("a field that is wrong", strings.Replace(access, "example.com\",\"organization", "\",\"organization", 1), "signIn.domain", "Google"),
		Entry("a secret that is a number", strings.Replace(access, `"the-client-secret"`, `987654321`, 1), "signIn.clientSecret", "type"),
		Entry("a field that there is not", strings.Replace(access, `"issuer"`, `"the-client-secret"`, 1), "", "JSON"),
		Entry("two bodies", access+access, "", "JSON"),
		Entry("no JSON", "the-client-secret", "", "JSON"),
		Entry("too much", `{"name":"`+strings.Repeat("x", 1<<17)+`"}`, "", "large"),
	)
}
