package join

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// The list is the EFF's long one for passphrases, under CC BY 3.0:
// https://www.eff.org/deeplinks/2016/07/new-wordlists-random-passphrases
//
//go:embed words.txt
var embedded string

var list = strings.Fields(embedded)

// Words are an invite. The first finds it, and may be known to anybody. The
// others are the password.
type Words [3]string

// NewWords picks an invite's words.
func NewWords() (w Words, err error) {
	for i := range w {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(list))))
		if err != nil {
			return w, err
		}
		w[i] = list[n.Int64()]
	}
	return w, nil
}

// ParseWords reads what somebody typed. It names a word that cannot be right,
// since a wrong one costs the invite.
func ParseWords(text string) (w Words, err error) {
	typed := strings.Fields(strings.ToLower(text))
	if len(typed) != len(w) {
		return w, fmt.Errorf("an invite has %d words, not %d", len(w), len(typed))
	}
	for _, word := range typed {
		if _, known := slices.BinarySearch(list, word); !known {
			return w, fmt.Errorf("%q is not a word of any invite", word)
		}
	}
	return Words(typed), nil
}

func (w Words) String() string   { return strings.Join(w[:], " ") }
func (w Words) password() []byte { return []byte(w[1] + " " + w[2]) }

// Place is where an organization's vault is, as /.well-known/telltale-vault on
// its domain says.
type Place struct {
	Hub string `json:"hub"`
	// Ledger is the origin of the organization's ledger, and Genesis the digest
	// of its first entry.
	Ledger  string `json:"ledger"`
	Genesis string `json:"genesis"`
}

func (p Place) channel(first string) []byte {
	return lvCat([]byte("telltale vault join v1"), []byte(p.Ledger), []byte(p.Genesis), []byte(first))
}

const scheme = "telltale-vault"

// Link is an invite for a QR code. Whoever sees it can join.
func Link(p Place, w Words) string {
	query := url.Values{"hub": {p.Hub}, "ledger": {p.Ledger}, "genesis": {p.Genesis}, "words": {w.String()}}
	return (&url.URL{Scheme: scheme, Opaque: "join", RawQuery: query.Encode()}).String()
}

// ParseLink reads a Link.
func ParseLink(link string) (p Place, w Words, err error) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != scheme || u.Opaque != "join" {
		return p, w, errors.New("that is not an invite to a vault")
	}
	query := u.Query()
	p = Place{Hub: query.Get("hub"), Ledger: query.Get("ledger"), Genesis: query.Get("genesis")}
	if p.Hub == "" || p.Ledger == "" || p.Genesis == "" {
		return p, w, errors.New("the invite does not say which vault it is to")
	}
	w, err = ParseWords(query.Get("words"))
	return p, w, err
}

// Mark is what two screens show of a vault's first entry, for somebody to see that they
// mean the same one.
func Mark(genesis string) string {
	sum := sha256.Sum256([]byte("telltale vault mark v1\n" + genesis))
	word := func(from int) string {
		return list[int(binary.BigEndian.Uint32(sum[from:]))%len(list)]
	}
	return fmt.Sprintf("%s %s %02d", word(0), word(4), binary.BigEndian.Uint32(sum[8:])%100)
}

// IsWord reports whether an invite can have a word.
func IsWord(word string) bool {
	_, known := slices.BinarySearch(list, word)
	return known
}

// Check finds a place that a device should not join: anybody could read what goes
// to a hub without HTTPS, and only a test may do without.
func (p Place) Check() error {
	environment, _, err := ledger.ParseOrigin(p.Ledger)
	if err != nil {
		return err
	}
	u, err := url.Parse(p.Hub)
	if err != nil {
		return err
	}
	if u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || environment != ledger.Test) {
		return fmt.Errorf("%q is not the https address of a hub", p.Hub)
	}
	if p.Genesis == "" {
		return errors.New("nothing says which vault that is")
	}
	return nil
}
