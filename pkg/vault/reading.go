package vault

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ReadingHour is the longest that a reading key can be used.
const ReadingHour = time.Hour

// Reading lets another key read ledgers as somebody, until a time. That key can do
// nothing else: nobody looks for one where something is signed, approved or opened.
type Reading struct {
	Key       []byte `json:"key"`
	From      int64  `json:"from"`
	Until     int64  `json:"until"`
	Signature []byte `json:"signature"`
}

// text names the ledger of the member's own organization, which says whether the
// network is for tests.
func (r *Reading) text(by, origin string) []byte {
	return fmt.Appendf(nil, "%s\n%s\n%x\n%d %d\n", by, origin, r.Key, r.From, r.Until)
}

// NewReading has somebody sign that a key may read as them for some time. Origin is
// the ledger of their organization.
func NewReading(signer Signer, origin string, key crypto.PublicKey, from time.Time, last time.Duration) (*Reading, error) {
	point, err := Point(key)
	if err != nil {
		return nil, err
	}
	r := &Reading{Key: point, From: from.Unix(), Until: from.Add(last).Unix()}
	r.Signature, err = signer.Key.Sign(rand.Reader, signedHash("reading", r.text(signer.Name, origin)), crypto.SHA256)
	return r, err
}

// check is what a ledger does with one that claims to be of somebody, whose key is
// given.
func (r *Reading) check(by, origin string, key []byte, now time.Time) error {
	from, until := time.Unix(r.From, 0), time.Unix(r.Until, 0)
	switch last := until.Sub(from); {
	case last <= 0 || last > ReadingHour:
		return fmt.Errorf("a reading key is for %s at most, and this one is for %s", ReadingHour, last)
	case now.Before(from.Add(-Clocks)):
		return errors.New("the reading key is not of now")
	case !now.Before(until):
		return errors.New("the time of the reading key is over")
	}
	if !verifyPoint(key, "reading", r.text(by, origin), r.Signature) {
		return fmt.Errorf("nothing shows that %s let this key read", by)
	}
	return nil
}

// hourly makes a new reading key in memory each time that the last one is nearly over.
// The key of a member can be in a cloud's key service, which charges for each use and
// can be away.
type hourly struct {
	mu      sync.Mutex
	key     *ecdsa.PrivateKey
	reading *Reading
}

func (h *hourly) current(signer Signer, origin string, now time.Time) (crypto.Signer, *Reading, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	left := time.Duration(0)
	// One from the future is of a clock that went back.
	if h.reading != nil && !now.Before(time.Unix(h.reading.From, 0).Add(-Clocks)) {
		left = time.Unix(h.reading.Until, 0).Sub(now)
	}
	if left > Clocks {
		return h.key, h.reading, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	reading, err := NewReading(signer, origin, key.Public(), now, ReadingHour)
	if err != nil {
		if left > 0 {
			return h.key, h.reading, nil
		}
		return nil, nil, fmt.Errorf("start to read as %s: %w", signer.Name, err)
	}
	h.key, h.reading = key, reading
	return key, reading, nil
}
