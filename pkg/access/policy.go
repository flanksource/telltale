// Package access implements the AccessPolicy custom resource: what people and
// workloads can be granted for a limited time, who has to agree, and how it
// reaches their tools. Its roles are typed. Cedar policies and CEL transforms
// narrow every one of them in the same way, whatever it opens.
//
// It needs no database, so that a gateway in a Worker can use it.
package access

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// The resource's kind, in the group and version of EgressPolicy.
const (
	Kind    = "AccessPolicy"
	Plural  = "accesspolicies"
	CRDFile = "crds/" + policy.Group + "_" + Plural + ".yaml"
)

// AccessPolicy says which roles its principals can have.
type AccessPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              Spec `json:"spec"`
}

// Spec offers Roles to Principals. Policy and Transform apply to each of them.
type Spec struct {
	Description string `json:"description,omitempty" clicky:"title=Description"`
	// Callers says whether the principals are people or workloads. A policy for
	// one never matches the other, whatever its principals say.
	Callers    Callers            `json:"callers,omitempty" clicky:"title=Callers,desc=people (default) who sign in or workloads such as GitHub Actions jobs"`
	Principals []policy.Principal `json:"principals" clicky:"required,title=Principals,desc=Callers this policy offers its roles to (OR across entries; AND within an entry)"`
	Roles      []Role             `json:"roles" clicky:"required,title=Roles,desc=What the principals can be granted"`
	// Policy are Cedar rules for every role. They can narrow a role and never
	// widen it, and a role's own cannot widen what these narrow.
	Policy    string     `json:"policy,omitempty" clicky:"title=Policy,desc=Cedar policies for every role: on grants and on each request through a proxy"`
	Transform *Transform `json:"transform,omitempty" clicky:"title=Transform,desc=CEL expressions for every role that change grants and what passes through a proxy"`
}

// Role is one thing that can be granted: a typed Target, who has to agree, and
// how it reaches the tools.
type Role struct {
	// Name is the role's identity in tokens, groups and logs.
	Name        string `json:"name" clicky:"required,title=Name,desc=Unique name in lowercase letters and digits and hyphens"`
	Description string `json:"description,omitempty" clicky:"title=Description"`
	Target      `json:",inline"`
	// Privileged marks access that can change the security, availability or
	// data of production.
	Privileged bool               `json:"privileged,omitempty" clicky:"title=Privileged,desc=Can materially change production; people then need self-2fa or two-man"`
	Approval   Approval           `json:"approval" clicky:"required,title=Approval,desc=Who has to agree: auto or self or self-2fa or two-man"`
	Approvers  []policy.Principal `json:"approvers,omitempty" clicky:"title=Approvers,desc=Who can approve a two-man role or is told of an emergency"`
	// Access are the ways the role can reach a tool, the default first. A
	// target that elevates somebody's own account has none.
	Access      []Access `json:"access,omitempty" clicky:"title=Access,desc=How the credential reaches tools with the default first"`
	MaxDuration string   `json:"maxDuration,omitempty" clicky:"title=Maximum duration,desc=Longest a grant can last such as 1h; required unless approval is auto"`
	// Emergency is break-glass: it starts at once, tells every approver, and
	// needs a review afterwards.
	Emergency bool `json:"emergency,omitempty" clicky:"title=Emergency,desc=Break-glass: starts at once and tells every approver"`
	// Unenforced accepts that spec.policy and spec.transform cannot reach this
	// role's requests, because they do not pass through a proxy.
	Unenforced bool       `json:"unenforced,omitempty" clicky:"title=Unenforced,desc=Accept that the document's rules on requests cannot reach this role"`
	Policy     string     `json:"policy,omitempty" clicky:"title=Policy,desc=Cedar policies for this role alone"`
	Transform  *Transform `json:"transform,omitempty" clicky:"title=Transform,desc=CEL expressions for this role alone"`
}

// Callers are who a policy is for.
type Callers string

const (
	People    Callers = "people"
	Workloads Callers = "workloads"
)

func (Callers) JSONSchema() map[string]any { return enum(People, Workloads) }

// Approval is who has to agree to a grant.
type Approval string

const (
	// Auto grants as soon as the caller matches.
	Auto Approval = "auto"
	// Self grants to whoever asks with a reason.
	Self Approval = "self"
	// SelfTwoFactor is Self with a second factor at that moment.
	SelfTwoFactor Approval = "self-2fa"
	// TwoMan needs another person, and a second factor from both.
	TwoMan Approval = "two-man"
)

func (Approval) JSONSchema() map[string]any { return enum(Auto, Self, SelfTwoFactor, TwoMan) }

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
	return enum(RemoteProxy, LocalProxy, Install, InstallAuto)
}

// Proxied reports whether telltale sees each request made this way, and so can
// apply rules to it.
func (a Access) Proxied() bool { return a == RemoteProxy || a == LocalProxy }

func enum[T ~string](values ...T) map[string]any {
	names := make([]any, 0, len(values))
	for _, value := range values {
		names = append(names, string(value))
	}
	return map[string]any{"type": "string", "enum": names}
}

func known[T ~string](field string, value T, values ...T) error {
	var names []string
	for _, candidate := range values {
		if value == candidate {
			return nil
		}
		names = append(names, string(candidate))
	}
	return fmt.Errorf("%s %q is not one of %s", field, value, strings.Join(names, ", "))
}

// Duration is the longest a grant can last, or zero when the role sets none.
func (r *Role) Duration() time.Duration {
	duration, _ := time.ParseDuration(r.MaxDuration)
	return duration
}

// Decode reads one AccessPolicy from YAML or JSON, refusing unknown fields.
func Decode(data []byte) (*AccessPolicy, error) {
	raw, err := yaml.YAMLToJSONStrict(data)
	if err != nil {
		return nil, fmt.Errorf("decode access policy: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var decoded AccessPolicy
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode access policy: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode access policy: more than one document")
	}
	if decoded.APIVersion != policy.APIVersion || decoded.Kind != Kind {
		return nil, fmt.Errorf("decode access policy: want apiVersion %s and kind %s, got %q and %q", policy.APIVersion, Kind, decoded.APIVersion, decoded.Kind)
	}
	return &decoded, nil
}

// LoadPath reads every AccessPolicy document in a YAML file, or in each .yaml
// file of a directory.
func LoadPath(path string) ([]AccessPolicy, error) {
	files := []string{path}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read access policies: %w", err)
	}
	if info.IsDir() {
		if files, err = filepath.Glob(filepath.Join(path, "[^.]*.yaml")); err != nil {
			return nil, fmt.Errorf("read access policies in %s: %w", path, err)
		}
	}
	var loaded []AccessPolicy
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read access policies: %w", err)
		}
		policies, err := Load(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		loaded = append(loaded, policies...)
	}
	if len(loaded) == 0 {
		return nil, fmt.Errorf("%s has no access policies", path)
	}
	return loaded, nil
}

// Load reads every AccessPolicy document in YAML.
func Load(data []byte) ([]AccessPolicy, error) {
	documents, err := policy.SplitYAMLDocuments(data)
	if err != nil {
		return nil, err
	}
	var loaded []AccessPolicy
	for i, document := range documents {
		decoded, err := Decode(document)
		if err != nil {
			return nil, fmt.Errorf("document %d: %w", i+1, err)
		}
		loaded = append(loaded, *decoded)
	}
	return loaded, nil
}
