package secrets

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/flanksource/commons-db/secret/keeper"
	"github.com/gofrs/flock"

	"github.com/flanksource/telltale/pkg/vault/envelope"
)

// Administrators are people of whom Need can together move the secrets to another
// machine. Keys are the public halves of a key that each has on their own Mac.
type Administrators struct {
	Need int               `json:"need"`
	Keys map[string][]byte `json:"keys"`
}

// Validate refuses one person who could do it alone, and a group that a single lost
// Mac would end.
func (a *Administrators) Validate() error {
	if a.Need < 2 || len(a.Keys) <= a.Need {
		return fmt.Errorf("recovery needs at least 2 administrators, and one more than that who has a key: not %d of %d", a.Need, len(a.Keys))
	}
	owners := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(a.Keys)) {
		if _, err := ecdh.P256().NewPublicKey(a.Keys[name]); err != nil {
			return fmt.Errorf("recovery: the key of %s: %w", name, err)
		}
		if other := owners[string(a.Keys[name])]; other != "" {
			return fmt.Errorf("recovery: %s and %s have the same key", other, name)
		}
		owners[string(a.Keys[name])] = name
	}
	return nil
}

func (a *Administrators) digest() (string, error) {
	text, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:]), nil
}

// seal splits the data key between the administrators, if there are any.
func (a *Administrators) seal(key []byte) (*envelope.Envelope, error) {
	if a == nil {
		return nil, nil
	}
	digest, err := a.digest()
	if err != nil {
		return nil, err
	}
	group := envelope.Group{Name: "administrators", Need: a.Need}
	for _, name := range slices.Sorted(maps.Keys(a.Keys)) {
		group.Members = append(group.Members, envelope.Member{Name: name, Key: a.Keys[name]})
	}
	sealed, err := envelope.Seal(envelope.Header{Secret: purpose, Version: format, Policy: digest}, []envelope.Group{group}, key)
	if err != nil {
		return nil, fmt.Errorf("recovery: %w", err)
	}
	return sealed, nil
}

// sealed reports whether e is for these administrators already.
func (a *Administrators) sealed(e *envelope.Envelope) bool {
	if a == nil || e == nil {
		return a == nil && e == nil
	}
	digest, err := a.digest()
	return err == nil && e.Policy == digest
}

// Recovery moves a file to a machine with another key. What it needs to open the
// shares of administrators is only in this process.
type Recovery struct {
	path string
	lock *flock.Flock
	file *file
	key  *ecdh.PrivateKey
	id   []byte
	text string
}

type recoveryRequest struct {
	ID       []byte             `json:"id"`
	Key      []byte             `json:"key"`
	Envelope *envelope.Envelope `json:"envelope"`
}

// Recover starts to move a file.
func Recover(path string) (*Recovery, error) {
	found, err := read(path)
	if err != nil {
		return nil, err
	}
	if found.Recovery == nil {
		return nil, fmt.Errorf("%s has no administrators who could open it", path)
	}
	r := &Recovery{path: path, lock: flock.New(path + ".lock"), file: found, id: make([]byte, 16)}
	if _, err := rand.Read(r.id); err != nil {
		return nil, err
	}
	if r.key, err = ecdh.P256().GenerateKey(rand.Reader); err != nil {
		return nil, err
	}
	text, err := json.Marshal(recoveryRequest{ID: r.id, Key: r.key.PublicKey().Bytes(), Envelope: found.Recovery})
	if err != nil {
		return nil, err
	}
	r.text = base64.RawURLEncoding.EncodeToString(text)
	return r, nil
}

// Request is for each administrator to answer with Give. It is no secret.
func (r *Recovery) Request() string { return r.text }

// Code is what an administrator has to hear from whoever is at the new machine.
// Somebody who has a copy of the file could send a request of their own.
func (r *Recovery) Code() string { return code(r.text) }

// Need is how many administrators have to answer.
func (r *Recovery) Need() int { return r.file.Recovery.Groups[0].Need }

func code(request string) string {
	sum := sha256.Sum256([]byte(request))
	text := strings.ToLower(base32.StdEncoding.EncodeToString(sum[:])[:20])
	return strings.Join([]string{text[:5], text[5:10], text[10:15], text[15:]}, "-")
}

// Give is an administrator's answer to a request, if it has the code that they
// heard.
func Give(request, heard, name string, key ecdh.KeyExchanger) (string, error) {
	if subtle.ConstantTimeCompare([]byte(code(request)), []byte(strings.ToLower(strings.TrimSpace(heard)))) != 1 {
		return "", errors.New("the request has another code: it is not from the machine that you heard it from")
	}
	text, err := base64.RawURLEncoding.DecodeString(request)
	if err != nil {
		return "", fmt.Errorf("the request: %w", err)
	}
	var asked recoveryRequest
	if err := json.Unmarshal(text, &asked); err != nil || asked.Envelope == nil {
		return "", errors.New("that is no request for a recovery")
	}
	released, err := asked.Envelope.Release(name, key, asked.Key, asked.ID)
	if err != nil {
		return "", err
	}
	answer, err := json.Marshal(released)
	return base64.RawURLEncoding.EncodeToString(answer), err
}

// Finish writes the file again for the key of this machine, with the answers of
// enough administrators.
func (r *Recovery) Finish(ctx context.Context, k keeper.Keeper, answers []string) error {
	var released []envelope.Released
	for i, answer := range answers {
		text, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(answer))
		if err != nil {
			return fmt.Errorf("answer %d: %w", i+1, err)
		}
		var share envelope.Released
		if err := json.Unmarshal(text, &share); err != nil {
			return fmt.Errorf("answer %d: %w", i+1, err)
		}
		released = append(released, share)
	}
	key, err := r.file.Recovery.Open(r.key, r.id, released)
	if err != nil {
		return err
	}
	s := &Store{path: r.path, lock: r.lock, key: key, header: *r.file}
	secrets, err := r.file.open(key)
	if err != nil {
		clear(key)
		return fmt.Errorf("%s: %w", r.path, err)
	}
	if err := s.acquire(); err != nil {
		clear(key)
		return err
	}
	if s.header.Key, err = k.Encrypt(ctx, key); err == nil {
		err = s.save(secrets)
	}
	return errors.Join(err, s.Close())
}
