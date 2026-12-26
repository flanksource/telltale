package otelreceiver

import (
	"time"

	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/telltale/internal/storage"
	"github.com/flanksource/telltale/pkg/tracing/httptop"
	"github.com/flanksource/telltale/pkg/tracing/jmstop"
	"github.com/flanksource/telltale/pkg/tracing/spans"
	"github.com/flanksource/telltale/pkg/tracing/sqltop"
)

type resultRegistration struct {
	schema   func() (recordstore.KindSchema, error)
	register func(*recordresults.Registry) error
}

func receiverResult[T any](definition recordresults.ResultType[T]) resultRegistration {
	return resultRegistration{
		schema: definition.KindSchema,
		register: func(registry *recordresults.Registry) error {
			return recordresults.RegisterResultType(registry, definition)
		},
	}
}

func receiverResults() []resultRegistration {
	received := spans.ResultType()
	received.Retention = recordstore.RetainRows
	results := []resultRegistration{
		receiverResult(received),
		receiverResult(spans.TracesType()),
		receiverResult(httptop.ResultType()),
		receiverResult(sqltop.ActiveResult()),
		receiverResult(profileIdentityResult()),
		receiverResult(jmstop.ResultType()),
	}
	for _, kind := range []string{"http_top_frames", "sql_top_active_frames", "jms_top_frames"} {
		results = append(results, receiverResult(recordresults.ResultType[sampleframe.Frame]{
			Kind: kind, Title: "Completed profile snapshots", TimeColumn: "completedAt", Follow: true,
		}))
	}
	return results
}

func openReceiverResults(dir string, retention time.Duration) (*recordresults.Results, error) {
	results := receiverResults()
	schemas := recordstore.NewSchemas()
	// Concurrent opens share the first SQLite backend and its schema resolver.
	for _, result := range results {
		schema, err := result.schema()
		if err != nil {
			return nil, err
		}
		if err := schemas.Register(schema.Kind, schema.Columns, schema.Options); err != nil {
			return nil, err
		}
	}
	return recordresults.Open(recordresults.OpenOptions{
		Prefix: "traces", ConnectionName: "receiver", Schemas: schemas,
		TrackIngestion: true, OnQuery: storage.ObserveQuery,
		Settings: recordstore.Settings{Prefix: "receiver", Backend: recordstore.BackendSQLite, Dir: dir, TTL: retention},
		Register: func(registry *recordresults.Registry) error {
			for _, result := range results {
				if err := result.register(registry); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
