package vault

import (
	"context"
	"crypto"
	"crypto/rand"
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
	hourly   *hourly

	mu        sync.Mutex
	witnessed map[string]time.Time
	// made is the last state, for as long as no ledger has more.
	made *State
}

// NodeOptions are what a node is made of.
type NodeOptions struct {
	Network *Network
	Signer  Signer
	// Member is the statement that enrolled the signer. An administrator, whom
	// every ledger knows already, needs none.
	Member    *Signed
	Directory string
	// ReadHourly has the signer sign once an hour to read, and not each time.
	ReadHourly *ReadHourly
	Client     *http.Client
	Now        func() time.Time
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
	n := &Node{Network: options.Network, Signer: options.Signer, Now: options.Now, client: options.Client, member: options.Member, replicas: map[string]*ledger.Replica{}, witnessed: map[string]time.Time{}}
	if options.ReadHourly != nil {
		n.hourly = &hourly{ReadHourly: *options.ReadHourly}
	}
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
	By     string  `json:"by"`
	At     int64   `json:"at"`
	Member *Signed `json:"member,omitempty"`
	// Reading is there if another key than that of By signed the request.
	Reading   *Reading `json:"reading,omitempty"`
	Signature []byte   `json:"signature"`
}

func (n *Node) introduce(text func(at int64) []byte) (*reader, error) {
	who := &reader{By: n.Signer.Name, At: n.Now().Unix(), Member: n.member}
	key := n.Signer.Key
	var err error
	if n.hourly != nil {
		if key, who.Reading, err = n.hourly.current(n.Signer, n.Origin(), n.Now()); err != nil {
			return nil, err
		}
	}
	who.Signature, err = key.Sign(rand.Reader, signedHash("reader", text(who.At)), crypto.SHA256)
	return who, err
}

// FindEnrolment looks in the ledger of its own organization for the statement that
// enrolled this node, which other organizations need to know it at once. It is for
// who was not given that.
func (n *Node) FindEnrolment(ctx context.Context) error {
	if n.member != nil {
		return nil
	}
	organization := n.Signer.Organization()
	entries, err := n.Reads(organization).Entries(ctx, 0)
	if err != nil {
		return err
	}
	state, err := newMembership(n.Network, map[string]Books{organization: {Entries: entries, Fresh: n.Now()}}, nil)
	if err != nil {
		return err
	}
	member := state.Members[n.Signer.Name]
	if member == nil || member.Suspended != "" {
		return fmt.Errorf("%s is not enrolled", n.Signer.Name)
	}
	n.member = member.signed
	return nil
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
		books[name] = Books{Entries: entries, Fresh: latest.At, Signed: latest.Signed, Witnessed: func(index int64, quorum ledger.Quorum) (time.Time, error) {
			return n.Witnessed(ctx, Where{Organization: name, Index: index}, quorum)
		}}
	}
	n.mu.Lock()
	made := n.made
	n.mu.Unlock()
	if made.still(books) {
		same := *made
		same.books, same.Fresh = books, map[string]time.Time{}
		for name, book := range books {
			same.Fresh[name] = book.Fresh
		}
		return &same, nil
	}
	state, err := NewState(n.Network, books)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	n.made = state
	n.mu.Unlock()
	return state, nil
}

// still reports whether books say what they did when a state was made of them. What was
// ignored then could count by now, such as once its witnesses saw it.
func (s *State) still(books map[string]Books) bool {
	if s == nil || len(s.Ignored) > 0 || len(s.Waiting) > 0 || len(s.books) != len(books) {
		return false
	}
	for name, book := range books {
		if len(s.books[name].Entries) != len(book.Entries) {
			return false
		}
	}
	return true
}

// Membership is who takes part by the ledger of this node's organization alone, which
// says who may still speak for it while others are away.
func (n *Node) Membership(ctx context.Context) (*State, error) {
	organization := n.Signer.Organization()
	replica := n.replicas[organization]
	if err := replica.Sync(ctx); err != nil {
		return nil, err
	}
	entries, latest := replica.Entries()
	return newMembership(n.Network, map[string]Books{organization: {Entries: entries, Fresh: latest.At}}, nil)
}

// Membership is who takes part by the ledger of one organization alone, as this state has
// read it. Known is an earlier answer, which is given again if there is nothing new.
func (s *State) Membership(organization string, known *State) (*State, error) {
	book := s.books[organization]
	if known != nil && len(known.books[organization].Entries) == len(book.Entries) {
		return known, nil
	}
	return newMembership(s.network, map[string]Books{organization: {Entries: book.Entries, Fresh: book.Fresh}}, nil)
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

// Recorded is when the ledger says that it added an entry.
func (n *Node) Recorded(where Where) (time.Time, error) {
	replica := n.replicas[where.Organization]
	if replica == nil {
		return time.Time{}, fmt.Errorf("there is no ledger of %s", where.Organization)
	}
	return replica.Recorded(where.Index)
}

// Witnessed is a time by which enough witnesses had seen an entry. It remembers
// what they said first.
func (n *Node) Witnessed(ctx context.Context, where Where, quorum ledger.Quorum) (time.Time, error) {
	key := fmt.Sprintf("%s %d %x", where.Organization, where.Index, quorum)
	n.mu.Lock()
	at, known := n.witnessed[key]
	n.mu.Unlock()
	if known {
		return at, nil
	}
	replica := n.replicas[where.Organization]
	if replica == nil {
		return at, fmt.Errorf("there is no ledger of %s", where.Organization)
	}
	at, err := replica.Witnessed(ctx, where.Index, quorum)
	if err == nil {
		n.mu.Lock()
		n.witnessed[key] = at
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
	signed, err := NewSigned(kind, n.Origin(), n.Now(), audience, body)
	if err != nil {
		return nil, err
	}
	if err := signed.Sign(n.Signer); err != nil {
		return nil, err
	}
	return signed, n.Record(ctx, signed)
}

// Record adds a statement that is signed already. When it returns without an
// error, the ledger has it, for everybody to read that it is for.
func (n *Node) Record(ctx context.Context, signed *Signed) error {
	entry, err := signed.entry()
	if err != nil {
		return err
	}
	index, err := n.source(n.Network.Find(n.Signer.Organization())).Append(ctx, entry)
	if err != nil {
		return err
	}
	if err := n.replicas[n.Signer.Organization()].Holds(ctx, index, entry); err != nil {
		return fmt.Errorf("the ledger took it, and does not show it as it should: %w", err)
	}
	return nil
}

// Everybody is every organization of the network.
func (n *Network) Everybody() (names []string) {
	for _, o := range n.Organizations {
		_, name, _ := ledger.ParseOrigin(o.Ledger.Origin)
		names = append(names, name)
	}
	return names
}
