// Package device has the key of a hub in the Secure Enclave of its Mac.
package device

import (
	"context"
	"errors"
	"fmt"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/envelope"
)

// Place is a file that Make wrote. It is of no use on another Mac.
type Place struct {
	File string `json:"file"`
}

func (p *Place) Validate() error {
	if p.File == "" {
		return errors.New("it needs the file of the key")
	}
	return nil
}

// Open refuses what was encrypted for another purpose.
func (p *Place) Open(_ context.Context, purpose string) (keeper.Keeper, error) {
	key, err := enclave.Load(p.File, "open "+purpose)
	if err != nil {
		return nil, err
	}
	exchanger, err := enclave.NewExchanger(key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.File, err)
	}
	return &envelope.Keeper{Key: exchanger, Purpose: purpose}, nil
}

// Make makes the key for a service on this Mac, and never writes over another. It
// works once somebody has logged in since the Mac started.
func (p *Place) Make(helper enclave.Helper) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return enclave.Save(p.File, func() (*enclave.Key, error) { return enclave.CreateExchange(helper, enclave.Service) })
}
