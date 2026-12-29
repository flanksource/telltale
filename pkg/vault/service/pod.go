package service

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/platform/pod"
)

// Pod are the settings of a vault that is a Kubernetes pod.
type Pod struct {
	// URL is where the other members reach it, for its enrolment.
	URL string `json:"url"`
	// Keys is a directory on its volume. The vault makes its two keys there when it
	// starts for the first time.
	Keys string `json:"keys"`
	// Storage encrypts the key that opens its shares, which a production network needs.
	Storage Storage `json:"storage,omitempty"`
	// API is the cluster's, and its own if it is left out.
	API cluster.API `json:"api,omitzero"`
}

// podKeys are those of the vault. It signs with a key in a cloud's key service if its
// settings name one, and else with one on the volume.
type podKeys struct {
	sign       crypto.Signer
	readHourly *vault.ReadHourly
	share      *ecdh.PrivateKey
}

func (p *Pod) signPath() string  { return filepath.Join(p.Keys, "sign.pem") }
func (p *Pod) sharePath() string { return filepath.Join(p.Keys, "share.pem") }

// sealedPath is of the share key when a key of Storage encrypts it.
func (p *Pod) sealedPath() string { return filepath.Join(p.Keys, "share.sealed") }

func isThere(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode().Perm()&0o007 != 0 {
		return false, fmt.Errorf("everybody on this machine can use %s: its mode is %s", path, info.Mode().Perm())
	}
	return true, nil
}

// load opens the keys. It fails with os.ErrNotExist only when there is none on the
// volume: with one of two gone, new ones could not open the shares that there are.
func (p *Pod) load(ctx context.Context, sign Key) (*podKeys, error) {
	storage, err := p.Storage.Open(ctx, "vault share key")
	if err != nil {
		return nil, err
	}
	keys, err := p.read(ctx, sign, storage)
	return keys, closed(storage, err)
}

func (p *Pod) read(ctx context.Context, sign Key, storage keeper.Keeper) (*podKeys, error) {
	needed := []string{p.sharePath()}
	if storage != nil {
		if err := p.seal(ctx, storage); err != nil {
			return nil, err
		}
		needed[0] = p.sealedPath()
	} else if is, err := isThere(p.sealedPath()); err != nil || is {
		return nil, errors.Join(err, fmt.Errorf("%s is encrypted, and kubernetes.storage does not say with which key", p.sealedPath()))
	}
	if sign.IsZero() {
		needed = append(needed, p.signPath())
	}
	var found []string
	for _, path := range needed {
		is, err := isThere(path)
		if err != nil {
			return nil, err
		}
		if is {
			found = append(found, path)
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("%s has no keys: %w", p.Keys, os.ErrNotExist)
	}
	if len(found) < len(needed) {
		return nil, fmt.Errorf("%s is there without the other key of this vault: bring that back, or remove this one too if the vault holds no share yet", found[0])
	}
	data, err := readStored(ctx, needed[0], storage, "kubernetes.storage")
	if err != nil {
		return nil, err
	}
	private, err := parseKey(needed[0], data)
	if err != nil {
		return nil, err
	}
	keys := &podKeys{}
	if keys.share, err = private.ECDH(); err != nil {
		return nil, err
	}
	if !sign.IsZero() {
		opened, err := sign.Open(ctx, "")
		if err != nil {
			return nil, err
		}
		keys.sign, keys.readHourly = opened.Sign, opened.ReadHourly
		return keys, nil
	}
	keys.sign, err = ReadKey(p.signPath())
	return keys, err
}

// seal encrypts a share key that is on the volume in plain text, and removes that only
// once what it wrote can be read again.
func (p *Pod) seal(ctx context.Context, storage keeper.Keeper) error {
	is, err := isThere(p.sharePath())
	if err != nil || !is {
		return err
	}
	plain, err := os.ReadFile(p.sharePath())
	if err != nil {
		return err
	}
	sealed, err := Seal(ctx, storage, plain)
	if err != nil {
		return fmt.Errorf("encrypt %s: %w", p.sharePath(), err)
	}
	if err := Replace(p.sealedPath(), sealed); err != nil {
		return err
	}
	again, err := readStored(ctx, p.sealedPath(), storage, "kubernetes.storage")
	if err != nil {
		return err
	}
	if !bytes.Equal(again, plain) {
		return fmt.Errorf("%s does not have what was encrypted, so %s stays", p.sealedPath(), p.sharePath())
	}
	return os.Remove(p.sharePath())
}

// ensure makes the keys where there are none.
func (p *Pod) ensure(ctx context.Context, sign Key) (*podKeys, error) {
	keys, err := p.load(ctx, sign)
	if !errors.Is(err, os.ErrNotExist) {
		return keys, err
	}
	pair, err := newPair()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p.Keys, 0o700); err != nil {
		return nil, err
	}
	if sign.IsZero() {
		if err := writeKey(p.signPath(), pair.Sign); err != nil {
			return nil, err
		}
	}
	if err := p.writeShare(ctx, pair.Share); err != nil {
		return nil, err
	}
	return p.load(ctx, sign)
}

// writeShare keeps a new share key, which is never on the volume in plain text if there
// is a key to encrypt it.
func (p *Pod) writeShare(ctx context.Context, share *ecdsa.PrivateKey) error {
	storage, err := p.Storage.Open(ctx, "vault share key")
	if err != nil {
		return err
	}
	if storage == nil {
		return writeKey(p.sharePath(), share)
	}
	text, err := keyPEM(share)
	if err != nil {
		return closed(storage, err)
	}
	sealed, err := Seal(ctx, storage, text)
	if err = closed(storage, err); err != nil {
		return err
	}
	return WriteNew(p.sealedPath(), sealed)
}

func (s *Vault) checkPod() error {
	if s.Attest != "" {
		return errors.New("attest is for a vault on a machine, and not for one with the setting kubernetes")
	}
	if !s.Key.IsZero() && s.Key.cloudKey() == "" {
		return errors.New("a vault with the setting kubernetes signs with key.awsKMS or key.gcpKMS, or makes a key on its volume if there is no key")
	}
	if s.Pod.URL == "" || s.Pod.Keys == "" {
		return errors.New("kubernetes needs a url, and a directory for the keys")
	}
	return nil
}

func (s *Vault) permittedPod(environment ledger.Environment) error {
	if environment == ledger.Production && s.Key.IsZero() {
		return errors.New("a production network needs a vault to sign in a cloud's key service: make a key with telltale vault keys --in aws-kms, or in gcp-kms, and name it as key")
	}
	return s.Pod.Storage.permitted(environment, "the key that opens a vault's shares", "kubernetes.storage")
}

// Describe is what administrators enrol a vault as that is a pod: the public halves
// of its keys, and how others know its cluster. The keys have to be there.
func (s *Vault) Describe(ctx context.Context) (*vault.Member, error) {
	if s.Pod == nil {
		return nil, errors.New("only a vault with the setting kubernetes can describe itself: telltale vault aws init does it for one on AWS")
	}
	if err := s.checkPod(); err != nil {
		return nil, err
	}
	keys, err := s.Pod.load(ctx, s.Key)
	if err != nil {
		return nil, err
	}
	platform, err := s.podPlatform(keys)
	if err != nil {
		return nil, err
	}
	return s.describe(ctx, keys, platform)
}

func (s *Vault) podPlatform(keys *podKeys) (*pod.Platform, error) {
	api, err := s.Pod.API.Resolve()
	if err != nil {
		return nil, err
	}
	self, err := api.Self()
	if err != nil {
		return nil, err
	}
	return &pod.Platform{API: api, Self: *self, Share: keys.share}, nil
}

func (s *Vault) describe(ctx context.Context, keys *podKeys, platform *pod.Platform) (*vault.Member, error) {
	public, err := platform.API.Public(ctx)
	if err != nil {
		return nil, fmt.Errorf("the keys of the cluster: %w", err)
	}
	signKey, err := vault.Point(keys.sign.Public())
	if err != nil {
		return nil, err
	}
	organization, name, _ := strings.Cut(s.Name, "/")
	return &vault.Member{Organization: organization, Name: name, Role: vault.RoleVault, SignKey: signKey, ShareKey: keys.share.PublicKey().Bytes(), URL: s.Pod.URL,
		Kubernetes: &vault.Kubernetes{Cluster: *public, Namespace: platform.Self.Namespace, ServiceAccount: platform.Self.ServiceAccount}}, nil
}

// openPod makes the keys if this is the first start, and waits until administrators
// enrolled the vault.
func (s *Vault) openPod(ctx context.Context, interval time.Duration, log *slog.Logger) (*vault.Node, *pod.Platform, error) {
	if err := s.checkPod(); err != nil {
		return nil, nil, err
	}
	network, err := vault.LoadNetwork(s.Network)
	if err != nil {
		return nil, nil, err
	}
	if err := s.permittedPod(network.Environment()); err != nil {
		return nil, nil, err
	}
	keys, err := s.Pod.ensure(ctx, s.Key)
	if err != nil {
		return nil, nil, err
	}
	platform, err := s.podPlatform(keys)
	if err != nil {
		return nil, nil, err
	}
	node, err := s.open(&Keys{Sign: keys.sign, ReadHourly: keys.readHourly})
	if err != nil {
		return nil, nil, err
	}
	if err := node.FindEnrolment(ctx); err != nil {
		member, described := s.describe(ctx, keys, platform)
		if described != nil {
			return nil, nil, described
		}
		log.Info("no enrolment of this vault can be read yet: unless there is one, administrators enrol this member", "member", member)
		if err := enrolled(ctx, node, interval, log); err != nil {
			return nil, nil, err
		}
		log.Info("this vault is enrolled")
	}
	return node, platform, s.checkEnrolment(ctx, node, keys, platform, log)
}

func enrolled(ctx context.Context, node *vault.Node, interval time.Duration, log *slog.Logger) error {
	said := ""
	for {
		err := node.FindEnrolment(ctx)
		if err == nil {
			return nil
		}
		if err.Error() != said && ctx.Err() == nil {
			said = err.Error()
			log.Info("wait to be enrolled", "reason", said)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

// checkEnrolment says so when nobody would accept what this pod proves. It is no
// reason to end: administrators can enrol it again while it runs.
func (s *Vault) checkEnrolment(ctx context.Context, node *vault.Node, keys *podKeys, platform *pod.Platform, log *slog.Logger) error {
	state, err := node.Sync(ctx)
	if err != nil {
		return err
	}
	member := state.Members[s.Name]
	if member == nil || member.Kubernetes == nil {
		return fmt.Errorf("%s was not enrolled as a vault on Kubernetes", s.Name)
	}
	now, err := s.describe(ctx, keys, platform)
	if err != nil {
		return err
	}
	known, k := member.Kubernetes, now.Kubernetes
	missing := slices.ContainsFunc(k.Keys, func(key attest.TokenKey) bool { return !slices.Contains(known.Keys, key) })
	if missing || known.Issuer != k.Issuer || known.Namespace != k.Namespace || known.ServiceAccount != k.ServiceAccount || string(member.ShareKey) != string(now.ShareKey) {
		log.Error("this vault or the keys of its cluster are not as they were enrolled, so holders may refuse it: enrol this member again", "member", now)
	}
	return nil
}
