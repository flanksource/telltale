package opensearchactivity

import (
	"time"

	"github.com/flanksource/commons-db/query/searchactivity"
	"github.com/flanksource/commons-db/recordstore/recordresults"
)

const Result = "search_activity"
const StorageKind = "query_" + Result

type Metrics struct {
	Cluster             string   `json:"cluster,omitempty" filter:"terms"`
	Status              string   `json:"status,omitempty" filter:"terms"`
	ActiveShardsPercent *float64 `json:"activeShardsPercent,omitempty" pretty:"label=Active shards,unit=percent"`
	UnassignedShards    *int64   `json:"unassignedShards,omitempty"`
	RelocatingShards    *int64   `json:"relocatingShards,omitempty"`
	PendingTasks        *int64   `json:"pendingTasks,omitempty"`
	HeapPercent         *float64 `json:"heapPercent,omitempty" pretty:"label=Heap,unit=percent"`
	CPUPercent          *float64 `json:"cpuPercent,omitempty" pretty:"label=Node CPU,unit=percent"`
	SearchActive        *int64   `json:"searchActive,omitempty"`
	SearchQueue         *int64   `json:"searchQueue,omitempty"`
	SearchRejected      *int64   `json:"searchRejected,omitempty"`
}

func ClusterMetrics(sample searchactivity.Sample) Metrics {
	m := Metrics{Cluster: sample.Cluster, Status: sample.Status, HeapPercent: sample.HeapPercent, CPUPercent: sample.CPUPercent,
		SearchActive: sample.SearchActive, SearchQueue: sample.SearchQueue, SearchRejected: sample.SearchRejected}
	if sample.Cluster != "" {
		m.ActiveShardsPercent = &sample.ActiveShardsPercent
		m.UnassignedShards, m.RelocatingShards, m.PendingTasks = &sample.UnassignedShards, &sample.RelocatingShards, &sample.PendingTasks
	}
	return m
}

type Row struct {
	Identity        string    `json:"identity" pretty:"hide"`
	SampledAt       time.Time `json:"sampledAt" pretty:"label=Sampled" filter:"time" sort:"sampledAt"`
	State           string    `json:"state" filter:"terms"`
	QueryID         string    `json:"queryId,omitempty" pretty:"label=Query ID" filter:"exact"`
	TaskID          string    `json:"taskId,omitempty" pretty:"label=Task ID" filter:"exact"`
	Node            string    `json:"node,omitempty" filter:"terms"`
	Action          string    `json:"action,omitempty" filter:"terms"`
	Description     string    `json:"description,omitempty" filter:"text"`
	StartedAt       time.Time `json:"startedAt,omitzero" pretty:"label=Started" filter:"time"`
	ElapsedMs       *float64  `json:"elapsedMs,omitempty" pretty:"label=Elapsed,type=duration,unit=ms" sort:"elapsedMs" filter:"duration"`
	Cancellable     *bool     `json:"cancellable,omitempty"`
	Cancelled       *bool     `json:"cancelled,omitempty"`
	CPUMs           *float64  `json:"cpuMs,omitempty" pretty:"label=CPU,type=duration,unit=ms" sort:"cpuMs"`
	MemoryBytes     *int64    `json:"memoryBytes,omitempty" pretty:"label=Memory,type=bytes" sort:"memoryBytes"`
	Pages           *int      `json:"pages,omitempty"`
	RowsRead        *int64    `json:"rowsRead,omitempty" pretty:"label=Rows read"`
	TotalHits       *int64    `json:"totalHits,omitempty" pretty:"label=Total hits"`
	TotalRelation   string    `json:"totalRelation,omitempty"`
	PercentComplete *float64  `json:"percentComplete,omitempty" pretty:"label=Progress,unit=percent"`
	Error           string    `json:"error,omitempty"`
	Metrics
}

func FromSample(sample searchactivity.Sample, identity string, progress bool) Row {
	row := Row{Identity: identity, SampledAt: sample.SampledAt, State: sample.State, QueryID: sample.QueryID,
		TaskID: sample.TaskID, Node: sample.Node, Action: sample.Action, Description: sample.Description,
		StartedAt: sample.StartedAt, CPUMs: sample.CPUMs, MemoryBytes: sample.MemoryBytes, Metrics: ClusterMetrics(sample)}
	if sample.TaskID != "" {
		row.ElapsedMs, row.Cancellable, row.Cancelled = &sample.ElapsedMs, &sample.Cancellable, &sample.Cancelled
	}
	if progress {
		row.setProgress(sample.SearchProgress)
	}
	return row
}

func (r *Row) setProgress(progress searchactivity.SearchProgress) {
	r.Pages, r.RowsRead, r.TotalHits = &progress.Pages, &progress.RowsRead, progress.TotalHits
	r.TotalRelation, r.PercentComplete = progress.TotalRelation, progress.PercentComplete
}

func Schema() recordresults.ResultType[Row] {
	return recordresults.ResultType[Row]{Title: "OpenSearch activity", TimeColumn: "sampledAt", Follow: true,
		SearchColumns: []string{"queryId", "taskId", "node", "description"}}
}
