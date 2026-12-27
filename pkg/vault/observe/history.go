package observe

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
)

// history is what an observer knows of the log of a vault since it was
// enrolled. It is on disk, so that it survives the observer and CloudTrail.
type history struct {
	Vault  string    `json:"vault"`
	Member string    `json:"member"`
	Since  time.Time `json:"since"`
	// Digests are the last that was verified in each region, together with the
	// log files of it and of those before.
	Digests map[string]checkpoint `json:"digests"`
	// Events are those that matter, by ID. Whether one is a problem depends on
	// the policy, so that is decided each time.
	Events map[string]event `json:"events"`
	// Looked are the regions and names whose events were looked up from the
	// start once.
	Looked map[string]bool `json:"looked"`

	path    string
	changed bool
}

type checkpoint struct {
	Object    string    `json:"object"`
	Hash      string    `json:"hash"`
	Signature string    `json:"signature"`
	End       time.Time `json:"end"`
}

// openHistory reads that of one enrolment, or starts it.
func openHistory(directory string, member *vault.Enrolled) (*history, error) {
	h := &history{Vault: member.ID(), Member: member.Digest, Since: member.Since.UTC(), Digests: map[string]checkpoint{}, Events: map[string]event{}, Looked: map[string]bool{}}
	key, err := json.Marshal([]any{h.Vault, h.Member, h.Since})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(key)
	h.path = filepath.Join(directory, "vault-"+hex.EncodeToString(sum[:16])+".json")
	data, err := os.ReadFile(h.path)
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	known := history{path: h.path}
	if err := json.Unmarshal(data, &known); err != nil {
		return nil, fmt.Errorf("%s: %w", h.path, err)
	}
	if known.Vault != h.Vault || known.Member != h.Member || !known.Since.Equal(h.Since) || known.Digests == nil || known.Events == nil || known.Looked == nil {
		return nil, fmt.Errorf("%s is not what is known of %s since %s", h.path, h.Vault, h.Since.Format(time.RFC3339))
	}
	return &known, nil
}

func (h *history) add(e event) {
	if _, known := h.Events[e.ID]; !known {
		h.Events[e.ID], h.changed = e, true
	}
}

// save replaces the file at once, so that it is never half of it.
func (h *history) save() (err error) {
	if !h.changed {
		return nil
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return err
	}
	// Only its owner can read what CreateTemp makes.
	file, err := os.CreateTemp(filepath.Dir(h.path), filepath.Base(h.path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), h.path); err != nil {
		return err
	}
	h.changed = false
	return syncDirectory(filepath.Dir(h.path))
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
