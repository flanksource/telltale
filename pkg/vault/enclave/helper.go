package enclave

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const (
	helper = "telltale-enclave"
	// setting names another helper, for whoever works on it.
	setting = "TELLTALE_ENCLAVE"
	app     = "/Applications/Telltale vault.app/Contents/MacOS"
	// Install gets the helper too.
	Install = "brew install flanksource/tap/telltale"
)

// Code is what kept the helper from doing something.
type Code string

const (
	Cancelled      Code = "cancelled"
	Locked         Code = "locked"
	NoEnclave      Code = "no-enclave"
	NoFinger       Code = "no-finger"
	NotRecognized  Code = "not-recognized"
	FingersChanged Code = "fingers-changed"
	Unusable       Code = "unusable"
	BadRequest     Code = "bad-request"
	// NoHelper and NotMac are from here, since a helper that is not there says nothing.
	NoHelper Code = "no-helper"
	NotMac   Code = "not-mac"
)

// Error says what somebody can do about it.
type Error struct {
	Code Code
	// Said is what the system said.
	Said string
}

func (e *Error) Error() string {
	switch e.Code {
	case Cancelled:
		return "the request for your finger was cancelled, so the key was not used"
	case Locked:
		return "unlock this Mac first: its keys work only while it is unlocked, or for a service once it was"
	case NoEnclave:
		return "this Mac has no Secure Enclave: keep the keys in the keychain, with --in keychain"
	case NoFinger:
		return "Touch ID can't be used on this Mac now (" + e.Said + "): add a finger in System Settings, or open the lid"
	case NotRecognized:
		return "your finger was not recognized, so the key was not used: try again"
	case FingersChanged:
		return "the fingers of this Mac are others than when the key was made, which ended the key for good: make new keys, and have an administrator enrol them"
	case Unusable:
		return "the Secure Enclave does not take this key, which is of another Mac or damaged: make new keys, and have an administrator enrol them (" + e.Said + ")"
	case BadRequest:
		return "telltale-enclave is of another version than telltale: install both again, with `" + Install + "` (" + e.Said + ")"
	case NotMac:
		return "only a Mac has a Secure Enclave that telltale can use: keep the keys in the keychain, with --in keychain"
	case NoHelper:
		return e.Said + ": install it with `" + Install + "`"
	}
	return "the Secure Enclave: " + e.Said
}

// Is compares only codes.
func (e *Error) Is(other error) bool {
	same, ok := errors.AsType[*Error](other)
	return ok && same.Code == e.Code
}

// Find is where telltale-enclave is: next to the program that runs, where every
// download has it, then in PATH and in the vault app.
func Find() (string, error) {
	if path := os.Getenv(setting); path != "" {
		if err := runs(path); err != nil {
			return "", fmt.Errorf("%s is %s, which can't be run: %w", setting, path, err)
		}
		return path, nil
	}
	if runtime.GOOS != "darwin" {
		return "", &Error{Code: NotMac}
	}
	var places []string
	if self, err := os.Executable(); err == nil {
		// Homebrew has a link in PATH to where both programs are.
		if real, err := filepath.EvalSymlinks(self); err == nil {
			self = real
		}
		places = append(places, filepath.Join(filepath.Dir(self), helper))
	}
	if path, err := exec.LookPath(helper); err == nil {
		places = append(places, path)
	}
	for _, path := range append(places, filepath.Join(app, helper)) {
		if runs(path) == nil {
			return path, nil
		}
	}
	return "", &Error{NoHelper, "telltale-enclave isn't installed, which telltale needs for keys in the Secure Enclave"}
}

func runs(path string) error {
	info, err := os.Stat(path)
	if err == nil && (info.IsDir() || info.Mode().Perm()&0o111 == 0) {
		err = fs.ErrPermission
	}
	return err
}

// Check finds what would keep this Mac from making a key. It asks nobody for a finger.
func Check(access Access) error {
	_, err := ask(request{Op: "check", Access: access})
	return err
}

type request struct {
	Op      string `json:"op"`
	Key     []byte `json:"key,omitempty"`
	Fingers []byte `json:"fingers,omitempty"`
	Digest  []byte `json:"digest,omitempty"`
	Peer    []byte `json:"peer,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Access  Access `json:"access,omitempty"`
}

type response struct {
	Key       []byte `json:"key"`
	PublicKey []byte `json:"publicKey"`
	Fingers   []byte `json:"fingers"`
	Signature []byte `json:"signature"`
	Secret    []byte `json:"secret"`
	Code      Code   `json:"code"`
	Message   string `json:"message"`
}

func ask(r request) (*response, error) {
	path, err := Find()
	if err != nil {
		return nil, err
	}
	input, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	var stdout, stderr bytes.Buffer
	command := exec.Command(path)
	command.Stdin, command.Stdout, command.Stderr = bytes.NewReader(input), &stdout, &stderr
	ended := command.Run()
	var answer response
	if err := json.Unmarshal(stdout.Bytes(), &answer); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", path, errors.Join(ended, err), bytes.TrimSpace(stderr.Bytes()))
	}
	if answer.Code != "" {
		return nil, &Error{answer.Code, answer.Message}
	}
	if ended != nil {
		return nil, fmt.Errorf("%s: %w: %s", path, ended, bytes.TrimSpace(stderr.Bytes()))
	}
	return &answer, nil
}
