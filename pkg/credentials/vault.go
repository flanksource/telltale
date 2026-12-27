package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	SourceVault       = "telltale-vault"
	SourceEnvironment = "environment"
)

type Resolved struct {
	Token  string
	Source string
	Detail string
}

// File keeps tokens in the clear, for this user alone.
type File struct {
	path string
}

var pathOverride string

func SetPathForTesting(path string) {
	pathOverride = path
}

func Path() (string, error) {
	if pathOverride != "" {
		return pathOverride, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "telltale", "vault"), nil
}

func DefaultFile() (File, error) {
	path, err := Path()
	if err != nil {
		return File{}, err
	}
	return NewFile(path), nil
}

func NewFile(path string) File {
	return File{path: path}
}

func (f File) Path() string {
	return f.path
}

func (f File) Load() (map[string]string, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read credentials file %s: %w", f.path, err)
	}
	values := map[string]string{}
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("parse credentials file %s: %w", f.path, err)
	}
	return values, nil
}

func (f File) Resolve(provider string, envVars []string, getenv func(string) string) (Resolved, error) {
	values, err := f.Load()
	if err != nil {
		return Resolved{}, err
	}
	if token := strings.TrimSpace(values[provider]); token != "" {
		return Resolved{Token: token, Source: SourceVault}, nil
	}
	for _, envVar := range envVars {
		if token := strings.TrimSpace(getenv(envVar)); token != "" {
			return Resolved{Token: token, Source: SourceEnvironment, Detail: envVar}, nil
		}
	}
	return Resolved{}, nil
}

func (f File) Set(provider, token string) error {
	provider = strings.TrimSpace(provider)
	token = strings.TrimSpace(token)
	if provider == "" {
		return fmt.Errorf("credential provider cannot be empty")
	}
	if token == "" {
		return fmt.Errorf("credential token cannot be empty")
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return fmt.Errorf("create credential directory: %w", err)
	}
	if err := os.Chmod(filepath.Dir(f.path), 0o700); err != nil {
		return fmt.Errorf("secure credential directory: %w", err)
	}

	lock, err := os.OpenFile(f.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open credentials file lock: %w", err)
	}
	defer func() { _ = lock.Close() }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return fmt.Errorf("lock credentials file: %w", err)
	}
	defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN) }()

	values, err := f.Load()
	if err != nil {
		return err
	}
	values[provider] = token
	return f.write(values)
}

func (f File) write(values map[string]string) error {
	data, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal credentials file: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".vault-*")
	if err != nil {
		return fmt.Errorf("create credentials file temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("secure credentials file temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write credentials file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync credentials file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close credentials file: %w", err)
	}
	if err := os.Rename(tmpPath, f.path); err != nil {
		return fmt.Errorf("replace credentials file: %w", err)
	}
	return nil
}
