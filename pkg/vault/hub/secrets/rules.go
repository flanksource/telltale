package secrets

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/principal"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Action is something that a rule can permit.
type Action string

const (
	List     Action = "list"
	Show     Action = "info"
	Get      Action = "get"
	Put      Action = "put"
	Activate Action = "activate"
	Delete   Action = "delete"
	// These use a secret, as operations of a vault do.
	Sign      = Action(policy.Sign)
	SignBatch = Action(policy.SignBatch)
	Issue     = Action(policy.Issue)
	Call      = Action(policy.Call)
)

// Renew is in the log when an operation replaced a secret. Nobody can ask for it, and
// no rule can name it.
const Renew Action = "renew"

// Actions are those that somebody can ask for.
var Actions = []Action{List, Show, Get, Put, Activate, Delete, Sign, SignBatch, Issue, Call}

// Broker is the provider of a caller with a token of the access broker. Nobody on a
// tailnet has it, in rules or in the log.
const Broker = "broker"

// brokerWorkload is the type of a caller with a token of the access broker, and never
// of one on a tailnet, who is a Workload.
const brokerWorkload = "BrokerWorkload"

// schema is what rules can say. A caller on a tailnet is as principal.Of has a
// Workload: its subject is a login, or the name of a machine with tags. Those are its
// groups, which each has, if only none. A caller of the broker has what a Workload has
// too, so that a rule for both can be written: its issuer and subject are those that
// the broker knows it by, and it is in no group.
var schema = sync.OnceValues(func() (*cedar.Schema, error) {
	return cedar.NewSchema([]byte(`
entity Workload = { issuer: String, subject: String, groups: Set<String> } tags String;
entity BrokerWorkload = { issuer: String, subject: String, groups: Set<String>, role: String } tags String;
entity Secret;
action "list", "info", "get", "put", "activate", "delete" appliesTo { principal: [Workload, BrokerWorkload], resource: [Secret], context: {} };
action "sign" appliesTo { principal: [Workload, BrokerWorkload], resource: [Secret], context: { sha256?: String } };
action "sign-batch" appliesTo { principal: [Workload, BrokerWorkload], resource: [Secret], context: { digests?: String } };
action "issue" appliesTo { principal: [Workload, BrokerWorkload], resource: [Secret], context: { repository?: String } };
action "call" appliesTo { principal: [Workload, BrokerWorkload], resource: [Secret], context: { method?: String, path?: String, body?: String } };
`))
})

// inputs are those that rules can read, by action.
var inputs = map[Action][]string{Sign: {"sha256"}, SignBatch: {"digests"}, Issue: {"repository"}, Call: {"method", "path", "body"}}

// Rules say who may do what. Without one that permits, it is refused.
type Rules struct{ policies *cedar.Policies }

// ReadRules reads a file with Cedar policies.
func ReadRules(path string) (*Rules, error) {
	document, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the rules: %w", err)
	}
	return ParseRules(path, document)
}

// ParseRules refuses rules that could never apply as they are written, and one that
// permits every action: get would be among them.
func ParseRules(name string, document []byte) (*Rules, error) {
	policies, err := cedar.Load(name, document)
	if err != nil {
		return nil, err
	}
	known, err := schema()
	if err != nil {
		return nil, err
	}
	if err := known.Check(policies); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	scopes, err := policies.Scopes()
	if err != nil {
		return nil, err
	}
	for _, scope := range scopes {
		if scope.Permit && scope.Every {
			return nil, fmt.Errorf("%s: @id %q permits every action: name those it is for, such as action == Action::\"issue\"", name, scope.ID)
		}
	}
	if !slices.ContainsFunc(scopes, func(s cedar.Scope) bool { return s.Permit }) {
		return nil, errors.New(name + ": no rule permits anything")
	}
	return &Rules{policies}, nil
}

// sayWhose refuses rules that permit something to every caller alike. They were
// written for a tailnet, where that is everybody on it, and would be for the
// workloads of a broker too.
func (r *Rules) sayWhose() error {
	scopes, err := r.policies.Scopes()
	if err != nil {
		return err
	}
	for _, scope := range scopes {
		if scope.Permit && scope.Principal == "" {
			return fmt.Errorf("@id %q permits it to callers on the tailnet and to those of the broker alike: write principal is Workload for the tailnet, or principal is %s", scope.ID, brokerWorkload)
		}
	}
	return nil
}

// of is a caller as rules see it. Which kind it is comes from the door that let it in,
// and from nothing that it brings.
func of(caller *identity.Caller) (cedargo.EntityUID, cedargo.EntityMap) {
	if caller.Provider != Broker {
		return principal.Of(caller)
	}
	attributes := cedargo.RecordMap{"groups": cedargo.NewSet()}
	for _, name := range []string{"role", "issuer", "subject"} {
		text, _ := caller.Claims[name].(string)
		attributes[cedargo.String(name)] = cedargo.String(text)
	}
	uid := cedargo.NewEntityUID(brokerWorkload, cedargo.String(caller.Subject))
	return uid, cedargo.EntityMap{uid: {UID: uid, Attributes: cedargo.NewRecord(attributes)}}
}

func (r *Rules) decide(caller *identity.Caller, action Action, name string, input map[string]any) cedar.Decision {
	context := cedargo.RecordMap{}
	for _, field := range inputs[action] {
		if text, ok := input[field].(string); ok {
			context[cedargo.String(field)] = cedargo.String(text)
		}
	}
	who, entities := of(caller)
	return r.policies.Decide(entities, cedargo.Request{
		Principal: who, Action: cedargo.NewEntityUID("Action", cedargo.String(action)),
		Resource: cedargo.NewEntityUID("Secret", cedargo.String(name)), Context: cedargo.NewRecord(context),
	})
}
