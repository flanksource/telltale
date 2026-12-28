package xeprovider

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/telltale/pkg/tracing/sqlconn"
	"github.com/flanksource/telltale/pkg/tracing/sqlserver/xetrace"
)

func init() { query.RegisterProvider(sqlXEventProvider{}) }

// SQLXEventProviderType names the Extended Events provider in a profile's
// `provider.type`. A profile naming it must also declare `trace:` — the
// capture has no single-shot form, so Execute refuses.
const SQLXEventProviderType = "sqlserver-xevent"

// sqlXEventProvider captures live SQL Server statements through an Extended
// Events session: it creates the session, drains it for as long as the caller
// streams, and drops it on the way out.
type sqlXEventProvider struct{}

func (sqlXEventProvider) Type() string { return SQLXEventProviderType }

// Execute refuses rather than returning an empty page. A trace reads events
// that do not exist until a session is running, so a caller that reached here
// asked the wrong question — usually a profile that named this provider and
// forgot its `trace:` block.
func (sqlXEventProvider) Execute(context.Context, query.ProviderRequest) ([]query.Row, error) {
	return nil, fmt.Errorf(
		"provider %q captures events live and has no single-shot form; declare `trace:` on the profile and start a session",
		SQLXEventProviderType)
}

// XEventCaptureOptions are the capture knobs a profile sets under
// `provider.options`. Databases/Users/Apps/Hosts are pushed into the Extended
// Events predicate so they filter inside SQL Server; Types/Tables are applied to
// the parsed events, because the predicate has no structured statement type or
// referenced-object to match on. All of them take collections.MatchItem
// patterns (exact, prefix/suffix `*` wildcard, `!` exclusion).
//
// The sizing and poll knobs are zero by default so an unset one means "take
// the documented default" rather than a number this struct has to keep in step
// with xetrace.
type XEventCaptureOptions struct {
	Session ExistingSession `json:"session,omitempty" clicky:"title=Existing session,desc=Session that is already there to read instead of making one"`
	// SessionName is the optional base name of a managed session. A unique
	// suffix keeps concurrent captures from colliding on the server.
	SessionName string `json:"sessionName,omitempty" clicky:"desc=Start of the name of the session that is made; a unique suffix is added"`

	// Databases scopes the session by database name; empty uses the
	// connection's own, and "*" captures the whole instance.
	Databases []string `json:"databases,omitempty" clicky:"desc=Databases to record; empty takes the connection's own and * takes all"`

	Users []string `json:"users,omitempty" clicky:"desc=Logins to record with * as a wildcard and ! to leave one out"`
	Apps  []string `json:"apps,omitempty" clicky:"desc=Application names to record with * as a wildcard and ! to leave one out"`
	Hosts []string `json:"hosts,omitempty" clicky:"desc=Client hosts to record with * as a wildcard and ! to leave one out"`

	// Events selects the Extended Events to capture; empty uses xetrace's
	// defaults. Add sp_statement_completed to see statements inside procedures.
	Events []string `json:"events,omitempty" clicky:"desc=Extended Events to capture; add sp_statement_completed for statements inside procedures"`

	// Types narrows to statement types (SELECT/INSERT/UPDATE/DELETE/MERGE/EXEC/DML).
	Types []string `json:"types,omitempty" clicky:"desc=Types of statement to keep such as SELECT or DML"`
	// Tables narrows to referenced tables, or a procedure name for an EXEC.
	Tables []string `json:"tables,omitempty" clicky:"desc=Tables that a statement has to use or the procedure that it runs"`

	// MinDuration drops statements faster than this threshold, e.g. "10ms".
	MinDuration string `json:"minDuration,omitempty" clicky:"desc=Leave out statements that were faster than this such as 10ms"`
	// Poll is the ring-buffer poll cadence, e.g. "1s". Empty uses xetrace's.
	Poll string `json:"poll,omitempty" clicky:"desc=How often to read the events; 1s when empty"`

	// MaxEvents caps the ring buffer's event count; MaxMemoryKB its size.
	MaxEvents   int `json:"maxEvents,omitempty" clicky:"desc=Most events that the server holds until they are read"`
	MaxMemoryKB int `json:"maxMemoryKb,omitempty" clicky:"desc=Most memory in KB that the server uses to hold events"`
}

type ExistingSession string

func (ExistingSession) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []any{xetrace.SystemHealthSession}}
}

// decodeXEventOptions reads the profile's options, refusing any key this
// provider does not define.
//
// The shared decoder ignores what it does not recognise, which for a capture is
// the wrong answer: a misspelled `minDuration` would be dropped and the session
// would run unfiltered, recording every statement on the instance instead of the
// slow ones the author asked for. Nothing about that looks wrong from the
// outside, so it has to be refused at the point the profile is read.
func decodeXEventOptions(options map[string]any) (XEventCaptureOptions, error) {
	var decoded XEventCaptureOptions
	if len(options) == 0 {
		return decoded, nil
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return decoded, fmt.Errorf("encode provider options: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return decoded, fmt.Errorf("provider %q options: %w", SQLXEventProviderType, err)
	}
	return decoded, nil
}

// CaptureOptions projects the decoded options onto the two xetrace option sets,
// rejecting any value the session could not honour.
//
// It is separate from Stream so a bad profile fails at decode with the option
// named, rather than as an opaque SQL Server syntax error once a session is
// half-created.
func (o XEventCaptureOptions) CaptureOptions() (xetrace.CreateOptions, xetrace.DrainOptions, error) {
	var create xetrace.CreateOptions
	var drain xetrace.DrainOptions

	if o.Session != "" && o.Session != xetrace.SystemHealthSession {
		return create, drain, fmt.Errorf("unsupported existing session %q", o.Session)
	}
	events, err := xetrace.NormalizeEvents(o.Events)
	if err != nil {
		return create, drain, err
	}
	minimum, err := parsePositiveDuration("minDuration", o.MinDuration)
	if err != nil {
		return create, drain, err
	}
	poll, err := parsePositiveDuration("poll", o.Poll)
	if err != nil {
		return create, drain, err
	}
	if o.MaxEvents < 0 {
		return create, drain, fmt.Errorf("maxEvents %d: must not be negative", o.MaxEvents)
	}
	if o.MaxMemoryKB < 0 {
		return create, drain, fmt.Errorf("maxMemoryKb %d: must not be negative", o.MaxMemoryKB)
	}

	for _, patterns := range []struct {
		name   string
		values []string
	}{{"databases", o.Databases}, {"users", o.Users}, {"apps", o.Apps}, {"hosts", o.Hosts}} {
		if err := xetrace.ValidateMatchPatterns(patterns.values); err != nil {
			return create, drain, fmt.Errorf("%s: %w", patterns.name, err)
		}
	}

	create = xetrace.CreateOptions{
		Session:           string(o.Session),
		Databases:         o.Databases,
		Users:             o.Users,
		Apps:              o.Apps,
		Hosts:             o.Hosts,
		Events:            events,
		MinDurationMicros: minimum.Microseconds(),
		MaxEvents:         o.MaxEvents,
		MaxMemoryKB:       o.MaxMemoryKB,
		Filter:            xetrace.EventFilter{Types: o.Types, Tables: o.Tables},
	}
	if base := strings.TrimSpace(o.SessionName); base != "" && create.Session == "" {
		create.Name = uniqueSessionName(base)
	}
	drain = xetrace.DrainOptions{Interval: poll, Filter: create.Filter}
	return create, drain, nil
}

const sessionNameSuffixLength = 12

func uniqueSessionName(base string) string {
	return base + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:sessionNameSuffixLength]
}

// DefaultSessionName names a managed session for the connection's database and
// its UTC start time, within SQL Server's 128-character session name limit.
func DefaultSessionName(database string, started time.Time) string {
	const prefix = "telltale_"
	const maxNameLength = 128
	dated := "_" + started.UTC().Format("20060102T150405Z")
	database = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, database)
	maxDatabaseLength := maxNameLength - len(prefix) - len(dated) - 1 - sessionNameSuffixLength
	return uniqueSessionName(prefix + database[:min(len(database), maxDatabaseLength)] + dated)
}

// parsePositiveDuration reads an optional duration option. Empty returns zero,
// which every xetrace knob reads as "use the default"; a negative one would
// either busy-loop the drain or render into the session predicate, so it is
// rejected rather than clamped.
func parsePositiveDuration(name, value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", name, value, err)
	}
	if parsed < 0 {
		return 0, fmt.Errorf("%s %q: must not be negative", name, value)
	}
	return parsed, nil
}

func (sqlXEventProvider) Stream(ctx context.Context, req query.ProviderRequest, emit func(query.Row)) (err error) {
	options, err := decodeXEventOptions(req.Options)
	if err != nil {
		return err
	}
	create, drain, err := options.CaptureOptions()
	if err != nil {
		return fmt.Errorf("provider %q: %w", SQLXEventProviderType, err)
	}
	if create.Session == "" && create.Name == "" {
		return fmt.Errorf("provider %q: sessionName is required for a managed Extended Events session", SQLXEventProviderType)
	}

	client, release, err := OpenSQLServer(ctx, req.Connection)
	if err != nil {
		return err
	}
	defer release()

	var session *xetrace.Session
	if create.Session == xetrace.SystemHealthSession {
		session, err = xetrace.AttachSystemHealth(ctx, client, create)
	} else {
		session, err = xetrace.Create(ctx, client, create)
	}
	if err != nil {
		return err
	}
	defer func() {
		if failure := errors.Join(err, session.Drop(ctx)); failure != nil {
			// Final polling and teardown use independent deadlines. Their failure
			// must not be normalized as the caller's ordinary cancellation.
			err = fmt.Errorf("SQL XEvents capture failed: %v", failure)
		}
	}()

	// The same filter, scoped to the databases the session resolved for the
	// deadlock reports its predicate does not reach.
	drain.Filter = session.DrainFilter()
	drain.FinalDelay = session.FinalDelay()
	drain.OnEvent = func(event xetrace.Event) { emit(eventRow(event)) }
	drain.OnDropped = func(delta int64, stats xetrace.TargetStats) {
		emit(query.Row{
			"timestamp": time.Now().UTC(),
			"name":      "warning",
			"error_message": fmt.Sprintf(
				"SQL Server lost or truncated events before they were read (unseen: %d, dropped: %d, truncated: %t)",
				delta, stats.DroppedCount, stats.Truncated),
		})
	}
	return xetrace.Drain(ctx, session, drain)
}

// OpenSQLServer leases the SQL Server connection named reference and opens a
// client on it for an Extended Events capture; release closes the client and
// gives the lease back. A connection of any other type is refused.
func OpenSQLServer(ctx context.Context, reference string) (*sql.DB, func(), error) {
	client, _, release, err := sqlconn.Open(ctx, sqlconn.OpenOptions{Reference: reference, Types: []string{models.ConnectionTypeSQLServer}, Purpose: "SQL XEvents"})
	return client, release, err
}

// eventRow converts a captured event to a generic row through its own JSON
// encoding, so the row keys are the Event field tags — the contract the trace
// tab, the profile columns and any stored session result all read.
func eventRow(event xetrace.Event) query.Row {
	data, _ := json.Marshal(event)
	var row query.Row
	_ = json.Unmarshal(data, &row)
	return row
}
