package accessresources

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/flanksource/commons-db/connection/crd"
	"github.com/flanksource/commons-db/models"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Connection is a Connection resource.
type Connection struct {
	Name string
	Spec crd.ConnectionSpec
	// Model is what commons-db makes of it, with references in place of credentials.
	Model models.Connection
	// Err is why it cannot be used. Then only its name counts.
	Err error
}

// connection refuses a field that this program does not know: left out, it would be a
// setting that has no effect.
func connection(object *unstructured.Unstructured) Connection {
	document := object.DeepCopy()
	delete(document.Object, "status")
	var read crd.Connection
	made := Connection{Name: object.GetName()}
	if made.Err = runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(document.Object, &read, true); made.Err != nil {
		return made
	}
	made.Spec = read.Spec
	made.Model, made.Err = crd.ToModel(&read)
	return made
}

// Selected are the connections of a namespace that a selector picks.
func Selected(selectors []policy.ConnectionSelector, objects []*unstructured.Unstructured) []Connection {
	var picked []Connection
	for _, object := range objects {
		one := connection(object)
		about := policy.Selectable{Name: one.Name, Type: one.Model.Type, Labels: object.GetLabels()}
		if slices.ContainsFunc(selectors, func(s policy.ConnectionSelector) bool { return s.Matches(about) }) {
			picked = append(picked, one)
		}
	}
	return picked
}

// ReadSelectors reads a setting with a list of selectors, which is empty without one.
func ReadSelectors[S interface{ Validate() error }](name, raw string) ([]S, error) {
	if raw == "" {
		return nil, nil
	}
	var listed []S
	if err := json.Unmarshal([]byte(raw), &listed, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(listed) == 0 {
		return nil, fmt.Errorf("%s is an empty list, which picks nothing", name)
	}
	var errs []error
	for i, one := range listed {
		if err := one.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("%s[%d]: %w", name, i, err))
		}
	}
	return listed, errors.Join(errs...)
}
