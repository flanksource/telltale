package traces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/owner"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/pkg/tracing/opensearchactivity"
)

type searchActivityRun struct {
	backend *recordstore.Notifier
	path    string
	stream  string
}

func openSearchActivityRun(ctx context.Context, dataDir, runID, stream string) (_ *searchActivityRun, err error) {
	if dataDir == "" || !IsRunID(runID) {
		return nil, fmt.Errorf("OpenSearch activity attachment needs a data directory and a valid Telltale run ID, got %q", runID)
	}
	result := opensearchactivity.Schema()
	result.Kind = opensearchactivity.StorageKind
	schema, err := result.KindSchema()
	if err != nil {
		return nil, err
	}
	schemas := recordstore.NewSchemas()
	if err := schemas.Register(schema.Kind, schema.Columns, schema.Options); err != nil {
		return nil, err
	}
	path := recordresults.RecordsPath(StoreDir(dataDir, runID))
	backend, err := sqlite.Open(sqlite.Options{Path: path, Schema: schemas.Kind, ReadOnly: true, SweepInterval: time.Minute})
	if err != nil {
		return nil, fmt.Errorf("open source run %q: %w", runID, err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, backend.Close())
		}
	}()
	streams, err := backend.StreamsByKind(ctx, opensearchactivity.StorageKind)
	if err != nil {
		return nil, err
	}
	stream, err = selectActivityStream(runID, stream, streams)
	if err != nil {
		return nil, err
	}
	notifier, err := recordstore.NewNotifier(backend, recordstore.NotifierOptions{RecheckInterval: 250 * time.Millisecond})
	if err != nil {
		return nil, err
	}
	return &searchActivityRun{backend: notifier, path: path, stream: stream}, nil
}

func selectActivityStream(runID, stream string, streams []string) (string, error) {
	if len(streams) == 0 {
		return "", fmt.Errorf("run %q has no OpenSearch activity. Start a query with --opensearch-activity", runID)
	}
	if stream == "" && len(streams) == 1 {
		return streams[0], nil
	}
	if slices.Contains(streams, stream) {
		return stream, nil
	}
	return "", fmt.Errorf("run %q requires an activity stream from %s; use --stream", runID, strings.Join(streams, ", "))
}

func (r *searchActivityRun) Close() error { return r.backend.Close() }

func (r *searchActivityRun) Follow(ctx context.Context, publish opensearchactivity.Publish) error {
	meta, err := r.backend.Meta(ctx, r.stream)
	var seq int64
	for err == nil {
		if seq < meta.HighSeq {
			if err := r.backend.Scan(ctx, r.stream, seq, func(next int64, row recordstore.Row) error {
				if err := publishActivity(ctx, row, publish); err != nil {
					return err
				}
				seq = next
				return nil
			}); err != nil {
				return err
			}
		}
		if meta.Sealed {
			return nil
		}
		meta, err = r.wait(ctx, seq, meta.Generation)
	}
	return err
}

func (r *searchActivityRun) wait(ctx context.Context, seq int64, generation string) (recordstore.Meta, error) {
	for {
		waitCtx, cancel := context.WithTimeout(ctx, time.Second)
		meta, err := r.backend.Wait(waitCtx, r.stream, seq, generation)
		cancel()
		if ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) {
			return meta, err
		}
		active, err := owner.Active(r.path)
		if err != nil {
			return meta, err
		}
		if active {
			continue
		}
		meta, err = r.backend.Meta(ctx, r.stream)
		if err == nil && !meta.Sealed && meta.HighSeq <= seq {
			err = fmt.Errorf("source activity stream %q was interrupted before completion", r.stream)
		}
		return meta, err
	}
}

func publishActivity(ctx context.Context, raw recordstore.Row, publish opensearchactivity.Publish) error {
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var row opensearchactivity.Row
	if err := json.Unmarshal(data, &row); err != nil {
		return fmt.Errorf("decode source OpenSearch activity: %w", err)
	}
	return publish(ctx, row)
}
