// Package gooverlay has go run and go test build a program whose os/exec
// reports the commands it runs, without changing the program.
package gooverlay

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// SocketEnv names the Unix socket an overlaid program reports its commands
// to, one JSON object a line.
const SocketEnv = "TELLTALE_GO_EXEC"

// ErrToolchain is a Go toolchain whose standard library cannot be overlaid.
var ErrToolchain = errors.New("this Go toolchain cannot be overlaid")

//go:embed report.go.txt
var report []byte

// Options name a command and where the overlay it needs is kept.
type Options struct {
	Command []string
	// Dir is the directory the command runs in; empty is this process's.
	Dir string
	// Cache keeps the overlays, one directory for each content, so that
	// repeated runs reuse go's build cache.
	Cache string
}

// invocation is a go command that builds and runs a program: where its
// subcommand's flags begin, and the -C flags that must stay before them.
type invocation struct {
	flags int
	chdir []string
}

func parse(command []string) (invocation, bool) {
	if len(command) == 0 || filepath.Base(command[0]) != "go" {
		return invocation{}, false
	}
	at, chdir := chdirFlags(command, 1)
	if at >= len(command) || command[at] != "run" && command[at] != "test" {
		return invocation{}, false
	}
	at, after := chdirFlags(command, at+1)
	return invocation{flags: at, chdir: append(chdir, after...)}, true
}

// chdirFlags are the -C flag at command[at], if there is one, and what follows it.
func chdirFlags(command []string, at int) (int, []string) {
	if at >= len(command) {
		return at, nil
	}
	switch {
	case command[at] == "-C" && at+1 < len(command):
		return at + 2, command[at : at+2]
	case strings.HasPrefix(command[at], "-C="):
		return at + 1, command[at : at+1]
	}
	return at, nil
}

// Runs reports whether command is a go run or go test.
func Runs(command []string) bool {
	_, ok := parse(command)
	return ok
}

// Command is options.Command with the overlay's flag added.
func Command(ctx context.Context, options Options) ([]string, error) {
	invocation, ok := parse(options.Command)
	if !ok {
		return nil, fmt.Errorf("%q is not a go run or go test", strings.Join(options.Command, " "))
	}
	env, err := goEnv(ctx, options, invocation.chdir)
	if err != nil {
		return nil, err
	}
	if overlaid := func(flag string) bool {
		return strings.HasPrefix(strings.TrimLeft(flag, "-"), "overlay") && strings.HasPrefix(flag, "-")
	}; slices.ContainsFunc(options.Command[invocation.flags:], overlaid) || slices.ContainsFunc(strings.Fields(env.GOFLAGS), overlaid) {
		return nil, errors.New("the command already has an -overlay, and go takes one")
	}
	if within(env.GOROOT, env.GOMODCACHE) {
		return nil, fmt.Errorf("%w: go refuses to overlay one it downloaded into the module cache (%s); install Go %s and run with GOTOOLCHAIN=local", ErrToolchain, env.GOROOT, strings.TrimPrefix(env.GOVERSION, "go"))
	}
	path, err := write(options.Cache, filepath.Join(env.GOROOT, "src", "os", "exec"))
	if err != nil {
		return nil, err
	}
	return slices.Insert(slices.Clone(options.Command), invocation.flags, "-overlay="+path), nil
}

type environment struct{ GOROOT, GOMODCACHE, GOFLAGS, GOVERSION string }

// goEnv asks the go the command names, in its directory, as go.mod may choose
// another toolchain.
func goEnv(ctx context.Context, options Options, chdir []string) (environment, error) {
	args := append(slices.Clone(chdir), "env", "-json", "GOROOT", "GOMODCACHE", "GOFLAGS", "GOVERSION")
	cmd := exec.CommandContext(ctx, options.Command[0], args...)
	cmd.Dir = options.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return environment{}, fmt.Errorf("go env: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var env environment
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		return environment{}, fmt.Errorf("go env: %w", err)
	}
	if env.GOROOT == "" {
		return environment{}, errors.New("go env names no GOROOT")
	}
	return env, nil
}

func within(path, dir string) bool {
	relative, err := filepath.Rel(dir, path)
	return dir != "" && err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// write keeps the overlay of the os/exec in pkg under cache, named by its
// content, and returns the path of its overlay.json.
func write(cache, pkg string) (string, error) {
	source := filepath.Join(pkg, "exec.go")
	original, err := os.ReadFile(source)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrToolchain, err)
	}
	patched, err := patch(string(original))
	if err != nil {
		return "", fmt.Errorf("%w: %s: %w", ErrToolchain, source, err)
	}
	if cache, err = filepath.Abs(cache); err != nil {
		return "", fmt.Errorf("go overlay: %w", err)
	}
	sum := sha256.New()
	for _, part := range []string{pkg, patched, string(report)} {
		_, _ = fmt.Fprintf(sum, "%d:%s", len(part), part)
	}
	dir := filepath.Join(cache, hex.EncodeToString(sum.Sum(nil))[:16])
	execPath, reportPath := filepath.Join(dir, "exec.go"), filepath.Join(dir, "telltale_report.go")
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {
		source: execPath, filepath.Join(pkg, "telltale_report.go"): reportPath,
	}})
	if err != nil {
		return "", fmt.Errorf("go overlay: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("go overlay: %w", err)
	}
	path := filepath.Join(dir, "overlay.json")
	for name, content := range map[string][]byte{execPath: []byte(patched), reportPath: report, path: overlay} {
		if err := replaceFile(name, content); err != nil {
			return "", fmt.Errorf("go overlay: %w", err)
		}
	}
	return path, nil
}

// replaceFile renames content into place, as another run may be reading name.
func replaceFile(name string, content []byte) error {
	if current, err := os.ReadFile(name); err == nil && bytes.Equal(current, content) {
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(name), filepath.Base(name)+".*")
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(file.Name(), name)
	}
	if err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

// patch has Start and Wait call telltaleReport, which report.go.txt sets.
func patch(source string) (string, error) {
	for _, edit := range []struct{ anchor, replacement string }{
		{"type Cmd struct {\n", `var telltaleReport func(c *Cmd, started time.Time, err error)

type Cmd struct {
	telltaleStarted time.Time

`},
		{"func (c *Cmd) Start() error {\n", `func (c *Cmd) Start() (telltaleErr error) {
	if telltaleReport != nil && c.telltaleStarted.IsZero() {
		c.telltaleStarted = time.Now()
		defer func() {
			if telltaleErr != nil {
				telltaleReport(c, c.telltaleStarted, telltaleErr)
			}
		}()
	}
`},
		{"func (c *Cmd) Wait() error {\n", `func (c *Cmd) Wait() (telltaleErr error) {
	if telltaleReport != nil && c.Process != nil && c.ProcessState == nil {
		defer func() { telltaleReport(c, c.telltaleStarted, telltaleErr) }()
	}
`},
	} {
		if count := strings.Count(source, edit.anchor); count != 1 {
			return "", fmt.Errorf("want one %q, found %d", strings.TrimSpace(edit.anchor), count)
		}
		source = strings.Replace(source, edit.anchor, edit.replacement, 1)
	}
	return source, nil
}
