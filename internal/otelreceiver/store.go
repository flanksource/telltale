package otelreceiver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/flanksource/commons-db/cmd/query/sessionstore"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/owner"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/internal/storage"
	"github.com/flanksource/telltale/pkg/traceserve"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/httptop"
	"github.com/flanksource/telltale/pkg/tracing/jmstop"
	"github.com/flanksource/telltale/pkg/tracing/spans"
	"github.com/flanksource/telltale/pkg/tracing/sqltop"
)

type StoreOptions struct {
	DataDir      string
	Retention    time.Duration
	Writable     bool
	SessionStore query.SessionStore
}

type ReadOptions struct {
	From, Until time.Time
	TraceIDs    []string
	Keys        []string
	Limit       int
}

type Outcome struct {
	Accepted, Rejected, Duplicates int64
	Reason                         string
}

const stream = "received"

type Store struct {
	results   *recordresults.Results
	runtime   *tracing.Runtime
	options   StoreOptions
	release   func() error
	lifecycle sync.RWMutex
	write     sync.Mutex
	closed    bool
	// served is the data dir key this store is registered as serving under.
	served string
}

// StorePath is the receiver's spans store under the data dir.
func StorePath(dataDir string) string {
	return storage.ReceiverPath(dataDir)
}

// lockPath is the lock the writing receiver holds, beside the stores of every
// version.
func lockPath(dataDir string) string {
	return filepath.Join(dataDir, "otel", "receiver.lock")
}

func StoreExists(dataDir string) (bool, error) {
	_, err := os.Stat(sqlite.VersionedPath(StorePath(dataDir)))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func OpenStore(options StoreOptions) (_ *Store, err error) {
	if options.DataDir == "" || options.Retention <= 0 {
		return nil, fmt.Errorf("OTLP store requires a data directory and positive retention")
	}
	store := &Store{options: options}
	defer func() {
		if err != nil {
			err = errors.Join(err, store.Close())
		}
	}()
	dir := filepath.Dir(StorePath(options.DataDir))
	if options.Writable {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, err
		}
		store.release, err = owner.Exclusive(lockPath(options.DataDir), "telltale OTLP receiver")
		if err != nil {
			return nil, err
		}
	} else if _, err := os.Stat(sqlite.VersionedPath(StorePath(options.DataDir))); err != nil {
		return nil, err
	}
	store.results, err = recordresults.Open(recordresults.OpenOptions{
		Prefix: "traces", ConnectionName: "receiver",
		TrackIngestion: true, OnQuery: storage.ObserveQuery,
		Settings: recordstore.Settings{Prefix: "receiver", Backend: recordstore.BackendSQLite, Dir: dir, TTL: options.Retention},
		Register: func(registry *recordresults.Registry) error {
			resultType := spans.ResultType()
			resultType.Retention = recordstore.RetainRows
			if err := recordresults.RegisterResultType(registry, resultType); err != nil {
				return err
			}
			if err := recordresults.RegisterResultType(registry, spans.TracesType()); err != nil {
				return err
			}
			if err := recordresults.RegisterResultType(registry, httptop.ResultType()); err != nil {
				return err
			}
			if err := recordresults.RegisterResultType(registry, sqltop.ActiveResult()); err != nil {
				return err
			}
			if err := recordresults.RegisterResultType(registry, profileIdentityResult()); err != nil {
				return err
			}
			if err := recordresults.RegisterResultType(registry, jmstop.ResultType()); err != nil {
				return err
			}
			for _, kind := range []string{"http_top_frames", "sql_top_active_frames", "jms_top_frames"} {
				if err := recordresults.RegisterResultType(registry, recordresults.ResultType[sampleframe.Frame]{Kind: kind, Title: "Completed profile snapshots", TimeColumn: "completedAt", Follow: true}); err != nil {
					return err
				}
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	kinds := tracing.NewKinds()
	if err := kinds.RegisterKind(jmstop.Kind, jmstop.NewKind(nil)); err != nil {
		return nil, err
	}
	if err := kinds.RegisterKind(spans.Kind, spans.NewKind(nil)); err != nil {
		return nil, err
	}
	if err := kinds.RegisterKind(httptop.Kind, httptop.NewKind(nil)); err != nil {
		return nil, err
	}
	if err := kinds.RegisterKind("sql_top_active", sqltop.NewActiveKind()); err != nil {
		return nil, err
	}
	sessionStore := options.SessionStore
	if sessionStore == nil {
		sessionStore, err = sessionstore.NewMemoryKVStore(sessionstore.KVStoreOptions{})
		if err != nil {
			return nil, err
		}
	}
	store.runtime = &tracing.Runtime{
		Results: store.results, Kinds: kinds,
		Sessions:     query.NewSessionRegistry(query.RegistryOptions{Store: sessionStore, BeforeRead: store.results.Registry.BeforeRead}),
		SessionStore: sessionStore,
	}
	if options.Writable {
		if err := store.backfillSummaries(context.Background(), defaultBackfill); err != nil {
			return nil, err
		}
		if options.SessionStore != nil {
			if err := traceserve.Recover(store.runtime); err != nil {
				return nil, err
			}
		}
		if err := store.serve(); err != nil {
			return nil, err
		}
	}
	return store, nil
}

// Runtime is the store's runtime, serving its spans kind.
func (s *Store) Runtime() *tracing.Runtime { return s.runtime }

// serve registers the writable store as this process's receiver for its work
// dir, so the receiver pseudo-run reads it rather than reopening the file.
func (s *Store) serve() error {
	key, err := servingKey(s.options.DataDir)
	if err != nil {
		return err
	}
	serving.mu.Lock()
	defer serving.mu.Unlock()
	serving.stores[key], s.served = s, key
	return nil
}

func (s *Store) unserve() {
	serving.mu.Lock()
	defer serving.mu.Unlock()
	if s.served != "" && serving.stores[s.served] == s {
		delete(serving.stores, s.served)
	}
}

func (s *Store) Close() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.unserve()
	var err error
	if s.results != nil {
		err = s.results.Close()
	}
	if s.release != nil {
		err = errors.Join(err, s.release())
	}
	return err
}
