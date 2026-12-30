// Package service runs the parts of a vault network, each from one file of
// settings: a ledger, a vault and an observer.
package service

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/executor"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/observe"
	"github.com/flanksource/telltale/pkg/vault/platform/nitro"
)

// Load reads settings, refusing those that nobody knows.
func Load[T any](path string) (*T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var settings T
	if err := yaml.UnmarshalStrict(data, &settings); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &settings, nil
}

// Identity is who a service is.
type Identity struct {
	// Name is organization/name.
	Name string `json:"name"`
	// Key says where its P-256 keys are.
	Key Key `json:"key,omitzero"`
	// Member is a file with the statement that enrolled it. Administrators need
	// none.
	Member  string `json:"member,omitempty"`
	Network string `json:"network"`
	// Directory keeps the copies of the ledgers.
	Directory string `json:"directory"`
	// Quiet never asks for a finger to read. It is no setting.
	Quiet bool `json:"-"`
}

// ReadKey reads a P-256 private key in PEM.
func ReadKey(path string) (*ecdsa.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseKey(path, data)
}

func parseKey(path string, data []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%s has no key in PEM", path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s has a %T, not a P-256 key", path, parsed)
	}
	return key, nil
}

// ReadSigned reads a statement from a file.
func ReadSigned(path string) (*vault.Signed, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var signed vault.Signed
	if err := json.Unmarshal(data, &signed); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &signed, nil
}

// Person are the settings of an administrator, a job or a device.
type Person struct {
	Identity `json:",inline"`
	// Hub is the address of the organization's hub.
	Hub string `json:"hub,omitempty"`

	Share   *moved `json:"share,omitempty"`
	Enclave *moved `json:"enclave,omitempty"`
}

// Open makes the node of an identity, and the key for its shares if it has one. Reason
// is what a Mac shows when it asks for a finger.
func (i Identity) Open(ctx context.Context, reason string) (*vault.Node, ecdh.KeyExchanger, error) {
	keys, err := i.Key.Open(ctx, reason)
	if err != nil {
		return nil, nil, err
	}
	if i.Key.Enclave != nil {
		keys.ReadHourly.Kept, keys.ReadHourly.Quiet = &readingKey{path: i.readingPath()}, i.Quiet
	}
	node, err := i.open(keys)
	return node, keys.Share, err
}

func (i Identity) open(keys *Keys) (*vault.Node, error) {
	network, err := vault.LoadNetwork(i.Network)
	if err != nil {
		return nil, err
	}
	options := vault.NodeOptions{Network: network, Signer: vault.Signer{Name: i.Name, Key: keys.Sign}, Directory: i.Directory, ReadHourly: keys.ReadHourly}
	if network.Environment() == ledger.Production && i.Key.Insecure != nil {
		return nil, errors.New("a production network takes no key that is a plain file (key.insecure): a person keeps theirs with telltale vault keys, and a service or job in awsKMS or gcpKMS")
	}
	if i.Member != "" {
		if options.Member, err = ReadSigned(i.Member); err != nil {
			return nil, err
		}
	}
	return vault.NewNode(options)
}

// Listener is where a service answers.
type Listener struct {
	Listen string `json:"listen"`
	// Certificate and CertificateKey are PEM files, to answer with HTTPS. Without
	// them something in front has to, which production needs.
	Certificate    string `json:"certificate,omitempty"`
	CertificateKey string `json:"certificateKey,omitempty"`
}

// Vault are the settings of a cloud vault.
type Vault struct {
	Identity `json:",inline"`
	Listener `json:",inline"`
	// Interval is how often it looks for something to do.
	Interval string `json:"interval,omitempty"`
	// Attest is the program that gets attestation documents.
	Attest string `json:"attest,omitempty"`
	// Pod is for a vault that is a Kubernetes pod, in place of a machine on AWS.
	Pod *Pod `json:"kubernetes,omitempty"`
}

// Observer are the settings of an observer.
type Observer struct {
	Identity  `json:",inline"`
	Interval  string `json:"interval,omitempty"`
	ProbeWait string `json:"probeWait,omitempty"`
	// Delivery is how late a call may come to CloudTrail's log files, 15m unless
	// it is given. It is an allowance, since AWS promises no time: observations
	// cover the log only until this long before the end of its last digest.
	Delivery string `json:"delivery,omitempty"`
	// Clusters are where it may read the pods of vaults on Kubernetes, by the vault's
	// organization/name. An empty one is the cluster that this runs in.
	Clusters map[string]cluster.API `json:"clusters,omitempty"`
}

func duration(value string, usual time.Duration) (time.Duration, error) {
	if value == "" {
		return usual, nil
	}
	d, err := time.ParseDuration(value)
	if err == nil && d <= 0 {
		err = fmt.Errorf("%s is not positive", value)
	}
	return d, err
}

// Outside is for what operations call. It also trusts a test network's web
// root.
func Outside(network *vault.Network) (*http.Client, error) {
	roots, err := network.Web()
	if err != nil {
		return nil, err
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}, nil
}

// Run serves a vault until the context ends.
func (s *Vault) Run(ctx context.Context, log *slog.Logger) error {
	interval, err := duration(s.Interval, 5*time.Second)
	if err != nil {
		return err
	}
	v := &executor.Vault{HTTP: &http.Client{Timeout: 30 * time.Second}, Log: log}
	if s.Pod != nil {
		v.Node, v.Platform, err = s.openPod(ctx, interval, log)
		if ctx.Err() != nil {
			return nil
		}
	} else {
		err = s.openMachine(ctx, v)
	}
	if err != nil {
		return err
	}
	if v.Outside, err = Outside(v.Node.Network); err != nil {
		return err
	}
	return s.serve(ctx, v, func(ctx context.Context) {
		every(ctx, interval, func() {
			step, stop := finishing(ctx, grace)
			defer stop()
			if err := v.Step(step); err != nil {
				log.Error("step", "error", err)
			}
		})
	})
}

// openMachine makes a vault on AWS, which can also witness ledgers.
func (s *Vault) openMachine(ctx context.Context, v *executor.Vault) (err error) {
	if v.Node, _, err = s.Open(ctx, "run a vault"); err != nil {
		return err
	}
	platform := nitro.Platform{Machine: attest.NitroTPM}
	if s.Attest != "" {
		platform.Machine = attest.Command(s.Attest)
	}
	if platform.Config, err = config.LoadDefaultConfig(ctx); err != nil {
		return err
	}
	v.Platform = platform
	v.Witness, err = v.Node.Witness(s.Directory)
	return err
}

// Run observes until the context ends.
func (s *Observer) Run(ctx context.Context, log *slog.Logger) error {
	interval, err := duration(s.Interval, 2*time.Minute)
	if err != nil {
		return err
	}
	wait, err := duration(s.ProbeWait, 15*time.Minute)
	if err != nil {
		return err
	}
	delivery, err := duration(s.Delivery, observe.Delivery)
	if err != nil {
		return err
	}
	clusters := map[string]cluster.API{}
	for name, api := range s.Clusters {
		if clusters[name], err = api.Resolve(); err != nil {
			return fmt.Errorf("the cluster of %s: %w", name, err)
		}
	}
	node, _, err := s.Open(ctx, "observe the vaults")
	if err != nil {
		return err
	}
	o := &observe.Observer{Node: node, HTTP: &http.Client{Timeout: 30 * time.Second}, ProbeWait: wait, Delivery: delivery, Directory: s.Directory, Clusters: clusters}
	every(ctx, interval, func() {
		state, err := node.Sync(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Error("read the ledgers", "error", err)
			}
			return
		}
		for _, task := range observe.Tasks(state) {
			seen, err := o.Observe(ctx, state, task)
			if err != nil {
				if ctx.Err() == nil {
					log.Error("observe", "vault", task.Vault, "error", err)
				}
				continue
			}
			for check, problem := range seen.Checks {
				if problem != "" {
					log.Warn("failed", "vault", task.Vault, "check", check, "reason", problem)
				}
			}
		}
	})
	return nil
}

func every(ctx context.Context, interval time.Duration, do func()) {
	for {
		do()
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// grace is how long a step may still take when the service ends. A vault that is
// using a secret has to be able to finish that, and to record what came of it.
const grace = time.Minute

// finishing is a context that ends only some time after another one.
func finishing(ctx context.Context, late time.Duration) (context.Context, func()) {
	step, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		select {
		case <-step.Done():
			return
		case <-ctx.Done():
		}
		select {
		case <-step.Done():
		case <-time.After(late):
			cancel()
		}
	}()
	return step, cancel
}

// serve answers requests and does the work until the context ends. Then it lets
// the work finish what it is at, and after that the requests.
func (l Listener) serve(ctx context.Context, handler http.Handler, work func(context.Context)) error {
	if (l.Certificate == "") != (l.CertificateKey == "") {
		return errors.New("certificate and certificateKey go together")
	}
	listener, err := net.Listen("tcp", l.Listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	failed := make(chan error, 1)
	go func() {
		if l.Certificate != "" {
			failed <- server.ServeTLS(listener, l.Certificate, l.CertificateKey)
			return
		}
		failed <- server.Serve(listener)
	}()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if work != nil {
			work(ctx)
		}
	}()
	select {
	case err := <-failed:
		stop()
		<-done
		return err
	case <-ctx.Done():
		<-done
	}
	ending, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ending); err != nil {
		return err
	}
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ReadSeed reads the seed of an Ed25519 key, in base64.
func ReadSeed(path string) ([]byte, error) {
	data, err := readStored(context.Background(), path, nil, "nothing here")
	if err != nil {
		return nil, err
	}
	return parseSeed(path, data)
}

func parseSeed(path string, data []byte) ([]byte, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return seed, nil
}

// Ledger are the settings of an organization's ledger.
type Ledger struct {
	Organization string `json:"organization"`
	Network      string `json:"network"`
	Seed         string `json:"seed"`
	// SeedKey encrypts the seed, which a production network needs.
	SeedKey   Storage `json:"seedKey,omitempty"`
	Directory string  `json:"directory"`
	Listener  `json:",inline"`
	Refresh   string `json:"refresh,omitempty"`
}

// seed is in plain text only in memory.
func (s *Ledger) seed(ctx context.Context, environment ledger.Environment) ([]byte, error) {
	if err := s.SeedKey.permitted(environment, "the seed of its ledger", "seedKey"); err != nil {
		return nil, err
	}
	key, err := s.SeedKey.Open(ctx, SeedPurpose)
	if err != nil {
		return nil, err
	}
	data, err := readStored(ctx, s.Seed, key, "seedKey")
	if err = closed(key, err); err != nil {
		return nil, err
	}
	return parseSeed(s.Seed, data)
}

// Run serves a ledger until the context ends. It begins one that is empty with
// the first entry that the network trusts.
func (s *Ledger) Run(ctx context.Context, logger *slog.Logger) error {
	network, err := vault.LoadNetwork(s.Network)
	if err != nil {
		return err
	}
	o := network.Find(s.Organization)
	if o == nil {
		return fmt.Errorf("the network has no organization %s", s.Organization)
	}
	seed, err := s.seed(ctx, network.Environment())
	if err != nil {
		return err
	}
	refresh, err := duration(s.Refresh, 30*time.Second)
	if err != nil {
		return err
	}
	var keeper *vault.Keeper
	log, err := ledger.OpenLog(ledger.Options{Environment: network.Environment(), Organization: s.Organization, Directory: s.Directory, Seed: seed, Refresh: refresh,
		Witnesses: func(entries []ledger.Entry) map[string]ledger.Asked { return keeper.Witnesses(entries) }})
	if err != nil {
		return err
	}
	if log.Key() != o.Ledger.Key {
		return fmt.Errorf("the seed %s is not of the ledger that the network trusts", s.Seed)
	}
	keeper, err = vault.NewKeeper(vault.KeeperOptions{Network: network, Log: log, Organization: s.Organization, Seed: seed, Directory: filepath.Join(s.Directory, "others")})
	if err != nil {
		return err
	}
	if _, err := log.Append(ctx, o.First); err != nil {
		return fmt.Errorf("begin the ledger: %w", err)
	}
	return s.serve(ctx, ledger.Handler{Log: log, Admit: keeper.Admit, Reader: keeper.Reader}, func(ctx context.Context) {
		every(ctx, 5*time.Second, func() {
			if err := keeper.Follow(ctx); err != nil && ctx.Err() == nil {
				logger.Warn("read the other ledgers", "error", err)
			}
		})
	})
}
