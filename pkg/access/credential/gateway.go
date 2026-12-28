package credential

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Engine is which of telltale's proxies judges the requests of a role.
type Engine string

const (
	HTTP       Engine = "http"
	MCP        Engine = "mcp"
	Cloudflare Engine = "cloudflare"
)

// Upstream is where a gateway sends what a role allows, with a credential that
// stays there.
type Upstream struct {
	Engine Engine
	// Address is where the role's requests go, or empty for that of its type.
	Address string
	// Credential is the name of the one that the gateway adds, or empty for none.
	Credential string
	// Account is the one of Cloudflare's.
	Account string
	// Targets are all that requests can be on, as an endpoint's match has them, or
	// everything when empty.
	Targets []string
	// Actions are all that requests can do, by their names in Cedar, or everything
	// when empty.
	Actions []string
}

// Gated is a role that a gateway can open.
type Gated interface {
	Role
	Upstream() Upstream
}

// Session is how a command reaches a role through a gateway, or through a relay
// to one.
type Session struct {
	// Address has the role's name in its path, and no slash after it.
	Address string `json:"address"`
	Token   string `json:"token"`
	// Account is the one of Cloudflare's that it is for.
	Account string `json:"account,omitempty"`
}

// Session is how the command reaches a credential's gateway: through Relay, if
// there is one.
func (o Options) Session(issued Issued) (Session, error) {
	session, err := Read[Session](issued)
	if err != nil {
		return session, err
	}
	if !strings.HasPrefix(session.Address, "https://") || session.Token == "" {
		return session, errors.New("the broker gave no gateway that can be used safely")
	}
	if o.Relay == nil {
		return session, nil
	}
	return o.Relay(issued.Role, session)
}

// RulesChanged is the code of a gateway that has other rules for the role than the
// broker had for the token. Nothing was sent to the upstream, and a new token of the
// same grant may be accepted.
const RulesChanged = "rules_changed"

// Refusal is how a gateway or a relay to one refuses, in the shape that the tools of
// AI services print.
type Refusal struct {
	Message string `json:"message"`
	// Code is for programs, where there is something that they can do about it.
	Code string `json:"code,omitempty"`
}

const refusalType = "telltale_error"

type refusalBody struct {
	Type  string `json:"type"`
	Error struct {
		Type string `json:"type"`
		Refusal
	} `json:"error"`
}

// Write answers with the refusal.
func (r Refusal) Write(w http.ResponseWriter, status int) {
	body := refusalBody{Type: "error"}
	body.Error.Type, body.Error.Refusal = refusalType, r
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, body)
}

// ReadRefusal is the refusal in an answer, or nil if it has none.
func ReadRefusal(text []byte) *Refusal {
	var body refusalBody
	if err := json.Unmarshal(text, &body); err != nil || body.Error.Type != refusalType {
		return nil
	}
	return &body.Error.Refusal
}

// Named installs each session in two variables, whose names start with what
// somebody chose for its role.
type Named struct {
	// Path comes after a session's address.
	Path string
}

func (Named) Usage() Usage {
	return Usage{Gives: "NAME_URL and NAME_TOKEN, for the NAME that you give with --variable", Several: "A name for each, with --variable role=NAME"}
}

func (n Named) Install(issued []Issued, options Options) (*Installation, error) {
	installation := &Installation{Set: map[string]string{}}
	for _, one := range issued {
		name, err := options.Variable(one.Role)
		if err != nil {
			return nil, err
		}
		session, err := options.Session(one)
		if err != nil {
			return nil, err
		}
		if _, taken := installation.Set[name+"_URL"]; taken {
			return nil, fmt.Errorf("two roles have the variables %s_URL and %s_TOKEN", name, name)
		}
		installation.Set[name+"_URL"], installation.Set[name+"_TOKEN"] = session.Address+n.Path, session.Token
	}
	return installation, nil
}
