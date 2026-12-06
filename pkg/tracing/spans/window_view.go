package spans

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/flanksource/commons-db/db/sqlitetable"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	telltale "github.com/flanksource/telltale/sdk"
)

const (
	// WindowTracesView reads every span of the traces that have a span starting in a window.
	WindowTracesView = "window_traces"
	// WindowTraceIDsView reads only the IDs of those traces.
	WindowTraceIDsView = "window_trace_ids"
	// TraceCountView counts the distinct traces of a stream.
	TraceCountView   = "trace_count"
	WindowFromParam  = "windowFrom"
	WindowUntilParam = "windowUntil"
	// WindowTimeLayout is the fixed-width form the store keeps startedAt in, so
	// bounds compare as text.
	WindowTimeLayout = "2006-01-02T15:04:05.000000000Z"

	// windowTracesPageSize: the view re-runs its subquery per page; measured 36.7s
	// at 500 rows and 7.5s at 5000 on a 1h window.
	windowTracesPageSize   = 5000
	windowTraceIDsPageSize = 50000
)

// traceCountView is how many distinct traces a stream holds, from the traceId index alone.
func traceCountView() recordresults.ResultView {
	return recordresults.ResultView{
		Name:    TraceCountView,
		Title:   "Distinct traces held",
		Query:   `SELECT COUNT(DISTINCT traceId) AS traces, 1 AS seq FROM stream_rows`,
		Columns: []query.ColumnDef{{Name: "traces", Type: query.ColumnTypeNumber}, {Name: "seq", Type: query.ColumnTypeNumber}},
		Order:   query.Order{{Column: "seq", Unique: true}},
	}
}

// windowTraceIDsView is the distinct IDs of the traces with a span starting in
// a window, from the (traceId) and (stream, startedAt) indexes alone.
func windowTraceIDsView() recordresults.ResultView {
	return recordresults.ResultView{
		Name:  WindowTraceIDsView,
		Title: "IDs of the traces starting in a window",
		Query: fmt.Sprintf(`SELECT DISTINCT traceId FROM stream_rows WHERE startedAt >= {{.params.%s}} AND startedAt < {{.params.%s}}`,
			WindowFromParam, WindowUntilParam),
		Params: []query.ParamDef{
			{Name: WindowFromParam, Label: "Window from", Type: query.ParamTypeString, Required: true, Description: "Inclusive start, as " + WindowTimeLayout},
			{Name: WindowUntilParam, Label: "Window until", Type: query.ParamTypeString, Required: true, Description: "Exclusive end, as " + WindowTimeLayout},
		},
		Columns:  []query.ColumnDef{{Name: "traceId", Type: query.ColumnTypeString}},
		Order:    query.Order{{Column: "traceId", Unique: true}},
		PageSize: windowTraceIDsPageSize,
	}
}

// windowTracesView finds the traces through the (stream, startedAt) index and
// then streams the stream's primary key once, ordered by seq, keeping those
// traces' spans. stream_rows is read twice and stays inlined, so native is
// inflated only for the rows returned.
func windowTracesView() recordresults.ResultView {
	columns, err := query.ColumnsFor(reflect.TypeFor[telltale.Span]())
	if err != nil {
		panic(fmt.Sprintf("spans %s view columns: %v", WindowTracesView, err))
	}
	columns = append([]query.ColumnDef{{Name: "seq", Type: query.ColumnTypeNumber}}, columns...)
	names := make([]string, len(columns))
	for index, column := range columns {
		names[index] = sqlitetable.QuoteIdentifier(column.Name)
	}
	return recordresults.ResultView{
		Name:  WindowTracesView,
		Title: "Whole traces starting in a window",
		Query: fmt.Sprintf(`SELECT %s FROM stream_rows WHERE traceId IN (
  SELECT traceId FROM stream_rows WHERE startedAt >= {{.params.%s}} AND startedAt < {{.params.%s}})`,
			strings.Join(names, ", "), WindowFromParam, WindowUntilParam),
		Params: []query.ParamDef{
			{Name: WindowFromParam, Label: "Window from", Type: query.ParamTypeString, Required: true, Description: "Inclusive start, as " + WindowTimeLayout},
			{Name: WindowUntilParam, Label: "Window until", Type: query.ParamTypeString, Required: true, Description: "Exclusive end, as " + WindowTimeLayout},
		},
		Columns:  sqlitetable.ProfileColumns(columns),
		Order:    query.Order{{Column: "seq", Unique: true}},
		PageSize: windowTracesPageSize,
	}
}
