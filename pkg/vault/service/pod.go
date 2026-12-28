package service

import (
	"context"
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

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/platform/pod"
)

// Pod are the settings of a vault that is a Kubernetes pod.
type Pod struct {
	// URL is where the other members reach it, for its enrolment.
	URL string `json:"url"`
	// Keys is a directory on its volume. The vault makes its two keys there when it
	// starts for the first time.
	Keys string `json:"keys"`
	// API is the cluster's, and its own if it is left out.
	API cluster.API `json:"api,omitzero"`
}

// podKeys are the two on the volume.
type podKeys struct {
	sign  *ecdsa.PrivateKey
	share *ecdh.PrivateKey
}

func (p *Pod) signPath() string  { return filepath.Join(p.Keys, "sign.pem") }
func (p *Pod) sharePath() string { return filepath.Join(p.Keys, "share.pem") }

// load reads both keys. It fails with os.ErrNotExist only when there is neither:
// with one of them gone, new ones could not open the shares that there are.
func (p *Pod) load() (*podKeys, error) {
	var found []string
	for _, path := range []string{p.signPath(), p.sharePath()} {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode().Perm()&0o007 != 0 {
			return nil, fmt.Errorf("everybody on this machine can use %s: its mode is %s", path, info.Mode().Perm())
		}
		found = append(found, path)
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("%s has no keys: %w", p.Keys, os.ErrNotExist)
	case 1:
		return nil, fmt.Errorf("%s is there without the other key of this vault: bring that back, or remove this one too if the vault holds no share yet", found[0])
	}
	sign, err := ReadKey(p.signPath())
	if err != nil {
		return nil, err
	}
	private, err := ReadKey(p.sharePath())
	if err != nil {
		return nil, err
	}
	share, err := private.ECDH()
	return &podKeys{sign: sign, share: share}, err
}

// ensure makes the keys where there are none.
func (p *Pod) ensure() (*podKeys, error) {
	keys, err := p.load()
	if !errors.Is(err, os.ErrNotExist) {
		return keys, err
	}
	if _, err := (NewKeys{In: InFiles, Directory: p.Keys}).Make(); err != nil {
		return nil, err
	}
	return p.load()
}

func (s *Vault) checkPod() error {
	if !s.Key.IsZero() || s.Attest != "" {
		return errors.New("key and attest are for a vault on a machine: one with the setting kubernetes makes its own keys")
	}
	if s.Pod.URL == "" || s.Pod.Keys == "" {
		return errors.New("kubernetes needs a url, and a directory for the keys")
	}
	return nil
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
	keys, err := s.Pod.load()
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
	keys, err := s.Pod.ensure()
	if err != nil {
		return nil, nil, err
	}
	platform, err := s.podPlatform(keys)
	if err != nil {
		return nil, nil, err
	}
	node, err := s.open(keys.sign)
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
