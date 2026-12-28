package setup

import (
	"encoding/base64"
	"errors"
	"strings"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// CheckOrganization is of the name of an organization that begins.
func CheckOrganization(name string) error {
	if _, _, err := ledger.ParseOrigin(ledger.Origin(ledger.Test, name)); err != nil {
		return errors.New("a name is needed, without spaces, + or /")
	}
	return nil
}

// CheckMemberName is of the name of an administrator or a member.
func CheckMemberName(name string) error {
	if name == "" || strings.ContainsAny(name, "/ \t") {
		return errors.New("a name is needed, without spaces or /")
	}
	return nil
}

// CheckLedgerURL is of where a ledger will be, which may not be known yet.
func CheckLedgerURL(address string, environment ledger.Environment) error {
	if address == "" || strings.HasPrefix(address, "https://") || environment == ledger.Test && strings.HasPrefix(address, "http://") {
		return nil
	}
	return errors.New("an https address is needed, or http for a test")
}

// ParseSignKey reads the public half of a key, as telltale vault keys prints it.
func ParseSignKey(line string) ([]byte, error) {
	point, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
	if err != nil || !vault.IsSignKey(point) {
		return nil, errors.New("that is not a signKey, which is one long line that telltale vault keys prints")
	}
	return point, nil
}
