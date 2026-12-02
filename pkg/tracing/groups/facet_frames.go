package groups

import (
	"fmt"
	"reflect"
	"slices"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/process"
)

// FacetPageSize is how many descriptors one facet frame or page carries.
const FacetPageSize = 1000

// FacetFrame ops: a reset replaces what the follower holds, a page appends
// rows to it, and a delta removes and appends rows of a new reading.
const (
	FacetFrameReset = "reset"
	FacetFramePage  = "page"
	FacetFrameDelta = "delta"
)

// FacetFrame is one step of a process's descriptors as a follower receives
// them. A reading arrives as a reset (or delta) frame followed by page frames
// until the one marked Complete: Counts are the reading's sizes by facet, so
// a follower can show how much of it has arrived.
type FacetFrame struct {
	Op     string    `json:"op"`
	ReadAt time.Time `json:"readAt"`
	// Header is the process's header, on a reset and on a delta when it changed.
	Header *FacetsHeader `json:"header,omitempty"`
	// Counts are the reading's descriptors by facet, on a reset and a delta.
	Counts map[string]int `json:"counts,omitempty"`
	// Rows are appended to their facets' lists.
	Rows map[string][]clickyprocess.Descriptor `json:"rows,omitempty"`
	// Removed rows are taken out of their facets' lists, one occurrence each.
	Removed  map[string][]clickyprocess.Descriptor `json:"removed,omitempty"`
	Complete bool                                  `json:"complete"`
}

// FacetFollower is what one follower of a process holds, turning each new
// reading into the frames that bring it up to date.
type FacetFollower struct {
	PageSize int
	header   *FacetsHeader
	reading  *DescriptorReading
}

// Next are the frames that take the follower to header and reading: nothing
// when it holds both already, a reset when it holds no reading or when more
// than half of the new one changed, a delta otherwise.
func (f *FacetFollower) Next(header FacetsHeader, reading *DescriptorReading) []FacetFrame {
	if f.PageSize <= 0 {
		panic(fmt.Sprintf("facet follower page size must be positive, got %d", f.PageSize))
	}
	headerChanged := f.header == nil || !reflect.DeepEqual(*f.header, header)
	if !headerChanged && f.reading == reading {
		return nil
	}
	previous := f.reading
	f.header, f.reading = &header, reading
	counts := facetCounts(reading)
	if previous != nil {
		added, removed, changes := facetChanges(previous, reading)
		if changes*2 <= total(counts) {
			first := FacetFrame{Op: FacetFrameDelta, ReadAt: reading.ReadAt, Counts: counts, Removed: removed}
			if headerChanged {
				first.Header = &header
			}
			return pack(first, added, f.PageSize)
		}
	}
	return pack(FacetFrame{Op: FacetFrameReset, ReadAt: reading.ReadAt, Header: &header, Counts: counts}, reading.Facets, f.PageSize)
}

// pack puts rows, facet by facet in process.Facets order, into first and the
// page frames after it, each carrying at most size rows, the last Complete.
func pack(first FacetFrame, rows map[string][]clickyprocess.Descriptor, size int) []FacetFrame {
	frames := []FacetFrame{first}
	room := size
	for _, facet := range process.Facets {
		for list := rows[facet]; len(list) > 0; {
			if room == 0 {
				frames = append(frames, FacetFrame{Op: FacetFramePage, ReadAt: first.ReadAt})
				room = size
			}
			frame := &frames[len(frames)-1]
			if frame.Rows == nil {
				frame.Rows = map[string][]clickyprocess.Descriptor{}
			}
			take := min(room, len(list))
			frame.Rows[facet] = append(frame.Rows[facet], list[:take]...)
			list, room = list[take:], room-take
		}
	}
	frames[len(frames)-1].Complete = true
	return frames
}

// facetChanges are, by facet, the rows next holds that previous did not and
// those it no longer holds, counting each occurrence of a repeated row, and
// how many rows changed in all.
func facetChanges(previous, next *DescriptorReading) (added, removed map[string][]clickyprocess.Descriptor, changes int) {
	added, removed = map[string][]clickyprocess.Descriptor{}, map[string][]clickyprocess.Descriptor{}
	for _, facet := range process.Facets {
		held := map[clickyprocess.Descriptor]int{}
		for _, row := range previous.Facets[facet] {
			held[row]++
		}
		for _, row := range next.Facets[facet] {
			if held[row] > 0 {
				held[row]--
				continue
			}
			added[facet] = append(added[facet], row)
		}
		for _, row := range previous.Facets[facet] {
			if held[row] > 0 {
				held[row]--
				removed[facet] = append(removed[facet], row)
			}
		}
		changes += len(added[facet]) + len(removed[facet])
	}
	return added, removed, changes
}

func facetCounts(reading *DescriptorReading) map[string]int {
	counts := make(map[string]int, len(process.Facets))
	for _, facet := range process.Facets {
		counts[facet] = len(reading.Facets[facet])
	}
	return counts
}

func total(counts map[string]int) int {
	sum := 0
	for _, count := range counts {
		sum += count
	}
	return sum
}

// FacetPage is one page of a facet of a reading.
type FacetPage struct {
	Facet  string                     `json:"facet"`
	ReadAt time.Time                  `json:"readAt"`
	Offset int                        `json:"offset"`
	Total  int                        `json:"total"`
	Rows   []clickyprocess.Descriptor `json:"rows"`
}

// PageFacet is up to limit rows of facet from offset.
func PageFacet(reading *DescriptorReading, facet string, offset, limit int) (FacetPage, error) {
	if !slices.Contains(process.Facets, facet) {
		return FacetPage{}, fmt.Errorf("facet=%q is not one of %v", facet, process.Facets)
	}
	if offset < 0 || limit <= 0 {
		return FacetPage{}, fmt.Errorf("offset must be at least 0 and limit positive, got %d and %d", offset, limit)
	}
	rows := reading.Facets[facet]
	start := min(offset, len(rows))
	return FacetPage{Facet: facet, ReadAt: reading.ReadAt, Offset: offset, Total: len(rows), Rows: rows[start:min(start+limit, len(rows))]}, nil
}
