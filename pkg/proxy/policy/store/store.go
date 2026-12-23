// Package store keeps EgressPolicies in telltale's config dirs.
package store

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/datadir"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Dir is where each config dir stores EgressPolicy files, one <name>.yaml each.
const Dir = "policies"

// Stored is one policy as read from disk.
type Stored struct {
	Name            string               `json:"name"`
	Layer           string               `json:"layer"`
	Path            string               `json:"path"`
	ResourceVersion string               `json:"resourceVersion"`
	Policy          *policy.EgressPolicy `json:"policy,omitempty"`
	Problem         string               `json:"problem,omitempty"`
	Data            []byte               `json:"-"`
}

// Store reads EgressPolicy files from the layered config dirs
// (.telltale/policies, then ~/.config/telltale/policies).
type Store struct {
	dirs []datadir.ConfigDir
}

// Open opens the policy store over datadir.ConfigDirs().
func Open() (*Store, error) {
	dirs, err := datadir.ConfigDirs()
	if err != nil {
		return nil, err
	}
	return New(dirs), nil
}

// New opens a policy store over dirs in override order.
func New(dirs []datadir.ConfigDir) *Store { return &Store{dirs: slices.Clone(dirs)} }

// List returns every effective EgressPolicy across layers, sorted by name.
func (s *Store) List() ([]Stored, error) {
	effective := map[string]Stored{}
	for _, dir := range s.dirs {
		root := filepath.Join(dir.Dir, Dir)
		entries, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s policies in %s: %w", dir.Name, root, err)
		}
		for _, entry := range entries {
			name, ok := strings.CutSuffix(entry.Name(), ".yaml")
			if entry.IsDir() || !ok || strings.HasPrefix(name, ".") {
				continue
			}
			if _, shadowed := effective[name]; shadowed {
				continue
			}
			filePath := filepath.Join(root, entry.Name())
			data, err := os.ReadFile(filePath)
			if err != nil {
				return nil, fmt.Errorf("read egress policy %s: %w", filePath, err)
			}
			effective[name] = storedPolicy(dir.Name, filePath, data)
		}
	}
	all := make([]Stored, 0, len(effective))
	for _, item := range effective {
		all = append(all, item)
	}
	slices.SortFunc(all, func(a, b Stored) int { return cmp.Compare(a.Name, b.Name) })
	return all, nil
}

// Get returns the effective policy named name, or os.ErrNotExist.
func (s *Store) Get(name string) (Stored, error) {
	if err := validName(name); err != nil {
		return Stored{}, fmt.Errorf("get egress policy: %w", err)
	}
	for _, dir := range s.dirs {
		filePath := filepath.Join(dir.Dir, Dir, name+".yaml")
		data, err := os.ReadFile(filePath)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Stored{}, fmt.Errorf("read egress policy %s: %w", name, err)
		}
		item := storedPolicy(dir.Name, filePath, data)
		if item.Problem != "" {
			return Stored{}, fmt.Errorf("egress policy %s (%s): %s", name, item.Path, item.Problem)
		}
		return item, nil
	}
	return Stored{}, fmt.Errorf("egress policy %s: %w", name, os.ErrNotExist)
}

// ForDefinition returns every valid stored policy whose definitionRef matches
// defName (explicitly, skipping policies with an empty definitionRef unless
// passed directly on the command line or co-located with the definition).
func (s *Store) ForDefinition(defName string) ([]policy.EgressPolicy, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	var matched []policy.EgressPolicy
	for _, item := range all {
		if item.Problem != "" || item.Policy == nil {
			continue
		}
		if item.Policy.Spec.DefinitionRef == defName {
			matched = append(matched, *item.Policy)
		}
	}
	return matched, nil
}

func storedPolicy(layer, path string, data []byte) Stored {
	name := strings.TrimSuffix(filepath.Base(path), ".yaml")
	sum := sha256.Sum256(data)
	item := Stored{Name: name, Layer: layer, Path: path, ResourceVersion: hex.EncodeToString(sum[:8]), Data: data}
	pol, err := policy.Decode(data)
	switch {
	case err != nil:
		item.Problem = err.Error()
	case pol.Name != name:
		item.Problem = fmt.Sprintf("metadata.name %q is not its file name %q", pol.Name, name)
	default:
		pol.ResourceVersion = item.ResourceVersion
		item.Name = pol.Name
		item.Policy = pol
	}
	return item
}

func validName(name string) error {
	if name == "" {
		return errors.New("a name is required")
	}
	if strings.Contains(name, "..") || name != filepath.Base(name) || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `\ `) {
		return fmt.Errorf("%q must be a plain file name that does not start with a dot", name)
	}
	return nil
}
