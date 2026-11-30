package read

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/tracing"
)

// RunRefs enumerates a run's captures and named tables, including its process trace.
func RunRefs(info telltale.RunInfo, runtime *tracing.Runtime) ([]Ref, error) {
	refs := []Ref{}
	seen := map[string]bool{}
	primary := []tracing.TraceRef{}
	for _, capture := range info.Captures {
		primary = append(primary, capture.Ref)
	}
	if info.Process != nil {
		primary = append(primary, info.Process.Tree, info.Process.Stacks)
	}
	for _, ref := range primary {
		plugin, exists := runtime.Kinds.Get(ref.Kind)
		if !exists {
			return nil, fmt.Errorf("run %s uses unsupported trace kind %q; recordings with process_tree, process_samples or process_groups require the build that recorded them", info.RunID, ref.Kind)
		}
		for _, result := range runtime.Kinds.CaptureRefs(ref) {
			if err := result.Validate(); err != nil {
				return nil, err
			}
			if seen[result.Stream] {
				continue
			}
			if slices.ContainsFunc(plugin.ResultTables(), func(table tracing.ResultTable) bool {
				return table.Optional && result.Kind == ref.Kind+"_"+table.Name
			}) {
				if _, err := runtime.Results.Backend.Meta(context.Background(), result.Stream); err != nil {
					if errors.Is(err, recordstore.ErrNotFound) {
						continue
					}
					return nil, err
				}
			}
			seen[result.Stream] = true
			refs = append(refs, Ref{RunID: info.RunID, Runtime: runtime, TraceRef: result})
		}
	}
	return refs, nil
}
