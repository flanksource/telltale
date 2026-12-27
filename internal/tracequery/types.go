package tracequery

import (
	"github.com/flanksource/commons-db/connection/store"
	shared "github.com/flanksource/commons-db/query/tracequery"
)

type Span = shared.Span
type Request = shared.Request
type DocumentFormat = shared.DocumentFormat
type Source = shared.Source
type Summary = shared.Summary
type SearchResult = shared.SearchResult
type Detail = shared.Detail
type Modes = shared.Modes
type Mode = shared.Mode
type SpanFilter = shared.SpanFilter
type Lookup = shared.Lookup
type LookupResult = shared.LookupResult

const Include = shared.Include
const Exclude = shared.Exclude
const maxSpans = 100000

var (
	ErrTraceNotFound = shared.ErrTraceNotFound
	ParseRequest     = shared.ParseRequest
	QueryParameters  = shared.QueryParameters
)

type Service struct {
	DataDir     string
	Connections *store.Store
}
