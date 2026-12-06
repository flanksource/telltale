package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/flanksource/commons-db/recordstore/sqlite"
)

var ErrRange = errors.New("invalid storage history range")

type HistoryOptions struct {
	StoreID     string
	From, Until string
}

type History struct {
	StoreID       string    `json:"storeId"`
	From          time.Time `json:"from"`
	Until         time.Time `json:"until"`
	BucketSeconds int       `json:"bucketSeconds"`
	Buckets       []Bucket  `json:"buckets"`
}

type Bucket struct {
	Start      time.Time `json:"start"`
	IngestRate *float64  `json:"ingestRate"`
	QueryRate  *float64  `json:"queryRate"`
}

func (s Service) History(ctx context.Context, options HistoryOptions) (History, error) {
	files, err := s.files()
	if err != nil {
		return History{}, err
	}
	now := time.Now().UTC()
	for _, file := range files {
		if file.id != options.StoreID {
			continue
		}
		store, present := s.inspect(ctx, file, now)
		if present {
			return readHistory(ctx, store, options, now)
		}
	}
	return History{}, fmt.Errorf("storage store %q: %w", options.StoreID, os.ErrNotExist)
}

func readHistory(ctx context.Context, store Store, options HistoryOptions, now time.Time) (History, error) {
	var latest time.Time
	if !store.Active && options.From == "" && options.Until == "" {
		ingest, queries, err := readActivity(ctx, store.Path, time.Time{}, time.Time{})
		if err != nil {
			return History{}, err
		}
		latest = ingest.Latest
		if queries.Latest.After(latest) {
			latest = queries.Latest
		}
	}
	from, until, err := historyRange(options, now, latest)
	if err != nil {
		return History{}, err
	}
	ingest, queries, err := readActivity(ctx, store.Path, from, until)
	if err != nil {
		return History{}, err
	}
	interval := time.Minute
	if until.Sub(from) > 24*time.Hour {
		interval = time.Hour
	}
	result := History{StoreID: store.ID, From: from, Until: until, BucketSeconds: int(interval.Seconds()), Buckets: []Bucket{}}
	retained := now.Truncate(time.Minute).Add(-sqlite.ActivityRetention)
	for start := from; start.Before(until); start = start.Add(interval) {
		end := start.Add(interval)
		if end.After(until) {
			end = until
		}
		result.Buckets = append(result.Buckets, Bucket{
			Start: start, IngestRate: bucketRate(&ingest, retained, start, end), QueryRate: bucketRate(&queries, retained, start, end),
		})
	}
	return result, nil
}

func historyRange(options HistoryOptions, now, latest time.Time) (time.Time, time.Time, error) {
	from, err := parseBound("from", options.From)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	until, err := parseBound("until", options.Until)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if until.IsZero() {
		until = now.Truncate(time.Minute).Add(time.Minute)
		if !latest.IsZero() {
			until = latest.Add(time.Minute)
		}
	}
	if from.IsZero() {
		from = until.Add(-time.Hour)
	}
	if !from.Before(until) || until.Sub(from) > sqlite.ActivityRetention {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: from must precede until by at most 30 days", ErrRange)
	}
	if until.After(now.Truncate(time.Minute).Add(time.Minute)) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: until is in the future", ErrRange)
	}
	if floor := until.Truncate(time.Minute); floor.Before(until) {
		until = floor.Add(time.Minute)
	}
	return from.Truncate(time.Minute), until, nil
}

func parseBound(name, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %s must be RFC3339: %v", ErrRange, name, err)
	}
	return parsed.UTC(), nil
}

func readActivity(ctx context.Context, path string, from, until time.Time) (sqlite.Activity, sqlite.Activity, error) {
	ingest, ingestErr := sqlite.ReadActivity(ctx, path, from, until)
	sidecar := activityPath(path)
	_, err := os.Stat(sidecar)
	if errors.Is(err, os.ErrNotExist) {
		return ingest, sqlite.Activity{}, ingestErr
	}
	if err != nil {
		return ingest, sqlite.Activity{}, errors.Join(ingestErr, err)
	}
	queries, queryErr := sqlite.ReadActivity(ctx, sidecar, from, until)
	return ingest, queries, errors.Join(ingestErr, queryErr)
}

func rollingRate(activity sqlite.Activity, from, until time.Time) *float64 {
	return bucketRate(&activity, from, from, until)
}

func bucketRate(activity *sqlite.Activity, retained, from, until time.Time) *float64 {
	if activity.Since.IsZero() {
		return nil
	}
	if from.Before(activity.Since) {
		from = activity.Since
	}
	if from.Before(retained) {
		from = retained
	}
	if !from.Before(until) {
		return nil
	}
	var count int64
	for len(activity.Minutes) > 0 && activity.Minutes[0].Start.Before(until) {
		if !activity.Minutes[0].Start.Before(from) {
			count += activity.Minutes[0].Count
		}
		activity.Minutes = activity.Minutes[1:]
	}
	rate := float64(count) / until.Sub(from).Seconds()
	return &rate
}
