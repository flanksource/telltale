package definition

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/traces"
	"github.com/flanksource/telltale/pkg/tracing/logs"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

// InlineName is the name of the definition an ad-hoc start request's
// captures compile as, the prefix of their entries' default names.
const InlineName = "adhoc"

// inlined is an entry whose fields are not its kind's params by name: once
// the params are decoded into it, it moves them to its own fields.
type inlined interface {
	inline(params map[string]any) error
}

// Inline is a start request's ad-hoc captures as a definition, so they
// compile as a stored definition's entries do: each in the one typed list of
// its kind and seam whose entry carries every param it sets. Captures maps
// each entry's pointer to its capture's request pointer.
func Inline(captures []telltale.RequestedCapture, options Options) (*TraceDefinition, map[string]string, []telltale.FieldError) {
	def := &TraceDefinition{
		TypeMeta:   metav1.TypeMeta{APIVersion: APIVersion, Kind: Kind},
		ObjectMeta: metav1.ObjectMeta{Name: InlineName},
		adhoc:      true,
	}
	pointers := map[string]string{}
	var fields []telltale.FieldError
	for _, capture := range captures {
		at, err := placeCapture(&def.Spec, capture, options)
		if err != nil {
			fields = append(fields, telltale.FieldError{InstancePath: capture.Pointer, Message: err.Error()})
			continue
		}
		pointers[at.Pointer()] = capture.Pointer
	}
	return def, pointers, fields
}

// placeCapture appends capture's entry to the list of spec that carries it.
func placeCapture(spec *Spec, capture telltale.RequestedCapture, options Options) (Located, error) {
	if capture.Target.PID != 0 {
		return Located{}, errors.New("target.pid: a capture is aimed at the run's own pid; set the start request's pid")
	}
	hasAgent := capture.Target.Agent != ""
	hasSelector := len(capture.Target.Selector) > 0
	if capture.Seam != target.Agent && (hasAgent || hasSelector) {
		return Located{}, errors.New("target: agent and selector are only supported for an agent target")
	}
	if capture.Target.Wait && (capture.Seam != target.Agent || !hasSelector) {
		return Located{}, errors.New("target.wait requires an agent selector")
	}
	if capture.Kind == logs.Kind && capture.Seam == target.Agent && !capture.Target.AllowMutation {
		if levels, ok := capture.Params["levels"].(map[string]any); ok && len(levels) > 0 {
			return Located{}, errors.New("levels requires target.allowMutation to change the agent's log levels")
		}
	}
	registration, err := traces.Registered(capture.Kind)
	if err != nil {
		return Located{}, err
	}
	if !slices.Contains(registration.Seams, capture.Seam) {
		return Located{}, fmt.Errorf("%w %q for %s; supported seams: %v", target.ErrUnsupportedSeam, capture.Seam, capture.Kind, registration.Seams)
	}
	if registration.Base != "" {
		capture.Kind = registration.Base
	}
	var matches []Located
	var tried []string
	var lastErr error
	for _, list := range Lists() {
		if list.Kind != capture.Kind || !aimable(list, capture.Seam) {
			continue
		}
		tried = append(tried, list.Path())
		at, err := inlineEntry(list, capture)
		if err != nil {
			lastErr = err
			continue
		}
		matches = append(matches, at)
	}
	if own := slices.DeleteFunc(slices.Clone(matches), func(at Located) bool { return at.Preset }); len(own) > 0 {
		matches = own
	}
	if len(matches) > 1 {
		preferred := slices.DeleteFunc(slices.Clone(matches), func(at Located) bool {
			return (at.Section == SectionInstrument) != capture.Target.AllowMutation
		})
		if len(preferred) > 0 {
			matches = preferred
		}
	}
	if reference, _ := capture.Params["connection"].(string); len(matches) > 1 && capture.Seam == target.Connection && reference != "" {
		matches, err = matchConnection(matches, reference, options)
		if err != nil {
			return Located{}, err
		}
	}
	switch {
	case len(tried) == 0:
		return Located{}, fmt.Errorf("no trace definition list arms %s at the %s seam", capture.Kind, capture.Seam)
	case len(matches) == 0 && len(tried) == 1:
		return Located{}, lastErr
	case len(matches) == 0:
		return Located{}, fmt.Errorf("none of %s carries these params (%v): start a trace definition instead", strings.Join(tried, ", "), lastErr)
	case len(matches) > 1:
		paths := make([]string, 0, len(matches))
		for _, match := range matches {
			paths = append(paths, match.Path())
		}
		return Located{}, fmt.Errorf("%s each carry these params: start a trace definition that names one", strings.Join(paths, ", "))
	}
	matches[0].Index = appendEntry(spec, matches[0])
	return matches[0], nil
}

func matchConnection(matches []Located, reference string, options Options) ([]Located, error) {
	if options.Connections == nil {
		return nil, fmt.Errorf("cannot determine the type of %s without a connection store", reference)
	}
	stored, err := options.Connections.Find(reference)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return nil, fmt.Errorf("no saved connection %s", reference)
	}
	matchingType := slices.DeleteFunc(slices.Clone(matches), func(at Located) bool {
		entry, ok := at.Entry.(connectionEntry)
		return ok && entry.connection(at).connType != stored.Connection.Type
	})
	if len(matchingType) == 0 {
		return nil, fmt.Errorf("connection %s has unsupported type %s", reference, stored.Connection.Type)
	}
	return matchingType, nil
}

// aimable reports whether list's entries can be aimed at seam: its own, or an
// agent's for a process list whose entries may name one.
func aimable(list Located, seam target.Seam) bool {
	if list.Seam == seam {
		return true
	}
	_, agent := list.Entry.(agentEntry)
	return seam == target.Agent && list.Seam == target.Process && agent
}

// inlineEntry is capture decoded into a new entry of list, refused unless the
// entry compiles to every param the capture sets.
func inlineEntry(list Located, capture telltale.RequestedCapture) (Located, error) {
	entry := reflect.New(reflect.TypeOf(list.Entry).Elem()).Interface().(Entry)
	params := maps.Clone(capture.Params)
	if capture.Seam == target.Agent {
		params["agent"] = AgentRef{ID: capture.Target.Agent, Selector: capture.Target.Selector, Wait: capture.Target.Wait}
	}
	data, err := json.Marshal(params)
	if err == nil {
		err = json.Unmarshal(data, entry)
	}
	if moved, ok := entry.(inlined); ok && err == nil {
		err = moved.inline(params)
	}
	if err != nil {
		return Located{}, err
	}
	at := list
	at.Entry, at.Index, at.Count, at.Name = entry, 0, 1, ""
	options, _, err := entry.options(at)
	if err != nil {
		return Located{}, err
	}
	compiled := map[string]any{}
	if data, err = json.Marshal(options); err == nil {
		err = json.Unmarshal(data, &compiled)
	}
	if err != nil {
		return Located{}, err
	}
	for _, key := range slices.Sorted(maps.Keys(capture.Params)) {
		if !carries(capture.Params[key], compiled[key]) {
			return Located{}, fmt.Errorf("%s does not carry %s", list.Path(), key)
		}
	}
	return at, nil
}

// carries reports whether got holds every set value of want.
func carries(want, got any) bool {
	if isZero(want) {
		return true
	}
	wanted, isMap := want.(map[string]any)
	if !isMap {
		return reflect.DeepEqual(want, got)
	}
	held, ok := got.(map[string]any)
	if !ok {
		return false
	}
	for key, value := range wanted {
		if !carries(value, held[key]) {
			return false
		}
	}
	return true
}

// appendEntry appends at's entry to its list in spec, at the index it returns.
func appendEntry(spec *Spec, at Located) int {
	list := fieldByJSON(reflect.ValueOf(spec).Elem(), at.Section)
	if at.Group != "" {
		list = fieldByJSON(list, at.Group)
	}
	list = fieldByJSON(list, at.Type)
	list.Set(reflect.Append(list, reflect.ValueOf(at.Entry).Elem()))
	return list.Len() - 1
}

func fieldByJSON(value reflect.Value, name string) reflect.Value {
	for i := range value.NumField() {
		if jsonName(value.Type().Field(i)) == name {
			return value.Field(i)
		}
	}
	panic(fmt.Sprintf("trace definition: %s has no field %q", value.Type(), name))
}

// inline takes the exec kind's name glob, which decodes as the entry's name.
func (p *ExecProbe) inline(map[string]any) error {
	p.Executable, p.Name = p.Name, ""
	return nil
}

// inline takes the task kind's name glob, which decodes as the entry's name.
func (p *TaskProbe) inline(map[string]any) error {
	p.TaskName, p.Name = p.Name, ""
	return nil
}

// inline takes the spans kind's opensearch block.
func (s *OpenSearchSpans) inline(params map[string]any) error {
	data, err := json.Marshal(params["opensearch"])
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &s.Params)
}
