package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Attempt is what somebody wanted to do. It never has a value.
type Attempt struct {
	Time   time.Time `json:"time"`
	Who    string    `json:"who"`
	Node   string    `json:"node,omitempty"`
	Action Action    `json:"action"`
	Secret string    `json:"secret,omitempty"`
	// Version is missing if there is none, or if it was refused.
	Version int  `json:"version,omitempty"`
	Allowed bool `json:"allowed"`
	// Rules are those that decided.
	Rules []string `json:"rules,omitempty"`
}

// journal has a line of JSON for each attempt.
type journal struct {
	mu   sync.Mutex
	file *os.File
	// torn is whether the last line may have no end.
	torn bool
}

func openJournal(path string) (*journal, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the log: %w", err)
	}
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("the log: %w", err), file.Close())
	}
	j := &journal{file: file}
	if size > 0 {
		last := make([]byte, 1)
		if _, err := file.ReadAt(last, size-1); err != nil {
			return nil, errors.Join(fmt.Errorf("the log: %w", err), file.Close())
		}
		j.torn = last[0] != '\n'
	}
	return j, nil
}

// write returns once the entry is on disk.
func (j *journal) write(e Attempt) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.torn {
		line = append([]byte{'\n'}, line...)
	}
	j.torn = true
	if _, err := j.file.Write(line); err != nil {
		return fmt.Errorf("the log cannot be written, so nothing was done: %w", err)
	}
	j.torn = false
	if err := j.file.Sync(); err != nil {
		return fmt.Errorf("the log cannot be written, so nothing was done: %w", err)
	}
	return nil
}

func (j *journal) Close() error { return j.file.Close() }
