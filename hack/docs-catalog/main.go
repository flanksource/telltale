// Command docs-catalog writes the reference parts of docs/ from the program itself:
// the trace kinds, the commands and the fields of the CRDs. With --check it only says
// which of them are stale. It runs from the repository root.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/flanksource/telltale/internal/cli"
	"github.com/flanksource/telltale/pkg/traces"
	"github.com/flanksource/telltale/pkg/tracing"
)

type kind struct {
	tracing.KindInfo
	Flags []argument `json:"flags"`
}

type argument struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Default     string `json:"default"`
	Required    bool   `json:"required"`
}

// file is one that the catalog writes.
type file struct {
	path string
	data []byte
}

func main() {
	check := flag.Bool("check", false, "check that the documentation catalog is current")
	flag.Parse()
	files, err := catalog()
	if err == nil {
		if *check {
			err = checkFiles(files)
		} else {
			err = writeFiles(files)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func catalog() ([]file, error) {
	root := cli.NewRoot("dev")
	root.InitDefaultCompletionCmd()
	kinds, err := traceKinds(root)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(kinds, "", "  ")
	if err != nil {
		return nil, err
	}
	files := []file{{"docs/_data/kinds.json", append(data, '\n')}}

	commands, err := commandReference(root, kinds)
	if err != nil {
		return nil, err
	}
	pages := map[string]string{"docs/reference/cli.mdx": commands}
	crds, err := filepath.Glob("crds/*.yaml")
	if err != nil {
		return nil, err
	}
	var broken []error
	for _, path := range crds {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		name, err := resourceName(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if pages["docs/reference/resources/"+name+".mdx"], err = resourceReference(data); err != nil {
			broken = append(broken, fmt.Errorf("%s: %w", path, err))
		}
	}
	if len(broken) > 0 {
		return nil, errors.Join(broken...)
	}
	for page, reference := range pages {
		data, err := withReference(page, reference)
		if err != nil {
			return nil, err
		}
		files = append(files, file{page, data})
	}
	return files, nil
}

func traceKinds(root *cobra.Command) ([]kind, error) {
	catalog, err := traces.Kinds()
	if err != nil {
		return nil, err
	}
	list, err := catalog.List()
	if err != nil {
		return nil, err
	}
	entries := make([]kind, 0, len(list))
	for _, info := range list {
		cmd, _, err := root.Find([]string{"run", info.Name})
		if err != nil || cmd.Name() != info.Name {
			return nil, fmt.Errorf("find command for trace kind %s: %v", info.Name, err)
		}
		entry := kind{KindInfo: info, Flags: []argument{}}
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			if !f.Hidden && f.Name != "help" {
				entry.Flags = append(entry.Flags, argument{Name: f.Name, Type: f.Value.Type(), Description: f.Usage, Default: f.DefValue, Required: required(f)})
			}
		})
		entries = append(entries, entry)
	}
	return entries, nil
}

func required(f *pflag.Flag) bool { return len(f.Annotations[cobra.BashCompOneRequiredFlag]) > 0 }

// marker ends what people write in a page. The rest is in the page itself, and not in a
// component or an import, because Rspress looks for headings and words to search in the
// Markdown of a page alone. It is an element so that search leaves it out.
const marker = `<div data-generated="hack/docs-catalog" />`

// withReference is the page with everything below the marker replaced.
func withReference(page, reference string) ([]byte, error) {
	current, err := os.ReadFile(page)
	if err != nil {
		return nil, err
	}
	written, _, found := strings.Cut(string(current), "\n"+marker+"\n")
	if !found {
		return nil, fmt.Errorf("%s has no line %s, below which its reference goes", page, marker)
	}
	return []byte(written + "\n" + marker + "\n\n" + reference), nil
}

func checkFiles(files []file) error {
	var stale []error
	for _, one := range files {
		current, err := os.ReadFile(one.path)
		if err != nil {
			stale = append(stale, err)
		} else if !bytes.Equal(current, one.data) {
			stale = append(stale, fmt.Errorf("%s is stale; run go run ./hack/docs-catalog", one.path))
		}
	}
	return errors.Join(stale...)
}

func writeFiles(files []file) error {
	for _, one := range files {
		if err := os.WriteFile(one.path, one.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
