package jvmtrace

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/seam"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/flanksource/telltale/sdk/protocol"
)

const NotificationsKind = "jvm_notifications"
const ExpressionKind = "jvm_ognl"

type NotificationOptions struct {
	MBean    string   `json:"mbean" clicky:"required,title=MBean or ObjectName pattern,desc=The MBean to listen to or an ObjectName pattern"`
	Types    []string `json:"types,omitempty" clicky:"title=Notification type prefixes,desc=Record only the types that start with one of these; empty records all"`
	Capacity int      `json:"capacity,omitempty" clicky:"title=Buffer capacity,desc=Notifications kept until they are read up to 50000; 500 when zero"`
}

func (o NotificationOptions) Validate() error {
	if o.MBean == "" {
		return fmt.Errorf("mbean is required")
	}
	if o.Capacity < 0 || o.Capacity > 50000 {
		return fmt.Errorf("capacity must be between one and 50000, or zero for the default")
	}
	return nil
}

type NotificationParams struct {
	Target target.Target `json:"target,omitzero"`
	NotificationOptions
}

func (p NotificationParams) Validate() error { return p.NotificationOptions.Validate() }

type Notification struct {
	Timestamp      time.Time         `json:"timestamp"`
	TimeStamp      int64             `json:"timeStamp"`
	Type           string            `json:"type"`
	SequenceNumber int64             `json:"sequenceNumber,omitempty"`
	Message        string            `json:"message,omitempty"`
	Source         string            `json:"source,omitempty"`
	UserData       json.RawMessage   `json:"userData,omitempty"`
	GC             json.RawMessage   `json:"gc,omitempty"`
	GCError        string            `json:"gcError,omitempty"`
	Dropped        int64             `json:"dropped,omitempty"`
	Resource       map[string]string `json:"resource,omitempty"`
}
type ExpressionOptions struct {
	Expression   string `json:"expression" clicky:"required,title=OGNL expression,type=code,desc=The expression to evaluate; it can run any code in the JVM"`
	Loader       string `json:"loader,omitempty" clicky:"title=Application loader hash,desc=Hash of the class loader to use when several have the class; list them with telltale jvm loaders"`
	IntervalMs   int    `json:"intervalMs,omitempty" clicky:"title=Interval in milliseconds,desc=Defaults to 1000"`
	UntilStopped bool   `json:"untilStopped,omitempty" clicky:"title=Until stopped,desc=Evaluate at explicit checkpoints only"`
}

func (o ExpressionOptions) Validate() error {
	if strings.TrimSpace(o.Expression) == "" {
		return fmt.Errorf("expression is required")
	}
	if o.UntilStopped && o.IntervalMs != 0 {
		return fmt.Errorf("untilStopped evaluates at checkpoints and takes no intervalMs")
	}
	if o.IntervalMs != 0 && (o.IntervalMs < 100 || o.IntervalMs > 3600000) {
		return fmt.Errorf("intervalMs must be between 100 and 3600000")
	}
	return nil
}

func (o ExpressionOptions) CompatibleWith(spec protocol.ProbeSpec) error {
	if o.UntilStopped && spec.Version < 1 {
		return fmt.Errorf("untilStopped requires a jvm_ognl probe with checkpoint-only support; update the agent")
	}
	return nil
}

type ExpressionParams struct {
	Target target.Target `json:"target,omitzero"`
	ExpressionOptions
}

func (p ExpressionParams) Validate() error { return p.ExpressionOptions.Validate() }

type Expression struct {
	Timestamp  time.Time         `json:"timestamp"`
	Expression string            `json:"expression"`
	Result     json.RawMessage   `json:"result,omitempty"`
	Error      string            `json:"error,omitempty"`
	Resource   map[string]string `json:"resource,omitempty"`
}

type diagnostic[P, R any] struct {
	agent    seam.AgentSeam[P, R]
	defaults P
	schema   recordresults.ResultType[R]
}

func (h diagnostic[P, R]) Params() P                           { return h.defaults }
func (h diagnostic[P, R]) Schema() recordresults.ResultType[R] { return h.schema }
func (h diagnostic[P, R]) AgentAvailable(probe string, t target.Target) (bool, error) {
	return h.agent.Available(probe, t)
}
func (h diagnostic[P, R]) Prepare(ctx dbcontext.Context, p P, out tracing.Emitter[R]) (dbcontext.Context, func() error, error) {
	return h.agent.Prepare(ctx, p, out)
}
func (h diagnostic[P, R]) Handle(ctx dbcontext.Context, p P, out tracing.Emitter[R], _ tracing.Records[R]) error {
	return h.agent.Handle(ctx, p, out)
}
func (h diagnostic[P, R]) Checkpoint(ctx dbcontext.Context, _ P, out tracing.Emitter[R]) error {
	raw, err := checkpointParams(ctx)
	if err != nil {
		return err
	}
	return h.agent.Checkpoint(ctx, raw, out)
}

func NewNotificationKind(registry *agentclient.Registry) *tracing.Handler[NotificationParams, Notification] {
	agent := seam.AgentSeam[NotificationParams, Notification]{Probe: NotificationsKind, Registry: registry, Target: func(p NotificationParams) target.Target { return p.Target }, Mutates: func(NotificationParams) bool { return false }, ArmParams: func(p NotificationParams) (json.RawMessage, error) { return json.Marshal(p.NotificationOptions) }, DecodeBlob: func(b agentclient.Blob, resource map[string]string) (seam.DecodedBlob[Notification], error) {
		if b.Info.ContentType != "application/json" {
			return seam.DecodedBlob[Notification]{}, fmt.Errorf("notifications require application/json")
		}
		var rows []Notification
		if err := json.Unmarshal(b.Data, &rows); err != nil {
			return seam.DecodedBlob[Notification]{}, err
		}
		for i := range rows {
			rows[i].Timestamp = time.UnixMilli(rows[i].TimeStamp).UTC()
			rows[i].Resource = resource
		}
		return seam.DecodedBlob[Notification]{Rows: rows}, nil
	}}
	return tracing.NewHandler[NotificationParams, Notification](diagnostic[NotificationParams, Notification]{agent: agent, defaults: NotificationParams{NotificationOptions: NotificationOptions{MBean: "java.lang:type=GarbageCollector,*", Capacity: 500}}, schema: recordresults.ResultType[Notification]{Title: "JMX notifications and GC", TimeColumn: "timestamp", Follow: true, SearchColumns: []string{"type", "source", "message"}}}, tracing.Capabilities{Live: true}, target.Agent)
}
func NewExpressionKind(registry *agentclient.Registry) *tracing.Handler[ExpressionParams, Expression] {
	agent := seam.AgentSeam[ExpressionParams, Expression]{Probe: ExpressionKind, Registry: registry, Target: func(p ExpressionParams) target.Target { return p.Target }, Mutates: func(ExpressionParams) bool { return true }, ArmParams: func(p ExpressionParams) (json.RawMessage, error) { return json.Marshal(p.ExpressionOptions) }, DecodeBlob: func(b agentclient.Blob, resource map[string]string) (seam.DecodedBlob[Expression], error) {
		if b.Info.ContentType != "application/json" {
			return seam.DecodedBlob[Expression]{}, fmt.Errorf("expressions require application/json")
		}
		var rows []Expression
		if err := json.Unmarshal(b.Data, &rows); err != nil {
			return seam.DecodedBlob[Expression]{}, err
		}
		for i := range rows {
			rows[i].Resource = resource
		}
		return seam.DecodedBlob[Expression]{Rows: rows}, nil
	}, Compatible: func(p ExpressionParams, spec protocol.ProbeSpec) error { return p.CompatibleWith(spec) }}
	return tracing.NewHandler[ExpressionParams, Expression](diagnostic[ExpressionParams, Expression]{agent: agent, schema: recordresults.ResultType[Expression]{Title: "OGNL samples", TimeColumn: "timestamp", Follow: true, SearchColumns: []string{"expression"}}}, tracing.Capabilities{Live: true}, target.Agent)
}
