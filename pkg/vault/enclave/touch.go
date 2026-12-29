package enclave

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// Touch is one request for a finger, for everything that is done with it. The Mac asks
// at the first use, and the helper forgets the finger when it ends. It ends with this
// program too, since nothing writes to it then.
type Touch struct {
	mu      sync.Mutex
	path    string
	command *exec.Cmd
	in      io.WriteCloser
	out     *json.Decoder
	said    *bytes.Buffer
}

func (t *Touch) ask(r request) (*response, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.command == nil {
		if err := t.start(); err != nil {
			return nil, err
		}
	}
	var answer response
	err := json.NewEncoder(t.in).Encode(r)
	// A helper that ends early can still have said why.
	if read := t.out.Decode(&answer); read != nil {
		path, said := t.path, t.said
		return nil, fmt.Errorf("%s: %w: %s", path, errors.Join(t.end(), err, read), bytes.TrimSpace(said.Bytes()))
	}
	if answer.Code != "" {
		return nil, &Error{answer.Code, answer.Message}
	}
	return &answer, nil
}

func (t *Touch) start() (err error) {
	if t.path, err = Find(); err != nil {
		return err
	}
	// One that knows no serve says so, and does not wait for the end of its input.
	command, said := exec.Command(t.path, "serve"), &bytes.Buffer{}
	command.Stderr = said
	in, err := command.StdinPipe()
	if err != nil {
		return err
	}
	out, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	t.command, t.in, t.out, t.said = command, in, json.NewDecoder(out), said
	return nil
}

func (t *Touch) end() error {
	if t.command == nil {
		return nil
	}
	command := t.command
	t.command = nil
	_ = t.in.Close()
	return command.Wait()
}

// Close has the next use ask for a finger again.
func (t *Touch) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.end()
}
