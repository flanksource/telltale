package accesssetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/calls"
)

// Secret is a Kubernetes Secret in a file that SOPS encrypts, with the rules of the
// .sops.yaml above it. What goes in is never on a disk or a command line in the
// clear.
type Secret struct {
	Path string
	// Namespace and Name are for a file that is not there yet.
	Namespace, Name string
	// Calls says how SOPS is run.
	Calls *calls.Announcer
}

// Check finds out whether SOPS can write the file, before there is anything to lose.
func (s Secret) Check(ctx context.Context) error {
	if s.Exists() {
		_, err := s.sops(ctx, nil, "decrypt", "--extract", `["kind"]`, s.Path)
		return err
	}
	if s.Namespace == "" || s.Name == "" {
		return fmt.Errorf("%s is not there yet: say the namespace and the name of its Secret", s.Path)
	}
	if info, err := os.Stat(filepath.Dir(s.Path)); err != nil || !info.IsDir() {
		return fmt.Errorf("the directory of %s is not there", s.Path)
	}
	_, err := s.encrypted(ctx, "CHECK", "nothing")
	return err
}

// Put sets one key of the Secret, and leaves the others.
func (s Secret) Put(ctx context.Context, key, value string) error {
	if s.Exists() {
		quoted, err := json.Marshal(value)
		if err != nil {
			return err
		}
		index, err := json.Marshal([]string{key})
		if err != nil {
			return err
		}
		_, err = s.sops(ctx, quoted, "set", "--value-stdin", s.Path, `["stringData"]`+string(index))
		return err
	}
	data, err := s.encrypted(ctx, key, value)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(s.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

// Exists is whether the file is there.
func (s Secret) Exists() bool {
	_, err := os.Stat(s.Path)
	return !errors.Is(err, fs.ErrNotExist)
}

// Has is whether the Secret has a key. SOPS leaves the names in the clear, so nothing
// is decrypted.
func (s Secret) Has(key string) (bool, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var document struct {
		Data       map[string]any `json:"data"`
		StringData map[string]any `json:"stringData"`
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		return false, fmt.Errorf("%s: %w", s.Path, err)
	}
	return document.Data[key] != nil || document.StringData[key] != nil, nil
}

func (s Secret) encrypted(ctx context.Context, key, value string) ([]byte, error) {
	document, err := yaml.Marshal(map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]string{"name": s.Name, "namespace": s.Namespace}, "type": "Opaque", "stringData": map[string]string{key: value}})
	if err != nil {
		return nil, err
	}
	data, err := s.sops(ctx, document, "encrypt", "--filename-override", s.Path, "--input-type", "yaml", "--output-type", "yaml")
	if err != nil {
		return nil, err
	}
	// A rule can leave some of a file as it is.
	if bytes.Contains(data, []byte(value)) {
		return nil, fmt.Errorf("the rules of .sops.yaml for %s do not encrypt stringData", s.Path)
	}
	return data, nil
}

func (s Secret) sops(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "sops", args...)
	// SOPS looks for its rules from where it runs.
	absolute, err := filepath.Abs(s.Path)
	if err != nil {
		return nil, err
	}
	command.Dir = filepath.Dir(absolute)
	for i, arg := range args {
		if arg == s.Path {
			args[i] = absolute
		}
	}
	command.Args = append([]string{"sops"}, args...)
	on := ""
	if len(input) > 0 {
		on = "what it encrypts, which is not shown"
	}
	s.Calls.Made(strings.Join(command.Args, " "), calls.Option{Name: "in", Value: command.Dir}, calls.Option{Name: "stdin", Value: on})
	command.Stdin = bytes.NewReader(input)
	var out, problems bytes.Buffer
	command.Stdout, command.Stderr = &out, &problems
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("sops %s %s: %w: %s", args[0], s.Path, err, strings.TrimSpace(problems.String()))
	}
	return out.Bytes(), nil
}
