// Package secrets keeps secrets for the programs of a private network, and rather
// uses one for them than give it out. Rules say who may do what, and a log has every
// attempt before it is answered.
package secrets

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"
	"github.com/gofrs/flock"

	"github.com/flanksource/telltale/pkg/vault/envelope"
)

const (
	format  = 1
	largest = 64 << 10
	// purpose is what the key of a hub is for.
	purpose = "hub secrets"
)

// ErrNotFound is for a secret, version or operation that is not there.
var ErrNotFound = errors.New("not found")

var named = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}$`)

// file is what is on disk. Its data key encrypts the names and values, and is
// itself encrypted by the hub's key, and split between the administrators.
type file struct {
	Format     int                `json:"format"`
	Key        []byte             `json:"key"`
	Recovery   *envelope.Envelope `json:"recovery,omitempty"`
	Nonce      []byte             `json:"nonce"`
	Ciphertext []byte             `json:"ciphertext"`
}

type secret struct {
	Active int `json:"active"`
	// Last is the highest number that was ever used.
	Last     int             `json:"last"`
	Versions map[int]version `json:"versions"`
}

type version struct {
	Value []byte    `json:"value"`
	Made  time.Time `json:"made"`
	By    string    `json:"by"`
}

// Info is what there is of a secret, without its values.
type Info struct {
	Name     string        `json:"name"`
	Active   int           `json:"active"`
	Versions []VersionInfo `json:"versions"`
}

// VersionInfo is who added a version, and when.
type VersionInfo struct {
	Version int       `json:"version"`
	Made    time.Time `json:"made"`
	By      string    `json:"by"`
}

// Store is a file with secrets. One process at a time can have it open.
type Store struct {
	path string
	lock *flock.Flock

	mu      sync.Mutex
	key     []byte
	header  file
	secrets map[string]*secret
}

// Record writes an attempt on a version down. Nothing happens if it fails.
type Record func(version int) error

// OpenStore opens a file with the hub's key, or makes a new one. Administrators, if
// they are given, are who can open it without that key.
func OpenStore(ctx context.Context, path string, k keeper.Keeper, administrators *Administrators) (_ *Store, err error) {
	s := &Store{path: path, lock: flock.New(path + ".lock"), secrets: map[string]*secret{}}
	if err := s.acquire(); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Close())
		}
	}()
	found, err := read(path)
	if errors.Is(err, fs.ErrNotExist) {
		s.key = make([]byte, 32)
		if _, err := rand.Read(s.key); err != nil {
			return nil, err
		}
		s.header.Format = format
		if s.header.Key, err = k.Encrypt(ctx, s.key); err != nil {
			return nil, fmt.Errorf("protect the secrets: %w", err)
		}
		if s.header.Recovery, err = administrators.seal(s.key); err != nil {
			return nil, err
		}
		return s, s.save(s.secrets)
	}
	if err != nil {
		return nil, err
	}
	if s.key, err = k.Decrypt(ctx, found.Key); err != nil {
		return nil, fmt.Errorf("%s: this hub's key does not open it: %w", path, err)
	}
	if s.secrets, err = found.open(s.key); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.header = *found
	if administrators.sealed(found.Recovery) {
		return s, nil
	}
	if s.header.Recovery, err = administrators.seal(s.key); err != nil {
		return nil, err
	}
	return s, s.save(s.secrets)
}

func (s *Store) acquire() error {
	held, err := s.lock.TryLock()
	if err != nil {
		return fmt.Errorf("%s: %w", s.path, err)
	}
	if !held {
		return fmt.Errorf("another hub has %s open", s.path)
	}
	return nil
}

// Close lets another process open the file.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.key)
	s.key, s.secrets = nil, nil
	return s.lock.Unlock()
}

func read(path string) (*file, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var found file
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&found); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if found.Format != format {
		return nil, fmt.Errorf("%s has format %d, and this hub knows %d", path, found.Format, format)
	}
	return &found, nil
}

// cipher also has what the ciphertext is bound to: everything else in the file.
func (f *file) cipher(key []byte) (cipher.AEAD, []byte, error) {
	bound, err := json.Marshal(file{Format: f.Format, Key: f.Key, Recovery: f.Recovery})
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	return aead, bound, err
}

func (f *file) open(key []byte) (map[string]*secret, error) {
	aead, bound, err := f.cipher(key)
	if err != nil {
		return nil, err
	}
	if len(f.Nonce) != aead.NonceSize() {
		return nil, errors.New("it was changed")
	}
	plain, err := aead.Open(nil, f.Nonce, f.Ciphertext, bound)
	if err != nil {
		return nil, errors.New("it was changed, or is of another hub")
	}
	defer clear(plain)
	secrets := map[string]*secret{}
	return secrets, json.Unmarshal(plain, &secrets)
}

// save replaces the file as a whole, so that a crash leaves the old or the new.
func (s *Store) save(secrets map[string]*secret) error {
	next := s.header
	aead, bound, err := next.cipher(s.key)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(secrets)
	if err != nil {
		return err
	}
	defer clear(plain)
	next.Nonce = make([]byte, aead.NonceSize())
	if _, err := rand.Read(next.Nonce); err != nil {
		return err
	}
	next.Ciphertext = aead.Seal(nil, next.Nonce, plain, bound)
	text, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := replace(s.path, text); err != nil {
		return fmt.Errorf("keep the secrets: %w", err)
	}
	s.header, s.secrets = next, secrets
	return nil
}

func replace(path string, text []byte) (err error) {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, filepath.Base(path)+".new-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(temporary.Name())
		}
	}()
	_, err = temporary.Write(text)
	if err = errors.Join(err, temporary.Sync(), temporary.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return err
	}
	opened, err := os.Open(directory)
	if err != nil {
		return err
	}
	return errors.Join(opened.Sync(), opened.Close())
}

func (s *Store) find(name string) (*secret, error) {
	if s.key == nil {
		return nil, errors.New("the secrets are closed")
	}
	found := s.secrets[name]
	if found == nil {
		return nil, fmt.Errorf("secret %s: %w", name, ErrNotFound)
	}
	return found, nil
}

// changed is every secret, with a copy of one that can be changed. The file has to
// take it before anybody sees it.
func (s *Store) changed(name string) (map[string]*secret, *secret) {
	next := maps.Clone(s.secrets)
	one := &secret{Versions: map[int]version{}}
	if old := s.secrets[name]; old != nil {
		one.Active, one.Last = old.Active, old.Last
		maps.Copy(one.Versions, old.Versions)
	}
	next[name] = one
	return next, one
}

// Names are those of every secret, in order.
func (s *Store) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.secrets))
}

// Info describes a secret.
func (s *Store) Info(name string) (*Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, err := s.find(name)
	if err != nil {
		return nil, err
	}
	info := &Info{Name: name, Active: found.Active}
	for _, number := range slices.Sorted(maps.Keys(found.Versions)) {
		info.Versions = append(info.Versions, VersionInfo{Version: number, Made: found.Versions[number].Made, By: found.Versions[number].By})
	}
	return info, nil
}

// Active gives the active version of a secret, which the caller clears.
func (s *Store) Active(name string, record Record) (number int, value []byte, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, err := s.find(name)
	if err != nil {
		return 0, nil, errors.Join(err, record(0))
	}
	if err := record(found.Active); err != nil {
		return 0, nil, err
	}
	return found.Active, bytes.Clone(found.Versions[found.Active].Value), nil
}

// Added is a version to add, by whom and when.
type Added struct {
	Name  string
	Value []byte
	By    string
	At    time.Time
}

// Put adds a version. Only the first is active at once.
func (s *Store) Put(added Added, record Record) (int, error) {
	if len(added.Value) == 0 || len(added.Value) > largest {
		return 0, fmt.Errorf("a secret has 1 to %d bytes, not %d", largest, len(added.Value))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key == nil {
		return 0, errors.New("the secrets are closed")
	}
	next, one := s.changed(added.Name)
	one.Last++
	if one.Active == 0 {
		one.Active = one.Last
	}
	one.Versions[one.Last] = version{Value: bytes.Clone(added.Value), Made: added.At.UTC(), By: added.By}
	if err := record(one.Last); err != nil {
		return 0, err
	}
	return one.Last, s.save(next)
}

// Replace adds a version in place of another, which is gone then, and active if that
// one still is.
func (s *Store) Replace(number int, added Added) (int, error) {
	if len(added.Value) == 0 || len(added.Value) > largest {
		return 0, fmt.Errorf("a secret has 1 to %d bytes, not %d", largest, len(added.Value))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, err := s.find(added.Name)
	if err != nil {
		return 0, err
	}
	if _, there := found.Versions[number]; !there {
		return 0, fmt.Errorf("version %d of %s: %w", number, added.Name, ErrNotFound)
	}
	next, one := s.changed(added.Name)
	one.Last++
	if one.Active == number {
		one.Active = one.Last
	}
	delete(one.Versions, number)
	one.Versions[one.Last] = version{Value: bytes.Clone(added.Value), Made: added.At.UTC(), By: added.By}
	return one.Last, s.save(next)
}

// Activate makes a version the one that everybody gets.
func (s *Store) Activate(name string, number int, record Record) error {
	return s.change(name, number, record, func(one *secret) error {
		one.Active = number
		return nil
	})
}

// Delete removes a version that is not active. Its number is never used again.
func (s *Store) Delete(name string, number int, record Record) error {
	return s.change(name, number, record, func(one *secret) error {
		if one.Active == number {
			return fmt.Errorf("version %d of %s is active: activate another first", number, name)
		}
		delete(one.Versions, number)
		return nil
	})
}

func (s *Store) change(name string, number int, record Record, apply func(*secret) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := record(number); err != nil {
		return err
	}
	found, err := s.find(name)
	if err != nil {
		return err
	}
	if _, there := found.Versions[number]; !there {
		return fmt.Errorf("version %d of %s: %w", number, name, ErrNotFound)
	}
	next, one := s.changed(name)
	if err := apply(one); err != nil {
		return err
	}
	return s.save(next)
}
