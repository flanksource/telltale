package groups

import (
	"context"
	"fmt"
	"sync"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/process"
)

// DescriptorReading is one read of a process's open descriptors, split by
// facet (process.Facets).
type DescriptorReading struct {
	ReadAt time.Time                             `json:"readAt"`
	Facets map[string][]clickyprocess.Descriptor `json:"facets"`
}

// ReadDescriptors reads a process's open descriptors; lsof by default.
type ReadDescriptors func(ctx context.Context, pid int) (map[string][]clickyprocess.Descriptor, error)

// LsofDescriptors reads pid's descriptors with one lsof call, by facet.
func LsofDescriptors(ctx context.Context, pid int) (map[string][]clickyprocess.Descriptor, error) {
	held, err := clickyprocess.Descriptors(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("read the descriptors of pid %d: %w", pid, err)
	}
	return process.FacetDescriptors(held[pid]), nil
}

// DescriptorCache keeps each process's latest descriptor reading for MaxAge,
// so a page, a GET and every follower of one process share one read, and
// reads of one process never run concurrently. Readings unused for evictAfter
// are dropped.
type DescriptorCache struct {
	maxAge     time.Duration
	evictAfter time.Duration
	read       ReadDescriptors
	now        func() time.Time
	mu         sync.Mutex
	entries    map[string]*descriptorEntry
}

type descriptorEntry struct {
	mu      sync.Mutex
	reading *DescriptorReading
	usedAt  time.Time
}

// NewDescriptorCache serves readings at most maxAge old, reading with read.
func NewDescriptorCache(maxAge time.Duration, read ReadDescriptors) *DescriptorCache {
	if maxAge <= 0 || read == nil {
		panic(fmt.Sprintf("descriptor cache needs a positive max age and a reader, got %s and %v", maxAge, read != nil))
	}
	return &DescriptorCache{maxAge: maxAge, evictAfter: 10 * maxAge, read: read, now: time.Now, entries: map[string]*descriptorEntry{}}
}

// Read is the reading of the process key (pid@start) at most maxAge old,
// read now when the cached one is older or there is none. Callers asking for
// the same key while it is read wait for that read rather than starting one.
func (c *DescriptorCache) Read(ctx context.Context, key string, pid int) (*DescriptorReading, error) {
	entry := c.entry(key)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.reading != nil && c.now().Sub(entry.reading.ReadAt) < c.maxAge {
		return entry.reading, nil
	}
	facets, err := c.read(ctx, pid)
	if err != nil {
		return nil, err
	}
	entry.reading = &DescriptorReading{ReadAt: c.now().UTC(), Facets: facets}
	return entry.reading, nil
}

func (c *DescriptorCache) entry(key string) *descriptorEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for other, entry := range c.entries {
		if other != key && now.Sub(entry.usedAt) > c.evictAfter && entry.mu.TryLock() {
			delete(c.entries, other)
			entry.mu.Unlock()
		}
	}
	entry := c.entries[key]
	if entry == nil {
		entry = &descriptorEntry{}
		c.entries[key] = entry
	}
	entry.usedAt = now
	return entry
}
