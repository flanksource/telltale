package access

import (
	"strings"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// Explanation says what one role comes to, for a review. No field is left out
// when empty: a table has only the columns of its first row.
type Explanation struct {
	Policy      string   `json:"policy" pretty:"label=Policy"`
	Role        string   `json:"role" pretty:"label=Role"`
	Target      string   `json:"target" pretty:"label=Target"`
	Callers     Callers  `json:"callers" pretty:"label=Callers"`
	Approval    Approval `json:"approval" pretty:"label=Approval"`
	Access      string   `json:"access" pretty:"label=Access"`
	MaxDuration string   `json:"maxDuration" pretty:"label=Longest"`
	Privileged  bool     `json:"privileged" pretty:"label=Privileged"`
	Emergency   bool     `json:"emergency" pretty:"label=Emergency"`
	// Unenforced are the rules for every role that do not reach this one.
	Unenforced string `json:"unenforced" pretty:"label=Rules that do not reach it"`
	// Opens are the ways of Access that give something to use. Only a broker knows.
	Opens []credential.Access `json:"opens,omitempty" pretty:"hide"`
}

// Explain says what each role of a valid policy comes to.
func (p *AccessPolicy) Explain() ([]Explanation, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	every, err := load(p.Spec.Policy, "")
	if err != nil {
		return nil, err
	}
	callers := p.Spec.Callers
	if callers == "" {
		callers = People
	}
	var explained []Explanation
	for i := range p.Spec.Roles {
		role := &p.Spec.Roles[i]
		kind, _, err := role.Chosen()
		if err != nil {
			return nil, err
		}
		explanation := Explanation{
			Policy: p.Name, Role: role.Name, Target: kind, Callers: callers, Approval: role.Approval, Access: join(role.Access),
			MaxDuration: role.MaxDuration, Privileged: role.Privileged, Emergency: role.Emergency,
		}
		if len(role.Access) == 0 {
			explanation.Access = "the person's own account"
		}
		if role.Unenforced {
			skipped := every.requests
			if p.Spec.Transform.onRequests() {
				skipped = append(skipped[:len(skipped):len(skipped)], "transform")
			}
			explanation.Unenforced = strings.Join(skipped, ", ")
		}
		explained = append(explained, explanation)
	}
	return explained, nil
}
