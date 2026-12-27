package enclave

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// Save keeps what create makes in a new file, and never writes over another. The
// file is of no use on another Mac.
func Save(path string, create func() (*Key, error)) (err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err = errors.Join(err, file.Close()); err != nil {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	key, err := create()
	if err != nil {
		return err
	}
	return json.NewEncoder(file).Encode(key)
}

// Load reads a key that Save kept. Reason is for whoever is asked for a finger.
func Load(path, reason string) (key Key, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return key, err
	}
	if err := json.Unmarshal(data, &key); err != nil {
		return key, fmt.Errorf("%s: %w", path, err)
	}
	key.Reason = reason
	return key, nil
}
