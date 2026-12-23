package cloudflare

import (
	"errors"
	"fmt"
	"slices"
)

// binding is what telltale knows of one kind of binding: the fields it may
// have beside name and type, and what it attaches.
type binding struct {
	fields []string
	attach func(fields map[string]any) ([]string, error)
}

// bindings are the kinds a version may have. One without attach stays inside
// the Worker.
var bindings = map[string]binding{
	"plain_text":       {fields: []string{"text"}},
	"json":             {fields: []string{"json"}},
	"assets":           {},
	"version_metadata": {},
	"wasm_module":      {fields: []string{"part"}},
	"text_blob":        {fields: []string{"part"}},
	"data_blob":        {fields: []string{"part"}},
	"ratelimit":        {fields: []string{"namespace_id", "simple"}},
	"images":           {attach: func(map[string]any) ([]string, error) { return []string{"images"}, nil }},
	"d1":               {fields: []string{"id"}, attach: attachField("d1", "id")},
	"r2_bucket":        {fields: []string{"bucket_name", "jurisdiction"}, attach: attachField("r2", "bucket_name")},
	"kv_namespace":     {fields: []string{"namespace_id"}, attach: attachField("kv", "namespace_id")},
	"service":          {fields: []string{"service", "environment", "entrypoint"}, attach: attachField("service", "service")},
	"send_email": {
		fields: []string{"destination_address", "allowed_destination_addresses", "allowed_sender_addresses"},
		attach: attachSenders,
	},
	"durable_object_namespace": {
		fields: []string{"class_name", "script_name"},
		attach: func(fields map[string]any) ([]string, error) {
			if _, foreign := fields["script_name"]; !foreign {
				return nil, nil
			}
			return attachField("durable-object", "script_name")(fields)
		},
	},
}

func attachField(kind, field string) func(map[string]any) ([]string, error) {
	return func(fields map[string]any) ([]string, error) {
		id, ok := fields[field].(string)
		if !ok || id == "" {
			return nil, fmt.Errorf("needs %q", field)
		}
		return []string{kind + ":" + id}, nil
	}
}

func attachSenders(fields map[string]any) ([]string, error) {
	raw, limited := fields["allowed_sender_addresses"]
	if !limited {
		return []string{"email:*"}, nil
	}
	senders, ok := raw.([]any)
	if !ok || len(senders) == 0 {
		return nil, errors.New(`needs a list of "allowed_sender_addresses"`)
	}
	var attached []string
	for _, sender := range senders {
		address, ok := sender.(string)
		if !ok || address == "" {
			return nil, errors.New("has a sender that is not an address")
		}
		attached = append(attached, "email:"+address)
	}
	return attached, nil
}

// object is value as a JSON object with no fields but allowed. Names are
// compared exactly, so one that differs only in case is unknown.
func object(what string, value any, allowed ...string) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s is not an object", what)
	}
	for name := range fields {
		if !slices.Contains(allowed, name) {
			return nil, fmt.Errorf("%s has %q, which this gateway does not know", what, name)
		}
	}
	return fields, nil
}

// list is an optional field that must be a list when present.
func list(fields map[string]any, name string) ([]any, error) {
	value, present := fields[name]
	if !present {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s is not a list", name)
	}
	return items, nil
}

func fields(allowed ...string) func(*Access, any) error {
	return func(_ *Access, body any) error {
		_, err := object("body", body, allowed...)
		return err
	}
}

// inspectVersion judges the metadata of a Worker's new version.
func inspectVersion(access *Access, body any) error {
	metadata, err := object("metadata", body,
		"main_module", "bindings", "compatibility_date", "compatibility_flags", "migrations", "assets",
		"observability", "keep_bindings", "keep_assets", "annotations", "placement", "limits", "logpush",
		"tail_consumers", "package_dependencies")
	if err != nil {
		return err
	}
	declared, err := list(metadata, "bindings")
	if err != nil {
		return err
	}
	for i, raw := range declared {
		attached, err := inspectBinding(raw)
		if err != nil {
			return fmt.Errorf("bindings[%d]: %w", i, err)
		}
		access.Attachments = append(access.Attachments, attached...)
	}
	if err := inspectMigrations(metadata); err != nil {
		return err
	}
	return attachTails(access, metadata)
}

func inspectBinding(raw any) ([]string, error) {
	fields, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("is not an object")
	}
	kind, _ := fields["type"].(string)
	known, ok := bindings[kind]
	if !ok {
		return nil, fmt.Errorf("binding type %q is not one this gateway knows", kind)
	}
	if _, err := object(kind+" binding", raw, append([]string{"name", "type"}, known.fields...)...); err != nil {
		return nil, err
	}
	if known.attach == nil {
		return nil, nil
	}
	attached, err := known.attach(fields)
	if err != nil {
		return nil, fmt.Errorf("%s binding %w", kind, err)
	}
	return attached, nil
}

// inspectMigrations refuses to take over another Worker's Durable Objects.
func inspectMigrations(metadata map[string]any) error {
	raw, present := metadata["migrations"]
	if !present {
		return nil
	}
	migrations, err := object("migrations", raw, "old_tag", "new_tag", "steps")
	if err != nil {
		return err
	}
	steps, err := list(migrations, "steps")
	if err != nil {
		return err
	}
	for _, step := range steps {
		if _, err := object("migration step", step, "new_classes", "new_sqlite_classes", "renamed_classes", "deleted_classes"); err != nil {
			return err
		}
	}
	return nil
}

// attachTails adds the Workers that would receive this one's logs, and sorts
// the attachments.
func attachTails(access *Access, fields map[string]any) error {
	consumers, err := list(fields, "tail_consumers")
	if err != nil {
		return err
	}
	for _, raw := range consumers {
		consumer, err := object("tail consumer", raw, "service", "environment")
		if err != nil {
			return err
		}
		attached, err := attachField("service", "service")(consumer)
		if err != nil {
			return fmt.Errorf("tail consumer %w", err)
		}
		access.Attachments = append(access.Attachments, attached...)
	}
	slices.Sort(access.Attachments)
	access.Attachments = slices.Compact(access.Attachments)
	return nil
}

func inspectSettings(access *Access, body any) error {
	settings, err := object("body", body, "observability", "tags", "logpush", "tail_consumers")
	if err != nil {
		return err
	}
	return attachTails(access, settings)
}

func inspectSubdomain(access *Access, body any) error {
	settings, err := object("body", body, "enabled", "previews_enabled")
	if err != nil {
		return err
	}
	for name, value := range settings {
		on, ok := value.(bool)
		if !ok {
			return fmt.Errorf("%s is not true or false", name)
		}
		if on {
			access.Hostnames = []string{"workers.dev"}
		}
	}
	return nil
}

func inspectSchedules(_ *Access, body any) error {
	schedules, ok := body.([]any)
	if !ok {
		return errors.New("body is not a list")
	}
	for _, schedule := range schedules {
		if _, err := object("schedule", schedule, "cron"); err != nil {
			return err
		}
	}
	return nil
}

func inspectDomains(access *Access, body any) error {
	settings, err := object("body", body, "override_scope", "override_existing_origin", "override_existing_dns_record", "origins")
	if err != nil {
		return err
	}
	origins, err := list(settings, "origins")
	if err != nil {
		return err
	}
	for _, raw := range origins {
		origin, err := object("origin", raw, "hostname", "zone_id", "zone_name")
		if err != nil {
			return err
		}
		hostname, ok := origin["hostname"].(string)
		if !ok || hostname == "" {
			return errors.New("origin has no hostname")
		}
		access.Hostnames = append(access.Hostnames, hostname)
	}
	slices.Sort(access.Hostnames)
	return nil
}
