package vault

import (
	"context"
	"crypto"
	"crypto/rand"
	"encoding/json"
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
	recorded map[string]time.Time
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
	n := &Node{Network: options.Network, Signer: options.Signer, Now: options.Now, client: options.Client, member: options.Member, replicas: map[string]*ledger.Replica{}, recorded: map[string]time.Time{}}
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

func (n *Node) source(o *Organization) *ledger.Client { return source(o, n.client, n.introduce) }

// Reads is an organization's ledger as this node reads it, unchecked.
func (n *Node) Reads(organization string) *ledger.Client {
	return n.source(n.Network.Find(organization))
}

// reader is what the header of a request to a ledger has. By is a member, an
// administrator or another ledger.
type reader struct {
	By        string  `json:"by"`
	At        int64   `json:"at"`
	Member    *Signed `json:"member,omitempty"`
	Signature []byte  `json:"signature"`
}

func (n *Node) introduce(text func(at int64) []byte) (*reader, error) {
	who := &reader{By: n.Signer.Name, At: n.Now().Unix(), Member: n.member}
	var err error
	who.Signature, err = n.Signer.Key.Sign(rand.Reader, signedHash("reader", text(who.At)), crypto.SHA256)
	return who, err
}

// Sync brings every copy up to date, and gives the state that follows. It fails
// if any ledger cannot be read or does not add up.
func (n *Node) Sync(ctx context.Context) (*State, error) {
	books := map[string]Books{}
	for name, replica := range n.replicas {
		if err := replica.Sync(ctx); err != nil {
			return nil, err
		}
		entries, latest := replica.Entries()
		books[name] = Books{Entries: entries, Fresh: latest.At, Signed: latest.Signed, Recorded: func(index int64) (time.Time, error) {
			return n.Recorded(ctx, Where{Organization: name, Index: index})
		}, Witnessed: func(index int64, quorum ledger.Quorum) (time.Time, error) {
			return n.Witnessed(ctx, Where{Organization: name, Index: index}, quorum)
		}}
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

// Recorded is when the ledger says that an entry was there.
func (n *Node) Recorded(ctx context.Context, where Where) (time.Time, error) {
	return n.once(where, "", func(replica *ledger.Replica) (time.Time, error) { return replica.Recorded(ctx, where.Index) })
}

// Witnessed is a time by which enough witnesses had seen an entry.
func (n *Node) Witnessed(ctx context.Context, where Where, quorum ledger.Quorum) (time.Time, error) {
	return n.once(where, fmt.Sprintf("%x", quorum), func(replica *ledger.Replica) (time.Time, error) {
		return replica.Witnessed(ctx, where.Index, quorum)
	})
}

// once remembers what never changes: the first time that somebody saw an entry.
func (n *Node) once(where Where, who string, ask func(*ledger.Replica) (time.Time, error)) (time.Time, error) {
	key := fmt.Sprintf("%s %d %s", where.Organization, where.Index, who)
	n.mu.Lock()
	at, known := n.recorded[key]
	n.mu.Unlock()
	if known {
		return at, nil
	}
	replica := n.replicas[where.Organization]
	if replica == nil {
		return at, fmt.Errorf("there is no ledger of %s", where.Organization)
	}
	at, err := ask(replica)
	if err == nil {
		n.mu.Lock()
		n.recorded[key] = at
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
// error, the ledger has it.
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
