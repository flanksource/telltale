package tracequery

import (
	"context"
	"errors"

	shared "github.com/flanksource/commons-db/query/tracequery"
)

const recordsSource = "records"

func (s Service) query(source string) shared.Service {
	service := shared.Service{Connections: s.Connections}
	if source == recordsSource {
		service.Read = s.recorded
	}
	return service
}
func (s Service) Sources() ([]Source, error) {
	return s.query("").Sources()
}

// Search of recorded traces opens the stores once for the whole search, which
// reads their summaries and then the spans of the traces an attribute filter needs.
func (s Service) Search(ctx context.Context, r Request) (_ SearchResult, err error) {
	if r.Source != recordsSource {
		return s.query(r.Source).Search(ctx, r)
	}
	stores, closeStores, err := s.openStores(ctx, r.Run)
	if err != nil {
		return SearchResult{}, err
	}
	defer func() { err = errors.Join(err, closeStores()) }()
	return shared.Service{
		Read: func(ctx context.Context, r Request, o shared.ReadOptions) ([]Span, error) {
			return readRecorded(ctx, stores, r, o)
		},
		Summaries: func(ctx context.Context, r Request) ([]shared.TraceSummary, error) {
			return summariesFrom(ctx, stores, r)
		},
	}.Search(ctx, r)
}
func (s Service) Trace(ctx context.Context, r Request, id string) (Detail, error) {
	return s.query(r.Source).Trace(ctx, r, id)
}
