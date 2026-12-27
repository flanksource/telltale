// Package places has every place that a key can be in.
package places

import (
	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/keys/awskms"
	"github.com/flanksource/telltale/pkg/vault/keys/azurekeyvault"
	"github.com/flanksource/telltale/pkg/vault/keys/device"
	"github.com/flanksource/telltale/pkg/vault/keys/gcpkms"
	"github.com/flanksource/telltale/pkg/vault/keys/insecure"
)

// All are by their names in a file of settings.
var All = keys.Registry{
	"enclave":       func() keys.Place { return &device.Place{} },
	"awsKMS":        func() keys.Place { return &awskms.Place{} },
	"gcpKMS":        func() keys.Place { return &gcpkms.Place{} },
	"azureKeyVault": func() keys.Place { return &azurekeyvault.Place{} },
	"insecure":      func() keys.Place { return &insecure.Place{} },
}
