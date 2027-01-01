// Package kinds has every operation that a hub can do with a secret.
package kinds

import (
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/apns"
	"github.com/flanksource/telltale/pkg/vault/operation/call"
	"github.com/flanksource/telltale/pkg/vault/operation/github"
	"github.com/flanksource/telltale/pkg/vault/operation/oauth"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
)

// All are by their names in a file of settings.
var All = operation.Registry{
	"sign":       func() operation.Operation { return &sign.Operation{} },
	"sign-batch": func() operation.Operation { return &sign.Batch{} },
	"github":     func() operation.Operation { return &github.Operation{} },
	"apns":       func() operation.Operation { return &apns.Operation{} },
	"oauth":      func() operation.Operation { return &oauth.Operation{} },
	"http":       func() operation.Operation { return &call.Operation{} },
}
