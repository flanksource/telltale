package hotspot

import (
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"

	psprocess "github.com/shirou/gopsutil/v4/process"
)

// The language runtimes a process is profiled through, where it has one.
const (
	RuntimeGo     = "go"
	RuntimeJava   = "java"
	RuntimeNode   = "node"
	RuntimePython = "python"
	RuntimeRuby   = "ruby"
	RuntimeDotnet = "dotnet"
)

// runtimePrograms are the programs that run a language, by their file name.
var runtimePrograms = []struct {
	name    *regexp.Regexp
	runtime string
}{
	{regexp.MustCompile(`^(java|javaw)(\.exe)?$`), RuntimeJava},
	{regexp.MustCompile(`^node(js)?(\.exe)?$`), RuntimeNode},
	{regexp.MustCompile(`^([Pp]ython)[0-9.]*t?(\.exe)?$`), RuntimePython},
	{regexp.MustCompile(`^ruby[0-9.]*(\.exe)?$`), RuntimeRuby},
	{regexp.MustCompile(`^dotnet(\.exe)?$`), RuntimeDotnet},
}

// executable is the file of the program pid runs.
func executable(ctx context.Context, pid int) (string, error) {
	path, err := (&psprocess.Process{Pid: int32(pid)}).ExeWithContext(ctx)
	if err != nil {
		return "", fmt.Errorf("find the binary of process %d: %w", pid, err)
	}
	return path, nil
}

// detectRuntime is the language runtime pid is: by the program it runs, not
// by its command line, which a process may write anything in. It is empty for
// a program of none, such as one written in C or one that embeds a runtime.
func detectRuntime(ctx context.Context, pid int) (string, error) {
	path, err := executable(ctx, pid)
	if err != nil {
		return "", err
	}
	for _, program := range runtimePrograms {
		if program.name.MatchString(filepath.Base(path)) {
			return program.runtime, nil
		}
	}
	// A file that is not Go's, or that this user may not read, is of no known
	// runtime: the sources that read any process still apply.
	if _, err := buildinfo.ReadFile(path); err == nil {
		return RuntimeGo, nil
	}
	return "", nil
}

// needsAttach is why a source that changes the process it profiles is not
// used without --attach.
func needsAttach(gives, sideEffect string) error {
	return fmt.Errorf("%w: with --attach it would %s, but %s", errNeedsAttach, gives, sideEffect)
}

var errNeedsAttach = errors.New("not used by default")
