package groups

import (
	"context"
	"errors"
	"fmt"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing"
)

// ErrNotListed is a process the latest tick did not list.
var ErrNotListed = errors.New("not listed at the latest tick")

// FacetsHeader is what a process runs with, as process_tree records it: its
// context and its environment with secrets masked. It lists no open files, so it
// reads in milliseconds; the process's descriptors come from a
// DescriptorCache, by page or as FacetFrames.
type FacetsHeader struct {
	PID     int     `json:"pid"`
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	Command string  `json:"command"`
	Context Context `json:"context"`
	// EnvironmentError is why the environment could not be read, such as
	// another user's process.
	Environment      map[string]string `json:"environment,omitempty"`
	EnvironmentError string            `json:"environmentError,omitempty"`
}

// FacetsHeader reads the header of a process the latest Tick listed.
func (t *Top) FacetsHeader(ctx context.Context, pid int) (FacetsHeader, error) {
	t.mu.Lock()
	var listed *ProcessSample
	for index := range t.processes {
		if t.processes[index].PID == pid {
			listed = &t.processes[index]
		}
	}
	if listed == nil {
		t.mu.Unlock()
		return FacetsHeader{}, fmt.Errorf("pid %d: %w", pid, ErrNotListed)
	}
	header := FacetsHeader{PID: pid, Key: listed.Key, Name: listed.Name, Command: listed.Command}
	anchor := clickyprocess.Process{PID: pid, PPID: listed.PPID, Command: listed.Command}
	header.Context = t.contexts.named(t.contexts.anchors(ctx, []clickyprocess.Process{anchor})[0])
	t.mu.Unlock()

	environment, err := clickyprocess.Environment(ctx, pid, clickyprocess.EnvironmentOptions{})
	if err != nil {
		header.EnvironmentError = err.Error()
	} else {
		header.Environment = tracing.MaskEnvironment(environment)
	}
	return header, nil
}
