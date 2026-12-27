// Package insecure has a key in a file, for tests. Whoever has the file and what
// it protects can read all of it.
package insecure

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/flanksource/commons-db/secret/keeper"
)

// Place is a file with 32 bytes in URL-safe base64.
type Place struct {
	File string `json:"file"`
}

func (p *Place) Validate() error {
	if p.File == "" {
		return errors.New("it needs the file of the key")
	}
	return nil
}

func (p *Place) Open(context.Context, string) (keeper.Keeper, error) {
	data, err := os.ReadFile(p.File)
	if err != nil {
		return nil, err
	}
	k, err := keeper.NewLocalFromBase64(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.File, err)
	}
	return k, nil
}
