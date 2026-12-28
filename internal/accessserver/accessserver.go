// Package accessserver is the access broker as a server of its own, for Kubernetes.
// Its policies are resources of the namespace that it runs in, its grants are in a
// SQLite file, and its secrets are the files of a directory.
package accessserver

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/dynamic"
	_ "modernc.org/sqlite"

	"github.com/flanksource/telltale/internal/accessbroker"
	"github.com/flanksource/telltale/internal/callers"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/github"
	"github.com/flanksource/telltale/pkg/proxy/signin"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

// Options are what a server is made of.
type Options struct {
	// Setting is one by its name, or nothing: SIGN_IN, ADMINISTRATORS and the others
	// that the broker has as a Worker.
	Setting func(name string) string
	// Secrets is the directory with a file for each secret, by its name.
	Secrets string
	// Database is the SQLite file, which is made if it is not there.
	Database string
	// Resources and Namespace are where the policies are.
	Resources dynamic.Interface
	Namespace string
	// Sign signs with a KMS key from a VaultPolicy's spec.keys.
	Sign github.Sign
	// Transport reaches the internet. It must keep nothing and follow no redirect.
	Transport http.RoundTripper
	// Log prints an entry, which holds no secret.
	Log func(entry any)
}

// Server answers for the broker.
type Server struct {
	broker   *accessbroker.Broker
	policies *policies
	log      func(any)
}

// New is a server that knows its policies once it runs.
func New(o Options) (*Server, error) {
	if o.Setting("GITHUB_APPS") != "" {
		return nil, errors.New("GITHUB_APPS is for the Worker: here a VaultPolicy with spec.keys says where the key of a GitHub App is")
	}
	database, err := open(o.Database)
	if err != nil {
		return nil, fmt.Errorf("the database %s: %w", o.Database, err)
	}
	policies, err := newPolicies(o.Resources, o.Namespace, o.Log)
	if err != nil {
		return nil, err
	}
	made, err := accessbroker.New(accessbroker.Options{
		Environment: &callers.Environment{
			Setting: o.Setting, Secret: o.secret, Has: o.has, Value: value, Log: o.Log,
			Database:  func() (driver.Connector, error) { return database, nil },
			Documents: &documents{transport: o.Transport, kept: map[string]document{}}, Outside: o.Transport,
		},
		Policies: policies.current, GitHub: &apps{policies: policies, sign: o.Sign, mounted: github.Secrets(o.secret), transport: o.Transport},
		Transform: func(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
			return transform.Evaluate(expression, variables)
		},
	})
	if err != nil {
		return nil, err
	}
	policies.opens = made.Issuers.Check
	return &Server{broker: made, policies: policies, log: o.Log}, nil
}

// Run follows the policies until ctx is done.
func (s *Server) Run(ctx context.Context) error { return s.policies.run(ctx) }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/health" {
		s.broker.ServeHTTP(w, r)
		return
	}
	if err := errors.Join(s.policies.ready(), s.broker.Ready(r.Context())); err != nil {
		s.log(map[string]string{"event": "health", "error": err.Error()})
		http.Error(w, "the broker is not ready; see its log", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"ok":true}`)
}

var secretName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func (o Options) secret(name string) (string, error) {
	if _, err := value(name); err != nil {
		return "", err
	}
	if !secretName.MatchString(name) {
		return "", fmt.Errorf("%q is not the name of a secret", name)
	}
	text, err := os.ReadFile(filepath.Join(o.Secrets, name))
	if err != nil {
		return "", fmt.Errorf("the secret %s: %w", name, err)
	}
	return string(text), nil
}

func (o Options) has(name string) bool {
	_, err := os.Stat(filepath.Join(o.Secrets, name))
	return err == nil
}

// value is what a setting says. Only a Worker has 1Password beside it.
func value(raw string) (string, error) {
	if strings.HasPrefix(raw, "op://") {
		return "", fmt.Errorf("%s: this server does not read 1Password; name a file in the directory of its secrets", raw)
	}
	return raw, nil
}

// connector opens connections to one SQLite file.
type connector struct {
	driver driver.Driver
	source string
}

func (c connector) Connect(context.Context) (driver.Conn, error) { return c.driver.Open(c.source) }
func (c connector) Driver() driver.Driver                        { return c.driver }

// open makes the tables that are not there yet.
func open(path string) (driver.Connector, error) {
	source := "file:" + (&url.URL{Path: path}).EscapedPath() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	database, err := sql.Open("sqlite", source)
	if err != nil {
		return nil, err
	}
	defer func() { _ = database.Close() }()
	if _, err := database.Exec(broker.Schema + signin.Schema); err != nil {
		return nil, err
	}
	return connector{database.Driver(), source}, nil
}

const (
	keep        = time.Minute
	maxDocument = 1 << 20
)

// documents reads what issuers publish, and keeps what it got for a minute.
type documents struct {
	transport http.RoundTripper
	mu        sync.Mutex
	kept      map[string]document
}

type document struct {
	body []byte
	read time.Time
}

func (d *documents) RoundTrip(r *http.Request) (*http.Response, error) {
	address := r.URL.String()
	d.mu.Lock()
	had, found := d.kept[address]
	d.mu.Unlock()
	if !found || time.Since(had.read) > keep {
		response, err := d.transport.RoundTrip(r)
		if err != nil || response.StatusCode != http.StatusOK {
			return response, err
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(response.Body, maxDocument))
		if err != nil {
			return nil, err
		}
		had = document{body, time.Now()}
		d.mu.Lock()
		d.kept[address] = had
		d.mu.Unlock()
	}
	return &http.Response{Status: "200 OK", StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(had.body)), ContentLength: int64(len(had.body)), Request: r}, nil
}
