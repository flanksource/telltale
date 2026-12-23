package hotspot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
)

// detachTime is how long an interrupted tool may take to let go of the
// process it profiles before it is killed.
const detachTime = 5 * time.Second

// tool is an external profiler that reads a process from outside it.
type tool struct {
	name string
	// names is what its profile would add, which a report without it says.
	names string
	// args profile pid for seconds into the file at out.
	args func(pid, seconds int, out string) []string
	// frame parses one frame of the collapsed stacks it writes.
	frame   func(string) stacks.Frame
	caveat  string
	lookFor func(file string) (string, error)
}

// pySpy reads a CPython process's memory. --nonblocking keeps it from pausing
// the process at every sample.
var pySpy = tool{
	name: "py-spy", names: "the Python functions",
	args: func(pid, seconds int, out string) []string {
		return []string{"record", "--pid", strconv.Itoa(pid), "--duration", strconv.Itoa(seconds), "--rate", "100", "--nonblocking", "--format", "raw", "--output", out}
	},
	frame:  parsePySpyFrame,
	caveat: "Samples by the clock of the threads py-spy found busy, not CPU time. It read them without pausing the process, so a few stacks may be wrong.",
}

// rbSpy does the same for a CRuby process.
var rbSpy = tool{
	name: "rbspy", names: "the Ruby methods",
	args: func(pid, seconds int, out string) []string {
		return []string{"record", "--pid", strconv.Itoa(pid), "--duration", strconv.Itoa(seconds), "--rate", "100", "--nonblocking", "--on-cpu", "--silent", "--format", "collapsed", "--file", out, "--raw-file", out + ".raw.gz"}
	},
	frame:  parseRbSpyFrame,
	caveat: "Samples by the clock of the thread rbspy found on CPU, not CPU time. It read them without pausing the process, so a few stacks may be wrong.",
}

func toolSource(t tool) Source {
	lookFor := t.lookFor
	if lookFor == nil {
		lookFor = exec.LookPath
	}
	return Source{Name: t.name, Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (reading Reading, err error) {
		path, err := lookFor(t.name)
		if err != nil {
			return Reading{}, fmt.Errorf("%s is not on PATH; with it the report would name %s: %w", t.name, t.names, err)
		}
		dir, err := os.MkdirTemp("", "telltale-profile-")
		if err != nil {
			return Reading{}, err
		}
		defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
		out := filepath.Join(dir, "stacks.txt")
		if _, err := runTool(ctx, path, t.args(pid, seconds, out)...); err != nil {
			return Reading{}, err
		}
		collapsed, err := os.ReadFile(out)
		if err != nil {
			return Reading{}, fmt.Errorf("%s wrote no profile: %w", t.name, err)
		}
		sampled, err := parseCollapsed(string(collapsed), t.frame)
		if err != nil {
			return Reading{}, fmt.Errorf("read the profile of %s: %w", t.name, err)
		}
		return Reading{Basis: BasisWall, Unit: "samples", Caveat: t.caveat, Stacks: sampled}, nil
	}}
}

// runTool runs a profiler and is its standard output. When ctx ends it is
// interrupted, not killed, so that it lets go of the process it profiles.
func runTool(ctx context.Context, path string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = detachTime
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w: %s", filepath.Base(path), err, strings.TrimSpace(stderr.String()+stdout.String()))
	}
	return stdout.String(), nil
}

// parseCollapsed reads stacks one to a line: frames root first joined by ";",
// then a space and how many samples they had.
func parseCollapsed(text string, parse func(string) stacks.Frame) ([]Stack, error) {
	var result []Stack
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cut := strings.LastIndexByte(line, ' ')
		if cut <= 0 {
			return nil, fmt.Errorf("stack line %q has no count", line)
		}
		count, err := strconv.ParseInt(line[cut+1:], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("stack line %q: %w", line, err)
		}
		result = append(result, Stack{Value: count, Frames: leafFirst(line[:cut], parse)})
	}
	return result, nil
}

// leafFirst are the frames of a collapsed stack, innermost first.
func leafFirst(collapsed string, parse func(string) stacks.Frame) []Frame {
	parts := strings.Split(collapsed, ";")
	frames := make([]Frame, len(parts))
	for i, part := range parts {
		frames[len(parts)-1-i].Frame = parse(part)
	}
	return frames
}

var pySpyFrame = regexp.MustCompile(`^(.+?) \((.+?)(?::(\d+))?\)$`)

// parsePySpyFrame reads "function (file:line)".
func parsePySpyFrame(text string) stacks.Frame {
	parts := pySpyFrame.FindStringSubmatch(text)
	if parts == nil {
		return stacks.Frame{Func: text}
	}
	return stacks.Frame{Func: parts[1], File: parts[2], Line: lineNumber(parts[3])}
}

var rbSpyFrame = regexp.MustCompile(`^(.+?) - (.+?)(?::(\d+))?$`)

// parseRbSpyFrame reads "method - file:line".
func parseRbSpyFrame(text string) stacks.Frame {
	parts := rbSpyFrame.FindStringSubmatch(text)
	if parts == nil {
		return stacks.Frame{Func: text}
	}
	return stacks.Frame{Func: parts[1], File: parts[2], Line: lineNumber(parts[3])}
}

// lineNumber is digits a pattern matched, or 0 for none, which a Frame has as
// no line.
func lineNumber(digits string) int {
	line, err := strconv.Atoi(digits)
	if err != nil {
		return 0
	}
	return line
}
