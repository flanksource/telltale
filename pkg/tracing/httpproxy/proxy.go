package httpproxy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/elazarl/goproxy"

	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/tracing"
	tracehttp "github.com/flanksource/telltale/pkg/tracing/http"
)

// drainTimeout bounds a recorder's close: it waits this long for in-flight
// exchanges and tunnels to finish on their own, then force-closes them, so
// one hung client never hangs the capture's end.
const drainTimeout = 2 * time.Second

// recorder is the proxy a capture's processes are pointed at, emitting each
// exchange it sees. Under connect mode a TLS tunnel is one exchange counting
// its bytes; under mitm each request decrypted inside it is one.
type recorder struct {
	params   Params
	rules    policy
	listener net.Listener
	server   *http.Server
	// upstream chains to the host's own proxy, from its HTTPS_PROXY. goproxy
	// would chain itself through ConnectDial, but ConnectDial takes precedence
	// over the per-tunnel dialer that counts bytes, so it is re-done here.
	upstream func(network, addr string) (net.Conn, error)
	// ca is set only in mitm mode.
	ca   *authority
	emit func(tracehttp.Exchange)
	// dispatcher enforces the endpoints; nil records only.
	dispatcher *egress.Dispatcher
	// change is the proxy's own transform, for requests that no endpoint routes.
	change intercept.Interceptor
	// identities checks every caller's token; nil admits anyone who reaches the port.
	identities *identity.Registry

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	streams map[*streamCapture]tracehttp.Exchange
	closing bool
	// ended refuses exchanges finishing once the recorder has closed, after
	// the capture they belong to.
	ended bool
}

// listen starts a recorder on the address its options name, by default a
// loopback port it keeps, so nothing can take the port between choosing and
// binding it.
func listen(params Params, rules policy, ca *authority, dispatcher *egress.Dispatcher, emit func(tracehttp.Exchange), warn func(string)) (*recorder, error) {
	roots, err := upstreamRoots(params.UpstreamCA)
	if err != nil {
		return nil, err
	}
	listener, err := tracing.Listen("http proxy", params.listenAddress())
	if err != nil {
		return nil, err
	}
	r := &recorder{
		params: params, rules: rules, listener: listener, ca: ca, emit: emit, dispatcher: dispatcher,
		change: params.interceptor(),
		conns:  map[net.Conn]struct{}{}, streams: map[*streamCapture]tracehttp.Exchange{},
	}
	if params.Auth.identifies() {
		if r.identities, err = identity.NewRegistry(params.Auth.OIDC, identity.Transport(roots)); err != nil {
			return nil, errors.Join(err, listener.Close())
		}
	}
	proxy := goproxy.NewProxyHttpServer()
	proxy.Logger = silentLogger{}
	// goproxy's own transport skips verifying the server, which under mitm
	// would hand a client trusting the capture's CA an unverified connection.
	proxy.Tr = &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	r.upstream, proxy.ConnectDial = proxy.ConnectDial, nil
	proxy.OnRequest().HandleConnectFunc(r.handleConnect)
	proxy.OnRequest().DoFunc(r.onRequest)
	proxy.OnResponse().DoFunc(r.onResponse)
	r.server = &http.Server{Handler: proxy, ReadHeaderTimeout: 30 * time.Second}
	serving := listener
	if params.TLS {
		serving = tls.NewListener(listener, serverTLS(ca, proxy))
	}
	go func() {
		if err := r.server.Serve(serving); !errors.Is(err, http.ErrServerClosed) {
			warn(fmt.Sprintf("http proxy %s stopped serving: %v", listener.Addr(), err))
		}
	}()
	return r, nil
}

// serverTLS serves the proxy with a certificate ca signs for the name each
// client dials, or, when it sends none, the address it reached, so any name a
// client knows the proxy by verifies against the CA it already trusts. It
// offers no HTTP/2: CONNECT is served by hijacking an HTTP/1.1 connection.
func serverTLS(ca *authority, proxy *goproxy.ProxyHttpServer) *tls.Config {
	sign := goproxy.TLSConfigFromCA(&ca.cert)
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		name := hello.ServerName
		if name == "" {
			name, _, _ = net.SplitHostPort(hello.Conn.LocalAddr().String())
		}
		config, err := sign(name, &goproxy.ProxyCtx{Proxy: proxy})
		if err != nil {
			return nil, fmt.Errorf("sign proxy certificate for %s: %w", name, err)
		}
		return &config.Certificates[0], nil
	}}
}

func (r *recorder) addr() string { return r.listener.Addr().String() }

// records reports whether host, with or without its port, is in scope.
func (r *recorder) records(host string) bool {
	return matchesAny(r.params.Hosts, hostOnly(host))
}

// recordsExchange reports whether a request seen in the clear is in scope:
// its host under hosts and its path under paths.
func (r *recorder) recordsExchange(target *url.URL) bool {
	return r.records(target.Host) && matchesAny(r.params.Paths, target.Path)
}

// matchesAny reports whether value matches one of patterns; no patterns
// match every value.
func matchesAny(patterns []string, value string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pattern := range patterns {
		if ok, _ := path.Match(pattern, value); ok {
			return true
		}
	}
	return false
}

// handleConnect accepts every tunnel. A host in scope is decrypted under
// mitm, its exchanges recorded by the same handlers as plain HTTP; otherwise
// its tunnel is dialed through a connection counting its own bytes, which
// leaves goproxy's half-close handling exactly as it is. A host out of scope
// stays encrypted and unrecorded, so hosts bounds what mitm decrypts.
func (r *recorder) handleConnect(host string, ctx *goproxy.ProxyCtx) (*goproxy.ConnectAction, string) {
	// The caller is verified once per tunnel; goproxy hands ctx.UserData to
	// every request decrypted from it.
	caller, err := r.authenticate(ctx.Req)
	if err != nil {
		if r.records(host) {
			r.add(connectExchange(host, "", time.Now(), 0, 0, 0, err))
		}
		return refuseConnect(err), host
	}
	ctx.UserData = caller
	// A host an endpoint routes is decrypted whether or not it is recorded,
	// so each request in its tunnel is judged.
	if r.dispatcher != nil && r.dispatcher.Routes(host) || r.records(host) && r.ca != nil {
		ctx.RoundTripper = goproxy.RoundTripperFunc(roundTripMITM)
		return &goproxy.ConnectAction{Action: goproxy.ConnectMitm, TLSConfig: goproxy.TLSConfigFromCA(&r.ca.cert)}, host
	}
	if !r.records(host) {
		ctx.Dialer = func(_ context.Context, network, addr string) (net.Conn, error) { return r.dial(network, addr) }
		return goproxy.OkConnect, host
	}
	started := time.Now()
	ctx.Dialer = func(_ context.Context, network, addr string) (net.Conn, error) {
		conn, err := r.dial(network, addr)
		if err != nil {
			r.add(connectExchange(host, "", started, time.Since(started), 0, 0, err))
			return nil, err
		}
		return r.track(newCountingConn(conn, r, host, started)), nil
	}
	return goproxy.OkConnect, host
}

// authenticate is the caller a request to the proxy names in
// Proxy-Authorization, or nil when the proxy verifies no identity.
func (r *recorder) authenticate(req *http.Request) (*identity.Caller, error) {
	if r.identities == nil {
		return nil, nil
	}
	token, ok := identity.FromProxyAuthorization(req.Header.Get("Proxy-Authorization"))
	if !ok {
		return nil, errors.New("proxy authentication required: put a workload identity token in the proxy URL")
	}
	caller, err := r.identities.Verify(token)
	if err != nil {
		return nil, fmt.Errorf("proxy authentication failed: %w", err)
	}
	return caller, nil
}

// refuseConnect answers a CONNECT 407 and closes the connection.
func refuseConnect(cause error) *goproxy.ConnectAction {
	return &goproxy.ConnectAction{Action: goproxy.ConnectHijack, Hijack: func(_ *http.Request, client net.Conn, _ *goproxy.ProxyCtx) {
		defer client.Close()
		body := "telltale-proxy: " + cause.Error() + "\n"
		_, _ = fmt.Fprintf(client, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"telltale\"\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	}}
}

// roundTripMITM relays a decrypted request. goproxy drops the client's
// connection when that fails, before any response handler runs, so the
// exchange would go unrecorded and the client see only a reset: the failure is
// kept on ctx for onResponse and the client answered 502 with its cause.
func roundTripMITM(req *http.Request, ctx *goproxy.ProxyCtx) (*http.Response, error) {
	return roundTripVia(ctx.Proxy.Tr, req, ctx)
}

// roundTripVia relays req through transport, answering a failure as
// roundTripMITM does.
func roundTripVia(transport http.RoundTripper, req *http.Request, ctx *goproxy.ProxyCtx) (*http.Response, error) {
	resp, err := transport.RoundTrip(req)
	if err == nil {
		return resp, nil
	}
	ctx.Error = err
	text := fmt.Sprintf("http proxy: %s: %s", req.URL.Host, intercept.ReplyTo(err))
	return &http.Response{
		StatusCode: http.StatusBadGateway, Status: "502 Bad Gateway", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"text/plain; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(text)),
		ContentLength: int64(len(text)), Request: req,
	}, nil
}

func (r *recorder) dial(network, addr string) (net.Conn, error) {
	if r.upstream != nil {
		return r.upstream(network, addr)
	}
	return net.Dial(network, addr)
}

// onRequest stamps the request's start and captures its body before the
// transport consumes it; goproxy hands the same ProxyCtx to onResponse.
func (r *recorder) onRequest(req *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	caller, tunnelled := ctx.UserData.(*identity.Caller)
	var authErr error
	if !tunnelled {
		caller, authErr = r.authenticate(req)
	} else if caller.Expired(time.Now()) {
		// A tunnel is verified once, so a keep-alive one would otherwise
		// outlive its caller's token.
		authErr = errors.New("proxy authentication expired: reconnect with a fresh workload identity token")
	}
	req.Header.Del("Proxy-Authorization")
	state := exchangeState{started: time.Now()}
	if caller != nil {
		state.comment = "caller: " + caller.Subject
	}
	if r.rules.bodies > 0 && req.Body != nil && r.recordsExchange(req.URL) {
		r.rules.capturePostData(req, &state)
	}
	ctx.UserData = state
	if authErr != nil {
		state.comment = joinComments(state.comment, "proxy authentication: "+authErr.Error())
		ctx.UserData = state
		resp := goproxy.NewResponse(req, goproxy.ContentTypeText, http.StatusProxyAuthRequired, "telltale-proxy: "+authErr.Error()+"\n")
		resp.Header.Set("Proxy-Authenticate", `Basic realm="telltale"`)
		return req, resp
	}
	if r.dispatcher == nil {
		return r.changed(req, ctx, state, caller)
	}
	// The request the client sent stays ctx.Req, which is what is recorded,
	// placeholder and all; only a changed or authenticated copy goes upstream.
	decision := r.dispatcher.Decide(caller, req)
	state.comment = joinComments(state.comment, "endpoint: "+decision.Reason)
	if decision.Cause != nil {
		state.comment = joinComments(state.comment, decision.Cause.Error())
	}
	ctx.UserData = state
	switch {
	case decision.Status != 0:
		return req, goproxy.NewResponse(req, goproxy.ContentTypeText, decision.Status, "telltale-proxy: "+decision.Reason+"\n")
	case decision.Endpoint == "":
		return r.changed(req, ctx, state, caller)
	case decision.Upstream == nil:
		return req, nil
	}
	ctx.RoundTripper = through(decision.Via(ctx.Proxy.Tr))
	return decision.Upstream, nil
}

// changed is the request to send in place of one that no endpoint routes. The
// proxy's transform changes those whose host is in scope: under mitm, the ones
// it decrypts.
func (r *recorder) changed(req *http.Request, ctx *goproxy.ProxyCtx, state exchangeState, caller *identity.Caller) (*http.Request, *http.Response) {
	if r.params.Transform == nil || !r.records(req.URL.Host) {
		return req, nil
	}
	about := intercept.About{Caller: caller}
	sent, err := r.change.ChangeRequest(req, about)
	if err == nil && r.dispatcher != nil && r.dispatcher.RoutesRequest(sent) {
		err = errors.New("the proxy's transform sends it to an endpoint, whose policies did not see it")
	}
	if err != nil {
		state.comment = joinComments(state.comment, err.Error())
		ctx.UserData = state
		return req, goproxy.NewResponse(req, goproxy.ContentTypeText, http.StatusForbidden, "telltale-proxy: "+intercept.ReplyTo(err)+"\n")
	}
	state.comment = joinComments(state.comment, "changed by "+r.change.Name)
	ctx.UserData = state
	ctx.RoundTripper = through(intercept.Around(ctx.Proxy.Tr, about, r.change))
	return sent, nil
}

// through has goproxy send a request by transport.
func through(transport http.RoundTripper) goproxy.RoundTripper {
	return goproxy.RoundTripperFunc(func(req *http.Request, ctx *goproxy.ProxyCtx) (*http.Response, error) {
		return roundTripVia(transport, req, ctx)
	})
}

func (r *recorder) onResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if ctx.Req == nil || !r.recordsExchange(ctx.Req.URL) {
		return resp
	}
	state, ok := ctx.UserData.(exchangeState)
	if !ok {
		state = exchangeState{started: time.Now(), comment: "request start not observed"}
	}
	relayed := resp
	if ctx.Error != nil {
		relayed = nil // the proxy's own answer, not the server's
	}
	exchange, stream := exchangeOf(r.rules, ctx.Req, relayed, state, ctx.Error)
	if stream == nil {
		r.add(exchange)
		return resp
	}
	stream.ended = r.streamEnded
	r.mu.Lock()
	r.streams[stream] = exchange
	r.mu.Unlock()
	return resp
}

// streamEnded emits an event stream's exchange once the stream has ended,
// unless the recorder already emitted it as it closed.
func (r *recorder) streamEnded(stream *streamCapture) {
	r.mu.Lock()
	defer r.mu.Unlock()
	exchange, ok := r.streams[stream]
	if !ok || r.ended {
		return
	}
	delete(r.streams, stream)
	stream.apply(&exchange)
	r.emit(exchange)
}

func (r *recorder) add(exchange tracehttp.Exchange) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.ended {
		r.emit(exchange)
	}
}

func (r *recorder) track(conn net.Conn) net.Conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.conns[conn] = struct{}{}
	return conn
}

func (r *recorder) untrack(conn net.Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.conns, conn)
}

// close stops accepting, waits out the drain window for in-flight exchanges,
// then force-closes what is left: every tunnel, which Shutdown never tracks
// since it is hijacked, and every connection still serving. An event stream
// still open is emitted with what has passed. Closing twice is a no-op.
func (r *recorder) close() error {
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return nil
	}
	r.closing = true
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	err := r.server.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		if err = r.server.Close(); errors.Is(err, net.ErrClosed) {
			err = nil
		}
	}
	r.mu.Lock()
	conns := make([]net.Conn, 0, len(r.conns))
	for conn := range r.conns {
		conns = append(conns, conn)
	}
	r.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
	r.flushStreams()
	return err
}

// flushStreams emits each event stream still open, and refuses whatever
// finishes from now on.
func (r *recorder) flushStreams() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for stream, exchange := range r.streams {
		stream.apply(&exchange)
		r.emit(exchange)
	}
	r.streams, r.ended = nil, true
}

// hostOnly strips a :port suffix, leaving an IPv6 literal intact.
func hostOnly(host string) string {
	if stripped, _, err := net.SplitHostPort(host); err == nil {
		return stripped
	}
	return host
}

// silentLogger drops goproxy's chatter, which would otherwise interleave with
// the host's output; a transport failure is still recorded, as its exchange's
// error.
type silentLogger struct{}

func (silentLogger) Printf(string, ...any) {}
