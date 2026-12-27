package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
)

// releaseTimeout is how long somebody waits after their command for upstreams to
// end its credentials.
const releaseTimeout = 10 * time.Second

// environment is what a command gets of all its credentials.
type environment struct {
	set   map[string]string
	unset []string
	files []credential.File
	// releases end the credentials early where that is possible.
	releases []func(context.Context) error
}

// install has each type of credential say how a command uses all that there are
// of it. Where one cannot, all are released.
func install(issued []credential.Issued, options credential.Options) (*environment, error) {
	options.Lookup = os.LookupEnv
	if options.Transport == nil {
		options.Transport = http.DefaultTransport
	}
	var types []string
	byType := map[string][]credential.Issued{}
	for _, one := range issued {
		if byType[one.Type] == nil {
			types = append(types, one.Type)
		}
		byType[one.Type] = append(byType[one.Type], one)
	}
	made, from := &environment{set: map[string]string{}}, map[string]string{}
	var errs []error
	for _, name := range types {
		errs = append(errs, made.add(name, byType[name], options, from))
	}
	for role, variable := range options.Variables {
		if from[variable] == "" && from[variable+"_URL"] == "" {
			errs = append(errs, fmt.Errorf("the credential of %s has variables of its own: leave out --variable %s=%s", role, role, variable))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, errors.Join(err, made.release())
	}
	return made, nil
}

// add installs the credentials of one type. from has the type that each variable
// is of so far.
func (e *environment) add(name string, issued []credential.Issued, options credential.Options, from map[string]string) error {
	installer, err := access.Installer(name)
	if err != nil {
		return err
	}
	installation, err := installer.Install(issued, options)
	if installation != nil && installation.Release != nil {
		e.releases = append(e.releases, installation.Release)
	}
	if err != nil {
		return err
	}
	variables := slices.Collect(maps.Keys(installation.Set))
	for _, file := range installation.Files {
		variables = append(variables, file.Variable)
	}
	slices.Sort(variables)
	for _, variable := range variables {
		if other, taken := from[variable]; taken {
			return fmt.Errorf("the credentials of types %s and %s both need the variable %s: run a command for each", other, name, variable)
		}
		from[variable] = name
	}
	maps.Copy(e.set, installation.Set)
	e.unset, e.files = append(e.unset, installation.Unset...), append(e.files, installation.Files...)
	return nil
}

// release ends every credential that can be, also where one fails. It does not
// go by the context of the command, which may be why that ended.
func (e *environment) release() error {
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()
	var errs []error
	for _, release := range e.releases {
		errs = append(errs, release(ctx))
	}
	return errors.Join(errs...)
}

// write puts the files in a directory of their own, and sets their variables.
func (e *environment) write() (remove func() error, err error) {
	if len(e.files) == 0 {
		return func() error { return nil }, nil
	}
	dir, err := os.MkdirTemp("", "telltale-access-")
	if err != nil {
		return nil, err
	}
	remove = func() error {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("the credential is still on disk: %w", err)
		}
		return nil
	}
	for _, file := range e.files {
		at := filepath.Join(dir, file.Name)
		if err := os.WriteFile(at, file.Content, 0o600); err != nil {
			return nil, errors.Join(fmt.Errorf("write %s: %w", file.Name, err), remove())
		}
		e.set[file.Variable] = at
	}
	return remove, nil
}

// over is an environment with these credentials, and no other way to sign in.
func (e *environment) over(inherited []string) []string {
	merged := slices.DeleteFunc(slices.Clone(inherited), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		_, replaced := e.set[name]
		return replaced || slices.Contains(e.unset, name)
	})
	for _, name := range slices.Sorted(maps.Keys(e.set)) {
		merged = append(merged, name+"="+e.set[name])
	}
	return merged
}

// script sets the variables in a shell.
func (e *environment) script() string {
	var lines []string
	if len(e.unset) > 0 {
		lines = append(lines, "unset "+strings.Join(e.unset, " "))
	}
	for _, name := range slices.Sorted(maps.Keys(e.set)) {
		lines = append(lines, "export "+name+"='"+strings.ReplaceAll(e.set[name], "'", `'\''`)+"'")
	}
	return strings.Join(lines, "\n")
}
