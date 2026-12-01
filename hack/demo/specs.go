package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/traces"
)

// demoRegistrations selects the registered kinds backed by demo workloads.
func demoRegistrations() []traces.Registration {
	return slices.DeleteFunc(traces.Registrations(), func(registration traces.Registration) bool {
		_, supported := demoWorkloads[registration.Name]
		return !supported
	})
}

var demoWorkloads = func() map[string]map[string]any {
	self := map[string]any{"seam": "self"}
	return map[string]map[string]any{
		"process":       {"target": map[string]any{"seam": "process"}, "interval": "500ms", "facets": []string{"files", "sockets", "connections"}},
		"stacks":        {"target": self},
		"goprof":        {"target": self},
		"http":          {"target": self, "features": []string{"demo"}},
		"sql":           {"target": self, "connections": []string{"demo"}},
		"exec":          {"target": self, "tailBytes": 4096},
		"logs":          {"target": self, "minLevel": "info"},
		"spans":         {"target": self},
		"terminal":      {"target": self, "width": 100, "height": 24, "command": []string{"git", "--version"}},
		"jvm_jfr":       {"engine": "jfr", "settings": "profile", "threads": true},
		"prometheus":    {"target": map[string]any{"seam": "host"}, "interval": "1s"},
		"query":         {"target": map[string]any{"seam": "host"}, "untilStopped": true, "provider": map[string]any{"type": "prometheus", "connection": "connection://telltale-prometheus", "query": "demo_requests_total", "prometheus": map[string]any{"range": map[string]any{"step": "1s"}}}},
		"sql_xevent":    {"connection": "connection://mssql", "poll": "200ms"},
		"sql_plancache": {"connection": "connection://mssql", "poll": "1s", "top": 20},
		"sql_deadlock":  {"connection": "connection://mssql", "poll": "1s"},
		"sql_top":       {"connection": "connection://mssql", "poll": "200ms"},
		"llm":           {"target": self, "includePrompts": true, "includeResponses": true},
	}
}()

func demoSpecs(url, database string, javaPID int) ([]telltale.TraceSpec, error) {
	databases := []string{database}
	runtimeParams := map[string]map[string]any{
		"jvm_jfr":       {"target": map[string]any{"seam": "process", "pid": javaPID}},
		"prometheus":    {"endpoints": []string{url + "/metrics"}},
		"sql_xevent":    {"databases": databases, "sessionName": database},
		"sql_plancache": {"databases": databases},
		"sql_deadlock":  {"databases": databases},
		"sql_top":       {"databases": databases},
	}
	registrations := demoRegistrations()
	if len(demoWorkloads) != len(registrations) {
		return nil, fmt.Errorf("only %d of %d demo workload kinds are registered", len(registrations), len(demoWorkloads))
	}
	var specs []telltale.TraceSpec
	for _, registration := range registrations {
		p := maps.Clone(demoWorkloads[registration.Name])
		maps.Copy(p, runtimeParams[registration.Name])
		raw, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		spec := telltale.TraceSpec{Kind: registration.Name, Params: raw}
		if registration.Name == "goprof" {
			spec.Checkpoint = json.RawMessage(`{"profile":"heap","source":"gops","reason":"demo"}`)
		}
		specs = append(specs, spec)
	}
	return specs, nil
}
