// Package awsfront adds to MiniStack what it lacks for the vault: attested key
// agreement in KMS, signed identity tokens, signed CloudTrail digests, and a
// Nitro hypervisor. It also takes trails out of CloudFormation templates, which
// MiniStack can't make. Everything else passes through. It is strict where AWS is,
// from AWS's documentation, and misbehaves only when a test tells it to.
package awsfront

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
)

const (
	// Region is that of everything here, unless something says otherwise.
	Region = "us-east-1"
	// global is where AWS logs the calls to IAM, wherever they come from.
	global = "us-east-1"
)

// Machine is an EC2 instance with NitroTPM.
type Machine struct {
	ID      string
	Account string
	Role    string
	PCRs    map[string]string
}

// Front is the endpoint of the emulated AWS.
type Front struct {
	// Nitro stands in for the hypervisor's root.
	Nitro *authority.Authority
	// URL is for AWS_ENDPOINT_URL, and Issuer of the identity tokens.
	URL    string
	Issuer string

	upstream string
	server   *httptest.Server
	web      *httptest.Server
	proxy    *httputil.ReverseProxy
	tokens   *ecdsa.PrivateKey
	// digests are the keys that sign those of each region.
	digests map[string]*rsa.PrivateKey

	// writing keeps digests one after another.
	writing sync.Mutex

	mu       sync.Mutex
	keys     map[string]*ecdh.PrivateKey
	sessions map[string]session
	machines map[string]*Machine
	events   map[string][]Event
	chains   map[string]*chain
	refused  map[string]string
	// federated are the accounts whose roles get identity tokens.
	federated map[string]bool
	delay     time.Duration
	silent    bool
}

type session struct {
	account, role string
	machine       *Machine
}

// New starts a front to the MiniStack at a URL.
func New(upstream string) (*Front, error) {
	nitro, err := authority.New("nitro")
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	f := &Front{Nitro: nitro, upstream: upstream, keys: map[string]*ecdh.PrivateKey{}, sessions: map[string]session{}, machines: map[string]*Machine{}, events: map[string][]Event{}, chains: map[string]*chain{}, refused: map[string]string{}, federated: map[string]bool{}, digests: map[string]*rsa.PrivateKey{}}
	if f.tokens, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader); err != nil {
		return nil, err
	}
	f.proxy = &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = target.Host
	}, ModifyResponse: f.learn}
	f.server, f.web = httptest.NewServer(f), httptest.NewTLSServer(http.HandlerFunc(f.serveKeys))
	f.URL, f.Issuer = f.server.URL, f.web.URL
	return f, nil
}

// Close stops the front.
func (f *Front) Close() {
	f.server.Close()
	f.web.Close()
}

var accessKey = regexp.MustCompile(`Credential=([^/]+)/[^/]+/([^/]+)/([^/]+)/`)

// call is one request to AWS, as the front understands it.
type call struct {
	action  string
	service string
	region  string
	session session
	key     string
	body    []byte
	form    url.Values
	agent   string
}

func (f *Front) read(r *http.Request) (*call, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	c := &call{body: body, agent: r.UserAgent()}
	if match := accessKey.FindStringSubmatch(r.Header.Get("Authorization")); match != nil {
		c.key, c.region, c.service = match[1], match[2], match[3]
	}
	c.session = f.session(c.key)
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		service, name, _ := strings.Cut(target[strings.LastIndex(target, "/")+1:], ".")
		if service == "TrentService" {
			service = "kms"
		} else if strings.Contains(service, "CloudTrail") {
			service = "cloudtrail"
		}
		c.action = service + ":" + name[strings.LastIndex(name, ".")+1:]
	} else if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if c.form, err = url.ParseQuery(string(body)); err != nil {
			return nil, err
		}
		c.action = c.form.Get("Action")
	} else {
		c.action = "s3:" + r.Method + "?" + r.URL.RawQuery
	}
	return c, nil
}

// session is whose an access key is. One of twelve digits is an account's own.
func (f *Front) session(key string) session {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, known := f.sessions[key]; known {
		return s
	}
	return session{account: key, role: "arn:aws:iam::" + key + ":root"}
}

func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/front/attest" {
		f.attest(w, r)
		return
	}
	c, err := f.read(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if code := f.refusal(c.action); code != "" {
		f.refuse(w, c, code, "no "+c.action+" now")
		return
	}
	switch c.action {
	case "kms:GetPublicKey":
		if key := f.keyOf(c); key != nil {
			f.getPublicKey(w, c, key)
			return
		}
	case "kms:DeriveSharedSecret":
		f.derive(w, r, c)
		return
	case "GetOutboundWebIdentityFederationInfo", "EnableOutboundWebIdentityFederation":
		f.federate(w, c)
		return
	case "CreateChangeSet":
		withoutTrail(r, c)
	case "GetWebIdentityToken":
		f.identityToken(w, c)
		return
	case "cloudtrail:LookupEvents":
		f.lookupEvents(w, r, c)
		return
	case "cloudtrail:ListPublicKeys":
		f.listPublicKeys(w, c)
		return
	}
	f.recordChange(c, r)
	f.proxy.ServeHTTP(w, r)
}

func (f *Front) refusal(action string) (code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refused[action]
}

func (f *Front) refuse(w http.ResponseWriter, c *call, code, message string) {
	if c.form != nil {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `<ErrorResponse><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error></ErrorResponse>`, code, message)
		return
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.Header().Set("X-Amzn-Errortype", code)
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": message})
}

func answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	_ = json.NewEncoder(w).Encode(value)
}

// learn sees MiniStack's answers: which keys are for agreement, and whose the
// credentials are that it gives out.
func (f *Front) learn(response *http.Response) error {
	if response.StatusCode != http.StatusOK {
		return nil
	}
	target := response.Request.Header.Get("X-Amz-Target")
	assume := strings.HasPrefix(response.Request.Header.Get("Content-Type"), "application/x-www-form-urlencoded")
	isKey := target == "TrentService.CreateKey" || target == "TrentService.GetPublicKey"
	if !isKey && !assume {
		return nil
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	if !assume {
		return f.learnKey(response, body)
	}
	var assumed struct {
		Key  string `xml:"AssumeRoleResult>Credentials>AccessKeyId"`
		Role string `xml:"AssumeRoleResult>AssumedRoleUser>Arn"`
	}
	// Other answers of the query services are not of this form.
	if err := xml.Unmarshal(body, &assumed); err != nil || assumed.Key == "" {
		return nil
	}
	parts := strings.Split(assumed.Role, ":")
	name := strings.Split(assumed.Role, "/")
	if len(parts) < 6 || len(name) < 3 {
		return fmt.Errorf("front: the role %q is of an unknown form", assumed.Role)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[assumed.Key] = session{account: parts[4], role: "arn:aws:iam::" + parts[4] + ":role/" + name[1]}
	return nil
}

// learnKey makes the key that the front uses in place of MiniStack's. One that a
// template made is seen first when somebody reads its public half.
func (f *Front) learnKey(response *http.Response, body []byte) error {
	type described struct{ KeyId, KeyUsage string }
	var seen struct {
		described
		KeyMetadata described
	}
	if err := json.Unmarshal(body, &seen); err != nil {
		return err
	}
	isRead := seen.KeyMetadata.KeyId == ""
	if isRead {
		seen.KeyMetadata = seen.described
	}
	if seen.KeyMetadata.KeyUsage != "KEY_AGREEMENT" {
		return nil
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.keys[lastPart(seen.KeyMetadata.KeyId)] = key
	f.mu.Unlock()
	if !isRead {
		return nil
	}
	if body, err = publicKeyAnswer(seen.KeyId, key); err != nil {
		return err
	}
	response.Body, response.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	response.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return nil
}

func lastPart(arn string) string { return arn[strings.LastIndex(arn, "/")+1:] }

var trailResource = regexp.MustCompile(`(?m)^  \w+:\n    Type: AWS::CloudTrail::Trail\n(?:    .*\n)*`)

func withoutTrail(r *http.Request, c *call) {
	c.form.Set("TemplateBody", trailResource.ReplaceAllString(c.form.Get("TemplateBody"), ""))
	body := c.form.Encode()
	r.Body, r.ContentLength = io.NopCloser(strings.NewReader(body)), int64(len(body))
	r.Header.Set("Content-Length", strconv.Itoa(len(body)))
}

// federate reads or turns on what gives an account's roles identity tokens.
func (f *Front) federate(w http.ResponseWriter, c *call) {
	f.mu.Lock()
	on, enable := f.federated[c.session.account], strings.HasPrefix(c.action, "Enable")
	f.federated[c.session.account] = on || enable
	f.mu.Unlock()
	if on == enable {
		f.refuse(w, c, map[bool]string{true: "FeatureEnabled", false: "FeatureDisabled"}[on], "outbound federation")
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	_, _ = fmt.Fprintf(w, `<%[1]sResponse><%[1]sResult><IssuerIdentifier>%[2]s</IssuerIdentifier><JwtVendingEnabled>true</JwtVendingEnabled></%[1]sResult></%[1]sResponse>`, c.action, f.Issuer)
}

// Federate gives an account's roles identity tokens.
func (f *Front) Federate(account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.federated[account] = true
}

// Launch adds a machine, whose access key acts as its role there.
func (f *Front) Launch(m Machine, accessKeyID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.machines[m.ID] = &m
	f.sessions[accessKeyID] = session{account: m.Account, role: m.Role, machine: &m}
}

// Deny has AWS refuse an action, such as cloudtrail:GetTrailStatus.
func (f *Front) Deny(action string, denied bool) {
	f.answerOnly(action, "AccessDeniedException", denied)
}

// Throttle has AWS answer an action only with that there are too many.
func (f *Front) Throttle(action string, throttled bool) {
	f.answerOnly(action, "ThrottlingException", throttled)
}

func (f *Front) answerOnly(action, code string, always bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !always {
		code = ""
	}
	f.refused[action] = code
}

// Delay is how late CloudTrail shows events, and writes them to log files.
func (f *Front) Delay(delay time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delay = delay
}

// Silence has CloudTrail show nothing new, while it says that it works.
func (f *Front) Silence(silent bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.silent = silent
}

// Reboot changes what a machine runs.
func (f *Front) Reboot(id string, pcrs map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.machines[id].PCRs = pcrs
}
