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

// ReadHourly is how somebody reads for an hour with one signature.
type ReadHourly struct {
	// Key lets a reading key read. It is that of the signer, and without one it is the
	// signer's own. A person's asks for a finger, and says there that this is to read.
	Key crypto.Signer
	// Kept has the reading key, for the next program to use. Without it, the key is only
	// in memory.
	Kept ReadingKeys
	// Quiet has reading fail with ErrReadingOver where Key would be needed.
	Quiet bool
}

// ErrReadingOver is for who reads without asking anybody for a finger.
var ErrReadingOver = errors.New("reading your vault needs your finger again: any other telltale vault command asks for it")

// ReadingKeys makes and keeps the key of one reading hour.
type ReadingKeys interface {
	New() (crypto.Signer, error)
	// Load gives nothing where nothing is kept.
	Load() (crypto.Signer, *Reading, error)
	// Save is for the key that New gave last.
	Save(reading *Reading) error
}

// inMemory is for a program that runs for long.
type inMemory struct{}

func (inMemory) New() (crypto.Signer, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}
func (inMemory) Load() (crypto.Signer, *Reading, error) { return nil, nil, nil }
func (inMemory) Save(*Reading) error                    { return nil }

// hourly makes a new reading key each time that the last one is nearly over. The key
// of a member can be in a cloud's key service, which charges for each use and can be
// away, or need a finger.
type hourly struct {
	ReadHourly

	mu      sync.Mutex
	key     crypto.Signer
	reading *Reading
}

func (h *hourly) current(signer Signer, origin string, now time.Time) (crypto.Signer, *Reading, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Kept == nil {
		h.Kept = inMemory{}
	}
	if h.Key != nil {
		signer.Key = h.Key
	}
	if h.reading == nil {
		if err := h.load(signer, origin, now); err != nil {
			return nil, nil, err
		}
	}
	left := time.Duration(0)
	// One from the future is of a clock that went back.
	if h.reading != nil && !now.Before(time.Unix(h.reading.From, 0).Add(-Clocks)) {
		left = time.Unix(h.reading.Until, 0).Sub(now)
	}
	if left > Clocks {
		return h.key, h.reading, nil
	}
	if h.Quiet {
		return nil, nil, ErrReadingOver
	}
	key, reading, err := h.begin(signer, origin, now)
	if err != nil {
		if left > 0 {
			return h.key, h.reading, nil
		}
		return nil, nil, fmt.Errorf("start to read as %s: %w", signer.Name, err)
	}
	h.key, h.reading = key, reading
	return key, reading, h.Kept.Save(reading)
}

// load takes what is kept only if a ledger would: it can be of another key or network.
func (h *hourly) load(signer Signer, origin string, now time.Time) error {
	key, reading, err := h.Kept.Load()
	if err != nil || reading == nil {
		return err
	}
	point, err := Point(signer.Key.Public())
	if err != nil {
		return err
	}
	if reading.check(signer.Name, origin, point, now) == nil {
		h.key, h.reading = key, reading
	}
	return nil
}

func (h *hourly) begin(signer Signer, origin string, now time.Time) (crypto.Signer, *Reading, error) {
	key, err := h.Kept.New()
	if err != nil {
		return nil, nil, err
	}
	reading, err := NewReading(signer, origin, key.Public(), now, ReadingHour)
	return key, reading, err
}
