package vault

import (
	"context"
	"crypto"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Node is somebody's own view of a network: a copy of every ledger, and their
// key to add to that of their organization.
type Node struct {
	Network *Network
	Signer  Signer
	Now     func() time.Time

	client   *http.Client
	member   *Signed
	replicas map[string]*ledger.Replica

	mu       sync.Mutex
	recorded map[Where]time.Time
}

// NodeOptions are what a node is made of.
type NodeOptions struct {
	Network *Network
	Signer  Signer
	// Member is the statement that enrolled the signer. An administrator, whom
	// every ledger knows already, needs none.
	Member    *Signed
	Directory string
	Client    *http.Client
	Now       func() time.Time
}

// NewNode opens the copies in a directory, which has to stay: they are what
// stops a ledger from going back.
func NewNode(options NodeOptions) (*Node, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Client == nil {
		options.Client = &http.Client{Timeout: 30 * time.Second}
	}
	n := &Node{Network: options.Network, Signer: options.Signer, Now: options.Now, client: options.Client, member: options.Member, replicas: map[string]*ledger.Replica{}, recorded: map[Where]time.Time{}}
	for i := range n.Network.Organizations {
		o := &n.Network.Organizations[i]
		_, name, err := ledger.ParseOrigin(o.Ledger.Origin)
		if err != nil {
			return nil, err
		}
		if n.replicas[name], err = ledger.OpenReplica(o.Ledger, n.source(o), n.Signer.Organization(), options.Directory); err != nil {
			return nil, err
		}
	}
	if n.replicas[n.Signer.Organization()] == nil {
		return nil, fmt.Errorf("%s is of no organization in this network", n.Signer.Name)
	}
	return n, nil
}

func (n *Node) source(o *Organization) *ledger.Client {
	return &ledger.Client{URL: o.URL, HTTP: n.client, Sign: func(r *http.Request) error {
		header, err := n.introduce(o.Ledger.Origin, r)
		if err == nil {
			r.Header.Set(readerHeader, header)
		}
		return err
	}}
}

// reader is what the header of a request to a ledger has.
type reader struct {
	By        string  `json:"by"`
	At        int64   `json:"at"`
	Member    *Signed `json:"member,omitempty"`
	Signature []byte  `json:"signature"`
}

func (n *Node) introduce(origin string, r *http.Request) (string, error) {
	who := reader{By: n.Signer.Name, At: n.Now().Unix(), Member: n.member}
	value, err := n.Signer.Key.Sign(rand.Reader, signedHash("reader", readText(origin, r, who.At)), crypto.SHA256)
	if err != nil {
		return "", err
	}
	who.Signature = value
	text, err := json.Marshal(who)
	return base64.StdEncoding.EncodeToString(text), err
}

// Reader finds which organization a request to one's ledger is from.
func (n *Network) Reader(origin string, now func() time.Time) func(*http.Request) (string, error) {
	return func(r *http.Request) (string, error) {
		text, err := base64.StdEncoding.DecodeString(r.Header.Get(readerHeader))
		if err != nil || len(text) == 0 {
			return "", errors.New("say who reads the ledger")
		}
		var who reader
		if err := decode(text, &who); err != nil {
			return "", err
		}
		if age := now().Sub(time.Unix(who.At, 0)); age > 5*time.Minute || age < -5*time.Minute {
			return "", errors.New("the request is not of now")
		}
		// Nobody's own ledger is needed for this, only how each begins.
		state, err := NewState(n, nil)
		if err != nil {
			return "", err
		}
		organization := Signer{Name: who.By}.Organization()
		if who.Member != nil {
			if err := state.introduce(organization, who.Member); err != nil {
				return "", err
			}
		}
		key, _ := state.key(who.By)
		if key == nil || !verifyPoint(key, "reader", readText(origin, r, who.At), who.Signature) {
			return "", fmt.Errorf("nothing shows that this is %s", who.By)
		}
		return organization, nil
	}
}

func (s *State) introduce(organization string, member *Signed) error {
	statement, by, err := s.Authenticate(organization, member)
	if err != nil {
		return err
	}
	return s.enrol(pending{signed: member, statement: statement, where: Where{Organization: organization}, by: by})
}

// Sync brings every copy up to date, and gives the state that follows. It fails
// if any ledger cannot be read or does not add up.
func (n *Node) Sync(ctx context.Context) (*State, error) {
	books := map[string]Books{}
	for name, replica := range n.replicas {
		if err := replica.Sync(ctx); err != nil {
			return nil, err
		}
		entries, fresh := replica.Entries()
		books[name] = Books{Entries: entries, Fresh: fresh}
	}
	return NewState(n.Network, books)
}

// Heads are the states of the ledgers that this node has seen.
func (n *Node) Heads() (heads []ledger.Head, err error) {
	for _, o := range n.Network.Organizations {
		_, name, _ := ledger.ParseOrigin(o.Ledger.Origin)
		head, err := n.replicas[name].Head()
		if err != nil {
			return nil, err
		}
		heads = append(heads, head)
	}
	return heads, nil
}

// Agrees checks that what somebody else saw of the ledgers is what this node
// has.
func (n *Node) Agrees(heads []ledger.Head) error {
	if len(heads) != len(n.replicas) {
		return fmt.Errorf("they saw %d ledgers of %d", len(heads), len(n.replicas))
	}
	seen := map[string]bool{}
	for _, head := range heads {
		_, name, err := ledger.ParseOrigin(head.Origin)
		if err != nil {
			return err
		}
		replica := n.replicas[name]
		if replica == nil || seen[name] {
			return fmt.Errorf("they saw ledger %s, which is unknown or there twice", head.Origin)
		}
		seen[name] = true
		if err := replica.Has(head); err != nil {
			return err
		}
	}
	return nil
}

// Recorded is a time by which witnesses say that an entry was there.
func (n *Node) Recorded(ctx context.Context, where Where) (time.Time, error) {
	n.mu.Lock()
	at, known := n.recorded[where]
	n.mu.Unlock()
	if known {
		return at, nil
	}
	replica := n.replicas[where.Organization]
	if replica == nil {
		return at, fmt.Errorf("there is no ledger of %s", where.Organization)
	}
	at, err := replica.Recorded(ctx, where.Index)
	if err == nil {
		n.mu.Lock()
		n.recorded[where] = at
		n.mu.Unlock()
	}
	return at, err
}

// Origin is the ledger that this node adds to.
func (n *Node) Origin() string {
	return ledger.Origin(n.Network.Environment(), n.Signer.Organization())
}

// State signs a statement and records it, for some organizations to read.
func (n *Node) State(ctx context.Context, kind Kind, audience []string, body any) (*Signed, error) {
	signed, err := NewSigned(kind, n.Origin(), n.Now(), body)
	if err != nil {
		return nil, err
	}
	if err := signed.Sign(n.Signer); err != nil {
		return nil, err
	}
	return signed, n.Record(ctx, signed, audience)
}

// Record adds a statement that is signed already. When it returns without an
// error, enough witnesses have seen it.
func (n *Node) Record(ctx context.Context, signed *Signed, audience []string) error {
	content, err := json.Marshal(signed)
	if err != nil {
		return err
	}
	_, err = n.source(n.Network.Find(n.Signer.Organization())).Append(ctx, ledger.NewEntry(append([]string{n.Signer.Organization()}, audience...), content))
	return err
}

// Everybody is every organization of the network.
func (n *Network) Everybody() (names []string) {
	for _, o := range n.Organizations {
		_, name, _ := ledger.ParseOrigin(o.Ledger.Origin)
		names = append(names, name)
	}
	return names
}

// Admit is what a ledger checks before it adds an entry: that somebody of its
// organization who may say this has signed it.
func (n *Network) Admit(log *ledger.Log, organization string) func(context.Context, ledger.Entry) error {
	return func(ctx context.Context, e ledger.Entry) error {
		if e.Check() != nil || e.Hidden() {
			return errors.New("that is not an entry with its content")
		}
		var signed Signed
		if err := decode(e.Content, &signed); err != nil {
			return err
		}
		entries, err := log.All(organization)
		if err != nil {
			return err
		}
		state, err := NewState(n, map[string]Books{organization: {Entries: entries}})
		if err != nil {
			return err
		}
		statement, by, err := state.Authenticate(organization, &signed)
		if err != nil {
			return err
		}
		if statement.Kind == KindGenesis || statement.Kind == KindChallenge {
			return fmt.Errorf("a %s is not for a ledger that has begun", statement.Kind)
		}
		if member := state.Members[by]; member != nil && member.Suspended != "" {
			return fmt.Errorf("%s is suspended: %s", by, member.Suspended)
		}
		if statement.Kind == KindMember {
			return state.introduce(organization, &signed)
		}
		return nil
	}
}
