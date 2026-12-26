package session

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Secrets keeps one secret of this person on this device.
type Secrets interface {
	// Load is nil if there is none.
	Load() ([]byte, error)
	Save(secret []byte) error
}

// Default is the keychain on macOS, and elsewhere a file.
func Default(file string) Secrets {
	if runtime.GOOS == "darwin" {
		return Keychain{}
	}
	return File(file)
}

// File keeps a secret in a file that only its owner can read.
type File string

func (f File) Load() ([]byte, error) {
	data, err := os.ReadFile(string(f))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (f File) Save(secret []byte) error {
	if err := os.MkdirAll(filepath.Dir(string(f)), 0o700); err != nil {
		return err
	}
	// CreateTemp gives it mode 0600.
	next, err := os.CreateTemp(filepath.Dir(string(f)), ".session-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(next.Name()) }()
	_, err = next.Write(secret)
	if err := errors.Join(err, next.Sync(), next.Close()); err != nil {
		return err
	}
	return os.Rename(next.Name(), string(f))
}

// Keychain keeps a secret in the user's keychain, or the one in File. Without
// cgo, it goes through macOS's own command.
type Keychain struct{ File string }

const (
	security        = "/usr/bin/security"
	keychainService = "telltale-access"
	keychainAccount = "session"
	// security cuts a longer line in two, and prints the second part.
	maxLine = 4000
	// notFound is errSecItemNotFound as an exit code.
	notFound = 44
)

func (k Keychain) in(args ...string) []string {
	if k.File != "" {
		args = append(args, k.File)
	}
	return args
}

func (k Keychain) Load() ([]byte, error) {
	text, err := exec.Command(security, k.in("find-generic-password", "-a", keychainAccount, "-s", keychainService, "-w")...).Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == notFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the sign-in from the keychain (is it locked?): %w", err)
	}
	secret, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(text)))
	if err != nil {
		return nil, fmt.Errorf("the item %[1]s in the keychain is damaged: delete it with `security delete-generic-password -s %[1]s`, then sign in again", keychainService)
	}
	return secret, nil
}

// Save gives the secret on standard input, since every process can read the
// arguments of another. It tells nothing that security prints, which can be the
// secret.
func (k Keychain) Save(secret []byte) error {
	line := fmt.Sprintf("add-generic-password -U -a %s -s %s -w %s", keychainAccount, keychainService, base64.StdEncoding.EncodeToString(secret))
	if k.File != "" {
		line += fmt.Sprintf(" %q", k.File)
	}
	if len(line) > maxLine {
		return errors.New("the sign-in is too long for the keychain")
	}
	command := exec.Command(security, "-i")
	command.Stdin = bytes.NewBufferString(line + "\n")
	if err := command.Run(); err != nil {
		return fmt.Errorf("keep the sign-in in the keychain (is it locked?): %w", err)
	}
	return nil
}
