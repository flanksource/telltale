package cli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/traces"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/spf13/cobra"
)

// kindSelection is the captures a trace command arms: per kind, a --<kind>
// flag arming it at its defaults and a --<kind>-<param> flag per param, any
// of which arms it with that param; and --trace for a kind given as JSON.
type kindSelection struct {
	kinds    []kindFlags
	specs    []string
	defaults []string
}

// kindFlags are one kind's flags on a trace command.
type kindFlags struct {
	registration traces.Registration
	enabled      *bool
	params       paramFlags
}

// kindFlagOptions choose the kinds a trace command arms and how.
type kindFlagOptions struct {
	// Keep takes the registered kinds the command offers.
	Keep func(traces.Registration) bool
	// Defaults are armed when no flag names a kind.
	Defaults []string
	// Attached binds only the params a run attached to a pid reads.
	Attached bool
}

// bindKindFlags gives cmd the flags of every registered kind options keep,
// and --trace. A flag one kind would define that cmd or another kind already
// has panics.
func bindKindFlags(cmd *cobra.Command, options kindFlagOptions) *kindSelection {
	catalog, err := traces.Kinds()
	if err != nil {
		panic(fmt.Sprintf("trace kind catalog: %v", err))
	}
	selection := &kindSelection{defaults: options.Defaults}
	for _, registration := range traces.Registrations() {
		if !options.Keep(registration) {
			continue
		}
		name := kindFlagName(registration.Name)
		if cmd.Flags().Lookup(name) != nil {
			panic(fmt.Sprintf("trace kind %s: --%s is already a flag of %s", registration.Name, name, cmd.CommandPath()))
		}
		kind := kindFlags{registration: registration, enabled: cmd.Flags().Bool(name, false, registration.Summary)}
		plugin, err := traces.Lookup(catalog, registration.Name)
		if err != nil {
			panic(err)
		}
		schema, err := plugin.Schema()
		if err != nil {
			panic(fmt.Sprintf("trace kind %s params: %v", registration.Name, err))
		}
		if kind.params, err = bindParamFlags(cmd.Flags(), schema, paramFlagOptions{Prefix: name + "-", Attached: options.Attached}); err != nil {
			panic(fmt.Sprintf("trace kind %s on %s: %v", registration.Name, cmd.CommandPath(), err))
		}
		// The help page's kinds section lists them by kind.
		cmd.Flags().Lookup(name).Hidden = true
		for _, param := range kind.params.bound {
			param.flag.Hidden = true
		}
		selection.kinds = append(selection.kinds, kind)
	}
	usage := `Capture to arm with params, as kind or kind:{json params}, e.g. sql:{"minDuration":"50ms"}`
	if len(options.Defaults) > 0 {
		usage += " (default " + strings.Join(options.Defaults, ", ") + " when no kind is named)"
	}
	cmd.Flags().StringArrayVar(&selection.specs, "trace", nil, usage)
	return selection
}

// kindFlagName is the flag that arms kind: its name with dashes.
func kindFlagName(kind string) string { return strings.ReplaceAll(kind, "_", "-") }

// traceSpecs are the captures the kind flags arm, in catalog order, then each
// --trace; the defaults when they name none.
func (s *kindSelection) traceSpecs(pid int) ([]telltale.TraceSpec, error) {
	var values []string
	for _, kind := range s.kinds {
		params, err := kind.params.values()
		if err != nil {
			return nil, err
		}
		switch {
		case len(params) > 0:
			encoded, err := json.Marshal(params)
			if err != nil {
				return nil, fmt.Errorf("trace %s params: %w", kind.registration.Name, err)
			}
			values = append(values, kind.registration.Name+":"+string(encoded))
		case *kind.enabled:
			values = append(values, kind.registration.Name)
		}
	}
	values = append(values, s.specs...)
	if len(values) == 0 {
		if s.defaults != nil && len(s.defaults) == 0 {
			return nil, nil
		}
		values = s.defaults
	}
	if len(values) == 0 {
		flags := make([]string, len(s.kinds))
		for i, kind := range s.kinds {
			flags[i] = "--" + kindFlagName(kind.registration.Name)
		}
		return nil, fmt.Errorf("name a kind: %s, or --trace kind:{json params}", strings.Join(flags, ", "))
	}
	return parseTraceSpecs(values, pid)
}

// everyKind keeps every registered kind.
func everyKind(traces.Registration) bool { return true }

// attachable keeps a kind of its own that reaches a running process: through
// its agent, or by observing it.
func attachable(registration traces.Registration) bool {
	return registration.Base == "" && (slices.Contains(registration.Seams, target.Agent) || slices.Contains(registration.Seams, target.Process))
}
