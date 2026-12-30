package telltale

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/flanksource/commons/logger"
	"github.com/flanksource/telltale/internal/gooverlay"
	"github.com/flanksource/telltale/pkg/tracing/exec"
	"github.com/flanksource/telltale/pkg/tracing/goprof"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

// goOverlayDir keeps the overlays of the Go toolchains runs were built with,
// under the data dir.
const goOverlayDir = "go-overlay"

// Keep the original command for the manifest. Explicit targets, including
// network proxies, are independent of the build overlay.
func overlayGo(ctx context.Context, options StartOptions) (StartOptions, []string, error) {
	enabled := !options.NoGoOverlay && options.DataDir != "" && gooverlay.Runs(options.Command)
	build := gooverlay.Options{Command: options.Command, Dir: options.Dir, Cache: filepath.Join(options.DataDir, goOverlayDir)}
	specs := slices.Clone(options.Traces)
	if enabled && len(specs) == 0 {
		specs = []TraceSpec{{Kind: exec.Kind}, {Kind: "http"}, {Kind: "sql"}, {Kind: goprof.Kind}}
	}
	required := ""
	hasExec := false
	for i, spec := range specs {
		selection, explicit, err := overlayTarget(spec)
		if err != nil {
			return options, nil, fmt.Errorf("trace %s params: %w", spec.Kind, err)
		}
		if selection == "" {
			continue
		}
		if explicit {
			required = spec.Kind
		} else if enabled {
			specs[i].Params, err = withSeam(spec.Params, selection)
			if err != nil {
				return options, nil, err
			}
		}
		switch spec.Kind {
		case exec.Kind:
			hasExec = true
		case "http":
			build.HTTP = true
		case "sql":
			build.SQL = true
		case goprof.Kind:
			build.Profile = true
		}
	}
	if !enabled {
		if required != "" && !options.host() {
			return options, nil, fmt.Errorf("trace %s requires a go run or go test built with an overlay", required)
		}
		return options, options.Command, nil
	}
	command, err := gooverlay.Command(ctx, build)
	if err != nil {
		if required != "" {
			return options, nil, fmt.Errorf("trace %s: %w", required, err)
		}
		logger.Warnf("Go overlay unavailable: %v", err)
		return options, options.Command, nil
	}
	if !hasExec {
		specs = append(specs, TraceSpec{Kind: exec.Kind, Params: json.RawMessage(`{"target":{"seam":"proxy"}}`)})
	}
	options.Traces = specs
	return options, command, nil
}

// overlayTarget selects an unaddressed capture or an explicit overlay.
func overlayTarget(spec TraceSpec) (target.Seam, bool, error) {
	seam := target.Overlay
	switch spec.Kind {
	case exec.Kind:
		seam = target.Proxy
	case "http", "sql", goprof.Kind:
	default:
		return "", false, nil
	}
	var p struct {
		Target target.Target `json:"target"`
	}
	if len(bytes.TrimSpace(spec.Params)) > 0 {
		if err := json.Unmarshal(spec.Params, &p); err != nil {
			return "", false, err
		}
	}
	if p.Target.Seam == seam {
		return seam, true, nil
	}
	if p.Target.Seam != "" || p.Target.PID != 0 || p.Target.Agent != "" || len(p.Target.Selector) > 0 || p.Target.Wait || p.Target.AllowMutation {
		return "", false, nil
	}
	if spec.Kind == goprof.Kind && len(spec.Checkpoint) > 0 {
		var checkpoint goprof.CheckpointParams
		if err := json.Unmarshal(spec.Checkpoint, &checkpoint); err != nil {
			return "", false, err
		}
		if checkpoint.Source == goprof.SourceFile || checkpoint.Source == goprof.SourcePProf || checkpoint.PID != 0 || checkpoint.Key != "" {
			return "", false, nil
		}
	}
	return seam, false, nil
}

func withSeam(params json.RawMessage, seam target.Seam) (json.RawMessage, error) {
	if bytes.Equal(bytes.TrimSpace(params), []byte("null")) {
		return nil, fmt.Errorf("Go overlay trace params must be an object")
	}
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage(`{}`)
	}
	return withValue(params, "target", target.Target{Seam: seam})
}

func profileEnvironment(spec TraceSpec, every time.Duration, env map[string]string) error {
	var checkpoint goprof.CheckpointParams
	checkpoint.Profile = "heap"
	if len(spec.Checkpoint) > 0 {
		if err := json.Unmarshal(spec.Checkpoint, &checkpoint); err != nil {
			return fmt.Errorf("Go overlay profile: %w", err)
		}
	}
	if !slices.Contains(goprof.Profiles, checkpoint.Profile) || checkpoint.Seconds < 0 || (checkpoint.Seconds != 0 && checkpoint.Profile != "cpu") {
		return fmt.Errorf("invalid Go overlay profile %q with seconds %d", checkpoint.Profile, checkpoint.Seconds)
	}
	if checkpoint.Source != "" && checkpoint.Source != goprof.SourceGops || checkpoint.PID != 0 || checkpoint.Key != "" || checkpoint.Path != "" {
		return fmt.Errorf("Go overlay profiles come from the command itself")
	}
	env["TELLTALE_GO_PROFILE"] = checkpoint.Profile
	env["TELLTALE_GO_EVERY"] = every.String()
	env["TELLTALE_GO_CPU_DURATION"] = fmt.Sprintf("%ds", checkpoint.Seconds)
	return nil
}
