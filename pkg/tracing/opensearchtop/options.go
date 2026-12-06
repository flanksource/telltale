package opensearchtop

import (
	"fmt"
	"strings"
	"time"

	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

const Kind = "opensearch_top"

const defaultPoll = 5 * time.Second
const defaultTop = 50

type Params struct {
	Target target.Target `json:"target,omitzero"`
	Options
}

type Options struct {
	Connection string         `json:"connection,omitempty" clicky:"title=Connection,desc=Saved OpenSearch connection to monitor"`
	QueryID    string         `json:"queryId,omitempty" clicky:"title=Query ID,desc=Match this exact X-Opaque-Id on the connection"`
	Profile    string         `json:"profile,omitempty" clicky:"title=Profile,desc=Saved OpenSearch-backed query profile to run once"`
	Params     map[string]any `json:"params,omitempty" clicky:"title=Profile parameters,desc=Values for the saved query profile"`
	RunID      string         `json:"runId,omitempty" clicky:"title=Source run ID,desc=Telltale query run started with --opensearch-activity"`
	Stream     string         `json:"stream,omitempty" clicky:"title=Source stream,desc=Activity stream to follow when a source run contains several"`
	Poll       string         `json:"poll,omitempty" clicky:"title=Poll,desc=Interval for connection monitoring; defaults to 5s"`
	Top        int            `json:"top,omitempty" clicky:"title=Top,desc=Number of active searches to retain per cluster sample; defaults to 50"`
}

func (o Options) Validate() error {
	sources := 0
	for _, value := range []string{o.Connection, o.Profile, o.RunID} {
		if value != "" {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("connection, profile and run ID cannot be blank")
			}
			sources++
		}
	}
	if sources != 1 {
		return fmt.Errorf("choose exactly one of connection, profile or runId")
	}
	if o.QueryID != "" && (o.Connection == "" || strings.TrimSpace(o.QueryID) == "") {
		return fmt.Errorf("queryId must be non-blank and requires a connection")
	}
	if o.Poll != "" && o.Connection == "" {
		return fmt.Errorf("poll requires a connection")
	}
	if o.Top < 0 || (o.Top > 0 && (o.Connection == "" || o.QueryID != "")) {
		return fmt.Errorf("top must be non-negative and applies to cluster-wide monitoring")
	}
	if (o.Params != nil && o.Profile == "") || (o.Stream != "" && o.RunID == "") {
		return fmt.Errorf("params require a profile and stream requires a runId")
	}
	_, err := o.interval()
	return err
}

func (o Options) interval() (time.Duration, error) {
	if o.Poll == "" {
		return defaultPoll, nil
	}
	duration, err := time.ParseDuration(o.Poll)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("poll %q must be a positive duration", o.Poll)
	}
	return duration, nil
}

func (handler) ConnectionTypes() []string { return []string{models.ConnectionTypeOpenSearch} }

func (handler) DescribeSchema(schema *rpc.OpenAPISchema) {
	require := func(fields ...string) map[string]any { return map[string]any{"required": fields} }
	schema.Extensions["oneOf"] = []any{require("connection"), require("profile"), require("runId")}
	schema.Extensions["allOf"] = []any{
		map[string]any{"if": require("queryId"), "then": require("connection")},
		map[string]any{"if": require("poll"), "then": require("connection")},
		map[string]any{"if": require("top"), "then": map[string]any{"required": []string{"connection"}, "not": require("queryId")}},
		map[string]any{"if": require("params"), "then": require("profile")},
		map[string]any{"if": require("stream"), "then": require("runId")},
	}
	schema.Properties["top"].Extensions = map[string]any{"minimum": 0}
}
