package vault

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Network is what somebody has to know, from a source that they trust, to take
// part: each organization's ledger, and how it begins.
type Network struct {
	Organizations []Organization `json:"organizations"`
	// Apps are the IDs of the apps that a device's keys may be in, as team and
	// bundle ID. A device of any other is not enrolled.
	Apps []string `json:"apps,omitempty"`
	// Emulated are certificates of roots that stand in for AWS's and Apple's.
	// Only test ledgers can have them.
	Emulated *Emulated `json:"emulated,omitempty"`
}

// Organization is one of those that take part.
type Organization struct {
	Ledger ledger.Trust `json:"ledger"`
	URL    string       `json:"url"`
	// First is the first entry of its ledger, whose digest Ledger has.
	First ledger.Entry `json:"first"`
}

// Emulated are roots in PEM. Web is of the server that has the keys of the
// identity tokens.
type Emulated struct {
	Nitro string `json:"nitro"`
	Apple string `json:"apple"`
	Web   string `json:"web"`
}

// LoadNetwork reads a network from a YAML or JSON file.
func LoadNetwork(path string) (*Network, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var n Network
	if err := yaml.UnmarshalStrict(data, &n); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := n.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &n, nil
}

// Environment is that of every ledger. Validate checks that they are the same.
func (n *Network) Environment() ledger.Environment {
	if len(n.Organizations) == 0 {
		return ""
	}
	environment, _, _ := ledger.ParseOrigin(n.Organizations[0].Ledger.Origin)
	return environment
}

func (n *Network) Validate() error {
	if len(n.Organizations) == 0 {
		return errors.New("a network needs an organization")
	}
	names := map[string]bool{}
	for _, o := range n.Organizations {
		environment, name, err := ledger.ParseOrigin(o.Ledger.Origin)
		if err != nil {
			return err
		}
		if environment != n.Environment() {
			return fmt.Errorf("ledger %s is not a %s ledger like the others", o.Ledger.Origin, n.Environment())
		}
		if names[name] {
			return fmt.Errorf("organization %s is there twice", name)
		}
		names[name] = true
		if err := n.private(o.URL); err != nil {
			return fmt.Errorf("the ledger of %s: %w", name, err)
		}
		if _, err := o.genesis(); err != nil {
			return err
		}
	}
	_, err := n.Roots()
	return err
}

// private checks that nobody between can read what goes to an address. Only a
// test may do without.
func (n *Network) private(address string) error {
	if address == "" || n.Environment() == ledger.Test || strings.HasPrefix(address, "https://") {
		return nil
	}
	return fmt.Errorf("%s is not an https address, which a production network needs", address)
}

// admin is the key of somebody who administers an organization.
func (n *Network) admin(name string) []byte {
	organization, short, _ := strings.Cut(name, "/")
	o := n.Find(organization)
	if o == nil {
		return nil
	}
	genesis, err := o.genesis()
	if err != nil {
		return nil
	}
	for _, admin := range genesis.Admins {
		if admin.Name == short {
			return admin.Key
		}
	}
	return nil
}

// ledger is the organization whose ledger has an origin.
func (n *Network) ledger(origin string) *Organization {
	for i := range n.Organizations {
		if n.Organizations[i].Ledger.Origin == origin {
			return &n.Organizations[i]
		}
	}
	return nil
}

func (o *Organization) genesis() (*Genesis, error) {
	if o.First.Digest != o.Ledger.Genesis || o.First.Hidden() || o.First.Check() != nil {
		return nil, fmt.Errorf("the first entry of %s is not the one that is trusted", o.Ledger.Origin)
	}
	var signed Signed
	if err := decode(o.First.Content, &signed); err != nil {
		return nil, err
	}
	statement, err := signed.Statement()
	if err != nil {
		return nil, err
	}
	var genesis Genesis
	if err := statement.Read(KindGenesis, &genesis); err != nil {
		return nil, err
	}
	_, name, _ := ledger.ParseOrigin(o.Ledger.Origin)
	if statement.Ledger != o.Ledger.Origin || genesis.Organization != name {
		return nil, fmt.Errorf("the first entry of %s is of another ledger", o.Ledger.Origin)
	}
	return &genesis, genesis.validate()
}

// Roots are the hardware roots that this network accepts.
func (n *Network) Roots() (attest.Roots, error) {
	if n.Emulated == nil {
		return attest.RealRoots(), nil
	}
	if n.Environment() != ledger.Test {
		return attest.Roots{}, errors.New("a production ledger does not accept emulated roots")
	}
	var roots attest.Roots
	var err error
	if roots.Nitro, err = certificates("nitro", n.Emulated.Nitro); err != nil {
		return roots, err
	}
	roots.Apple, err = certificates("apple", n.Emulated.Apple)
	return roots, err
}

// Web are the roots for reading the keys of identity tokens. Nil are the
// system's.
func (n *Network) Web() (*x509.CertPool, error) {
	if n.Emulated == nil {
		return nil, nil
	}
	return certificates("web", n.Emulated.Web)
}

func certificates(name, encoded string) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(encoded)) {
		return nil, fmt.Errorf("emulated.%s has no certificate", name)
	}
	return pool, nil
}

// Find is an organization by its name.
func (n *Network) Find(name string) *Organization {
	for i := range n.Organizations {
		if strings.HasSuffix(n.Organizations[i].Ledger.Origin, "/"+name) {
			return &n.Organizations[i]
		}
	}
	return nil
}

// readerHeader is how somebody shows a ledger who they are, so that it gives
// them the contents that are for their organization.
const readerHeader = "Telltale-Vault-Reader"

func readText(origin string, r *http.Request, at int64) []byte {
	return fmt.Appendf(nil, "telltale vault reader v1\n%s\n%s %s\n%d\n", origin, r.Method, r.URL.RequestURI(), at)
}
