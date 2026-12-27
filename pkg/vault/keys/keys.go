// Package keys opens the key that protects what a hub stores. Each place that a
// key can be in is a package of its own below this one, and package places has
// all of them.
package keys

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/flanksource/commons-db/secret/keeper"
)

// Place is somewhere that a key can be, with its settings.
type Place interface {
	// Validate finds settings that cannot work, without using the key.
	Validate() error
	// Open gives the key for one purpose.
	Open(ctx context.Context, purpose string) (keeper.Keeper, error)
}

// Registry makes empty settings of each place, by the name that they have in a
// file.
type Registry map[string]func() Place

// Read takes settings in JSON, which name one place.
func (r Registry) Read(settings []byte) (Place, error) {
	var named map[string]json.RawMessage
	if err := json.Unmarshal(settings, &named); err != nil {
		return nil, fmt.Errorf("where the key is: %w", err)
	}
	known := strings.Join(slices.Sorted(maps.Keys(r)), ", ")
	if len(named) != 1 {
		return nil, fmt.Errorf("the key is in one place, not %d: give one of %s", len(named), known)
	}
	name := slices.Collect(maps.Keys(named))[0]
	empty := r[name]
	if empty == nil {
		return nil, fmt.Errorf("a key cannot be in %q: give one of %s", name, known)
	}
	place := empty()
	decoder := json.NewDecoder(bytes.NewReader(named[name]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(place); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := place.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return place, nil
}

// Open gives a place's key for one purpose, after a test that it works: one that
// is gone, or may not be used, has to show before anything depends on it.
func Open(ctx context.Context, place Place, purpose string) (keeper.Keeper, error) {
	if purpose == "" {
		return nil, errors.New("a key needs a purpose")
	}
	k, err := place.Open(ctx, purpose)
	if err != nil {
		return nil, err
	}
	if err := try(ctx, k, purpose); err != nil {
		return nil, errors.Join(fmt.Errorf("try the key for %s: %w", purpose, err), k.Close())
	}
	return k, nil
}

func try(ctx context.Context, k keeper.Keeper, purpose string) error {
	sealed, err := k.Encrypt(ctx, []byte(purpose))
	if err != nil {
		return err
	}
	opened, err := k.Decrypt(ctx, sealed)
	if err != nil {
		return err
	}
	if string(opened) != purpose {
		return errors.New("it gives back something else than it got")
	}
	return nil
}
