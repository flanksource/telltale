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

// Search of recorded traces reads their summaries, and then the spans of the traces
// that a filter needs.
func (s Service) Search(ctx context.Context, r Request) (result SearchResult, err error) {
	err = s.reading(ctx, r, func(service shared.Service) (err error) {
		result, err = service.Search(ctx, r)
		return err
	})
	return result, err
}

// Lookup is what one filter of a search offers.
func (s Service) Lookup(ctx context.Context, r Request, lookup Lookup) (result LookupResult, err error) {
	err = s.reading(ctx, r, func(service shared.Service) (err error) {
		result, err = service.Lookup(ctx, r, lookup)
		return err
	})
	return result, err
}

// reading gives do the service that r's source is read with. It opens the stores of
// recorded traces once for all that do reads.
func (s Service) reading(ctx context.Context, r Request, do func(shared.Service) error) (err error) {
	if r.Source != recordsSource {
		return do(s.query(r.Source))
	}
	stores, closeStores, err := s.openStores(ctx, r.Run)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeStores()) }()
	return do(shared.Service{
		Read: func(ctx context.Context, r Request, o shared.ReadOptions) ([]Span, error) {
			return readRecorded(ctx, stores, r, o)
		},
		Summaries: func(ctx context.Context, r Request) ([]shared.TraceSummary, error) {
			return summariesFrom(ctx, stores, r)
		},
	})
}
func (s Service) Trace(ctx context.Context, r Request, id string) (Detail, error) {
	return s.query(r.Source).Trace(ctx, r, id)
}
