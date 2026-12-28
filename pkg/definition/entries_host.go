package definition

import (
	"errors"

	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/telltale/pkg/tracing/logs"
	"github.com/flanksource/telltale/pkg/tracing/opensearch"
	"github.com/flanksource/telltale/pkg/tracing/opensearchtop"
	"github.com/flanksource/telltale/pkg/tracing/prometheus"
	"github.com/flanksource/telltale/pkg/tracing/spans"
	"github.com/flanksource/telltale/pkg/tracing/sqlserver/deadlock"
	"github.com/flanksource/telltale/pkg/tracing/sqlserver/plancache"
	"github.com/flanksource/telltale/pkg/tracing/sqlserver/xetrace"
	"github.com/flanksource/telltale/pkg/tracing/sqlserver/xevent"
	"github.com/flanksource/telltale/pkg/tracing/sqltop"
)

// Scrape scrapes Prometheus endpoints into the managed Prometheus.
type Scrape struct {
	Named
	prometheus.Options
}

func (s *Scrape) options(Located) (any, any, error) { return s.Options, nil, nil }

// OpenSearchSpans reads spans from an OpenSearch index.
type OpenSearchSpans struct {
	Named
	opensearch.Params
}

func (s *OpenSearchSpans) options(Located) (any, any, error) {
	params := s.Params
	return spans.Options{OpenSearch: &params}, nil, nil
}

func (s *OpenSearchSpans) connection(Located) connectionSlot {
	return connectionSlot{field: &s.Connection, connType: models.ConnectionTypeOpenTelemetry}
}

type OpenSearchTop struct {
	Named
	opensearchtop.Options
}

func (t *OpenSearchTop) options(Located) (any, any, error) { return t.Options, nil, nil }

func (t *OpenSearchTop) connection(Located) connectionSlot {
	return connectionSlot{field: &t.Connection, connType: models.ConnectionTypeOpenSearch, optional: t.Profile != "" || t.RunID != ""}
}

// XEvent captures a managed Extended Events session it creates on the server.
type XEvent struct {
	Named
	xevent.Options
}

func (x *XEvent) options(Located) (any, any, error) {
	if x.Session != "" {
		return nil, nil, errors.New("session attaches to an existing session: use collect.sqlserver.systemHealth to attach, or omit session to create a managed session")
	}
	return x.Options, nil, nil
}

func (x *XEvent) connection(Located) connectionSlot { return sqlServerSlot(&x.Connection) }

// SystemHealth attaches read-only to the server's system_health session.
type SystemHealth struct {
	Named
	xevent.Options
}

func (s *SystemHealth) options(Located) (any, any, error) {
	if s.SessionName != "" || s.MaxEvents != 0 || s.MaxMemoryKB != 0 {
		return nil, nil, errors.New("sessionName, maxEvents and maxMemoryKb configure a session telltale creates: that is instrument.sqlserver.xevent")
	}
	options := s.Options
	options.Session = xetrace.SystemHealthSession
	return options, nil, nil
}

func (s *SystemHealth) connection(Located) connectionSlot { return sqlServerSlot(&s.Connection) }

// PlanCache samples the plan cache's per-plan costs.
type PlanCache struct {
	Named
	plancache.Options
}

func (p *PlanCache) options(Located) (any, any, error) { return p.Options, nil, nil }

func (p *PlanCache) connection(Located) connectionSlot { return sqlServerSlot(&p.Connection) }

// DeadlockReport reads xml_deadlock_report events from system_health.
type DeadlockReport struct {
	Named
	deadlock.Options
}

func (d *DeadlockReport) options(Located) (any, any, error) { return d.Options, nil, nil }

func (d *DeadlockReport) connection(Located) connectionSlot { return sqlServerSlot(&d.Connection) }

// SQLServerTop samples the requests a SQL Server is running.
type SQLServerTop struct {
	Named
	sqltop.Options
}

func (t *SQLServerTop) options(Located) (any, any, error) { return t.Options, nil, nil }

func (t *SQLServerTop) connection(Located) connectionSlot { return sqlServerSlot(&t.Connection) }

// PostgresTop samples the queries a Postgres server is running.
type PostgresTop struct {
	Named
	sqltop.Options
}

func (t *PostgresTop) options(Located) (any, any, error) { return t.Options, nil, nil }

func (t *PostgresTop) connection(Located) connectionSlot {
	return connectionSlot{field: &t.Connection, connType: models.ConnectionTypePostgres}
}

func sqlServerSlot(field *string) connectionSlot {
	return connectionSlot{field: field, connType: models.ConnectionTypeSQLServer}
}

// KubernetesLogs follows the logs of a namespace's pods.
type KubernetesLogs struct {
	Named
	Connection  string `json:"connection,omitempty" clicky:"title=Kubeconfig connection,desc=Saved Kubernetes connection; empty uses the server kubeconfig"`
	Namespace   string `json:"namespace" clicky:"required,title=Namespace,desc=Namespace of the pods"`
	PodSelector string `json:"podSelector" clicky:"required,title=Pod selector,desc=Label selector such as app=checkout"`
	Container   string `json:"container,omitempty" clicky:"title=Container,desc=Container to read when a pod has several"`
	Match       string `json:"match,omitempty" clicky:"title=Match,desc=Keep only messages that contain this text"`
}

func (k *KubernetesLogs) options(Located) (any, any, error) {
	return logs.Options{Source: "kubernetes", Connection: k.Connection, Namespace: k.Namespace, PodSelector: k.PodSelector, Container: k.Container, Match: k.Match}, nil, nil
}

func (k *KubernetesLogs) connection(Located) connectionSlot {
	return connectionSlot{field: &k.Connection, connType: models.ConnectionTypeKubernetes, optional: true}
}

// ContainerLogs follows a local container's logs.
type ContainerLogs struct {
	Named
	Container string `json:"container" clicky:"required,title=Container,desc=Name or ID of the container"`
	Match     string `json:"match,omitempty" clicky:"title=Match,desc=Keep only messages that contain this text"`
}

func (c *ContainerLogs) options(Located) (any, any, error) {
	return logs.Options{Source: "container", Container: c.Container, Match: c.Match}, nil, nil
}

// CloudLogs reads a log backend over a connection; its list fixes the backend.
type CloudLogs struct {
	Named
	Connection string         `json:"connection,omitempty" clicky:"title=Connection,desc=Empty takes the definition's default connection of the backend's type"`
	Query      string         `json:"query,omitempty" clicky:"title=Query,desc=Query in the language of the backend"`
	MinLevel   string         `json:"minLevel,omitempty" clicky:"title=Minimum level,desc=Keep only messages at this level or above such as warn"`
	Match      string         `json:"match,omitempty" clicky:"title=Match,desc=Keep only messages that contain this text"`
	TimeField  string         `json:"timeField,omitempty" clicky:"title=Time field,desc=Column with the time that records are read in order of"`
	Options    map[string]any `json:"options,omitempty" clicky:"title=Options,desc=The backend's own options"`
}

func (c *CloudLogs) options(at Located) (any, any, error) {
	return logs.Options{
		Source: "cloud", Backend: at.Backend, Connection: c.Connection, Query: c.Query, MinLevel: c.MinLevel,
		Match: c.Match, TimeField: c.TimeField, ProviderOptions: c.Options,
	}, nil, nil
}

// logBackendConnections are the connection type each cloud logs backend reads.
var logBackendConnections = map[string]string{
	"loki": models.ConnectionTypeLoki, "cloudwatch": models.ConnectionTypeAWS, "opensearch": models.ConnectionTypeOpenSearch,
	"gcpcloudlogging": models.ConnectionTypeGCP, "azureloganalytics": models.ConnectionTypeAzure,
}

func (c *CloudLogs) connection(at Located) connectionSlot {
	return connectionSlot{field: &c.Connection, connType: logBackendConnections[at.Backend]}
}
