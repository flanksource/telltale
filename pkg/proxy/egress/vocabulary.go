package egress

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	egresspolicy "github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// access is what a request would do: the action Cedar decides on, the groups
// that has, and the resource it is on, which may be in a wider one.
type access struct {
	// target is what an endpoint's match narrows.
	target   string
	action   string
	groups   []string
	resource cedargo.EntityUID
	within   *cedargo.EntityUID
	// attributes are the resource's, of which only a model has any.
	attributes cedargo.RecordMap
	path       string
}

func (a access) String() string { return a.action + " on " + string(a.resource.ID) }

// vocabulary is what policies can say about requests to one type of connection.
type vocabulary struct {
	// entities declares the types of its resources, in Cedar's schema language.
	entities  string
	resources []string
	// actions are its actions, with the groups each is in.
	actions map[string][]string
	// refuses says why no request ever has an entity a policy names.
	refuses func(cedargo.EntityUID) error
}

// request is the question whether caller may do this at an endpoint.
func (a access) request(at string, caller *identity.Caller, r *http.Request) (cedargo.EntityMap, cedargo.Request) {
	who, entities := principal.Of(caller)
	action := cedargo.NewEntityUID("Action", cedargo.String(a.action))
	var groups []cedargo.EntityUID
	for _, group := range a.groups {
		groups = append(groups, cedargo.NewEntityUID("Action", cedargo.String(group)))
	}
	entities[action] = cedargo.Entity{UID: action, Parents: cedargo.NewEntityUIDSet(groups...)}
	resource := cedargo.Entity{UID: a.resource, Attributes: cedargo.NewRecord(a.attributes)}
	if a.within != nil {
		resource.Parents = cedargo.NewEntityUIDSet(*a.within)
	}
	entities[a.resource] = resource
	context := cedargo.RecordMap{"endpoint": cedargo.String(at), "method": cedargo.String(r.Method), "path": cedargo.String(a.path)}
	if caller.Client != "" {
		context["client"] = cedargo.String(caller.Client)
	}
	return entities, cedargo.Request{Principal: who, Action: action, Resource: a.resource, Context: cedargo.NewRecord(context)}
}

var methods = []string{http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

var httpVocabulary = vocabulary{
	entities: "entity Path;", resources: []string{"Path"}, actions: methodActions("http"),
	refuses: func(uid cedargo.EntityUID) error {
		if uid.Type == "Path" && !strings.HasPrefix(string(uid.ID), "/") {
			return fmt.Errorf("%s never matches: a path starts with /", uid)
		}
		return nil
	},
}

// methodActions are the actions of requests that nothing names better.
func methodActions(prefix string) map[string][]string {
	actions := map[string][]string{}
	for _, method := range methods {
		actions[prefix+":"+method] = []string{endpoint.MethodGroup(method)}
	}
	return actions
}

var githubVocabulary = vocabulary{
	entities:  "entity Organization, GitHub;\nentity Repository in [Organization];",
	resources: []string{"Repository", "Organization", "GitHub"},
	actions: func() map[string][]string {
		actions := methodActions("github")
		for _, op := range githubOperations {
			actions["github:"+op.id] = githubGroups(op.id, endpoint.MethodGroup(op.method))
		}
		actions["github:graphql/query"] = githubGroups("graphql/query", endpoint.Read)
		actions["github:graphql/mutation"] = githubGroups("graphql/mutation", endpoint.Write)
		return actions
	}(),
	refuses: func(uid cedargo.EntityUID) error {
		id := string(uid.ID)
		switch {
		case uid.Type != "Repository" && uid.Type != "Organization" && uid.Type != "GitHub":
			return nil
		case id != strings.ToLower(id):
			return fmt.Errorf("%s never matches: GitHub's names are compared in lowercase", uid)
		case uid.Type == "Repository" && strings.Count(id, "/") != 1:
			return fmt.Errorf("%s never matches: name a repository with its owner, as owner/repository", uid)
		case uid.Type == "GitHub" && !slices.Contains([]string{"user", "gists", "graphql", "other"}, id):
			return fmt.Errorf(`%s never matches: use GitHub::"user", "gists", "graphql" or "other"`, uid)
		}
		return nil
	},
}

// githubGroups are the group of an operation, and of all in its category:
// github:pulls for pulls/create.
func githubGroups(operation, group string) []string {
	category, _, _ := strings.Cut(operation, "/")
	return []string{"github:" + category, group}
}

func aiVocabulary(service string) vocabulary {
	return vocabulary{
		entities: "entity AI;\nentity Model in [AI] = {name: String};", resources: []string{"Model", "AI"},
		actions: map[string][]string{service + ":read": {endpoint.Read}, service + ":write": {endpoint.Write}, service + ":delete": {endpoint.Delete}, service + ":call": {endpoint.Call}},
	}
}

// schema is Cedar's for requests to endpoints of these connection types.
func schema(types []string) (*cedar.Schema, error) {
	entities, resources, actions, groups := map[string]bool{}, map[string]string{}, map[string]string{}, map[string]bool{}
	for _, group := range endpoint.Groups {
		groups[group] = true
	}
	for _, name := range types {
		words := families[name].vocabulary
		entities[words.entities] = true
		resources[name] = strings.Join(words.resources, ", ")
		for action, within := range words.actions {
			for _, group := range within {
				groups[group] = true
			}
			actions[action] = fmt.Sprintf("action %s in [%s] appliesTo { principal: [User, Workload], resource: [%s], context: Request };", strconv.Quote(action), quoted(within), resources[name])
		}
	}
	return cedar.NewSchema([]byte(strings.Join(slices.Concat(
		[]string{principal.Schema, "type Request = { endpoint: String, method: String, path: String, client?: String };", "action " + quoted(slices.Sorted(maps.Keys(groups))) + ";"},
		slices.Sorted(maps.Keys(entities)), slices.Sorted(maps.Values(actions)),
	), "\n")))
}

func quoted(names []string) string {
	var out []string
	for _, name := range names {
		out = append(out, strconv.Quote(name))
	}
	return strings.Join(out, ", ")
}

// ruled are the connection types that EgressPolicies decide on.
func ruled() []string {
	return slices.DeleteFunc(Types(), func(name string) bool { return families[name].judged })
}

var everySchema = sync.OnceValues(func() (*cedar.Schema, error) { return schema(ruled()) })

// CheckPolicy refuses rules that no request to any endpoint could meet. Which
// type of connection each endpoint has is not known yet: New checks that. The
// policy of an MCP server has actions that only the server knows.
func CheckPolicy(pol *egresspolicy.EgressPolicy) error {
	if pol.Spec.MCP != nil {
		return nil
	}
	every, err := everySchema()
	if err != nil {
		return err
	}
	return checkPolicy(pol, every, ruled())
}

func checkPolicy(pol *egresspolicy.EgressPolicy, against *cedar.Schema, types []string) error {
	policies, err := pol.CedarPolicies()
	if err != nil {
		return err
	}
	if err := against.Check(policies); err != nil {
		return fmt.Errorf("spec.policy: %w", err)
	}
	named, err := policies.Entities()
	if err != nil {
		return fmt.Errorf("spec.policy: %w", err)
	}
	var errs []error
	for _, uid := range named {
		if uid.Type == principal.User || uid.Type == principal.Workload {
			errs = append(errs, principalNamed(uid))
		}
		for _, name := range types {
			if refuses := families[name].vocabulary.refuses; refuses != nil {
				errs = append(errs, refuses(uid))
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("spec.policy: %w", err)
	}
	return nil
}

func principalNamed(uid cedargo.EntityUID) error {
	issuer, subject, _ := strings.Cut(string(uid.ID), "/")
	if unescaped, err := url.PathUnescape(issuer); err != nil || issuer == "" || subject == "" || url.PathEscape(unescaped) != issuer {
		return fmt.Errorf(`%s never matches: name a caller by issuer and subject, such as %s::"k8s/system:serviceaccount:agents:coder"`, uid, uid.Type)
	}
	return nil
}
