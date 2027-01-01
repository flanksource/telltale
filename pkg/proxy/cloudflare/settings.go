package cloudflare

import (
	"fmt"
	"slices"
)

// kept are the bindings a version may carry over without naming them: values
// of its own. Anything outside the Worker must be named, so a rule can see it.
var kept = []string{"plain_text", "json", "secret_text", "secret_key"}

func inspectKept(metadata map[string]any) error {
	kinds, err := list(metadata, "keep_bindings")
	if err != nil {
		return err
	}
	for _, kind := range kinds {
		if name, ok := kind.(string); !ok || !slices.Contains(kept, name) {
			return fmt.Errorf("keep_bindings has %q, which the version must name instead", kind)
		}
	}
	return nil
}

// inspectPlain refuses settings this gateway has not read that a version hides
// in ones that reach nothing outside the Worker.
func inspectPlain(metadata map[string]any) error {
	if _, err := within(metadata, "placement", "mode", "hint", "region", "host", "hostname"); err != nil {
		return err
	}
	if _, err := within(metadata, "limits", "cpu_ms", "subrequests"); err != nil {
		return err
	}
	if err := inspectCodeUpdate(metadata); err != nil {
		return err
	}
	assets, err := within(metadata, "assets", "jwt", "config")
	if err != nil {
		return err
	}
	_, err = within(assets, "config", "html_handling", "not_found_handling", "run_worker_first", "base_path", "_redirects", "_headers")
	return err
}

// inspectAnnotations finds the alias that gives a version an address.
func inspectAnnotations(access *Access, metadata map[string]any) error {
	annotations, err := within(metadata, "annotations", "workers/message", "workers/tag", "workers/alias", "workers/triggered_by")
	if err != nil {
		return err
	}
	if _, named := annotations["workers/alias"]; named {
		access.Hostnames = []string{"workers.dev"}
	}
	return nil
}

func telemetry(fields map[string]any) ([]string, error) {
	common := []string{"enabled", "head_sampling_rate", "persist", "destinations"}
	observability, err := within(fields, "observability", "enabled", "head_sampling_rate", "logs", "traces")
	if err != nil {
		return nil, err
	}
	logs, err := within(observability, "logs", append(common, "invocation_logs")...)
	if err != nil {
		return nil, err
	}
	traces, err := within(observability, "traces", common...)
	if err != nil {
		return nil, err
	}
	var attached []string
	for _, stream := range []map[string]any{logs, traces} {
		destinations, err := list(stream, "destinations")
		if err != nil {
			return nil, err
		}
		for _, destination := range destinations {
			name, ok := destination.(string)
			if !ok || name == "" {
				return nil, fmt.Errorf("telemetry destination %v is not a name", destination)
			}
			attached = append(attached, "telemetry:"+name)
		}
	}
	return attached, nil
}

// inspectCodeUpdate reads when the Worker's own Durable Objects take new code.
func inspectCodeUpdate(fields map[string]any) error {
	_, err := within(fields, "code_update_strategy", "mode", "max_delay")
	return err
}

// within is the object fields has as name, if any, with no fields but allowed.
func within(fields map[string]any, name string, allowed ...string) (map[string]any, error) {
	value, present := fields[name]
	if !present || value == nil {
		return nil, nil
	}
	return object(name, value, allowed...)
}
