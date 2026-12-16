package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/gofrs/flock"
)

const TracesDir = "traces"

func RecordsPath(dir string) string { return filepath.Join(dir, "records.sqlite") }

func ReceiverPath(dir string) string { return RecordsPath(filepath.Join(dir, "otel", "spans")) }

func RulesPath(dir string) string { return filepath.Join(dir, "monitor", "events.sqlite") }

func activityPath(path string) string {
	return strings.TrimSuffix(path, ".sqlite") + ".activity.sqlite"
}

type queryScope struct{}

func WithQuery(ctx context.Context) context.Context {
	if ctx.Value(queryScope{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, queryScope{}, &sync.Map{})
}

func ObserveQuery(ctx context.Context, path string) {
	stores, ok := ctx.Value(queryScope{}).(*sync.Map)
	if !ok {
		return
	}
	if _, counted := stores.LoadOrStore(path, struct{}{}); counted {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err := sqlite.RecordQuery(ctx, activityPath(path), time.Now()); err != nil {
		slog.Warn("Could not record storage query activity", "store", path, "error", err)
	}
}

func LeaseWriter(path string) (func() error, error) {
	lock := flock.New(path + ".writer.lock")
	if err := lock.RLock(); err != nil {
		return nil, fmt.Errorf("track writer for %s: %w", path, err)
	}
	return lock.Close, nil
}

func writerActive(path string) (bool, error) {
	lock := flock.New(path+".writer.lock", flock.SetFlag(os.O_RDONLY))
	free, err := lock.TryLock()
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return !free && err == nil, errors.Join(err, lock.Close())
}
