package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// keptHost is what the database has of a hosted ledger.
type keptHost struct {
	who
	account   string
	network   *vault.Network
	seed      []byte
	confirmed bool
	at        time.Time
}

// host is a ledger that the hub runs.
type host struct {
	who
	hub          *Hub
	organization string
	account      string
	at           time.Time
	busy         atomic.Bool
	// confirmed is guarded by the hub's hosting.
	confirmed bool
	directory string
	seed      []byte
	log       *ledger.Log

	// failed is why it could not be opened. Its name stays taken.
	failed error

	// mu is only for these, and never held while somebody reads or writes.
	mu     sync.Mutex
	keeper *vault.Keeper
	gone   bool
}

// now is who decides at the moment, or nil if the ledger does not answer.
func (o *host) now() *vault.Keeper {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.gone || o.failed != nil {
		return nil
	}
	return o.keeper
}

// host is the one with an origin, or nil.
func (h *Hub) host(origin string) *host {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hostings[origin]
}

func (h *Hub) hosted() map[string]*host {
	h.mu.Lock()
	defer h.mu.Unlock()
	return maps.Clone(h.hostings)
}

// openHost runs a ledger with a network, which can have others by now than when it
// began. It begins one that is empty.
func (h *Hub) openHost(ctx context.Context, k keptHost, network *vault.Network) (*host, error) {
	environment, organization, err := ledger.ParseOrigin(k.ledger)
	if err != nil {
		return nil, err
	}
	folder := sha256.Sum256([]byte(k.ledger + "\n" + k.genesis))
	one := &host{who: k.who, hub: h, organization: organization, account: k.account, at: k.at, confirmed: k.confirmed, directory: filepath.Join(h.options.Directory, "hosted", hex.EncodeToString(folder[:16]))}
	if one.seed, err = h.options.Key.Decrypt(ctx, k.seed); err != nil {
		return nil, fmt.Errorf("the key of %s: %w", k.ledger, err)
	}
	if one.log, err = ledger.OpenLog(ledger.Options{Environment: environment, Organization: organization, Directory: filepath.Join(one.directory, "ledger"), Seed: one.seed, Refresh: checkpointsLast, Now: h.options.Now,
		Witnesses: one.witnesses}); err != nil {
		return nil, err
	}
	set, err := one.prepare(network)
	if err != nil {
		return nil, err
	}
	set()
	if entries, _ := one.log.Size(); entries > 0 {
		return one, nil
	}
	if _, err := one.log.Append(ctx, k.network.Find(organization).First); err != nil {
		return nil, fmt.Errorf("begin the ledger: %w", err)
	}
	return one, nil
}

// maxOthers is how many organizations and witnesses a hosted ledger can have the hub ask.
const maxOthers = 20

func (o *host) witnesses(entries []ledger.Entry) map[string]ledger.Asked {
	keeper := o.now()
	if keeper == nil {
		return nil
	}
	all := keeper.Witnesses(entries)
	for _, name := range slices.Sorted(maps.Keys(all))[min(len(all), maxOthers):] {
		delete(all, name)
	}
	return all
}

// prepare checks that the ledger can go on with the organizations of a network. Nothing
// changes before set is called, which cannot fail.
func (o *host) prepare(network *vault.Network) (set func(), err error) {
	if len(network.Organizations) > maxOthers {
		return nil, refuse(http.StatusBadRequest, "a ledger here can have a network of %d organizations", maxOthers)
	}
	next, err := vault.NewKeeper(vault.KeeperOptions{Network: network, Log: o.log, Organization: o.organization, Seed: o.seed, Directory: filepath.Join(o.directory, "others"), Client: o.hub.options.Client, Now: o.hub.options.Now})
	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.keeper = next
	}, err
}

func (o *host) follow(ctx context.Context) error {
	if keeper := o.now(); keeper != nil {
		return keeper.Follow(ctx)
	}
	return nil
}

// remove ends it. Whoever still reads or writes finds nothing any more.
func (o *host) remove() error {
	o.mu.Lock()
	o.gone = true
	o.mu.Unlock()
	return os.RemoveAll(o.directory)
}

func (o *host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	keeper := o.now()
	if keeper == nil {
		http.Error(w, "this ledger does not answer now", http.StatusServiceUnavailable)
		return
	}
	ledger.Handler{Path: pathOf(o.ledger), Log: o.log, Admit: o.admit(keeper), Reader: keeper.Reader}.ServeHTTP(w, r)
}

// admit has a full ledger take only what takes somebody out. A tenth more room is for
// that, which nobody gets past.
func (o *host) admit(keeper *vault.Keeper) func(context.Context, ledger.Entry) error {
	return func(ctx context.Context, e ledger.Entry) error {
		if err := keeper.Admit(ctx, e); err != nil {
			return err
		}
		most := o.hub.options.Hosting
		entries, size := o.log.Size()
		size += int64(len(e.Content))
		if entries < most.Entries && size <= most.Bytes {
			return nil
		}
		kind, err := vault.KindOf(e)
		if err != nil {
			return err
		}
		if (kind == vault.KindSuspend || kind == vault.KindAdministrators) && entries <= most.Entries+most.Entries/10+10 && size <= most.Bytes+most.Bytes/10 {
			return nil
		}
		return fmt.Errorf("this ledger is full: it has %d entries", entries)
	}
}

// ledgers answers for every hosted ledger.
func (h *Hub) ledgers(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, wire.Hosted), "/", 3)
	if len(parts) == 3 {
		if one := h.host(ledger.Origin(ledger.Environment(parts[0]), parts[1])); one != nil {
			one.ServeHTTP(w, r)
			return
		}
	}
	http.NotFound(w, r)
}

// near reaches the ledgers that this hub hosts without going out and in again.
type near struct {
	hub  *Hub
	base string
	next http.RoundTripper
}

func (n *near) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.URL.String(), n.base) {
		return n.next.RoundTrip(r)
	}
	inside := r.Clone(r.Context())
	if r.Body != nil {
		body, err := io.ReadAll(r.Body)
		if err = errors.Join(err, r.Body.Close()); err != nil {
			return nil, err
		}
		inside.Body = io.NopCloser(bytes.NewReader(body))
	} else {
		inside.Body = http.NoBody
	}
	answered := make(chan *http.Response, 1)
	go func() {
		answer := httptest.NewRecorder()
		n.hub.ledgers(answer, inside)
		answered <- answer.Result()
	}()
	select {
	case answer := <-answered:
		answer.Request = r
		return answer, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}
