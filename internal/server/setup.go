package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/flanksource/clicky/rpc"

	"github.com/flanksource/telltale/internal/setup"
)

const (
	setupMount  = "/api/v1/setup"
	setupCookie = "telltale_setup"
	maxSetup    = 64 << 10
)

// withSetup has setup in front of everything that asks for a token of the API or
// records requests, since the bodies of setup have secrets. It serves only its own
// routes, so its session opens nothing else.
func withSetup(own, next http.Handler) http.Handler {
	if own == nil {
		own = SetupHandler(nil)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == setupMount || strings.HasPrefix(r.URL.Path, setupMount+"/") {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			own.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SetupHandler has the routes of setup, or says that it is off without a service.
func SetupHandler(service *setup.Service) http.Handler {
	return http.NewCrossOriginProtection().Handler(setupRoutes(service))
}

// ForwardSetup has setup in another process, which alone has rights in the cluster:
// whoever can use the API acts as this one, and could use what it has.
func ForwardSetup(address string) (http.Handler, error) {
	to, err := url.Parse(address)
	if err != nil || to.Scheme != "http" || to.Host == "" || !isLoopbackHost(to.Hostname()) || strings.Trim(to.Path, "/") != "" {
		return nil, fmt.Errorf("--setup-address is an address of this machine such as http://127.0.0.1:8082, not %q", address)
	}
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(to)
			// Setup compares the host with where a request comes from.
			r.Out.Host = r.In.Host
			if proto := r.In.Header.Get("X-Forwarded-Proto"); proto != "" {
				r.Out.Header.Set("X-Forwarded-Proto", proto)
			}
		},
		// Its own: the default one can record what passes through it.
		Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, IdleConnTimeout: time.Minute},
		ErrorLog:  log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			answer(w, 0, nil, &setup.Problem{Code: http.StatusBadGateway, Text: "Setup does not answer. Look at the log of its container."})
		},
	}, nil
}

// RunSetup is setup as a process of its own, for a server that forwards to it.
func RunSetup(ctx context.Context, options SetupOptions) error {
	if host, _, err := net.SplitHostPort(options.Listen); err != nil || !isLoopbackHost(host) {
		return fmt.Errorf("--listen is an address of this machine such as 127.0.0.1:8082, not %q", options.Listen)
	}
	cluster, err := setup.InCluster()
	if err != nil {
		return err
	}
	service, code, err := setup.New(ctx, setup.Options{Cluster: cluster, Release: options.Release, Print: options.Print})
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", options.Listen)
	if err != nil {
		return err
	}
	if err := options.Print(code); err != nil {
		return errors.Join(err, listener.Close())
	}
	return serve(ctx, httpOptions{listener: listener, handler: withSetup(SetupHandler(service), http.NotFoundHandler())})
}

// SetupOptions are those of setup as a process of its own.
type SetupOptions struct {
	Listen, Release string
	// Print shows a code to whoever can read what the process prints.
	Print func(code string) error
}

// isLoopbackHost takes an address alone: a name could lead elsewhere.
func isLoopbackHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func setupRoutes(service *setup.Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 0, nil, &setup.Problem{Code: http.StatusNotFound, Text: "There is no such page of setup, or setup is off. The server has it with telltale serve --setup."})
	})
	if service == nil {
		mux.HandleFunc("GET "+setupMount, func(w http.ResponseWriter, _ *http.Request) {
			answer(w, http.StatusOK, map[string]bool{"enabled": false}, nil)
		})
		return mux
	}
	mux.HandleFunc("GET "+setupMount, func(w http.ResponseWriter, r *http.Request) {
		answer(w, http.StatusOK, service.Status(r.Context(), sessionOf(service, r)), nil)
	})
	mux.HandleFunc("POST "+setupMount+"/session", func(w http.ResponseWriter, r *http.Request) { signInToSetup(w, r, service) })
	mux.HandleFunc("POST "+setupMount+"/code", func(w http.ResponseWriter, _ *http.Request) {
		if err := service.NewCode(); err != nil {
			answer(w, 0, nil, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST "+setupMount+"/access/plan", planned(service, func(_ context.Context, session string, in setup.AccessInput) (*setup.Plan, error) {
		return service.PlanAccess(session, in)
	}))
	mux.HandleFunc("POST "+setupMount+"/vault/plan", planned(service, service.PlanVault))
	mux.HandleFunc("POST "+setupMount+"/vault/key/plan", planned(service, service.PlanKey))
	mux.HandleFunc("POST "+setupMount+"/plans/{id}/apply", func(w http.ResponseWriter, r *http.Request) {
		id, err := service.Apply(r.Context(), sessionOf(service, r), r.PathValue("id"))
		answer(w, http.StatusAccepted, map[string]string{"run": id}, err)
	})
	mux.HandleFunc("GET "+setupMount+"/runs/{run}", func(w http.ResponseWriter, r *http.Request) {
		run, err := service.Run(sessionOf(service, r), r.PathValue("run"))
		answer(w, http.StatusOK, run, err)
	})
	return mux
}

// sessionOf is the token of the session, or empty. Another site of the same host could
// have put a cookie by that name before it.
func sessionOf(service *setup.Service, r *http.Request) string {
	for _, cookie := range r.CookiesNamed(setupCookie) {
		if service.SignedIn(cookie.Value) {
			return cookie.Value
		}
	}
	return ""
}

func signInToSetup(w http.ResponseWriter, r *http.Request, service *setup.Service) {
	var given struct {
		Code string `json:"code"`
	}
	if err := readSetup(w, r, &given); err != nil {
		answer(w, 0, nil, err)
		return
	}
	token, err := service.SignIn(given.Code)
	if err == nil {
		http.SetCookie(w, &http.Cookie{
			Name: setupCookie, Value: token, Path: setupMount, MaxAge: int(setup.Lifetime.Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode,
			// Something in front may end TLS. Whoever forges this only changes their own cookie.
			Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		})
	}
	answer(w, http.StatusOK, map[string]bool{"signedIn": true}, err)
}

func planned[T any](service *setup.Service, plan func(context.Context, string, T) (*setup.Plan, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session := sessionOf(service, r)
		var in T
		// Whoever has no session gets to know that, and not what is wrong with their body.
		if session != "" {
			if err := readSetup(w, r, &in); err != nil {
				answer(w, 0, nil, err)
				return
			}
		}
		made, err := plan(r.Context(), session, in)
		answer(w, http.StatusOK, made, err)
	}
}

// readSetup reads a body of JSON. What it says of a wrong one repeats nothing of it,
// since that could be a secret.
func readSetup(w http.ResponseWriter, r *http.Request, into any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSetup))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(into)
	if err == nil {
		if _, err = decoder.Token(); errors.Is(err, io.EOF) {
			return nil
		}
		err = errors.New("there is more after it")
	}
	problem := &setup.Problem{Code: http.StatusBadRequest, Text: "The request is not the JSON that setup takes."}
	var large *http.MaxBytesError
	var kind *json.UnmarshalTypeError
	switch {
	case errors.As(err, &large):
		problem.Text = "The request is too large."
	case errors.As(err, &kind):
		problem.Field, problem.Text = kind.Field, "This is of the wrong type."
	}
	return problem
}

// answer is JSON for a result, or for what a person has to know of a problem.
func answer(w http.ResponseWriter, code int, value any, err error) {
	if err != nil {
		problem := &setup.Problem{}
		if !errors.As(err, &problem) {
			problem = &setup.Problem{Code: http.StatusInternalServerError, Text: err.Error()}
		}
		said := map[string]string{"error": problem.Text}
		if problem.Field != "" {
			said["field"] = problem.Field
		}
		code, value = problem.Code, said
	}
	data, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Errorf("encode an answer of setup: %w", err))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	// Whoever asked may be gone.
	_, _ = w.Write(data)
}

func addSetupPaths(spec *rpc.OpenAPISpec) {
	if spec.Paths == nil {
		spec.Paths = map[string]rpc.OpenAPIPath{}
	}
	text := &rpc.OpenAPISchema{Type: "string"}
	object := func(field string) *rpc.OpenAPISchema {
		return &rpc.OpenAPISchema{Type: "object", Properties: map[string]*rpc.OpenAPISchema{field: text}}
	}
	for _, one := range []struct {
		method, path, summary, code string
		body, answer                *rpc.OpenAPISchema
		parameter                   string
	}{
		{"get", "", "Whether setup is on, and what there is already. Needs no session", "200", nil, rpc.SchemaForStruct(setup.Status{}), ""},
		{"post", "/session", "Sign in with the code that the server printed. It works once", "200", object("code"), &rpc.OpenAPISchema{Type: "object"}, ""},
		{"post", "/code", "Have the server print a new code, at most once a minute. The answer does not have it. Needs no session", "204", nil, nil, ""},
		{"post", "/access/plan", "Plan an access broker", "200", rpc.SchemaForStruct(setup.AccessInput{}), rpc.SchemaForStruct(setup.Plan{}), ""},
		{"post", "/vault/plan", "Plan the ledger of a vault", "200", rpc.SchemaForStruct(setup.VaultInput{}), rpc.SchemaForStruct(setup.Plan{}), ""},
		{"post", "/vault/key/plan", "Plan a key in AWS or Google Cloud KMS, with the server's own identity", "200", rpc.SchemaForStruct(setup.KeyInput{}), rpc.SchemaForStruct(setup.Plan{}), ""},
		{"post", "/plans/{id}/apply", "Make what a plan says, once", "202", nil, object("run"), "id"},
		{"get", "/runs/{run}", "Read what became of a plan", "200", nil, rpc.SchemaForStruct(setup.Run{}), "run"},
	} {
		operation := rpc.OpenAPIOperation{Summary: one.summary, Tags: []string{"Setup"}, Description: "For the web page of telltale serve --setup. A token of the API does not open it.", Responses: map[string]rpc.OpenAPIResponse{
			one.code: {Description: "Done"},
			"400":    {Description: "Something that was entered is wrong. field says what"},
			"401":    {Description: "No session of setup"},
			"404":    {Description: "Setup is off, or there is no such plan or run"},
			"409":    {Description: "It is there already, or the server can't make it"},
		}}
		if one.answer != nil {
			operation.Responses[one.code] = rpc.OpenAPIResponse{Description: "Done", Content: map[string]rpc.OpenAPIMediaType{"application/json": {Schema: one.answer}}}
		}
		if one.path == "/code" {
			operation.Responses["429"] = rpc.OpenAPIResponse{Description: "A code was printed less than a minute ago"}
		}
		if one.body != nil {
			operation.RequestBody = &rpc.OpenAPIRequestBody{Required: true, Content: map[string]rpc.OpenAPIMediaType{"application/json": {Schema: one.body}}}
		}
		if one.parameter != "" {
			operation.Parameters = []rpc.OpenAPIParameter{{Name: one.parameter, In: "path", Required: true, Schema: text}}
		}
		spec.Paths[setupMount+one.path] = rpc.OpenAPIPath{one.method: operation}
	}
}
