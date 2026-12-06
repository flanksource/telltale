package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/internal/storage"
)

type Journal interface {
	Append(context.Context, Event) error
	Events(context.Context) ([]Event, error)
	Close() error
}
type journal struct {
	backend *recordstore.Notifier
	path    string
	writer  func() error
}

// JournalPath is the rule event journal of dataDir.
func JournalPath(dataDir string) string {
	return storage.RulesPath(dataDir)
}

func OpenJournal(dataDir string) (Journal, error) {
	if err := os.MkdirAll(filepath.Dir(JournalPath(dataDir)), 0700); err != nil {
		return nil, err
	}
	schemas := recordstore.NewSchemas()
	if err := schemas.Register("rule_event", []query.ColumnDef{{Name: "event", Type: query.ColumnTypeString}}, recordstore.KindOptions{}); err != nil {
		return nil, err
	}
	backend, err := sqlite.Open(sqlite.Options{Path: JournalPath(dataDir), Schema: schemas.Kind, SweepInterval: time.Hour, TrackIngestion: true})
	if err != nil {
		return nil, err
	}
	watch, err := recordstore.NewNotifier(backend, recordstore.NotifierOptions{RecheckInterval: time.Second})
	if err != nil {
		return nil, errors.Join(err, backend.Close())
	}
	if _, err := watch.Append(context.Background(), "monitor", "rule_event", nil); err != nil {
		return nil, errors.Join(err, watch.Close())
	}
	writer, err := storage.LeaseWriter(backend.Path())
	if err != nil {
		return nil, errors.Join(err, watch.Close())
	}
	return &journal{backend: watch, path: backend.Path(), writer: writer}, nil
}
func (j *journal) Append(ctx context.Context, event Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = j.backend.Append(ctx, "monitor", "rule_event", []recordstore.Row{{"event": string(data)}})
	return err
}
func (j *journal) Events(ctx context.Context) ([]Event, error) {
	events := []Event{}
	err := j.backend.Scan(ctx, "monitor", 0, func(_ int64, row recordstore.Row) error {
		event, err := readEvent(row)
		if err != nil {
			return err
		}
		events = append(events, event)
		return nil
	})
	if errors.Is(err, recordstore.ErrNotFound) {
		return events, nil
	}
	if err == nil {
		storage.ObserveQuery(ctx, j.path)
	}
	return events, err
}

func readEvent(row recordstore.Row) (Event, error) {
	var event Event
	data, ok := row["event"].(string)
	if !ok {
		return event, fmt.Errorf("rule event must be a JSON string")
	}
	err := json.Unmarshal([]byte(data), &event)
	return event, err
}
func (j *journal) Close() error { return errors.Join(j.backend.Close(), j.writer()) }
