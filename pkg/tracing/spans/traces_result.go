package spans

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/telltale/pkg/tracing"
)

const (
	// TracesResult names the spans kind's per-trace summary table.
	TracesResult = "traces"
	// TracesKind is the storage kind of the summary table.
	TracesKind = Kind + "_" + TracesResult
)

// TracesType keeps one mergeable summary per trace beside a spans stream, so a
// search filters, sorts and counts traces without decoding their spans. A
// stream replaces a trace's row each time the trace gains spans, which moves it
// to a new seq.
func TracesType() recordresults.ResultType[tracequery.TraceSummary] {
	return recordresults.ResultType[tracequery.TraceSummary]{
		Kind: TracesKind, Title: "Trace summaries", TimeColumn: "startedAt", KeyColumn: "traceId",
		OnConflict: recordstore.OnConflictReplace, Retention: recordstore.RetainRows,
		Views: []recordresults.ResultView{byTraceIDsView[tracequery.TraceSummary]()},
	}
}

// TracesTable is the summary table of a spans capture. It is optional: a store
// written before summaries existed, or by a capture that does not keep them,
// has none, and a reader then computes the same summaries from its spans.
func TracesTable() tracing.ResultTable {
	table := tracing.NewResultTable(TracesResult, TracesType())
	table.Optional = true
	return table
}

// DecodeSummary reads a stored summary row back.
func DecodeSummary(row query.Row) (tracequery.TraceSummary, error) {
	encoded, err := json.Marshal(row)
	if err != nil {
		return tracequery.TraceSummary{}, err
	}
	var summary tracequery.TraceSummary
	if err := json.NewDecoder(bytes.NewReader(encoded)).Decode(&summary); err != nil {
		return tracequery.TraceSummary{}, fmt.Errorf("decode trace summary row: %w", err)
	}
	return summary, nil
}
