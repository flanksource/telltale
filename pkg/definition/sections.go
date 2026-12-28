package definition

import "github.com/flanksource/telltale/pkg/traces"

// Each typed list carries the kind it compiles to in its telltale tag
// (kind=<id>), and may fix the seam (seam=<seam>) or the logs backend
// (backend=<provider>). A group's tag gives the seam its lists are aimed at
// unless a list fixes its own. A preset group (preset) gathers lists of kinds
// other groups also arm, so an ad-hoc capture lands in it only when no other
// list takes it. The tags are read by the walker (walk.go);
// the field's json name is the path segment and the default-name part.

// Proxy are the proxies a command is routed through, each on its own port
// and exporting its own variables.
type Proxy struct {
	HTTP     []ProxyHTTP     `json:"http,omitempty" clicky:"title=HTTP proxies,desc=Proxies that record HTTP and can authenticate requests" telltale:"kind=http,seam=proxy"`
	Postgres []ProxyPostgres `json:"postgres,omitempty" clicky:"title=Postgres proxies,desc=Proxies that record the SQL sent to a PostgreSQL server" telltale:"kind=sql,seam=proxy"`
}

// Instrument are the captures that change the target's runtime: they attach,
// inject, start recorders or create server objects.
type Instrument struct {
	Go        InstrumentGo        `json:"go,omitzero" clicky:"title=Go,desc=Captures that change a Go process" telltale:"seam=process"`
	JVM       InstrumentJVM       `json:"jvm,omitzero" clicky:"title=JVM,desc=Captures that change a JVM" telltale:"seam=process"`
	SQLServer InstrumentSQLServer `json:"sqlserver,omitzero" clicky:"title=SQL Server,desc=Captures that make a session on a SQL Server" telltale:"seam=connection"`
}

type InstrumentGo struct {
	PProf []InstrumentPProf `json:"pprof,omitempty" clicky:"title=pprof,desc=Mutex and block profiles: sets the Go runtime's profile rate" telltale:"kind=goprof"`
	Logs  []LogsProbe       `json:"logs,omitempty" clicky:"title=Logs,desc=Record logs with temporary logger levels" telltale:"kind=logs,seam=agent"`
}

type InstrumentJVM struct {
	Notifications  []JVMNotifications `json:"notifications,omitempty" clicky:"title=JMX notifications and GC,desc=Record JMX notifications and garbage collections" telltale:"kind=jvm_notifications,seam=agent"`
	Expressions    []JVMExpression    `json:"expressions,omitempty" clicky:"title=Periodic OGNL,desc=Evaluate an OGNL expression at an interval" telltale:"kind=jvm_ognl,seam=agent"`
	Methods        []JVMMethods       `json:"methods,omitempty" clicky:"title=Watch or trace methods,desc=Record the arguments and results and nested calls of methods" telltale:"kind=jvm_trace,seam=agent"`
	Redefine       []JVMRedefine      `json:"redefine,omitempty" clicky:"title=Redefine Java code,desc=Replace a class or method while the run lasts" telltale:"kind=jvm_redefine,seam=agent"`
	FlightRecorder []FlightRecorder   `json:"flightRecorder,omitempty" clicky:"title=Flight Recorder,desc=Starts a JFR recording" telltale:"kind=jvm_jfr"`
	AsyncProfiler  []AsyncProfiler    `json:"asyncProfiler,omitempty" clicky:"title=async-profiler,desc=Attaches async-profiler" telltale:"kind=jvm_jfr"`
	HTTP           []HTTPProbe        `json:"http,omitempty" clicky:"title=HTTP exchanges,desc=Record HTTP requests that the JVM receives and makes" telltale:"kind=http,seam=agent"`
	HTTPTop        []HTTPTopProbe     `json:"httpTop,omitempty" clicky:"title=Active HTTP exchanges,desc=Sample the HTTP requests that are running" telltale:"kind=http_top,seam=agent"`
	SQL            []JVMSQLProbe      `json:"sql,omitempty" clicky:"title=SQL executions,desc=Record the SQL that the JVM runs" telltale:"kind=sql,seam=agent"`
	SQLTop         []JVMTop           `json:"sqlTop,omitempty" clicky:"title=Active SQL executions,desc=Sample the SQL that is running" telltale:"kind=sql_top,seam=agent"`
	JMS            []JMSProbe         `json:"jms,omitempty" clicky:"title=JMS operations,desc=Record the JMS messages that the JVM sends and receives" telltale:"kind=jms,seam=agent"`
	JMSTop         []JMSTopProbe      `json:"jmsTop,omitempty" clicky:"title=JMS receive handlers,desc=Sample the handlers that wait for JMS messages" telltale:"kind=jms_top,seam=agent"`
	Spans          []SpansProbe       `json:"spans,omitempty" clicky:"title=Existing OTel spans,desc=Record the OpenTelemetry spans that the application already makes" telltale:"kind=spans,seam=agent"`
}

type InstrumentSQLServer struct {
	XEvent []XEvent `json:"xevent,omitempty" clicky:"title=Extended Events,desc=Creates a server-scoped Extended Events session" telltale:"kind=sql_xevent"`
}

// Collect are the captures that only read: they never change the target, its
// runtime or the servers it reaches.
type Collect struct {
	Go         CollectGo         `json:"go,omitzero" clicky:"title=Go,desc=A Go process" telltale:"seam=process"`
	Clicky     CollectClicky     `json:"clicky,omitzero" clicky:"title=Clicky,desc=A process built with clicky" telltale:"seam=agent,preset"`
	Process    CollectProcess    `json:"process,omitzero" clicky:"title=Process,desc=The run's process tree" telltale:"seam=process"`
	Logs       CollectLogs       `json:"logs,omitzero" clicky:"title=Logs,desc=Logs from outside the process" telltale:"seam=host"`
	Query      CollectQuery      `json:"query,omitzero" clicky:"title=Query,desc=Rows from a database or metrics store or API" telltale:"seam=host"`
	Host       CollectHost       `json:"host,omitzero" clicky:"title=Host,desc=Everything that runs on the host" telltale:"seam=host"`
	Prometheus CollectPrometheus `json:"prometheus,omitzero" clicky:"title=Prometheus,desc=Prometheus endpoints" telltale:"seam=host"`
	OpenSearch CollectOpenSearch `json:"opensearch,omitzero" clicky:"title=OpenSearch,desc=An OpenSearch cluster" telltale:"seam=host"`
	SQLServer  CollectSQLServer  `json:"sqlserver,omitzero" clicky:"title=SQL Server,desc=A SQL Server" telltale:"seam=connection"`
	Postgres   CollectPostgres   `json:"postgres,omitzero" clicky:"title=Postgres,desc=A PostgreSQL server" telltale:"seam=connection"`
	Telltale   CollectTelltale   `json:"telltale,omitzero" clicky:"title=Telltale,desc=Telltale itself" telltale:"seam=self"`
}

// CollectGo reads a Go process: over its gops agent or pprof endpoint, or
// through a connected telltale Go agent.
type CollectGo struct {
	Gops  []Gops         `json:"gops,omitempty" clicky:"title=gops,desc=Goroutine dumps over the process's gops agent" telltale:"kind=stacks"`
	PProf []CollectPProf `json:"pprof,omitempty" clicky:"title=pprof,desc=Heap cpu allocs or goroutine profiles" telltale:"kind=goprof"`
	HTTP  []HTTPProbe    `json:"http,omitempty" clicky:"title=HTTP,desc=Record HTTP requests" telltale:"kind=http,seam=agent"`
	SQL   []SQLProbe     `json:"sql,omitempty" clicky:"title=SQL,desc=Record SQL statements" telltale:"kind=sql,seam=agent"`
	Exec  []ExecProbe    `json:"exec,omitempty" clicky:"title=Executions,desc=Record the commands that it runs" telltale:"kind=exec,seam=agent"`
	LLM   []LLMProbe     `json:"llm,omitempty" clicky:"title=LLM calls,desc=Record calls to AI models" telltale:"kind=llm,seam=agent"`
	Logs  []LogsProbe    `json:"logs,omitempty" clicky:"title=Logs,desc=Record what it logs" telltale:"kind=logs,seam=agent"`
	Spans []SpansProbe   `json:"spans,omitempty" clicky:"title=Spans,desc=Record the spans that it makes" telltale:"kind=spans,seam=agent"`
}

// CollectClicky reads the probes github.com/flanksource/clicky/telltale
// registers in a clicky process: its executions, entity operations, tasks,
// commons HTTP and commons logs, and the SDK's Go profiles. The agent is the run's pid's, or the one an
// entry names.
type CollectClicky struct {
	Exec   []ExecProbe    `json:"exec,omitempty" clicky:"title=Executions,desc=Record the commands that it runs" telltale:"kind=exec"`
	Entity []EntityProbe  `json:"entity,omitempty" clicky:"title=Entity operations,desc=Record operations on its entities" telltale:"kind=entity"`
	Task   []TaskProbe    `json:"task,omitempty" clicky:"title=Tasks,desc=Record its tasks and their progress" telltale:"kind=task"`
	HTTP   []HTTPProbe    `json:"http,omitempty" clicky:"title=HTTP,desc=Record HTTP requests" telltale:"kind=http"`
	Logs   []LogsProbe    `json:"logs,omitempty" clicky:"title=Logs,desc=Record what it logs" telltale:"kind=logs"`
	PProf  []CollectPProf `json:"pprof,omitempty" clicky:"title=pprof,desc=Heap cpu allocs or goroutine profiles read through the agent at each checkpoint" telltale:"kind=goprof"`
}

// CollectProcess reads the execution's process tree.
type CollectProcess struct {
	// Tree is the run-wide process tree every command or pid run records; it
	// is one object, not a capture list, and absent reads no facets.
	Tree         *traces.TreeOptions `json:"tree,omitempty" clicky:"title=Process tree,desc=What the run-wide process tree reads of each process"`
	NativeStacks []NativeStacks      `json:"nativeStacks,omitempty" clicky:"title=Native stacks,desc=Thread stacks of any process: sample (darwin) eu-stack or gdb (linux)" telltale:"kind=stacks"`
	Resources    []Resources         `json:"resources,omitempty" clicky:"title=Processes,desc=Startup metadata resource changes and metrics" telltale:"kind=process"`
}

// CollectLogs reads log sources outside the process, by the backend that
// serves them.
type CollectLogs struct {
	Kubernetes        []KubernetesLogs `json:"kubernetes,omitempty" clicky:"title=Kubernetes,desc=Follow the logs of pods" telltale:"kind=logs"`
	Container         []ContainerLogs  `json:"container,omitempty" clicky:"title=Container,desc=Follow the logs of a local container" telltale:"kind=logs"`
	Loki              []CloudLogs      `json:"loki,omitempty" clicky:"title=Loki,desc=Read Grafana Loki" telltale:"kind=logs,backend=loki"`
	Cloudwatch        []CloudLogs      `json:"cloudwatch,omitempty" clicky:"title=CloudWatch,desc=Read Amazon CloudWatch Logs" telltale:"kind=logs,backend=cloudwatch"`
	OpenSearch        []CloudLogs      `json:"opensearch,omitempty" clicky:"title=OpenSearch,desc=Read an OpenSearch index" telltale:"kind=logs,backend=opensearch"`
	GCPCloudLogging   []CloudLogs      `json:"gcpCloudLogging,omitempty" clicky:"title=GCP Cloud Logging,desc=Read Google Cloud Logging" telltale:"kind=logs,backend=gcpcloudlogging"`
	AzureLogAnalytics []CloudLogs      `json:"azureLogAnalytics,omitempty" clicky:"title=Azure Log Analytics,desc=Read Azure Log Analytics" telltale:"kind=logs,backend=azureloganalytics"`
}

// CollectQuery reads commons-db query providers over the run's window, by
// provider, or a saved profile by name.
type CollectQuery struct {
	SQL           []SQLQuery           `json:"sql,omitempty" clicky:"title=SQL,desc=Rows of a SQL query" telltale:"kind=query,provider=sql"`
	Prometheus    []PrometheusQuery    `json:"prometheus,omitempty" clicky:"title=Prometheus,desc=Results of PromQL" telltale:"kind=query,provider=prometheus"`
	OpenSearch    []OpenSearchQuery    `json:"opensearch,omitempty" clicky:"title=OpenSearch,desc=Documents of an OpenSearch index" telltale:"kind=query,provider=opensearch"`
	HTTP          []HTTPQuery          `json:"http,omitempty" clicky:"title=HTTP,desc=Rows of a JSON response" telltale:"kind=query,provider=http"`
	PostgREST     []PostgRESTQuery     `json:"postgrest,omitempty" clicky:"title=PostgREST,desc=Rows of a PostgREST API" telltale:"kind=query,provider=postgrest"`
	BigQuery      []BigQueryQuery      `json:"bigquery,omitempty" clicky:"title=BigQuery,desc=Rows of a BigQuery query" telltale:"kind=query,provider=bigquery"`
	Jaeger        []JaegerQuery        `json:"jaeger,omitempty" clicky:"title=Jaeger,desc=Traces in Jaeger" telltale:"kind=query,provider=jaeger"`
	OpenTelemetry []OpenTelemetryQuery `json:"opentelemetry,omitempty" clicky:"title=OpenTelemetry,desc=Spans that an OpenSearch index has in OpenTelemetry form" telltale:"kind=query,provider=opentelemetry"`
	// CloudWatchMetrics is named cloudwatchMetrics, apart from collect.logs.cloudwatch, which reads CloudWatch Logs.
	CloudWatchMetrics []CloudWatchMetricsQuery `json:"cloudwatchMetrics,omitempty" clicky:"title=CloudWatch metrics,desc=Metrics in Amazon CloudWatch" telltale:"kind=query,provider=cloudwatchmetrics"`
	Profile           []ProfileQuery           `json:"profile,omitempty" clicky:"title=Saved profile,desc=Rows of a query profile that you saved" telltale:"kind=query"`
}

type CollectHost struct {
	Processes []Resources `json:"processes,omitempty" clicky:"title=Processes,desc=Record the processes of the host with their resources" telltale:"kind=process"`
}

type CollectPrometheus struct {
	Scrape []Scrape `json:"scrape,omitempty" clicky:"title=Scrape,desc=Scrape endpoints into the Prometheus store that Telltale runs" telltale:"kind=prometheus"`
}

type CollectOpenSearch struct {
	Spans []OpenSearchSpans `json:"spans,omitempty" clicky:"title=Spans,desc=Read spans from an index" telltale:"kind=spans"`
	Top   []OpenSearchTop   `json:"top,omitempty" clicky:"title=Search activity,desc=Sample the searches that are running" telltale:"kind=opensearch_top"`
}

type CollectSQLServer struct {
	SystemHealth   []SystemHealth   `json:"systemHealth,omitempty" clicky:"title=system_health,desc=Attach read-only to the system_health session" telltale:"kind=sql_xevent"`
	PlanCache      []PlanCache      `json:"planCache,omitempty" clicky:"title=Plan cache,desc=Sample what each cached plan costs" telltale:"kind=sql_plancache"`
	DeadlockReport []DeadlockReport `json:"deadlockReport,omitempty" clicky:"title=Deadlock report,desc=Read the deadlocks that the server recorded" telltale:"kind=sql_deadlock"`
	Top            []SQLServerTop   `json:"top,omitempty" clicky:"title=Running requests,desc=Samples sys.dm_exec_requests top style" telltale:"kind=sql_top"`
}

// CollectPostgres reads a Postgres server over a connection.
type CollectPostgres struct {
	Top []PostgresTop `json:"top,omitempty" clicky:"title=Running queries,desc=Samples pg_stat_activity top style" telltale:"kind=sql_top"`
}

// CollectTelltale reads telltale's own process.
type CollectTelltale struct {
	HTTP     []HTTPProbe     `json:"http,omitempty" clicky:"title=HTTP,desc=Record HTTP requests" telltale:"kind=http"`
	SQL      []SQLProbe      `json:"sql,omitempty" clicky:"title=SQL,desc=Record SQL statements" telltale:"kind=sql"`
	Exec     []ExecProbe     `json:"exec,omitempty" clicky:"title=Executions,desc=Record the commands that it runs" telltale:"kind=exec"`
	LLM      []LLMProbe      `json:"llm,omitempty" clicky:"title=LLM calls,desc=Record calls to AI models" telltale:"kind=llm"`
	Logs     []LogsProbe     `json:"logs,omitempty" clicky:"title=Logs,desc=Record what it logs" telltale:"kind=logs"`
	Spans    []SpansProbe    `json:"spans,omitempty" clicky:"title=Spans,desc=Record the spans that it makes" telltale:"kind=spans"`
	Terminal []TerminalProbe `json:"terminal,omitempty" clicky:"title=Terminal,desc=Record the terminals that it runs" telltale:"kind=terminal"`
}
