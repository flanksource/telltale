package opensearchtop

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	dbconnection "github.com/flanksource/commons-db/connection"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/logs/opensearch"
	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/commons-db/query/searchactivity"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/opensearchactivity"
	"github.com/google/uuid"
	opensearchgo "github.com/opensearch-project/opensearch-go/v2"
)

func prepareConnection(ctx dbcontext.Context, options Options, out tracing.Emitter[opensearchactivity.Row]) (capture, error) {
	client, err := openClient(ctx, options.Connection)
	if err != nil {
		return nil, err
	}
	interval, err := options.interval()
	if err != nil {
		return nil, err
	}
	read := func(ctx context.Context) error {
		started := time.Now().UTC()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if options.QueryID != "" {
			return readOpaque(ctx, client, out, options)
		}
		return readCluster(ctx, client, out, started, options)
	}
	if err := read(ctx); err != nil {
		return nil, err
	}
	out.Describe("OpenSearch activity on " + options.Connection)
	return func(ctx dbcontext.Context, _ tracing.Emitter[opensearchactivity.Row]) error {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				if err := read(ctx); err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
			}
		}
	}, nil
}

func openClient(ctx dbcontext.Context, reference string) (*opensearchgo.Client, error) {
	if _, err := uuid.Parse(reference); err != nil && !strings.HasPrefix(reference, "connection://") {
		if strings.Contains(reference, "://") {
			return nil, fmt.Errorf("OpenSearch top requires a saved OpenSearch connection")
		}
		reference = "connection://" + reference
	}
	conn, err := ctx.HydrateConnectionByURL(reference)
	if err != nil {
		return nil, fmt.Errorf("resolve OpenSearch connection %q: %w", reference, err)
	}
	if conn == nil || conn.Type != models.ConnectionTypeOpenSearch || conn.URL == "" {
		return nil, fmt.Errorf("connection %q must be a saved OpenSearch connection with a URL", reference)
	}
	transport, err := dbconnection.NewHTTPConnection(ctx, *conn)
	if err != nil {
		return nil, fmt.Errorf("configure OpenSearch connection %q: %w", reference, err)
	}
	return opensearch.NewClient(ctx, opensearch.Backend{Address: conn.URL}, transport.Transport())
}

func readOpaque(ctx context.Context, client *opensearchgo.Client, out tracing.Emitter[opensearchactivity.Row], options Options) error {
	sample, err := searchactivity.Read(ctx, client, searchactivity.Filter{OpaqueID: options.QueryID})
	if err != nil {
		return err
	}
	if sample.TaskID == "" {
		sample.State = "task not observed"
	}
	return publishRows(out, options.Connection)(ctx, opensearchactivity.FromSample(sample, options.QueryID, false))
}

func readCluster(ctx context.Context, client *opensearchgo.Client, out tracing.Emitter[opensearchactivity.Row], started time.Time, options Options) error {
	snapshot, err := searchactivity.ReadCluster(ctx, client)
	if err != nil {
		return err
	}
	slices.SortFunc(snapshot.Searches, func(a, b searchactivity.Sample) int {
		if elapsed := cmp.Compare(b.ElapsedMs, a.ElapsedMs); elapsed != 0 {
			return elapsed
		}
		return cmp.Compare(a.TaskID, b.TaskID)
	})
	frame := activityFrame(options.Connection, started, snapshot.Summary.SampledAt, opensearchactivity.ClusterMetrics(snapshot.Summary))
	frame.Observed, frame.Limit = len(snapshot.Searches), cmp.Or(options.Top, defaultTop)
	rows := make([]opensearchactivity.Row, 0, min(frame.Observed, frame.Limit))
	for _, sample := range snapshot.Searches[:cap(rows)] {
		rows = append(rows, opensearchactivity.FromSample(sample, sample.TaskID, false))
	}
	return tracing.PublishFrame(ctx, out, frame, rows)
}
