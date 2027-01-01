package cloudflare

import (
	"errors"
	"fmt"
	"slices"
	"strings"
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
	"ratelimit":        {fields: []string{"namespace_id", "simple"}, attach: attachField("ratelimit", "namespace_id")},
	"images":           {attach: func(map[string]any) ([]string, error) { return []string{"images"}, nil }},
	"d1":               {fields: []string{"id", "database_id"}, attach: attachDatabase},
	"r2_bucket":        {fields: []string{"bucket_name", "jurisdiction"}, attach: attachBucket},
	"kv_namespace":     {fields: []string{"namespace_id"}, attach: attachCanonical("kv", "namespace_id")},
	"service":          {fields: []string{"service", "environment", "entrypoint"}, attach: attachService},
	"send_email": {
		fields: []string{"destination_address", "allowed_destination_addresses", "allowed_sender_addresses"},
		attach: attachMail,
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

// canonical refuses an id or hostname that Cloudflare could read as another
// one that a rule names.
func canonical(name string) error {
	if name != strings.ToLower(name) || strings.HasSuffix(name, ".") {
		return fmt.Errorf("%q must be written in lowercase, without a final dot", name)
	}
	return nil
}

func attachCanonical(kind, field string) func(map[string]any) ([]string, error) {
	return func(fields map[string]any) ([]string, error) {
		attached, err := attachField(kind, field)(fields)
		if err != nil {
			return nil, err
		}
		return attached, canonical(attached[0])
	}
}

// attachDatabase reads the field that newer Wranglers name database_id and older
// ones id. It refuses both, because Cloudflare could attach the one not judged.
func attachDatabase(fields map[string]any) ([]string, error) {
	_, older := fields["id"]
	_, newer := fields["database_id"]
	if older && newer {
		return nil, errors.New(`has both "id" and "database_id"`)
	}
	if newer {
		return attachCanonical("d1", "database_id")(fields)
	}
	return attachCanonical("d1", "id")(fields)
}

func attachBucket(fields map[string]any) ([]string, error) {
	attached, err := attachField("r2", "bucket_name")(fields)
	if err != nil {
		return nil, err
	}
	where, err := optional(fields, "jurisdiction")
	if where != "" {
		attached = []string{"r2:" + where + "/" + fields["bucket_name"].(string)}
	}
	return attached, err
}

func attachService(fields map[string]any) ([]string, error) {
	attached, err := attachField("service", "service")(fields)
	if err != nil {
		return nil, err
	}
	environment, err1 := optional(fields, "environment")
	entrypoint, err2 := optional(fields, "entrypoint")
	if environment != "" {
		attached[0] += "@" + environment
	}
	if entrypoint != "" {
		attached[0] += "#" + entrypoint
	}
	return attached, errors.Join(err1, err2)
}

func optional(fields map[string]any, name string) (string, error) {
	value, present := fields[name]
	text, ok := value.(string)
	if present && (!ok || text == "") {
		return "", fmt.Errorf("has a %q that is not a name", name)
	}
	return text, nil
}

// attachMail names who a Worker can write as, and to whom.
func attachMail(fields map[string]any) ([]string, error) {
	senders, err1 := addresses(fields, "allowed_sender_addresses")
	recipients, err2 := addresses(fields, "allowed_destination_addresses")
	only, err3 := optional(fields, "destination_address")
	if only != "" {
		recipients = append(recipients, only)
	}
	var attached []string
	for kind, allowed := range map[string][]string{"email:": senders, "email-to:": recipients} {
		if len(allowed) == 0 {
			allowed = []string{"*"}
		}
		for _, address := range allowed {
			attached = append(attached, kind+address)
		}
	}
	return attached, errors.Join(err1, err2, err3)
}

func addresses(fields map[string]any, name string) ([]string, error) {
	raw, limited := fields[name]
	if !limited {
		return nil, nil
	}
	listed, ok := raw.([]any)
	if !ok || len(listed) == 0 {
		return nil, fmt.Errorf("needs a list of %q", name)
	}
	var found []string
	for _, item := range listed {
		address, ok := item.(string)
		if !ok || address == "" {
			return nil, fmt.Errorf("has an entry in %q that is not an address", name)
		}
		found = append(found, address)
	}
	return found, nil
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
		"tail_consumers", "package_dependencies", "code_update_strategy")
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
	if err := errors.Join(inspectMigrations(metadata), inspectKept(metadata), inspectPlain(metadata)); err != nil {
		return err
	}
	if err := inspectAnnotations(access, metadata); err != nil {
		return err
	}
	return attachTelemetry(access, metadata)
}

func inspectDeployment(_ *Access, body any) error {
	deployment, err := object("body", body, "strategy", "versions", "annotations", "code_update_strategy")
	if err != nil {
		return err
	}
	return inspectCodeUpdate(deployment)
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

// inspectMigrations refuses to take over another Worker's Durable Objects, or
// to delete any with their data.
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
		if _, err := object("migration step", step, "new_classes", "new_sqlite_classes", "renamed_classes"); err != nil {
			return err
		}
	}
	return nil
}

// attachTelemetry adds everything that would receive this Worker's logs and
// traces, and sorts the attachments.
func attachTelemetry(access *Access, fields map[string]any) error {
	destinations, err := telemetry(fields)
	if err != nil {
		return err
	}
	access.Attachments = append(access.Attachments, destinations...)
	switch fields["logpush"] {
	case nil, false:
	case true:
		access.Attachments = append(access.Attachments, "logpush")
	default:
		return errors.New("logpush is not true or false")
	}
	consumers, err := list(fields, "tail_consumers")
	if err != nil {
		return err
	}
	for _, raw := range consumers {
		consumer, err := object("tail consumer", raw, "service", "environment")
		if err != nil {
			return err
		}
		attached, err := attachService(consumer)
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
	return attachTelemetry(access, settings)
}

func inspectSubdomain(access *Access, body any) error {
	settings, err := object("body", body, "enabled", "previews_enabled")
	if err != nil {
		return err
	}
	for _, name := range []string{"enabled", "previews_enabled"} {
		on, ok := settings[name].(bool)
		if !ok {
			return fmt.Errorf("%s must be true or false; set workers_dev and preview_urls in Wrangler's configuration", name)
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
		if err := canonical(hostname); err != nil {
			return err
		}
		access.Hostnames = append(access.Hostnames, hostname)
	}
	slices.Sort(access.Hostnames)
	return nil
}
