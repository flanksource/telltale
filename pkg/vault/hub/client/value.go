package client

import (
	"bytes"
	"context"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
)

// Value is a secret that a program needs as it is, such as the password of a
// database. The last one stays in use while the hub is away.
type Value struct {
	Hub    *Hub
	Secret string

	mu      sync.Mutex
	version int
	value   []byte
}

// Load asks whether there is another value, and reports whether there was.
func (v *Value) Load(ctx context.Context) (bool, error) {
	v.mu.Lock()
	have := v.version
	v.mu.Unlock()
	var given secrets.Value
	if err := v.Hub.Do(ctx, secrets.Get, secrets.Ask{Name: v.Secret, Have: have}, &given); err != nil {
		return false, err
	}
	if given.Version == have {
		return false, nil
	}
	if given.Version == 0 || len(given.Value) == 0 {
		return false, errNothing
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	clear(v.value)
	v.version, v.value = given.Version, given.Value
	return true, nil
}

// Get is a copy of the value that was loaded last, or nil.
func (v *Value) Get() []byte {
	v.mu.Lock()
	defer v.mu.Unlock()
	return bytes.Clone(v.value)
}

// Follow loads the value now and then until the context ends. It says each time what
// came of it: that there is another value, or why it could not ask.
func (v *Value) Follow(ctx context.Context, every time.Duration, said func(changed bool, err error)) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if changed, err := v.Load(ctx); changed || err != nil && ctx.Err() == nil {
				said(changed, err)
			}
		}
	}
}
