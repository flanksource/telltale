package hub

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/join"
)

const (
	// invitesLast is the longest that an invite can be open.
	invitesLast = 15 * time.Minute
	// maxInvites is how many of one organization can be open.
	maxInvites = 50
	// maxMisses is how many wrong first words an organization's devices can try in a
	// minute, so that nobody goes through all of them to use up its invites.
	maxMisses = 30
	// maxMessage is how large one can be.
	maxMessage = 512 << 10
	// patience is how long a request for a message waits.
	patience = 25 * time.Second
)

// side is one of the two that a mailbox is between.
type side int

const (
	administrator side = iota
	device
)

// writer is who sends each message.
var writer = map[join.Message]side{join.Hello: device, join.Welcome: administrator, join.Answer: device}

// box is a mailbox of one invite, which one device can use, once. It is only in
// memory: a restart ends an invite, and nobody is worse off than to ask again.
type box struct {
	ledger, word string
	until        time.Time
	secrets      [2]string
	messages     map[join.Message][]byte
	// arrived is closed with each message, and is then another one.
	arrived chan struct{}
}

type boxes struct {
	now    func() time.Time
	mu     sync.Mutex
	active map[string]*box
	misses map[string][]time.Time
}

func newBoxes(now func() time.Time) *boxes {
	return &boxes{now: now, active: map[string]*box{}, misses: map[string][]time.Time{}}
}

// tidy forgets what is over. The lock is held.
func (b *boxes) tidy() {
	now := b.now()
	for id, one := range b.active {
		if !now.Before(one.until) {
			close(one.arrived)
			delete(b.active, id)
		}
	}
	for ledger, at := range b.misses {
		if len(at) == 0 || now.Sub(at[len(at)-1]) > time.Minute {
			delete(b.misses, ledger)
		}
	}
}

func (b *boxes) open(ledger string, invite wire.Invite) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tidy()
	now := b.now()
	if !join.IsWord(invite.Word) || !invite.Until.After(now) || invite.Until.After(now.Add(invitesLast)) {
		return nil, refuse(http.StatusBadRequest, "an invite needs a word, and an end within %s", invitesLast)
	}
	count := 0
	for _, one := range b.active {
		if one.ledger != ledger {
			continue
		}
		count++
		if one.word == invite.Word && one.messages[join.Hello] == nil {
			return nil, refuse(http.StatusConflict, "another invite has that word: take others")
		}
	}
	if count >= maxInvites {
		return nil, refuse(http.StatusTooManyRequests, "%d invites are open already", count)
	}
	id := rand.Text()
	one := &box{ledger: ledger, word: invite.Word, until: invite.Until, secrets: [2]string{rand.Text(), rand.Text()}, messages: map[join.Message][]byte{}, arrived: make(chan struct{})}
	b.active[id] = one
	return wire.Box{ID: id, Secret: one.secrets[administrator]}, nil
}

// join is a device's first message, which closes the invite to anybody else.
func (h *Hub) join(_ *http.Request, body []byte) (any, error) {
	var hello wire.Hello
	if err := json.Unmarshal(body, &hello); err != nil || len(hello.Body) == 0 {
		return nil, refuse(http.StatusBadRequest, "that is not the first message of a device")
	}
	b := h.boxes
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tidy()
	for id, one := range b.active {
		if one.ledger == hello.Ledger && one.word == hello.Word && one.messages[join.Hello] == nil {
			one.put(join.Hello, hello.Body)
			return wire.Box{ID: id, Secret: one.secrets[device]}, nil
		}
	}
	if h.find(hello.Ledger) != nil {
		recent := b.misses[hello.Ledger]
		for len(recent) > 0 && b.now().Sub(recent[0]) > time.Minute {
			recent = recent[1:]
		}
		if len(recent) >= maxMisses {
			return nil, refuse(http.StatusTooManyRequests, "too many wrong words: wait a minute")
		}
		b.misses[hello.Ledger] = append(recent, b.now())
	}
	return nil, refuse(http.StatusNotFound, "there is no invite with that first word, or a device used it already")
}

// put adds a message. The lock is held.
func (o *box) put(m join.Message, body []byte) {
	o.messages[m] = body
	close(o.arrived)
	o.arrived = make(chan struct{})
}

// enter finds the mailbox of a request, and which side it is of. The lock is held.
func (b *boxes) enter(r *http.Request) (*box, join.Message, side, error) {
	b.tidy()
	one := b.active[r.PathValue("id")]
	secret := []byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	number, err := strconv.Atoi(r.PathValue("number"))
	if one != nil && err == nil {
		for _, s := range []side{administrator, device} {
			if subtle.ConstantTimeCompare(secret, []byte(one.secrets[s])) == 1 {
				if _, known := writer[join.Message(number)]; known {
					return one, join.Message(number), s, nil
				}
			}
		}
	}
	return nil, 0, 0, refuse(http.StatusNotFound, "there is no such invite, or it is over")
}

func (h *Hub) send(r *http.Request, body []byte) (any, error) {
	b := h.boxes
	b.mu.Lock()
	defer b.mu.Unlock()
	one, m, s, err := b.enter(r)
	switch {
	case err != nil:
		return nil, err
	case writer[m] != s:
		return nil, refuse(http.StatusForbidden, "that message is for the other side to send")
	case one.messages[m] != nil:
		return nil, refuse(http.StatusConflict, "that message was sent already")
	case m > join.Hello && one.messages[m-1] == nil:
		return nil, refuse(http.StatusConflict, "the message before it is missing")
	case len(body) == 0 || len(body) > maxMessage:
		return nil, refuse(http.StatusBadRequest, "a message has 1 to %d bytes", maxMessage)
	}
	one.put(m, body)
	return nil, nil
}

// message is what one side said.
type message struct {
	Body []byte `json:"body,omitempty"`
}

// receive waits a while for a message. An answer without one is to ask again.
func (h *Hub) receive(r *http.Request, _ []byte) (any, error) {
	b := h.boxes
	timer := time.NewTimer(patience)
	defer timer.Stop()
	for {
		b.mu.Lock()
		one, m, s, err := b.enter(r)
		if err != nil {
			b.mu.Unlock()
			return nil, err
		}
		body, arrived := one.messages[m], one.arrived
		b.mu.Unlock()
		if writer[m] == s {
			return nil, refuse(http.StatusForbidden, "that message is for the other side to read")
		}
		if body != nil {
			return message{body}, nil
		}
		select {
		case <-arrived:
		case <-timer.C:
			return message{}, nil
		case <-r.Context().Done():
			return message{}, nil
		}
	}
}
