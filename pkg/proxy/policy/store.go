package policy

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	yamlv3 "gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/datadir"
)

// Dir is where each config dir stores EgressPolicy files, one <name>.yaml each.
const Dir = "policies"

// Stored is one policy as read from disk.
type Stored struct {
	Name            string        `json:"name"`
	Layer           string        `json:"layer"`
	Path            string        `json:"path"`
	ResourceVersion string        `json:"resourceVersion"`
	Policy          *EgressPolicy `json:"policy,omitempty"`
	Problem         string        `json:"problem,omitempty"`
	Data            []byte        `json:"-"`
}

// Store reads EgressPolicy files from the layered config dirs
// (.telltale/policies, then ~/.config/telltale/policies).
type Store struct {
	dirs []datadir.ConfigDir
}

// OpenStore opens the policy store over datadir.ConfigDirs().
func OpenStore() (*Store, error) {
	dirs, err := datadir.ConfigDirs()
	if err != nil {
		return nil, err
	}
	return NewStore(dirs), nil
}

// NewStore opens a policy store over dirs in override order.
func NewStore(dirs []datadir.ConfigDir) *Store { return &Store{dirs: slices.Clone(dirs)} }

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
func (s *Store) ForDefinition(defName string) ([]EgressPolicy, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	var matched []EgressPolicy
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

// LoadPath loads one or more EgressPolicy resources from a YAML file (which
// may contain multiple documents) or all .yaml files in a directory.
func LoadPath(path string) ([]EgressPolicy, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read egress policy %s: %w", path, err)
	}
	if !info.IsDir() {
		return LoadFile(path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("read egress policy dir %s: %w", path, err)
	}
	var out []EgressPolicy
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		loaded, err := LoadFile(filepath.Join(path, entry.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, loaded...)
	}
	return out, nil
}

// LoadFile reads every EgressPolicy document in a YAML file.
func LoadFile(path string) ([]EgressPolicy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read egress policy %s: %w", path, err)
	}
	docs, err := SplitYAMLDocuments(data)
	if err != nil {
		return nil, fmt.Errorf("egress policy %s: %w", path, err)
	}
	var out []EgressPolicy
	for i, doc := range docs {
		pol, err := Decode(doc)
		if err != nil {
			return nil, fmt.Errorf("egress policy %s (doc %d): %w", path, i+1, err)
		}
		out = append(out, *pol)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("egress policy %s: file contains no YAML documents", path)
	}
	return out, nil
}

// DocumentKind returns the top-level kind field of a single YAML/JSON document.
func DocumentKind(doc []byte) (string, error) {
	var meta metav1.TypeMeta
	err := yaml.Unmarshal(doc, &meta)
	return meta.Kind, err
}

// SplitYAMLDocuments is each document of a YAML stream that holds more than
// comments.
func SplitYAMLDocuments(data []byte) ([][]byte, error) {
	var docs [][]byte
	decoder := yamlv3.NewDecoder(bytes.NewReader(data))
	for {
		var node yamlv3.Node
		if err := decoder.Decode(&node); errors.Is(err, io.EOF) {
			return docs, nil
		} else if err != nil {
			return nil, err
		}
		doc, err := yamlv3.Marshal(&node)
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(doc)) > 0 {
			docs = append(docs, doc)
		}
	}
}

func storedPolicy(layer, path string, data []byte) Stored {
	name := strings.TrimSuffix(filepath.Base(path), ".yaml")
	sum := sha256.Sum256(data)
	item := Stored{Name: name, Layer: layer, Path: path, ResourceVersion: hex.EncodeToString(sum[:8]), Data: data}
	pol, err := Decode(data)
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
