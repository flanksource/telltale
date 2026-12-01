// Package traces runs trace plugins: kinds of capture that each declare a params
// form and a record schema, and emit records a record store keeps.
package tracing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/clicky/rpc"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

// ErrNoTargetSeams identifies a handler without a target seam.
var ErrNoTargetSeams = errors.New("target seams are required")

// TraceHandler is a trace kind's implementation over its params P and its
// records R.
type TraceHandler[P, R any] interface {
	// Params are the defaults a session starts from; P's type is the params
	// form a client renders.
	Params() P
	// Schema declares how R's records are stored and read: its title, time
	// and key columns, indexes. R's own columns are reflected from its fields.
	Schema() recordresults.ResultType[R]
	// Handle captures until ctx is done, or until its source is exhausted,
	// emitting each record. It may read back the records it already emitted.
	Handle(ctx dbcontext.Context, params P, records Emitter[R], store Records[R]) error
}

// Preparer is a TraceHandler whose capture must be set up before its session
// runs: a subscription that must not miss a record, or a server-side session
// whose failure should refuse the start. Prepare runs as the session starts,
// before it reports running; Handle then runs under the context Prepare
// returns, which can carry what it set up, and release runs once Handle has
// returned, or at once if the capture never started. A release that fails
// is the session's error, its records still committed and sealed.
type Preparer[P, R any] interface {
	Prepare(ctx dbcontext.Context, params P, records Emitter[R]) (prepared dbcontext.Context, release func() error, err error)
}

// Checkpointer is a TraceHandler that takes a reading at each checkpoint its
// host marks in a running capture, such as the end of each step a span
// covers: the value of an expression, the state of a cache. Its records are
// committed before the checkpoint returns.
type Checkpointer[P, R any] interface {
	Checkpoint(ctx dbcontext.Context, params P, records Emitter[R]) error
}

// Capabilities say how a kind captures: Live captures what happens while a
// session runs, Historical reads what already happened and ends by itself,
// Follow goes on to capture what happens next.
type Capabilities struct {
	Live       bool `json:"live,omitempty"`
	Historical bool `json:"historical,omitempty"`
	Follow     bool `json:"follow,omitempty"`
}

// Emitter takes a handler's records.
type Emitter[R any] interface {
	// Emit waits while the session's buffer is full, and returns ctx's error
	// once it is done.
	Emit(ctx context.Context, record R) error
	// TryEmit never waits: a record a full buffer cannot take is dropped and
	// counted, so a handler called on someone else's goroutine never stalls it.
	TryEmit(record R) bool
	// Report replaces the kind's own summary of its capture, what it counts
	// beyond the records it emits, such as events its source lost. The
	// session shows the latest report with its progress and keeps the last.
	Report(summary any)
	// Warn adds a warning the session ends with.
	Warn(message string)
	// Describe names the session by what the capture set up on its source,
	// with the statements or settings that set it up. A session records them
	// once, as it starts running, so only a Preparer's Prepare describes it.
	Describe(handle string, metadata ...query.SessionMetadata)
	// Export hands the processes the capture observes an environment
	// variable, such as the address of a proxy it listens on. A session
	// records its exports once, as it starts running, so only a Preparer's
	// Prepare exports: a name that is no environment variable name, or one
	// exported twice, refuses the start, and an export once the capture runs
	// is left out and warns the session. A host reads them from the session's
	// status (query.SessionStatus.Exports) as soon as Runtime.Start returns.
	Export(name, value string)
}

// Records reads back the records a session has committed.
type Records[R any] interface {
	Scan(ctx context.Context, afterSeq int64, fn func(seq int64, record R) error) error
}

// Validator is implemented by params that check themselves once decoded.
type Validator interface {
	Validate() error
}

// InputValidator validates which fields the caller supplied after target resolution.
type InputValidator interface {
	ValidateInput(json.RawMessage) error
}

// TracePlugin is a trace kind as the kinds catalog holds it.
type TracePlugin interface {
	TargetSeams() ([]target.Seam, target.Seam)
	ResolveTarget(json.RawMessage) (target.Target, error)
	setKind(string)
	// Title is the kind's human name.
	Title() string
	// Schema describes the kind's capture arguments and their defaults.
	Schema() (*rpc.OpenAPISchema, error)
	// RecordSchema is the record-store schema the kind's records are stored under
	// when it is registered as kind.
	RecordSchema(kind string) (recordstore.KindSchema, error)
	Capabilities() Capabilities
	// ValidateParams decodes params as a session start would, refusing what
	// the session would refuse.
	ValidateParams(params json.RawMessage) error
	// ExportFormats are the formats the kind's records download in: NDJSON,
	// then those of a kind that is an Exporter.
	ExportFormats() []ExportFormat

	register(registry *recordresults.Registry, kind string) error
	open(ctx dbcontext.Context, options openOptions) (*source, error)
	export(ctx context.Context, store scanner, ref TraceRef, format string, w io.Writer) error
	summarize(ctx context.Context, store scanner, ref TraceRef) (map[string]any, error)
	recordType() reflect.Type
	jsonFields() []string
	ResultTables() []ResultTable
}

// openOptions are what a session gives the capture it opens.
type openOptions struct {
	kind, stream string
	params       json.RawMessage
	store        scanner
	bufferRows   int
	bufferBytes  int
}

// Handler is a TraceHandler as a TracePlugin, with the processing its records
// get before they are stored.
type Handler[P, R any] struct {
	top          *TopSpec
	tables       []ResultTable
	handler      TraceHandler[P, R]
	capabilities Capabilities
	defaults     *P

	dedup       *dedupOption[P, R]
	truncateAt  int
	parseJSON   bool
	jsonPaths   []string
	mask        bool
	keep        []string
	seams       []target.Seam
	defaultSeam target.Seam
	kind        string
	// title and presetSeam name a seam preset (Preset) and the seam it arms.
	title      string
	presetSeam target.Seam
	// invalid refuses the plugin's registration and every start.
	invalid error
}

// TargetSeams returns the seams supported by this handler and its default.
func (h *Handler[P, R]) TargetSeams() ([]target.Seam, target.Seam) {
	return slices.Clone(h.seams), h.defaultSeam
}

func (h *Handler[P, R]) setKind(kind string) { h.kind = kind }

// ResolveTarget resolves the target in a capture's params.
func (h *Handler[P, R]) ResolveTarget(params json.RawMessage) (target.Target, error) {
	if len(h.seams) == 0 {
		return target.Target{}, ErrNoTargetSeams
	}
	var selection struct {
		Target target.Target `json:"target"`
	}
	if len(bytes.TrimSpace(params)) > 0 {
		if err := json.Unmarshal(params, &selection); err != nil {
			return target.Target{}, fmt.Errorf("params: %w", err)
		}
	}
	if err := h.presetSeamError(selection.Target.Seam); err != nil {
		return target.Target{}, err
	}
	var available func(target.Target) bool
	var lookupErr error
	if resolver, ok := h.handler.(interface {
		AgentAvailable(string, target.Target) (bool, error)
	}); ok {
		available = func(t target.Target) bool {
			var found bool
			found, lookupErr = resolver.AgentAvailable(h.kind, t)
			return found
		}
	}
	resolved, err := target.Resolve(h.kind, selection.Target, h.seams, h.defaultSeam, available)
	if lookupErr != nil {
		return target.Target{}, fmt.Errorf("agent lookup: %w", lookupErr)
	}
	return resolved, err
}

type dedupOption[P, R any] struct {
	key    func(R) string
	window func(P) time.Duration
}

// NewHandler makes handler a plugin with capabilities.
func NewHandler[P, R any](handler TraceHandler[P, R], capabilities Capabilities, seams ...target.Seam) *Handler[P, R] {
	h := &Handler[P, R]{handler: handler, capabilities: capabilities, seams: slices.Clone(seams)}
	if len(seams) > 0 {
		h.defaultSeam = seams[0]
	}
	return h
}

// WithDefaults starts the kind's form and its captures from defaults rather
// than the handler's own Params, as a host that knows its connections does.
// A seam the defaults' target names is the seam a start naming none is armed
// on; one the kind does not support refuses its registration.
func (h *Handler[P, R]) WithDefaults(defaults P) *Handler[P, R] {
	h.defaults = &defaults
	seam, err := seamOf(defaults)
	switch {
	case err != nil:
		h.invalid = fmt.Errorf("params defaults: %w", err)
	case seam == "":
	case !slices.Contains(h.seams, seam):
		h.invalid = fmt.Errorf("params defaults: %w %q; supported seams: %v", target.ErrUnsupportedSeam, seam, h.seams)
	default:
		h.defaultSeam = seam
	}
	return h
}

// params are the defaults a capture starts from. A host's defaults are
// copied, so decoding a start's params into them never reaches the slices and
// maps the host and every other start share.
func (h *Handler[P, R]) params() (P, error) {
	if h.invalid != nil {
		var zero P
		return zero, h.invalid
	}
	if h.defaults == nil {
		return h.handler.Params(), nil
	}
	var params P
	if err := roundTrip(*h.defaults, &params); err != nil {
		return params, fmt.Errorf("params defaults: %w", err)
	}
	return params, nil
}

// WithDeduplication drops a record whose key a session already emitted within
// the window its params give; a window of zero or less keeps every record.
func (h *Handler[P, R]) WithDeduplication(key func(R) string, window func(P) time.Duration) *Handler[P, R] {
	h.dedup = &dedupOption[P, R]{key: key, window: window}
	return h
}

// WithSecretMasking masks secrets in every record (maskSecrets), never masking
// the keys named in keep, at any depth.
func (h *Handler[P, R]) WithSecretMasking(keep ...string) *Handler[P, R] {
	h.mask, h.keep = true, keep
	return h
}

// WithTruncation cuts every string in a record longer than maxBytes, listing
// what it cut in the record's Truncation, which R must embed.
func (h *Handler[P, R]) WithTruncation(maxBytes int) *Handler[P, R] {
	h.truncateAt = maxBytes
	return h
}

// WithJSONProcessor parses the text fields at paths, dotted JSON names such
// as "response.content.text", when they hold a JSON object or array, so their
// fields are stored, masked and filtered as structure. Records read back
// through Records hold that JSON as text again. Each path must name a string
// field of R.
func (h *Handler[P, R]) WithJSONProcessor(paths ...string) *Handler[P, R] {
	h.parseJSON, h.jsonPaths = true, paths
	return h
}

// processors are the record processing the handler's options ask for, in the
// order they run: truncate first, so nothing parses an unbounded string, then
// parse, so masking reaches into what was embedded JSON, then mask last, so
// nothing after it adds a secret back. Only the text and JSON columns of
// schema are truncated.
func (h *Handler[P, R]) processors(schema recordstore.KindSchema) []rowProcessor {
	var processors []rowProcessor
	if h.truncateAt > 0 {
		var fixed []string
		for _, column := range schema.Columns {
			if column.Type != query.ColumnTypeString && column.Type != query.ColumnTypeJSON {
				fixed = append(fixed, column.Name)
			}
		}
		processors = append(processors, truncateStrings(h.truncateAt, fixed))
	}
	if h.parseJSON {
		processors = append(processors, parseJSONAt(h.jsonPaths))
	}
	if h.mask {
		processors = append(processors, maskSecrets(h.keep))
	}
	return processors
}

func (h *Handler[P, R]) Title() string { return h.resultType(h.kind).Title }

func (h *Handler[P, R]) Capabilities() Capabilities { return h.capabilities }

func (h *Handler[P, R]) Schema() (*rpc.OpenAPISchema, error) {
	defaults, err := h.params()
	if err != nil {
		return nil, err
	}
	schema := rpc.SchemaForStruct(defaults)
	if property := schema.Properties["target"]; property != nil && len(h.seams) > 0 {
		schema.Required = slices.DeleteFunc(schema.Required, func(name string) bool { return name == "target" })
		property.Required = nil
		if property.Extensions == nil {
			property.Extensions = map[string]any{}
		}
		property.Extensions["x-telltale-seams"] = slices.Clone(h.seams)
		if seam := property.Properties["seam"]; seam != nil {
			seam.Description += fmt.Sprintf(" (supported seams: %v)", h.seams)
			seam.Default = string(h.defaultSeam)
			seam.Enum = make([]any, len(h.seams))
			for index, value := range h.seams {
				seam.Enum[index] = string(value)
			}
		}
	}
	var values map[string]any
	if err := roundTrip(defaults, &values); err != nil {
		return nil, fmt.Errorf("params defaults: %w", err)
	}
	for name, value := range values {
		if property, ok := schema.Properties[name]; ok && value != nil && !isZero(value) {
			property.Default = value
		}
	}
	if connection := schema.Properties["connection"]; connection != nil {
		var types []string
		if provider, ok := h.handler.(interface{ ConnectionTypes() []string }); ok {
			types = provider.ConnectionTypes()
		}
		DescribeConnection(connection, types...)
	}
	if provider, ok := h.handler.(interface{ DescribeSchema(*rpc.OpenAPISchema) }); ok {
		if schema.Extensions == nil {
			schema.Extensions = map[string]any{}
		}
		provider.DescribeSchema(schema)
	}
	// After DescribeSchema, which may replace a param's extensions.
	markParamSeams(schema, reflect.TypeFor[P](), nil)
	return schema, nil
}

func (h *Handler[P, R]) RecordSchema(kind string) (recordstore.KindSchema, error) {
	schema, err := h.resultType(kind).KindSchema()
	if err != nil {
		return schema, err
	}
	if h.truncateAt > 0 && !slices.ContainsFunc(schema.Columns, func(column query.ColumnDef) bool { return column.Name == TruncatedColumn }) {
		return schema, fmt.Errorf("records of kind %q are truncated, so they must embed traces.Truncation", kind)
	}
	if h.parseJSON {
		if len(h.jsonPaths) == 0 {
			return schema, fmt.Errorf("kind %q parses JSON but WithJSONProcessor names no fields to parse", kind)
		}
		for _, path := range h.jsonPaths {
			if !textFieldAt(reflect.TypeFor[R](), path) {
				return schema, fmt.Errorf("records of kind %q have no text field at %q for WithJSONProcessor to parse", kind, path)
			}
		}
	}
	return schema, nil
}

// textFieldAt reports whether path, dotted JSON names, leads through the
// structs of t to a string field.
func textFieldAt(t reflect.Type, path string) bool {
	for _, name := range strings.Split(path, ".") {
		t = indirect(t)
		if t.Kind() != reflect.Struct {
			return false
		}
		field, ok := jsonField(t, name)
		if !ok {
			return false
		}
		t = field.Type
	}
	return indirect(t).Kind() == reflect.String
}

// jsonField is the field of struct t that encoding/json names name, looking
// into embedded structs as encoding/json does.
func jsonField(t reflect.Type, name string) (reflect.StructField, bool) {
	for index := range t.NumField() {
		field := t.Field(index)
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if tag == "-" {
			continue
		}
		if field.Anonymous && tag == "" {
			if embedded := indirect(field.Type); embedded.Kind() == reflect.Struct {
				if found, ok := jsonField(embedded, name); ok {
					return found, true
				}
			}
			continue
		}
		if !field.IsExported() {
			continue
		}
		if tag == "" {
			tag = field.Name
		}
		if tag == name {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// paramSeamsTag names the seams a param is read on, as `seams:"proxy"` or
// `seams:"self,agent"`; a param without it is read on every seam. On an
// embedded struct it marks each param the struct holds.
const paramSeamsTag = "seams"

// markParamSeams sets x-telltale-seams on each of schema's params whose field
// of t, or the embedded struct holding it, carries paramSeamsTag.
func markParamSeams(schema *rpc.OpenAPISchema, t reflect.Type, inherited []target.Seam) {
	t = indirect(t)
	if t.Kind() != reflect.Struct {
		return
	}
	for index := range t.NumField() {
		field := t.Field(index)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" || (!field.IsExported() && !field.Anonymous) {
			continue
		}
		seams := inherited
		if tag, ok := field.Tag.Lookup(paramSeamsTag); ok {
			seams = nil
			for _, seam := range strings.Split(tag, ",") {
				seams = append(seams, target.Seam(strings.TrimSpace(seam)))
			}
		}
		if field.Anonymous && name == "" {
			markParamSeams(schema, field.Type, seams)
			continue
		}
		if name == "" {
			name = field.Name
		}
		if property := schema.Properties[name]; property != nil && len(seams) > 0 {
			if property.Extensions == nil {
				property.Extensions = map[string]any{}
			}
			property.Extensions["x-telltale-seams"] = slices.Clone(seams)
		}
	}
}

func indirect(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func (h *Handler[P, R]) ValidateParams(params json.RawMessage) error {
	_, err := h.decodeParams(params)
	return err
}

func (h *Handler[P, R]) register(registry *recordresults.Registry, kind string) error {
	if err := recordresults.RegisterResultType(registry, h.resultType(kind)); err != nil {
		return err
	}
	for _, table := range h.tables {
		if err := table.plugin.register(registry, kind+"_"+table.Name); err != nil {
			return err
		}
	}
	return nil
}

// open decodes params and prepares the handler's capture into a new source,
// which the session starts once its stream exists. A Preparer's setup runs
// here, so a capture that cannot be set up refuses its session's start.
func (h *Handler[P, R]) open(ctx dbcontext.Context, options openOptions) (*source, error) {
	params, err := h.decodeParams(options.params)
	if err != nil {
		return nil, err
	}
	schema, err := h.RecordSchema(options.kind)
	if err != nil {
		return nil, err
	}
	src := newSource(options.stream, options.bufferRows, options.bufferBytes, schema.Options.Key, schema.Options.OnConflict == recordstore.OnConflictReplace)
	emitter := &emitter[R]{source: src, process: pipeline(h.processors(schema)), top: h.top}
	if h.top != nil {
		backend, ok := options.store.(sampleframe.Backend)
		if !ok {
			return nil, fmt.Errorf("Top capture requires an atomic sample backend")
		}
		emitter.frames = &sampleframe.Writer{Backend: backend, Schema: schema, Stream: options.stream}
	}
	if h.dedup != nil {
		if window := h.dedup.window(params); window > 0 {
			emitter.dedup = newDeduplicator(window, h.dedup.key)
		}
	}
	ctx = ctx.WithValue(streamKey{}, options.stream)
	ctx = ctx.WithValue(captureBackendKey{}, options.store)
	captureCtx, release := ctx, func() error { return nil }
	if preparer, ok := h.handler.(Preparer[P, R]); ok {
		prepared, prepareRelease, err := preparer.Prepare(ctx, params, emitter)
		if err != nil {
			return nil, err
		}
		captureCtx = prepared
		if prepareRelease != nil {
			release = prepareRelease
		}
	}
	if err := src.closeExports(); err != nil {
		return nil, errors.Join(fmt.Errorf("prepare: %w", err), release())
	}
	if emitter.frames != nil {
		if err := openFrames(ctx, emitter.frames); err != nil {
			return nil, errors.Join(fmt.Errorf("open Top frame stream: %w", err), release())
		}
	}
	var read func(context.Context) error
	if checkpointer, ok := h.handler.(Checkpointer[P, R]); ok {
		read = func(ctx context.Context) error {
			return checkpointer.Checkpoint(captureCtx.Wrap(checkpointContext{Context: ctx, capture: captureCtx}), params, emitter)
		}
	}
	src.checkpoint = func(ctx context.Context) error { return takeCheckpointReading(ctx, options.kind, read) }
	records := storedRecords[R]{store: options.store, stream: options.stream, jsonPaths: h.jsonPaths}
	src.prepare(captureCtx, func(capture dbcontext.Context) error {
		return h.handler.Handle(capture, params, emitter, records)
	}, func() error {
		err := release()
		if emitter.frames != nil {
			err = errors.Join(err, emitter.frames.Close(context.WithoutCancel(captureCtx)))
		}
		return err
	})
	return src, nil
}

// checkpointContext is the context a checkpoint reads under: the values its
// capture's Prepare set up, ahead of the host's, and the cancellation and
// deadline of the host that marked it.
type checkpointContext struct {
	context.Context
	capture context.Context
}

func (c checkpointContext) Value(key any) any {
	if value := c.capture.Value(key); value != nil {
		return value
	}
	return c.Context.Value(key)
}

type streamKey struct{}

// StreamOf is the stream a capture's records are written to, from the context
// its Prepare and Handle run under. A kind that writes companion streams, such
// as bodies kept apart from its records, names them after it.
func StreamOf(ctx context.Context) string {
	stream, _ := ctx.Value(streamKey{}).(string)
	return stream
}

func (h *Handler[P, R]) resultType(kind string) recordresults.ResultType[R] {
	resultType := h.handler.Schema()
	resultType.Kind = kind
	if h.title != "" {
		resultType.Title = h.title
	}
	return resultType
}

// decodeParams decodes params over the handler's defaults, refusing unknown
// fields and trailing data, then lets params that validate themselves do so.
// No params, or null, start from the defaults.
func (h *Handler[P, R]) decodeParams(params json.RawMessage) (P, error) {
	decoded, err := h.params()
	if err != nil {
		return decoded, err
	}
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := decodeStrict(trimmed, &decoded); err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
	}
	resolved, err := h.ResolveTarget(params)
	if err != nil {
		return decoded, fmt.Errorf("params: %w", err)
	}
	paramType := indirect(reflect.TypeFor[P]())
	hasTarget := false
	if paramType.Kind() == reflect.Struct {
		_, hasTarget = jsonField(paramType, "target")
	}
	if hasTarget {
		var values map[string]json.RawMessage
		data, err := json.Marshal(decoded)
		if err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
		if err := json.Unmarshal(data, &values); err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
		values["target"], err = json.Marshal(resolved)
		if err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
		data, err = json.Marshal(values)
		if err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
		if err := decodeStrict(data, &decoded); err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
	}
	if validator, ok := any(&decoded).(InputValidator); ok {
		if err := validator.ValidateInput(params); err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
	}
	if validator, ok := any(decoded).(Validator); ok {
		if err := validator.Validate(); err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
	} else if validator, ok := any(&decoded).(Validator); ok {
		if err := validator.Validate(); err != nil {
			return decoded, fmt.Errorf("params: %w", err)
		}
	}
	return decoded, nil
}

func roundTrip(value, into any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, into)
}

// isZero reports a JSON value that says nothing a form should prefill.
func isZero(value any) bool {
	switch v := value.(type) {
	case string:
		return v == ""
	case float64:
		return v == 0
	case bool:
		return !v
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}
