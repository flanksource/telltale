// Package setup lets a person make an access broker or a vault's ledger from the
// browser, in the namespace that the server runs in, and a key for it in a cloud. It only
// ever makes objects, and never changes or removes one.
package setup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// Lifetime is that of the code, and of the session that it gives.
	Lifetime = time.Hour

	codeTries    = 5
	codeEvery    = time.Minute
	codeGroups   = 4
	codeGroup    = 5
	planLifetime = 15 * time.Minute
	// Plans have secrets, so only a few are kept. Runs have none.
	maxPlans = 8
	maxRuns  = 16
	// maxRelease is what the chart's fullname can be at most.
	maxRelease = 40
)

// Options are what setup is made of.
type Options struct {
	// Cluster is nil where nothing can be made. Plans work without it.
	Cluster Cluster
	// Release is the fullname of the chart, which the names of a vault's objects begin
	// with.
	Release string
	Now     func() time.Time
	// Print shows a new code to whoever can read what the server prints.
	Print func(code string) error
	// Clouds are where keys are made: by default, with the identity of the server.
	Clouds Clouds
	// Poll and Patience are for a broker that starts.
	Poll, Patience time.Duration
}

// Problem is what a person has to know of what could not be done. Code is that of HTTP,
// and Field is of what they entered.
type Problem struct {
	Code        int
	Field, Text string
}

func (p *Problem) Error() string { return p.Text }

func wrong(field, format string, args ...any) error {
	return &Problem{Code: http.StatusBadRequest, Field: field, Text: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) error {
	return &Problem{Code: http.StatusConflict, Text: fmt.Sprintf(format, args...)}
}

// Service is setup of one server, from its code to what it made.
type Service struct {
	Options
	// life ends with the server.
	life context.Context

	mu    sync.Mutex
	code  [sha256.Size]byte
	ends  time.Time
	tries int
	// made is when the last code was.
	made     time.Time
	sessions []*session
	// runs are of every session, so that who signs in again finds theirs.
	runs []*run

	asking sync.Mutex
	asked  time.Time
	status Status
}

// session has its plans, so nobody else's can be named.
type session struct {
	token [sha256.Size]byte
	ends  time.Time
	plans []*plan
}

// New starts setup, and gives the code. Only its hash is kept.
func New(ctx context.Context, o Options) (*Service, string, error) {
	if problems := validation.IsDNS1035Label(o.Release); len(problems) > 0 || len(o.Release) > maxRelease {
		return nil, "", fmt.Errorf("%q is not the name of a release: %s", o.Release, strings.Join(problems, "; "))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if own := ownClouds(); o.Clouds.AWS == nil {
		o.Clouds.AWS = own.AWS
	}
	if own := ownClouds(); o.Clouds.GCP == nil {
		o.Clouds.GCP = own.GCP
	}
	if o.Poll == 0 {
		o.Poll = 2 * time.Second
	}
	if o.Patience == 0 {
		o.Patience = 5 * time.Minute
	}
	s := &Service{Options: o, life: ctx}
	return s, s.renew(), nil
}

// NewCode prints another code. It ends the last one, and no session.
func (s *Service) NewCode() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Now().Before(s.made.Add(codeEvery)) {
		return &Problem{Code: http.StatusTooManyRequests, Text: "The server prints a new code once a minute. Look for the last one in its log, or ask again soon."}
	}
	if s.Print == nil {
		return errors.New("setup has nowhere to print a code")
	}
	if err := s.Print(s.renew()); err != nil {
		return errors.New("the new code could not be printed")
	}
	return nil
}

// renew makes a code of 100 bits. With five tries for each, and one a minute, somebody
// who guesses for a year finds it with a chance of 1 in 10^23. The caller has the lock.
func (s *Service) renew() string {
	secret := rand.Text()
	var groups []string
	for i := range codeGroups {
		groups = append(groups, secret[i*codeGroup:(i+1)*codeGroup])
	}
	code := strings.Join(groups, "-")
	s.code, s.made, s.tries = digestOf(code), s.Now(), codeTries
	s.ends = s.made.Add(Lifetime)
	return code
}

// digestOf is of a code however it was typed.
func digestOf(code string) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))))
}

// SignIn gives a new session for the code, which then is of no more use.
func (s *Service) SignIn(code string) (string, error) {
	if strings.TrimSpace(code) == "" {
		return "", wrong("code", "Enter the code that the server printed.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tries == 0 || !s.Now().Before(s.ends) {
		return "", &Problem{Code: http.StatusUnauthorized, Field: "code", Text: "The code does not work any more. Have the server print a new one."}
	}
	given := digestOf(code)
	if subtle.ConstantTimeCompare(given[:], s.code[:]) != 1 {
		s.tries--
		return "", &Problem{Code: http.StatusUnauthorized, Field: "code", Text: fmt.Sprintf("That is not the code. It can be tried %d more times.", s.tries)}
	}
	s.tries = 0
	token := rand.Text()
	s.sessions = append(s.sessions, &session{token: sha256.Sum256([]byte(token)), ends: s.Now().Add(Lifetime)})
	return token, nil
}

// SignedIn is whether a token is that of a session.
func (s *Service) SignedIn(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.of(token)
	return err == nil
}

// of is the session of a token. The caller has the lock.
func (s *Service) of(token string) (*session, error) {
	s.sessions = slices.DeleteFunc(s.sessions, func(one *session) bool { return !s.Now().Before(one.ends) })
	given := sha256.Sum256([]byte(token))
	for _, one := range s.sessions {
		if subtle.ConstantTimeCompare(given[:], one.token[:]) == 1 {
			return one, nil
		}
	}
	return nil, &Problem{Code: http.StatusUnauthorized, Text: "Sign in with the code that the server printed, or have it print a new one."}
}

// within is a session that is there, without the lock.
func (s *Service) within(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.of(token)
	return err
}
