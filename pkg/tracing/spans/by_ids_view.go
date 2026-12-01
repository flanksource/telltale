package spans

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/flanksource/commons-db/db/sqlitetable"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore/recordresults"
)

const (
	// ByTraceIDsView reads the rows of the traces a JSON array of IDs names, in
	// the spans and the trace summaries streams alike. The IDs are one bound
	// parameter, so a read is not capped by SQLite's bound-variable limit and
	// finds each trace through the traceId index instead of paging the stream.
	ByTraceIDsView = "by_trace_ids"
	TraceIDsParam  = "traceIds"

	// byTraceIDsPageSize: each page re-runs the ID lookup; 5000 took a 1h
	// summaries search from 4.6s to 3.0s.
	byTraceIDsPageSize = 5000
)

// TraceIDsViewParams are ByTraceIDsView's params for the traces ids.
func TraceIDsViewParams(ids []string) (map[string]any, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("encode trace IDs: %w", err)
	}
	return map[string]any{TraceIDsParam: string(encoded)}, nil
}

func byTraceIDsView[T any]() recordresults.ResultView {
	columns, err := query.ColumnsFor(reflect.TypeFor[T]())
	if err != nil {
		panic(fmt.Sprintf("%s view columns: %v", ByTraceIDsView, err))
	}
	columns = append([]query.ColumnDef{{Name: "seq", Type: query.ColumnTypeNumber}}, columns...)
	names := make([]string, len(columns))
	for index, column := range columns {
		names[index] = sqlitetable.QuoteIdentifier(column.Name)
	}
	return recordresults.ResultView{
		Name:  ByTraceIDsView,
		Title: "Rows of the traces named by ID",
		Query: fmt.Sprintf(`SELECT %s FROM stream_rows WHERE traceId IN (SELECT value FROM json_each({{.params.%s}}))`, strings.Join(names, ", "), TraceIDsParam),
		Params: []query.ParamDef{
			{Name: TraceIDsParam, Label: "Trace IDs", Type: query.ParamTypeString, Required: true, Description: "A JSON array of trace IDs"},
		},
		Columns:  sqlitetable.ProfileColumns(columns),
		Order:    query.Order{{Column: "seq", Unique: true}},
		PageSize: byTraceIDsPageSize,
	}
}
