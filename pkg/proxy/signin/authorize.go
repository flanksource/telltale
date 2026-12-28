package signin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

// authorize takes a client's request, and asks the person whether they want it.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		s.stop(w, http.StatusBadRequest, "The app that sent you here made a mistake: its request cannot be read.")
		return
	}
	for name, values := range query {
		if len(values) > 1 {
			s.stop(w, http.StatusBadRequest, "The app that sent you here made a mistake: it gives "+printable(name)+" more than once.")
			return
		}
	}
	id := query.Get("client_id")
	client, err := s.Client(r.Context(), id)
	if err != nil {
		s.Log(Entry{Event: "sign-in", Client: fmt.Sprintf("%.200s", id), Reason: "the client: " + err.Error()})
		s.stop(w, http.StatusBadRequest, "The app that sent you here could not be identified.")
		return
	}
	// Nothing is sent to an address before it is known to be the client's.
	redirect := query.Get("redirect_uri")
	if redirect == "" || !client.Redirects(redirect) {
		s.stop(w, http.StatusBadRequest, "The app that sent you here asked to continue at an address that is not one of its own.")
		return
	}
	in := signIn{client: id, redirect: redirect, state: query.Get("state"), challenge: query.Get("code_challenge"), refreshes: client.MayRefresh()}
	// Anybody can publish a client of their own, so its address says nothing of
	// where it leads. Until the person has seen that address and pressed a
	// button, nothing sends them there: a link to here would otherwise lead
	// anywhere (RFC 9700, section 4.11.2).
	refuse := func(problem string) {
		s.Log(Entry{Event: "sign-in", Client: id, Server: in.server, Reason: problem})
		s.stop(w, http.StatusBadRequest, "The app that sent you here made a mistake: "+problem+".")
	}
	if len(in.state) > maxState {
		refuse("state is too long")
		return
	}
	if query.Get("response_type") != "code" {
		refuse("response_type must be code")
		return
	}
	if !isHash(in.challenge) || query.Get("code_challenge_method") != "S256" {
		refuse("PKCE with S256 is required")
		return
	}
	if s.Proof != nil {
		if in.key = query.Get("dpop_jkt"); !isHash(in.key) {
			refuse("dpop_jkt must be the thumbprint of the device's key")
			return
		}
	}
	if in.server, err = s.serverAt(r.Context(), query.Get("resource")); err != nil {
		if !errors.Is(err, errNoServer) {
			s.fail(w, "find the server", err)
			return
		}
		refuse(err.Error())
		return
	}
	request := secret("")
	if err := s.begin(r.Context(), request, in); err != nil {
		s.fail(w, "keep the sign-in", err)
		return
	}
	if err := s.browser.Start(w, request); err != nil {
		s.fail(w, "mark the browser", err)
		return
	}
	s.ask(w, *client, in, request)
}

// approve sends a person who agreed on to sign in, and one who did not back.
func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		s.stop(w, http.StatusBadRequest, "That form could not be read.")
		return
	}
	id := r.PostForm.Get("request")
	in, ok := s.resume(w, r, id, false)
	if !ok {
		return
	}
	if r.PostForm.Get("answer") != "continue" {
		if _, err := s.done(r.Context(), id); err != nil {
			s.fail(w, "end the sign-in", err)
			return
		}
		s.browser.Finish(w, id)
		s.Log(Entry{Event: "sign-in", Client: in.client, Server: in.server, Reason: "the person declined"})
		http.Redirect(w, r, s.back(*in, url.Values{"error": {"access_denied"}, "error_description": {"the person declined"}}), http.StatusSeeOther)
		return
	}
	at, err := s.Provider.discover(r.Context())
	if err != nil {
		s.fail(w, "reach the sign-in provider", err)
		return
	}
	switch first, err := s.approved(r.Context(), id); {
	case err != nil:
		s.fail(w, "keep the approval", err)
	case !first:
		s.stop(w, http.StatusBadRequest, over)
	default:
		http.Redirect(w, r, s.Provider.start(at, s.Address+callbackPath, id, s.bound("nonce", id), challengeOf(s.bound("verifier", id))), http.StatusSeeOther)
	}
}

// callback takes a person back from the provider, and gives the client a code
// if a policy lets the person use the server at all.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	id := query.Get("state")
	in, ok := s.resume(w, r, id, true)
	if !ok {
		return
	}
	// The provider takes its code once, and so is this used once.
	switch first, err := s.done(r.Context(), id); {
	case err != nil:
		s.fail(w, "end the sign-in", err)
		return
	case !first:
		s.stop(w, http.StatusBadRequest, over)
		return
	}
	s.browser.Finish(w, id)
	entry := Entry{Event: "sign-in", Client: in.client, Server: in.server}
	if problem := query.Get("error"); problem != "" || query.Get("code") == "" {
		entry.Reason = fmt.Sprintf("%s refused: %.64q", s.Provider.Name, problem)
		s.Log(entry)
		http.Redirect(w, r, s.back(*in, url.Values{"error": {"access_denied"}, "error_description": {"the sign-in was not completed"}}), http.StatusFound)
		return
	}
	caller, err := s.Provider.finish(r.Context(), s.Address+callbackPath, query.Get("code"), s.bound("nonce", id), s.bound("verifier", id))
	if err != nil {
		entry.Reason = err.Error()
		s.Log(entry)
		s.stop(w, http.StatusForbidden, "Your sign-in was not accepted. If you have several accounts, start again from the app and choose the one for work.")
		return
	}
	caller.Client = in.client
	entry.Caller = describe(caller)
	if err := s.group(r.Context(), caller); err != nil {
		s.fail(w, "look up your groups", err)
		return
	}
	permitted, err := s.Permits(r.Context(), caller, in.server)
	if err != nil {
		s.fail(w, "ask the policies", err)
		return
	}
	if !permitted {
		entry.Reason = "no policy permits it"
		s.Log(entry)
		who := caller.Subject
		if email := entry.Caller["email"]; email != "" {
			who = email
		}
		s.stop(w, http.StatusForbidden, "You are signed in as "+printable(who)+", but no policy lets you use "+in.server+" from this app.")
		return
	}
	code, err := s.allow(r.Context(), caller, *in)
	if err != nil {
		s.fail(w, "keep the sign-in", err)
		return
	}
	entry.Allow = true
	s.Log(entry)
	http.Redirect(w, r, s.back(*in, url.Values{"code": {code}}), http.StatusFound)
}

const over = "This sign-in is over, or was started in another browser. Start again from the app."

// resume finds the sign-in that this browser started.
func (s *Server) resume(w http.ResponseWriter, r *http.Request, id string, approved bool) (*signIn, bool) {
	if id == "" || s.browser.Started(r, id) != nil {
		s.stop(w, http.StatusBadRequest, over)
		return nil, false
	}
	in, err := s.under(r.Context(), id, approved)
	if err != nil {
		s.fail(w, "find the sign-in", err)
		return nil, false
	}
	if in == nil {
		s.stop(w, http.StatusBadRequest, over)
		return nil, false
	}
	return in, true
}

// back is the client's address with an answer. It names this server, so that a
// client of several knows which one answered (RFC 9207).
func (s *Server) back(in signIn, answer url.Values) string {
	if in.state != "" {
		answer.Set("state", in.state)
	}
	answer.Set("iss", s.Address)
	separator := "?"
	if strings.Contains(in.redirect, "?") {
		separator = "&"
	}
	return in.redirect + separator + answer.Encode()
}

// token gives a client its tokens, for a code or a refresh token.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		oauth.WriteError(w, http.StatusBadRequest, "invalid_request", "the form cannot be read")
		return
	}
	form := r.PostForm
	for name, values := range form {
		if len(values) > 1 {
			oauth.WriteError(w, http.StatusBadRequest, "invalid_request", printable(name)+" is there more than once")
			return
		}
	}
	kind, value := "", ""
	switch form.Get("grant_type") {
	case "authorization_code":
		kind, value = kindCode, form.Get("code")
	case "refresh_token":
		kind, value = kindRefresh, form.Get("refresh_token")
	case oauth.GrantTypeExchange:
		if s.Exchange != nil {
			s.Exchange(w, r)
			return
		}
		fallthrough
	default:
		oauth.WriteError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be one of "+strings.Join(s.metadata().GrantTypes, ", "))
		return
	}
	failed := func(err error) {
		s.Log(Entry{Event: "token", Reason: err.Error()})
		oauth.WriteError(w, http.StatusInternalServerError, "server_error", "the gateway failed; see its log")
	}
	t, err := s.find(r.Context(), kind, value)
	if err != nil {
		failed(err)
		return
	}
	invalid := func(description string) {
		entry := Entry{Event: "token", Reason: description}
		if t != nil {
			entry.Client, entry.Server = t.grant.client, t.grant.server
			entry.Caller = map[string]string{"issuer": t.grant.issuer, "sub": t.grant.subject}
		}
		s.Log(entry)
		oauth.WriteError(w, http.StatusBadRequest, "invalid_grant", description)
	}
	switch {
	case t == nil:
		invalid("it is not known here, or its grant has ended")
		return
	case form.Get("client_id") != t.grant.client:
		invalid("it was given to another client")
		return
	case s.over(t.expires) || s.over(t.grant.expires):
		invalid("it has expired")
		return
	case kind == kindCode && form.Get("redirect_uri") != t.redirect:
		invalid("redirect_uri is not the one the code was sent to")
		return
	case kind == kindCode && !same(challengeOf(form.Get("code_verifier")), t.challenge):
		invalid("code_verifier does not fit")
		return
	}
	if err := oauth.SameResource(form, s.Address+s.path(t.grant.server)); err != nil {
		oauth.WriteError(w, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}
	kindOf := oauth.Bearer
	if s.Proof != nil {
		// Before anything is used up, so that who lacks the key can end nothing.
		key, err := s.Proof(r)
		if err != nil || !same(key, t.grant.key) {
			s.Log(Entry{Event: "token", Client: t.grant.client, Server: t.grant.server, Caller: map[string]string{"issuer": t.grant.issuer, "sub": t.grant.subject}, Reason: refusedProof(err)})
			oauth.WriteError(w, http.StatusBadRequest, "invalid_dpop_proof", "send a proof from the key that the sign-in started with")
			return
		}
		kindOf = oauth.DPoP
	}
	first := !t.used
	if first {
		if first, err = s.use(r.Context(), t); err != nil {
			failed(err)
			return
		}
	}
	if !first {
		// Two have it, and one of them should not. Neither keeps anything.
		if err := s.end(r.Context(), t.grant); err != nil {
			failed(err)
			return
		}
		invalid("it was used before, so the grant has ended; sign in again")
		return
	}
	access, refresh, seconds, err := s.issue(r.Context(), t.grant)
	if err != nil {
		failed(err)
		return
	}
	oauth.WriteTokens(w, oauth.Tokens{Type: kindOf, Access: access, Refresh: refresh, Seconds: seconds})
}

func refusedProof(err error) string {
	if err != nil {
		return "the proof of the device's key: " + err.Error()
	}
	return "the proof is from another key than the sign-in's"
}
