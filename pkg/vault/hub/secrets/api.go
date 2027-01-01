package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

const (
	// Path is what every action is below.
	Path = "/v1/secrets/"
	// Header has to be on each request. No web page can send it without asking first,
	// and nothing here says yes.
	Header = "Telltale-Hub"
	// HeaderValue is its value.
	HeaderValue = "secrets"

	largestRequest = 1 << 20
)

// ErrRefused is the same for everybody whom no rule lets do something, whether or
// not the secret exists.
var ErrRefused = errors.New("no rule permits it")

// Ask is what somebody wants done with a secret.
type Ask struct {
	Name string `json:"name,omitempty"`
	// Version is for activate and delete.
	Version int `json:"version,omitempty"`
	// Have is for get: the version that the caller has already.
	Have int `json:"have,omitempty"`
	// Value is for put.
	Value []byte `json:"value,omitempty"`
	// Input is for sign, sign-batch, issue and call.
	Input map[string]any `json:"input,omitempty"`
}

// Value is the answer to get. It has no Value if that is the version that the caller
// has.
type Value struct {
	Version int    `json:"version"`
	Value   []byte `json:"value,omitempty"`
}

// Changed is the answer to put, activate and delete.
type Changed struct {
	Version int `json:"version"`
}

// Service does what its rules permit.
type Service struct {
	store      *Store
	rules      *Rules
	journal    *journal
	operations map[string]map[policy.OperationKind]operation.Operation
	http       *http.Client
	now        func() time.Time
}

// ForBroker refuses a service whose rules do not tell the workloads of an access broker
// from the callers on a tailnet. It has to be asked before either gets in by the
// broker's door.
func (s *Service) ForBroker() error { return s.rules.sayWhose() }

// Close ends the use of its files.
func (s *Service) Close() error { return errors.Join(s.store.Close(), s.journal.Close()) }

// Do does one thing for a caller, after the log has it.
func (s *Service) Do(ctx context.Context, caller *identity.Caller, action Action, ask Ask) (any, error) {
	if caller == nil || caller.Subject == "" {
		return nil, ErrRefused
	}
	entry := Attempt{Time: s.now().UTC(), Who: caller.Provider + "/" + caller.Subject, Action: action, Secret: ask.Name}
	entry.Node, _ = caller.Claims["node"].(string)
	if action == List {
		return s.list(caller, entry)
	}
	if !named.MatchString(ask.Name) {
		return nil, errors.New("a secret's name has small letters, digits and . _ / -, and 128 of them at most")
	}
	decision := s.rules.decide(caller, action, ask.Name, ask.Input)
	entry.Allowed, entry.Rules = decision.Allow, decision.Rules
	if !decision.Allow {
		if err := s.journal.write(entry); err != nil {
			return nil, err
		}
		return nil, ErrRefused
	}
	record := func(version int) error {
		entry.Version = version
		return s.journal.write(entry)
	}
	switch action {
	case Show:
		if err := record(0); err != nil {
			return nil, err
		}
		return s.store.Info(ask.Name)
	case Get:
		version, value, err := s.store.Active(ask.Name, record)
		if err != nil {
			return nil, err
		}
		if version == ask.Have {
			clear(value)
			value = nil
		}
		return &Value{Version: version, Value: value}, nil
	case Put:
		version, err := s.store.Put(Added{Name: ask.Name, Value: ask.Value, By: entry.Who, At: entry.Time}, record)
		if err != nil {
			return nil, err
		}
		return &Changed{Version: version}, nil
	case Activate:
		if err := s.store.Activate(ask.Name, ask.Version, record); err != nil {
			return nil, err
		}
		return &Changed{Version: ask.Version}, nil
	case Delete:
		if err := s.store.Delete(ask.Name, ask.Version, record); err != nil {
			return nil, err
		}
		return &Changed{Version: ask.Version}, nil
	}
	return s.use(ctx, entry, ask, record)
}

// list has only what a rule lets the caller see.
func (s *Service) list(caller *identity.Caller, entry Attempt) (any, error) {
	infos := []*Info{}
	for _, name := range s.store.Names() {
		decision := s.rules.decide(caller, List, name, nil)
		if !decision.Allow {
			continue
		}
		entry.Allowed = true
		entry.Rules = append(entry.Rules, decision.Rules...)
		info, err := s.store.Info(name)
		if err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	slices.Sort(entry.Rules)
	entry.Rules = slices.Compact(entry.Rules)
	return infos, s.journal.write(entry)
}

func (s *Service) use(ctx context.Context, entry Attempt, ask Ask, record Record) (any, error) {
	does := s.operations[ask.Name][policy.OperationKind(entry.Action)]
	if does == nil {
		return nil, errors.Join(fmt.Errorf("secret %s has no operation of kind %s in the hub's settings: %w", ask.Name, entry.Action, ErrNotFound), record(0))
	}
	if one, ok := does.(sync.Locker); ok {
		one.Lock()
		defer one.Unlock()
	}
	number, value, err := s.store.Active(ask.Name, record)
	if err != nil {
		return nil, err
	}
	defer clear(value)
	return operation.Do(ctx, does, operation.Use{Secret: value, Input: ask.Input, HTTP: s.http, Now: s.now, Replace: func(secret []byte) error {
		return s.renewed(entry, number, secret)
	}})
}

// renewed saves before it writes the log, unlike everything else: the old secret is
// already worth nothing, and the attempt that led here is in the log.
func (s *Service) renewed(entry Attempt, number int, secret []byte) error {
	entry.Time, entry.Action = s.now().UTC(), Renew
	var err error
	if entry.Version, err = s.store.Replace(number, Added{Name: entry.Secret, Value: secret, By: entry.Who, At: entry.Time}); err != nil {
		return fmt.Errorf("the service replaced the login of %s, and the new one could not be saved, so somebody may have to sign in again: %w", entry.Secret, err)
	}
	if err := s.journal.write(entry); err != nil {
		return fmt.Errorf("the new login of %s is saved, but not in the log: %w", entry.Secret, err)
	}
	return nil
}

// ServeHTTP answers below Path, to callers whom the door knows.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	action := Action(r.URL.Path[min(len(Path), len(r.URL.Path)):])
	switch {
	case !slices.Contains(Actions, action):
		http.NotFound(w, r)
		return
	case r.Method != http.MethodPost:
		http.Error(w, "it has to be a POST", http.StatusMethodNotAllowed)
		return
	case r.Header.Get(Header) != HeaderValue:
		http.Error(w, "it needs the header "+Header, http.StatusForbidden)
		return
	case r.TLS == nil && r.Header.Get("Authorization") != "":
		// On a tailnet WireGuard says who calls, and nobody needs one.
		http.Error(w, "a token must not go over plain HTTP, and this address takes none: it may be known to others now", http.StatusBadRequest)
		return
	}
	var ask Ask
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, largestRequest))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&ask); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer clear(ask.Value)
	answer, err := s.Do(r.Context(), hub.Caller(r.Context()), action, ask)
	switch {
	case errors.Is(err, ErrRefused):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}
}
