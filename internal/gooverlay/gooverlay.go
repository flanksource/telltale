// Package gooverlay instruments Go programs without modifying their source or toolchain.
package gooverlay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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

const (
	HTTPEnv    = "TELLTALE_GO_HTTP"
	SQLEnv     = "TELLTALE_GO_SQL"
	ProfileEnv = "TELLTALE_GO_GOPROF"
)

//go:embed *.go.txt
var templates embed.FS

// Options name a command and where the overlay it needs is kept.
type Options struct {
	Command []string
	// Dir is the directory the command runs in; empty is this process's.
	Dir string
	// Cache keeps the overlays, one directory for each content, so that
	// repeated runs reuse go's build cache.
	Cache              string
	HTTP, SQL, Profile bool
}

// invocation is a go command that builds and runs a program: where its
// subcommand's flags begin, and the -C flags that must stay before them.
type invocation struct {
	tool  string
	flags int
	test  bool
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
	test := command[at] == "test"
	at, after := chdirFlags(command, at+1)
	return invocation{flags: at, test: test, chdir: append(chdir, after...)}, true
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

// Flag can add a build option to the original command, never select a program.
type Flag struct {
	at   int
	path string
}

func (f *Flag) Apply(cmd *exec.Cmd) {
	if f != nil {
		cmd.Args = slices.Insert(cmd.Args, f.at, "-overlay="+f.path)
	}
}

// installedGo resolves probes independently of the command. An explicit
// installation can select a later PATH entry, as when go test prepends GOROOT/bin.
func installedGo(name string) (string, error) {
	if name == "go" {
		return exec.LookPath("go")
	}
	if filepath.IsAbs(name) {
		requested, err := os.Stat(name)
		if err != nil {
			return "", err
		}
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if !filepath.IsAbs(dir) {
				continue
			}
			candidate := filepath.Join(dir, "go")
			if info, err := os.Stat(candidate); err == nil && os.SameFile(requested, info) {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("%w: %q is not a Go installation on PATH", ErrToolchain, name)
}

// Prepare builds the overlay before the command starts.
func Prepare(ctx context.Context, options Options) (*Flag, error) {
	invocation, ok := parse(options.Command)
	if !ok {
		return nil, fmt.Errorf("%q is not a go run or go test", strings.Join(options.Command, " "))
	}
	tool, err := installedGo(options.Command[0])
	if err != nil {
		return nil, err
	}
	invocation.tool = tool
	env, err := goEnv(ctx, options.Dir, invocation)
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
	files, err := sources(ctx, options, invocation, filepath.Join(env.GOROOT, "src"))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrToolchain, err)
	}
	path, err := write(options.Cache, files)
	if err != nil {
		return nil, err
	}
	return &Flag{at: invocation.flags, path: path}, nil
}

type environment struct{ GOROOT, GOMODCACHE, GOFLAGS, GOVERSION string }

// goEnv asks the go the command names, in its directory, as go.mod may choose
// another toolchain.
func goEnv(ctx context.Context, dir string, inv invocation) (environment, error) {
	args := append(slices.Clone(inv.chdir), "env", "-json", "GOROOT", "GOMODCACHE", "GOFLAGS", "GOVERSION")
	cmd := exec.CommandContext(ctx, inv.tool, args...)
	cmd.Dir = dir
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

func write(cache string, files map[string]string) (string, error) {
	var err error
	if cache, err = filepath.Abs(cache); err != nil {
		return "", fmt.Errorf("go overlay: %w", err)
	}
	sum := sha256.New()
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		_, _ = fmt.Fprintf(sum, "%d:%s%d:%s", len(name), name, len(files[name]), files[name])
	}
	dir := filepath.Join(cache, hex.EncodeToString(sum.Sum(nil))[:16])
	replacements := map[string]string{}
	for i, name := range names {
		replacements[name] = filepath.Join(dir, fmt.Sprintf("%d_%s", i, filepath.Base(name)))
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": replacements})
	if err != nil {
		return "", fmt.Errorf("go overlay: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("go overlay: %w", err)
	}
	path := filepath.Join(dir, "overlay.json")
	for name, dest := range replacements {
		if err := replaceFile(dest, []byte(files[name])); err != nil {
			return "", fmt.Errorf("go overlay: %w", err)
		}
	}
	return path, replaceFile(path, overlay)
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
