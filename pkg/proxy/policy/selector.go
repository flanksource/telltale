package policy

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// Selector picks resources of one kind in one namespace. All that one Selector says
// must match (AND); one of several has to match (OR).
type Selector struct {
	MatchLabels      map[string]string `json:"matchLabels,omitempty" clicky:"title=Labels,desc=Labels that the resource has to have"`
	MatchExpressions []LabelExpression `json:"matchExpressions,omitempty" clicky:"title=Label expressions,desc=Conditions on labels as in a Kubernetes label selector"`
	// Names are exact or path.Match globs.
	Names []string `json:"names,omitempty" clicky:"title=Names,desc=Names of which the resource has to have one (exact or glob)"`
	// All explicitly picks every one of them.
	All bool `json:"all,omitempty" clicky:"title=All,desc=Explicitly pick every resource of the namespace"`
}

// LabelExpression is a metav1.LabelSelectorRequirement whose fields say what they are.
type LabelExpression struct {
	Key      string                       `json:"key" clicky:"required,title=Label,desc=Name of the label"`
	Operator metav1.LabelSelectorOperator `json:"operator" clicky:"required,title=Operator,desc=In or NotIn or Exists or DoesNotExist"`
	Values   []string                     `json:"values,omitempty" clicky:"title=Values,desc=What In and NotIn compare the label with; the others take none"`
}

// ConnectionSelector picks Connection resources, or names connections that a plugin
// has, which have no labels.
type ConnectionSelector struct {
	Selector `json:",inline"`
	Types    []string `json:"types,omitempty" clicky:"title=Types,desc=Types of connection such as anthropic or http; it has to have one of them"`
	Refs     []string `json:"refs,omitempty" clicky:"title=References,desc=Connections of plugins such as connection://acme/billing; nothing else can be said beside them"`
}

// Selectable is what a selector looks at. Type is only of a connection.
type Selectable struct {
	Name, Type string
	Labels     map[string]string
}

func (s Selector) empty() bool {
	return len(s.MatchLabels) == 0 && len(s.MatchExpressions) == 0 && len(s.Names) == 0 && !s.All
}

func (s Selector) labels() (labels.Selector, error) {
	selector := metav1.LabelSelector{MatchLabels: s.MatchLabels}
	for _, one := range s.MatchExpressions {
		selector.MatchExpressions = append(selector.MatchExpressions, metav1.LabelSelectorRequirement(one))
	}
	return metav1.LabelSelectorAsSelector(&selector)
}

// Validate is the static check of a selector.
func (s Selector) Validate() error {
	if s.empty() {
		return errors.New("selector must specify at least one of matchLabels, matchExpressions, names or all")
	}
	return s.check()
}

func (s Selector) check() error {
	var errs []error
	if s.All && (len(s.MatchLabels) > 0 || len(s.MatchExpressions) > 0 || len(s.Names) > 0) {
		errs = append(errs, errors.New("all cannot be combined with matchLabels, matchExpressions or names"))
	}
	for name, value := range s.MatchLabels {
		if _, err := (Selector{MatchLabels: map[string]string{name: value}}).labels(); err != nil {
			errs = append(errs, fmt.Errorf("matchLabels.%s: %w", name, err))
		}
	}
	for i, one := range s.MatchExpressions {
		if _, err := (Selector{MatchExpressions: []LabelExpression{one}}).labels(); err != nil {
			errs = append(errs, fmt.Errorf("matchExpressions[%d] of %q: %w", i, one.Key, err))
		}
	}
	for i, name := range s.Names {
		errs = append(errs, validateGlob(fmt.Sprintf("names[%d]", i), name))
	}
	return errors.Join(errs...)
}

// Matches reports whether one satisfies all that s says. A selector that does not
// hold matches nothing.
func (s Selector) Matches(one Selectable) bool {
	return !s.empty() && s.matches(one)
}

func (s Selector) matches(one Selectable) bool {
	selector, err := s.labels()
	return err == nil && selector.Matches(labels.Set(one.Labels)) &&
		(len(s.Names) == 0 || slices.ContainsFunc(s.Names, func(pattern string) bool { return globMatch(pattern, one.Name) }))
}

// Validate is the static check of a selector.
func (s ConnectionSelector) Validate() error {
	if len(s.Refs) > 0 {
		var errs []error
		if !s.empty() || len(s.Types) > 0 {
			errs = append(errs, errors.New("refs cannot be combined with anything else: use an entry of their own"))
		}
		for i, ref := range s.Refs {
			if err := checkRef(ref); err != nil {
				errs = append(errs, fmt.Errorf("refs[%d]: %w", i, err))
			}
		}
		return errors.Join(errs...)
	}
	if s.empty() && len(s.Types) == 0 {
		return errors.New("selector must specify at least one of matchLabels, matchExpressions, names, types, refs or all")
	}
	errs := []error{s.check()}
	for i, kind := range s.Types {
		if strings.TrimSpace(kind) == "" {
			errs = append(errs, fmt.Errorf("types[%d] must not be blank", i))
		}
	}
	return errors.Join(errs...)
}

// checkRef takes the form connection://<plugin>/<name>. One without a plugin would be
// a resource, which has a name and labels to be picked by.
func checkRef(ref string) error {
	rest, is := strings.CutPrefix(ref, "connection://")
	plugin, name, two := strings.Cut(rest, "/")
	if !is || !two || plugin == "" || name == "" || strings.ContainsAny(ref, " \t\r\n?#*") {
		return fmt.Errorf("%q is not a connection of a plugin, such as connection://acme/billing", ref)
	}
	return nil
}

// Matches reports whether a Connection resource satisfies all that s says.
func (s ConnectionSelector) Matches(one Selectable) bool {
	if len(s.Refs) > 0 || (s.empty() && len(s.Types) == 0) {
		return false
	}
	return s.matches(one) && (len(s.Types) == 0 || slices.Contains(s.Types, one.Type))
}
