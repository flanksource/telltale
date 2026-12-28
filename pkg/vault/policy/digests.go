package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

const (
	// MostDigests is how many one request can have signed: more than anybody reads
	// before they approve would hide something.
	MostDigests = 256

	longestName = 200
)

// Digest is something to sign. Its name is what whoever asks calls it, and nothing
// proves that the digest is of that.
type Digest struct {
	Name   string
	SHA256 [sha256.Size]byte
}

// ParseDigests reads what shasum -a 256 prints: a digest and a name on each line. It
// takes all of them or none, and no name that could show something else than it is.
func ParseDigests(list string) ([]Digest, error) {
	if list == "" {
		return nil, errors.New("there is no digest")
	}
	lines := strings.Split(strings.TrimSuffix(list, "\n"), "\n")
	if len(lines) > MostDigests {
		return nil, fmt.Errorf("there are %d digests, and %d at most", len(lines), MostDigests)
	}
	digests := make([]Digest, 0, len(lines))
	names := map[string]bool{}
	for i, line := range lines {
		d, err := parseDigest(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if names[d.Name] {
			return nil, fmt.Errorf("line %d: two digests are named %q", i+1, d.Name)
		}
		names[d.Name] = true
		digests = append(digests, d)
	}
	return digests, nil
}

func parseDigest(line string) (Digest, error) {
	const digits = 2 * sha256.Size
	// Between them are a space, and another or a * for a file that was read as binary.
	if len(line) < digits+3 || line[digits] != ' ' || (line[digits+1] != ' ' && line[digits+1] != '*') {
		return Digest{}, fmt.Errorf("it is not %d hexadecimal digits, two spaces and a name", digits)
	}
	d := Digest{Name: line[digits+2:]}
	if _, err := hex.Decode(d.SHA256[:], []byte(line[:digits])); err != nil || line[:digits] != strings.ToLower(line[:digits]) {
		return Digest{}, fmt.Errorf("the digest is not %d hexadecimal digits in small letters", digits)
	}
	hidden := func(r rune) bool { return !unicode.IsPrint(r) || r == unicode.ReplacementChar }
	if len(d.Name) > longestName || strings.TrimSpace(d.Name) != d.Name || strings.ContainsFunc(d.Name, hidden) {
		return Digest{}, fmt.Errorf("the name %q has more than %d bytes, a space at an end or something that cannot be seen", d.Name, longestName)
	}
	return d, nil
}

// validateInput finds a request that cannot be done, before anybody approves it.
func (k OperationKind) validateInput(input map[string]any) error {
	if k != SignBatch {
		return nil
	}
	list, isText := input["digests"].(string)
	if !isText {
		return errors.New("the request needs digests")
	}
	if len(input) > 1 {
		return fmt.Errorf("%s takes only digests", k)
	}
	if _, err := ParseDigests(list); err != nil {
		return fmt.Errorf("digests: %w", err)
	}
	return nil
}
