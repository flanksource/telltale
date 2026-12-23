// Package hotspot answers why one local process is hot: it profiles it once,
// from the best source that can, and ranks the calls it was in.
package hotspot

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
)

// What a source's values measure.
const (
	// BasisCPU is CPU time: a frame's share is of the CPU the process used.
	BasisCPU = "cpu-time"
	// BasisWall is samples taken by the clock, those known to be idle left
	// out as well as the source can tell, which its Caveat says.
	BasisWall = "wall-clock"
)

// Reading is one profile a source took.
type Reading struct {
	Basis string
	Unit  string
	// Caveat is how a source that does not measure CPU time chose its samples.
	Caveat string
	Stacks []Stack
	// Waiting are the samples left out, by the call they waited in, or that
	// the profile itself caused.
	Waiting map[string]int
	Notes   []string
}

// Stack is a call stack, innermost frame first, and what the process spent in it.
type Stack struct {
	Value   int64   `json:"value"`
	Percent float64 `json:"percent"`
	Frames  []Frame `json:"frames"`
}

// Frame is one call of a stack, and the binary it is in when the source says.
type Frame struct {
	stacks.Frame
	Binary string `json:"binary,omitempty"`
	// MayWait is a system call that waits when it has no data yet, so that
	// some of its samples may be of an idle thread.
	MayWait bool `json:"mayWait,omitempty"`
}

// Source takes profiles of one kind.
type Source = Reader[Reading]

// Refusal is a better source that was not used, and why.
type Refusal struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// Wait is an idle call and its samples, which the ranking leaves out.
type Wait struct {
	Func    string `json:"func"`
	Samples int    `json:"samples"`
}

// Hot is a function of the ranking: what was spent in it alone (Self) and in
// it and what it called (Total).
type Hot struct {
	Func         string  `json:"func"`
	Binary       string  `json:"binary,omitempty"`
	File         string  `json:"file,omitempty"`
	Self         int64   `json:"self"`
	SelfPercent  float64 `json:"selfPercent"`
	Total        int64   `json:"total"`
	TotalPercent float64 `json:"totalPercent"`
	MayWait      bool    `json:"mayWait,omitempty"`
	unit         string
}

// Result is what one profile of a process found.
type Result struct {
	Run
	Basis     string  `json:"basis"`
	Unit      string  `json:"unit"`
	Total     int64   `json:"total"`
	Functions []Hot   `json:"functions"`
	Stacks    []Stack `json:"stacks"`
	Waiting   []Wait  `json:"waiting,omitempty"`
}

// Options choose the process Profile reads and how.
type Options struct {
	Target
	// Stacks is how many of the hottest stacks are kept.
	Stacks int
	// Sources are what a process of runtime, empty when unknown, is profiled
	// from, tried in order: the first that reads is used.
	Sources func(runtime string) []Source
}

// Profile profiles one process from the first source that can, keeping why
// each before it could not. No source is an error with every reason.
func Profile(ctx context.Context, options Options) (*Result, error) {
	if options.Stacks < 0 {
		return nil, fmt.Errorf("stacks %d must not be negative", options.Stacks)
	}
	run, reading, err := read(ctx, options.Target, options.Sources)
	if err != nil {
		return nil, err
	}
	report := &Result{Run: run}
	report.rank(reading, options)
	return report, nil
}

// function is what a ranking tells functions apart by.
type function struct{ name, binary string }

// rank sums what reading's stacks spent by function and keeps the highest.
func (r *Result) rank(reading Reading, options Options) {
	r.Basis, r.Unit, r.Caveat, r.Notes = reading.Basis, reading.Unit, reading.Caveat, reading.Notes
	hot := map[function]*Hot{}
	for _, stack := range reading.Stacks {
		r.Total += stack.Value
		seen := map[function]bool{}
		for i, frame := range stack.Frames {
			id := function{frame.Func, frame.Binary}
			if hot[id] == nil {
				hot[id] = &Hot{Func: frame.Func, Binary: frame.Binary, File: frame.File, MayWait: frame.MayWait, unit: reading.Unit}
			}
			if i == 0 {
				hot[id].Self += stack.Value
			}
			// A recursive function is in a stack once.
			if !seen[id] {
				hot[id].Total += stack.Value
			}
			seen[id] = true
		}
	}
	for _, entry := range hot {
		entry.SelfPercent, entry.TotalPercent = r.percent(entry.Self), r.percent(entry.Total)
		r.Functions = append(r.Functions, *entry)
	}
	slices.SortFunc(r.Functions, func(a, b Hot) int {
		return cmp.Or(cmp.Compare(b.Self, a.Self), cmp.Compare(b.Total, a.Total), cmp.Compare(a.Func, b.Func), cmp.Compare(a.Binary, b.Binary))
	})
	r.Functions = r.Functions[:min(len(r.Functions), options.Limit)]
	r.Stacks = slices.SortedStableFunc(slices.Values(merged(reading.Stacks)), func(a, b Stack) int { return cmp.Compare(b.Value, a.Value) })
	r.Stacks = r.Stacks[:min(len(r.Stacks), options.Stacks)]
	for i := range r.Stacks {
		r.Stacks[i].Percent = r.percent(r.Stacks[i].Value)
	}
	for _, name := range slices.Sorted(maps.Keys(reading.Waiting)) {
		r.Waiting = append(r.Waiting, Wait{Func: name, Samples: reading.Waiting[name]})
	}
	slices.SortStableFunc(r.Waiting, func(a, b Wait) int { return cmp.Compare(b.Samples, a.Samples) })
}

// percent is value's share of the total; it is asked only of a share of one,
// so the total is never 0.
func (r *Result) percent(value int64) float64 { return float64(value) / float64(r.Total) * 100 }

// merged are stacks with those of the same functions, on any thread or line,
// as one.
func merged(all []Stack) []Stack {
	var order []string
	byKey := map[string]Stack{}
	for _, stack := range all {
		key := ""
		for _, frame := range stack.Frames {
			key += frame.Func + "\x00" + frame.Binary + "\n"
		}
		sum, ok := byKey[key]
		if !ok {
			sum = stack
			sum.Value = 0
			order = append(order, key)
		}
		sum.Value += stack.Value
		byKey[key] = sum
	}
	result := make([]Stack, len(order))
	for i, key := range order {
		result[i] = byKey[key]
	}
	return result
}
