// Package credential is what each type of target implements: what it supports,
// how its credential is made, and how a command gets it. It knows no type
// itself: those are the packages beside it, which pkg/access lists.
package credential

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Access is how a credential reaches a tool.
type Access string

const (
	// RemoteProxy adds it in a gateway: it is never on the laptop.
	RemoteProxy Access = "remote-proxy"
	// LocalProxy adds it in the laptop's agent, which keeps it in memory.
	LocalProxy Access = "local-proxy"
	// Install gives it to one command that asks.
	Install Access = "install"
	// InstallAuto keeps it in the tools' own helpers while the grant lives.
	InstallAuto Access = "install-auto"
)

func (Access) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []any{string(RemoteProxy), string(LocalProxy), string(Install), string(InstallAuto)}}
}

// Proxied reports whether telltale sees each request made this way, and so can
// apply rules to it.
func (a Access) Proxied() bool { return a == RemoteProxy || a == LocalProxy }

// Anywhere is for a credential that a laptop may hold.
func Anywhere() []Access { return []Access{RemoteProxy, LocalProxy, Install, InstallAuto} }

// GatewayOnly is for a stored secret, which must not reach a laptop, not even its
// agent.
func GatewayOnly() []Access { return []Access{RemoteProxy} }

// Role is what a policy says to open on one type of target.
type Role interface {
	Validate() error
	Supports() Support
}

// Support is what a role can be used with.
type Support struct {
	// Access are the ways it can reach a tool. None means that it raises the
	// person's own account, so that there is nothing to deliver.
	Access []Access
	// Privileged is why it has to be marked so, if it does.
	Privileged string
	// Lifetime is how long its credential lasts where the upstream decides that,
	// and 0 where it ends with the lease.
	Lifetime time.Duration
}

// Lease is what one credential is made for.
type Lease struct {
	// Name is the role's, and Role what it opens.
	Name   string
	Role   Role
	Caller *identity.Caller
	Until  time.Time
	// Longest is how long a grant of the role can last.
	Longest time.Duration
}

// Issued is a credential. Only the package of its type reads Data. As JSON, that
// is under the name of the type: {"role": …, "expires": …, "aws": {…}}.
type Issued struct {
	Role string
	// Type is the name of its field in a policy, such as kubernetes.
	Type    string
	Expires time.Time
	Data    jsontext.Value
}

func (i Issued) MarshalJSON() ([]byte, error) {
	if i.Type == "" || i.Type == "role" || i.Type == "expires" {
		return nil, fmt.Errorf("a credential cannot be of type %q", i.Type)
	}
	return json.Marshal(map[string]any{"role": i.Role, "expires": i.Expires, i.Type: i.Data}, json.Deterministic(true))
}

// UnmarshalJSON has errors that hold nothing of the credential.
func (i *Issued) UnmarshalJSON(text []byte) error {
	var told struct {
		Role    string                    `json:"role"`
		Expires time.Time                 `json:"expires"`
		Rest    map[string]jsontext.Value `json:",embed"`
	}
	if err := json.Unmarshal(text, &told); err != nil {
		return errors.New("it is not a credential")
	}
	if len(told.Rest) != 1 {
		return errors.New("it is not one credential that this telltale can read: update it")
	}
	for name, data := range told.Rest {
		*i = Issued{Role: told.Role, Type: name, Expires: told.Expires, Data: data}
	}
	return nil
}

// New is the credential of a lease, which ends with it.
func New(lease Lease, kind string, data any) (*Issued, error) {
	text, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("write the credential of %s: %w", lease.Name, err)
	}
	return &Issued{Role: lease.Name, Type: kind, Expires: lease.Until, Data: text}, nil
}

// Read is the data of a credential as its type wrote it. The error holds nothing
// of it.
func Read[T any](issued Issued) (T, error) {
	var data T
	if err := json.Unmarshal(issued.Data, &data); err != nil {
		return data, fmt.Errorf("the credential of %s is not one of %s that this telltale knows: update it", issued.Role, issued.Type)
	}
	return data, nil
}

// Issuer is the broker's side of a type that gives its credential away. Its
// errors hold no secret, since the caller is told them.
type Issuer interface {
	// Check refuses a role that this broker cannot open.
	Check(role Role) error
	Issue(ctx context.Context, lease Lease) (*Issued, error)
}

// Installer is the laptop's side. It gets every credential of its type at once,
// and decides whether several fit together. Beside an error it can give an
// installation, for its Release alone.
type Installer interface {
	Usage() Usage
	Install(issued []Issued, options Options) (*Installation, error)
}

// Usage tells people what an installer does.
type Usage struct {
	// Gives is what a command gets.
	Gives string
	// Several is how the credentials of several roles fit together.
	Several string
}

// Options are what an installer can go by.
type Options struct {
	// Lookup reads the environment that the command would have.
	Lookup func(name string) (string, bool)
	// Variables are what somebody named for the credential of a role.
	Variables map[string]string
	// Relay gives a command a session of its own to a gateway, which renews the
	// one from the broker. Without it, the command gets that one.
	Relay func(role string, session Session) (Session, error)
	// Transport reaches the upstreams that a credential can be given back to.
	Transport http.RoundTripper
}

// Installation is how a command uses credentials.
type Installation struct {
	Set map[string]string
	// Unset are other ways to sign in, which a tool might prefer.
	Unset []string
	Files []File
	// Release ends the credentials early where the upstream can.
	Release func(ctx context.Context) error
}

// File is one that only its user can read, for as long as the command runs. Its
// path is the value of Variable.
type File struct {
	Variable string
	Name     string
	Content  []byte
}
