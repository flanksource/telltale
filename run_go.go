package telltale

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/flanksource/commons/logger"
	"github.com/flanksource/telltale/internal/gooverlay"
	"github.com/flanksource/telltale/pkg/tracing/exec"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

// goOverlayDir keeps the overlays of the Go toolchains runs were built with,
// under the data dir.
const goOverlayDir = "go-overlay"

// overlayGo has a go run or go test build a program that reports the commands
// it runs, and arms an exec capture for them. The returned options carry that
// capture; the command to start is returned apart, as the run is recorded with
// the one it was given. A toolchain that cannot be overlaid leaves the run as
// it was, with a warning, unless an exec capture asked for the overlay.
func overlayGo(ctx context.Context, options StartOptions) (StartOptions, []string, error) {
	at, aimed, err := execSpec(options.Traces)
	if err != nil {
		return options, nil, err
	}
	asked := at >= 0 && aimed == target.Proxy
	if options.NoGoOverlay || options.DataDir == "" || !gooverlay.Runs(options.Command) {
		if asked && !options.host() {
			return options, nil, fmt.Errorf("trace %s: its %s seam records the commands of a go run or go test, built with an overlay", exec.Kind, target.Proxy)
		}
		return options, options.Command, nil
	}
	command, err := gooverlay.Command(ctx, gooverlay.Options{
		Command: options.Command, Dir: options.Dir, Cache: filepath.Join(options.DataDir, goOverlayDir),
	})
	if err != nil {
		if asked {
			return options, nil, fmt.Errorf("trace %s: %w", exec.Kind, err)
		}
		logger.Warnf("the commands this program runs are not recorded: %v", err)
		return options, options.Command, nil
	}
	options.Traces = slices.Clone(options.Traces)
	switch {
	case at < 0:
		options.Traces = append(options.Traces, TraceSpec{Kind: exec.Kind, Params: json.RawMessage(`{"target":{"seam":"proxy"}}`)})
	case aimed == "":
		if options.Traces[at].Params, err = withSeam(options.Traces[at].Params, target.Proxy); err != nil {
			return options, nil, fmt.Errorf("trace %s params: %w", exec.Kind, err)
		}
	}
	return options, command, nil
}

// execSpec is the index of the exec capture the overlay serves: one aimed at
// the proxy seam, else one aimed nowhere; -1 when there is neither.
func execSpec(specs []TraceSpec) (int, target.Seam, error) {
	found := -1
	for index, spec := range specs {
		if spec.Kind != exec.Kind {
			continue
		}
		var params struct {
			Target target.Target `json:"target"`
		}
		if len(bytes.TrimSpace(spec.Params)) > 0 {
			if err := json.Unmarshal(spec.Params, &params); err != nil {
				return -1, "", fmt.Errorf("trace %s params: %w", spec.Kind, err)
			}
		}
		if params.Target.Seam == target.Proxy {
			return index, target.Proxy, nil
		}
		if params.Target.Seam == "" && params.Target.PID == 0 && params.Target.Agent == "" && len(params.Target.Selector) == 0 && found < 0 {
			found = index
		}
	}
	return found, "", nil
}

func withSeam(params json.RawMessage, seam target.Seam) (json.RawMessage, error) {
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage(`{}`)
	}
	return withValue(params, "target", target.Target{Seam: seam})
}
