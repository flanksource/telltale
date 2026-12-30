package gooverlay

import (
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// A test binary has a common entry point. For go run, ask Go which source
// files survived build constraints, excluding arguments passed to the program.
func profileEntry(ctx context.Context, opts Options, inv invocation, files map[string]string) error {
	if inv.test {
		// testing/internal/testdeps already imports runtime/pprof.
		return nil
	}
	args := append(slices.Clone(inv.chdir), "list", "-json=Dir,ImportPath,GoFiles,CgoFiles")
	args = append(args, runPackage(opts.Command[inv.flags:])...)
	cmd := exec.CommandContext(ctx, opts.Command[0], args...)
	cmd.Dir = opts.Dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("locate main for Go profiling: %w: %s", err, stderr.String())
	}
	var pkg struct {
		Dir, ImportPath   string
		GoFiles, CgoFiles []string
	}
	if err := json.Unmarshal(output, &pkg); err != nil {
		return err
	}
	if pkg.Dir == "" {
		return fmt.Errorf("go list did not identify a program directory")
	}
	// Package builds can include a virtual file without caching application source.
	if pkg.ImportPath != "command-line-arguments" {
		path := filepath.Join(pkg.Dir, "telltale_profile.go")
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			return fmt.Errorf("cannot add overlay file %s", path)
		}
		files[path] = "package main\nimport _ \"runtime/pprof\"\n"
		return nil
	}
	names := append(pkg.GoFiles, pkg.CgoFiles...)
	if len(names) == 0 {
		return fmt.Errorf("no main function in %s", pkg.Dir)
	}
	path := filepath.Join(pkg.Dir, names[0])
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, path, source, parser.PackageClauseOnly)
	if err != nil {
		return err
	}
	// Keep import "C" adjacent to its preamble and line numbers intact.
	start := set.PositionFor(file.Name.End(), false).Offset
	files[path] = string(source[:start]) + "; import _ \"runtime/pprof\"" + string(source[start:])
	return nil
}

func runPackage(args []string) []string {
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if i > 0 && slices.Contains([]string{"-tags", "-mod", "-modfile", "-gcflags", "-ldflags", "-asmflags", "-p", "-toolexec", "-compiler", "-buildmode", "-pkgdir", "-coverpkg", "-pgo"}, args[i-1]) {
			continue
		}
		if !strings.HasSuffix(arg, ".go") {
			return args[:i+1]
		}
		for i < len(args) && strings.HasSuffix(args[i], ".go") {
			i++
		}
		return args[:i]
	}
	return args
}
