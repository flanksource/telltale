package setup

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// VaultInput is what a person says of an organization that begins.
type VaultInput struct {
	Organization   string       `json:"organization"`
	Environment    string       `json:"environment"`
	Need           int          `json:"need"`
	Administrators []VaultAdmin `json:"administrators"`
	LedgerURL      string       `json:"ledgerUrl"`
	// SeedKey encrypts the ledger's seed, which production needs.
	SeedKey *CloudKey `json:"seedKey,omitempty"`
	// Level is where the vault will be, as policy.Trust names it. The ledger is the same.
	Level string `json:"level,omitempty"`
}

// VaultAdmin has the public half of a key that its owner made.
type VaultAdmin struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// plainName can be in a command that somebody copies.
var plainName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

const plain = "The name needs letters, digits, dots, _ and -, and has at most 63 of them."

func (s *Service) seedName() string { return s.Release + "-vault-seed" }

func (s *Service) filesName() string { return s.Release + "-vault-setup" }

// PlanVault is what the ledger of an organization needs, with a new seed.
func (s *Service) PlanVault(ctx context.Context, token string, in VaultInput) (*Plan, error) {
	if err := s.within(token); err != nil {
		return nil, err
	}
	genesis, err := in.genesis()
	if err != nil {
		return nil, err
	}
	next, err := s.vaultNext(genesis.Organization, in.Level)
	if err != nil {
		return nil, err
	}
	environment, address := ledger.Environment(in.Environment), strings.TrimSuffix(strings.TrimSpace(in.LedgerURL), "/")
	if err := checkLedgerAddress(address, environment); err != nil {
		return nil, err
	}
	seed := ledger.NewSeed()
	stored, seedKey, err := s.storedSeed(ctx, seed, in.SeedKey, environment)
	if err != nil {
		return nil, err
	}
	begun, err := client.Begin{Environment: environment, Genesis: *genesis, Seed: seed, URL: address, Now: s.Now()}.Make()
	if err != nil {
		return nil, wrong("", "%s", err)
	}
	network, err := yaml.Marshal(vault.Network{Organizations: []vault.Organization{*begun}})
	if err != nil {
		return nil, err
	}
	// The paths are those of chart/charts/vault.
	settings, err := yaml.Marshal(service.Ledger{
		Organization: genesis.Organization, Network: "/etc/telltale-network/network.yaml", Seed: "/etc/telltale-secret/ledger.seed", SeedKey: seedKey,
		Directory: "/var/lib/telltale-vault/ledger", Refresh: "30s", Listener: service.Listener{Listen: ":8181"},
	})
	if err != nil {
		return nil, err
	}
	p := &plan{
		objects: []*unstructured.Unstructured{
			secretOf(s.namespace(), s.seedName(), map[string]any{"ledger.seed": stored}),
			object("v1", "ConfigMap", s.namespace(), s.filesName(), map[string]any{"data": map[string]any{"network.yaml": string(network), "ledger.yaml": string(settings)}}),
		},
		result: Result{Address: address, Files: []File{{Name: "network.yaml", Text: string(network)}}},
	}
	if err := p.identities(genesis); err != nil {
		return nil, err
	}
	p.result.Next = next
	p.shown.Steps = []string{
		fmt.Sprintf("Make the Secret %s, with a new seed for the key that the ledger signs with", s.seedName()),
		fmt.Sprintf("Make the ConfigMap %s, with network.yaml and the settings of the ledger", s.filesName()),
	}
	p.shown.Warnings = vaultWarnings(genesis, environment, address, s.seedName())
	if in.SeedKey != nil {
		p.shown.Steps[0] += ", encrypted by the key " + strings.TrimSpace(in.SeedKey.KeyID)
		p.shown.Warnings[0] = fmt.Sprintf("Back up the Secret %s, and never delete the key that encrypts it: without either, the ledger can't sign.", s.seedName())
		p.shown.Warnings = append(p.shown.Warnings, "The ledger's service account has to be allowed to use the key. In the chart, vault.ledger.serviceAccount.annotations names its cloud identity.")
	}
	return s.keep(token, p)
}

func encodeSeed(seed []byte) string { return base64.StdEncoding.EncodeToString(seed) + "\n" }

// genesis checks what was entered field by field. client.Begin checks all of it again.
func (in VaultInput) genesis() (*vault.Genesis, error) {
	made := &vault.Genesis{Organization: strings.TrimSpace(in.Organization), Need: in.Need}
	if err := CheckOrganization(made.Organization); err != nil {
		return nil, wrong("organization", "%s", err)
	}
	if !plainName.MatchString(made.Organization) {
		return nil, wrong("organization", plain)
	}
	if in.Environment != string(ledger.Test) && in.Environment != string(ledger.Production) {
		return nil, wrong("environment", "A ledger is for test or production.")
	}
	if len(in.Administrators) == 0 || len(in.Administrators) > maxAdministrators {
		return nil, wrong("administrators", "Name at least one administrator, and at most %d.", maxAdministrators)
	}
	for i, one := range in.Administrators {
		admin, err := one.checked(fmt.Sprintf("administrators[%d]", i), made.Admins)
		if err != nil {
			return nil, err
		}
		made.Admins = append(made.Admins, *admin)
	}
	if in.Need < 1 || in.Need > len(made.Admins) {
		return nil, wrong("need", "Between 1 and %d administrators have to sign, since there are %d.", len(made.Admins), len(made.Admins))
	}
	return made, nil
}

func (a VaultAdmin) checked(at string, others []vault.Admin) (*vault.Admin, error) {
	name := strings.TrimSpace(a.Name)
	if err := CheckMemberName(name); err != nil {
		return nil, wrong(at+".name", "%s", err)
	}
	if !plainName.MatchString(name) {
		return nil, wrong(at+".name", plain)
	}
	if strings.Contains(a.Key, "PRIVATE KEY") {
		return nil, wrong(at+".key", "That is a private key, which nobody else should have. Make new ones with telltale vault keys, and give the signKey that it prints.")
	}
	key, err := ParseSignKey(a.Key)
	if err != nil {
		return nil, wrong(at+".key", "%s", err)
	}
	for _, other := range others {
		if other.Name == name {
			return nil, wrong(at+".name", "%s is there twice.", name)
		}
		if slices.Equal(other.Key, key) {
			return nil, wrong(at+".key", "%s has the same key.", other.Name)
		}
	}
	return &vault.Admin{Name: name, Key: key}, nil
}

func checkLedgerAddress(address string, environment ledger.Environment) error {
	if err := CheckLedgerURL(address, environment); err != nil {
		return wrong("ledgerUrl", "%s", err)
	}
	if address == "" {
		return nil
	}
	at, err := url.Parse(address)
	if err != nil || at.Hostname() == "" || at.User != nil || at.Path != "" || at.RawQuery != "" || at.Fragment != "" || !isLine(address) {
		return wrong("ledgerUrl", "The address has only a host after its scheme, such as https://ledger.example.com.")
	}
	return nil
}

// identities are the settings of each administrator, for the folder with network.yaml.
// Only they know where their key is.
func (p *plan) identities(genesis *vault.Genesis) error {
	for _, admin := range genesis.Admins {
		text, err := yaml.Marshal(service.Person{Identity: service.Identity{Name: genesis.Organization + "/" + admin.Name, Network: "network.yaml", Directory: "ledgers"}})
		if err != nil {
			return err
		}
		p.result.Files = append(p.result.Files, File{Name: "vault-identity-" + admin.Name + ".yaml", Text: "# Add the key setting that telltale vault keys printed on your computer.\n" + string(text)})
	}
	return nil
}

func vaultWarnings(genesis *vault.Genesis, environment ledger.Environment, address, seed string) []string {
	warnings := []string{
		fmt.Sprintf("Back up the Secret %s: this page never shows the seed. Whoever has it can sign as the ledger.", seed),
		fmt.Sprintf("The ledger is for %s for good.", environment),
	}
	if address == "" {
		return append(warnings, "Without an address, nobody can reach the ledger. Add it to network.yaml as url before you give that to others.")
	}
	if strings.HasPrefix(address, "https://") {
		warnings = append(warnings, "Something has to end TLS for "+address+", such as the Ingress of vault.ledger.ingress in the chart.")
	}
	if all := len(genesis.Admins); all > 1 && genesis.Need == all {
		warnings = append(warnings, "If one key is lost, nothing more can be agreed, since everybody has to sign.")
	}
	return warnings
}

// vaultNext is how to go on with a vault of that level.
func (s *Service) vaultNext(organization, level string) ([]Next, error) {
	next := []Next{{
		Title:   "Each administrator puts network.yaml and their own vault-identity file into the folder that has their keys, and changes the paths in it if they are others. Then look at the ledger",
		Command: "telltale vault log --identity vault-identity-<name>.yaml",
	}}
	member := "member.yaml"
	switch level {
	case "", "kubernetes":
		member = "pod.yaml"
		next = append(next, Next{
			Title:   "Run the vault in a pod. Only the cluster says what runs there, so whoever administers the cluster, its nodes or its volumes can get at its shares",
			Command: "helm upgrade <release> <chart> -n " + s.namespace() + " --reset-then-reuse-values --set vault.pod.enabled=true,vault.pod.name=" + organization + "/pod --set vault.pod.url=https://<address of the vault>",
		}, Next{
			Title:   "Get what to enrol. Its kubernetes.keys have to be what kubectl get --raw /openid/v1/jwks prints",
			Command: "kubectl exec -n " + s.namespace() + " deploy/" + s.Release + "-vault -- /usr/local/bin/telltale-vault member /etc/telltale-vault/settings.yaml > pod.yaml",
		})
	case "aws-nitro":
		next = append(next, Next{
			Title:   "Make what the vault needs in your AWS account. AWS hardware proves its machine and its release, so nobody can get at its shares without a change that observers see",
			Command: "telltale vault aws init policy.yaml --vault " + organization + "-aws-1 --organization " + organization + " --region <region>",
		})
	default:
		return nil, wrong("level", "A vault is at the level aws-nitro or kubernetes.")
	}
	return append(next, Next{Title: "Enrol the vault. The other administrators sign the draft that this prints, and one of you records it", Command: "telltale vault enrol " + member}), nil
}
