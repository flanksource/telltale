package recording

import (
	"errors"
	"fmt"

	"github.com/flanksource/commons/logger"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
)

const (
	// maxSecrets and maxSecretBytes bound what every text is searched for.
	maxSecrets     = 1000
	maxSecretBytes = 256 << 10
)

// errUnmaskable is a job whose secrets cannot be masked within the limits. It
// says which limit, and nothing of the secrets.
var errUnmaskable = errors.New("the job's secrets cannot be masked")

// newMask replaces the job's secret values, then what looks like a secret.
// The values live in the returned function and nowhere else.
func newMask(values []string) (func(string) string, error) {
	if len(values) > maxSecrets {
		return nil, fmt.Errorf("%w: there are more than %d", errUnmaskable, maxSecrets)
	}
	total := 0
	for _, value := range values {
		if len(value) > processcapture.MaxSecretBytes {
			return nil, fmt.Errorf("%w: one is longer than %d bytes", errUnmaskable, processcapture.MaxSecretBytes)
		}
		total += len(value)
	}
	if total > maxSecretBytes {
		return nil, fmt.Errorf("%w: they are longer than %d bytes together", errUnmaskable, maxSecretBytes)
	}
	forms := logger.SecretForms(values...)
	return func(text string) string {
		return logger.StripSecretsFromCommand(logger.StripKnownSecrets(text, forms))
	}, nil
}
