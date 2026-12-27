// Package azurekeyvault has a key in Azure Key Vault.
package azurekeyvault

import (
	"context"

	"github.com/flanksource/commons-db/connection"
	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/keys/internal/cloud"
)

// Place is set up as commons-db's connection is.
type Place struct {
	connection.AzureKeyVault `json:",inline"`
}

func (p *Place) Validate() error { return cloud.Validate(p.KeyID) }

func (p *Place) Open(ctx context.Context, _ string) (keeper.Keeper, error) {
	return cloud.Open(ctx, p.KeyID, &p.AzureKeyVault)
}
