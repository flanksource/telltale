package policy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	yamlv3 "gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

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
