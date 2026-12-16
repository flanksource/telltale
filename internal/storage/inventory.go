package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flanksource/commons-db/recordstore/sqlite"
)

type Service struct {
	DataDir        string
	ReceiverActive func(string) (bool, error)
}

type Store struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Source      string             `json:"source"`
	Path        string             `json:"path"`
	Version     int                `json:"version,omitempty"`
	Active      bool               `json:"active"`
	Archived    bool               `json:"archived"`
	ModifiedAt  time.Time          `json:"modifiedAt,omitzero"`
	RecordCount *int64             `json:"recordCount"`
	Kinds       []sqlite.KindCount `json:"kinds"`
	SizeBytes   *int64             `json:"sizeBytes"`
	IngestRate  *float64           `json:"ingestRate"`
	QueryRate   *float64           `json:"queryRate"`
	Error       string             `json:"error,omitempty"`
}

type location struct {
	id, name, source, path string
}

type storeFile struct {
	location
	archived bool
}

func (s Service) List(ctx context.Context) ([]Store, error) {
	files, err := s.files()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	stores := make([]Store, 0, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if store, present := s.inspect(ctx, file, now); present {
			stores = append(stores, store)
		}
	}
	slices.SortFunc(stores, func(a, b Store) int {
		if a.Active != b.Active {
			if a.Active {
				return -1
			}
			return 1
		}
		if order := b.ModifiedAt.Compare(a.ModifiedAt); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return stores, nil
}

func (s Service) files() ([]storeFile, error) {
	if s.DataDir == "" {
		return nil, errors.New("storage inventory requires a data directory")
	}
	dir, err := filepath.Abs(s.DataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve storage directory: %w", err)
	}
	locations := []location{
		{id: "receiver", name: "OTLP receiver", source: "receiver", path: ReceiverPath(dir)},
		{id: "rules", name: "Rules journal", source: "rules", path: RulesPath(dir)},
	}
	runs := filepath.Join(dir, TracesDir)
	entries, err := os.ReadDir(runs)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("list trace stores: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			name := entry.Name()
			locations = append(locations, location{id: "trace:" + name, name: name, source: "trace", path: RecordsPath(filepath.Join(runs, name))})
		}
	}
	var files []storeFile
	for _, loc := range locations {
		versions, err := loc.files()
		if err != nil {
			return nil, err
		}
		files = append(files, versions...)
	}
	return files, nil
}

func (loc location) files() ([]storeFile, error) {
	dir, base := filepath.Split(loc.path)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list store versions in %s: %w", dir, err)
	}
	current := sqlite.VersionedPath(loc.path)
	var files []storeFile
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == base && entry.Type().IsRegular():
			files = append(files, loc.file("legacy", loc.path, current))
		case entry.IsDir() && isVersion(name):
			path := filepath.Join(dir, name, base)
			info, err := os.Lstat(path)
			if err == nil && info.Mode().IsRegular() {
				files = append(files, loc.file(name, path, current))
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("find store %s: %w", path, err)
			}
		}
	}
	return files, nil
}

func (loc location) file(version, path, current string) storeFile {
	loc.id += ":" + version
	loc.path = path
	return storeFile{location: loc, archived: path != current}
}

func isVersion(name string) bool {
	version, ok := strings.CutPrefix(name, "v")
	value, err := strconv.Atoi(version)
	return ok && err == nil && value > 0 && strconv.Itoa(value) == version
}

func (s Service) inspect(ctx context.Context, file storeFile, now time.Time) (Store, bool) {
	info, err := os.Stat(file.path)
	if errors.Is(err, os.ErrNotExist) {
		return Store{}, false
	}
	store := Store{ID: file.id, Name: file.name, Source: file.source, Path: file.path, Archived: file.archived, Kinds: []sqlite.KindCount{}}
	if err != nil {
		store.Error = err.Error()
		return store, true
	}
	store.ModifiedAt = info.ModTime().UTC()
	var activeErr error
	if !file.archived {
		if file.source == "receiver" && s.ReceiverActive != nil {
			store.Active, activeErr = s.ReceiverActive(s.DataDir)
		} else {
			store.Active, activeErr = writerActive(file.path)
		}
	}
	size, sizeErr := storeSize(file.path, info.Size())
	if sizeErr == nil {
		store.SizeBytes = &size
	}
	inspection, inspectErr := sqlite.Inspect(ctx, file.path, now)
	if inspectErr == nil {
		var count int64
		for _, kind := range inspection.Kinds {
			count += kind.Count
		}
		store.RecordCount, store.Version, store.Kinds = &count, inspection.Version, inspection.Kinds
	}
	until := now.Truncate(time.Minute)
	from := until.Add(-5 * time.Minute)
	ingest, queries, activityErr := readActivity(ctx, file.path, from, until)
	store.IngestRate, store.QueryRate = rollingRate(ingest, from, until), rollingRate(queries, from, until)
	if err := errors.Join(activeErr, sizeErr, inspectErr, activityErr); err != nil {
		store.Error = err.Error()
	}
	return store, true
}

func storeSize(path string, size int64) (int64, error) {
	for _, suffix := range []string{"-wal", "-shm"} {
		info, err := os.Stat(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		size += info.Size()
	}
	return size, nil
}
