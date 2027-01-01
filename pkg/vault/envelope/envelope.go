// Package envelope seals a secret so that only a quorum of every group of
// holders can open it, together and for one request.
//
// The secret's key comes from a random scalar, the sum of one for each group.
// Each of those is split with Shamir's scheme, and committed to as Feldman's
// does, so that a wrong share shows whose it is. A holder's share is sealed to
// its P-256 key, which can stay in hardware such as a Secure Enclave or KMS.
package envelope

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudflare/circl/group"
	"github.com/cloudflare/circl/secretsharing"
)

// Suite names the algorithms, so that others can follow.
const Suite = "ristretto255-feldman/hpke-p256-sha256-aes256gcm"

const (
	shareInfo   = "telltale vault share v1"
	releaseInfo = "telltale vault release v1"
	secretInfo  = "telltale vault secret v1"
)

// shares are split over Ristretto255, whose arithmetic is constant-time.
var field = group.Ristretto255

// Header is what a secret and its shares are bound to.
type Header struct {
	Secret  string `json:"secret"`
	Version int    `json:"version"`
	// Policy is the digest of the policy that says who can use it, and how.
	Policy string `json:"policy"`
}

// Group is holders of whom Need have to agree.
type Group struct {
	Name    string
	Need    int
	Members []Member
}

// Member is a holder and its P-256 key, as an uncompressed point.
type Member struct {
	Name string
	Key  []byte
}

// Envelope is a sealed secret. It can be kept anywhere.
type Envelope struct {
	Header
	Suite string `json:"suite"`
	// PublicKey is that of a key whose shares sign. Nonce and Ciphertext are empty
	// then.
	PublicKey  []byte        `json:"publicKey,omitempty"`
	Groups     []SealedGroup `json:"groups"`
	Nonce      []byte        `json:"nonce"`
	Ciphertext []byte        `json:"ciphertext"`
}

// SealedGroup is the shares of one group, and the commitments to them.
type SealedGroup struct {
	Name        string        `json:"name"`
	Need        int           `json:"need"`
	Commitments [][]byte      `json:"commitments"`
	Shares      []SealedShare `json:"shares"`
}

// SealedShare is a share that only its Holder can open.
type SealedShare struct {
	Holder string `json:"holder"`
	Index  uint64 `json:"index"`
	Sealed []byte `json:"sealed"`
}

// Released is a share that only one executor can open, for one request.
type Released struct {
	Holder string `json:"holder"`
	Sealed []byte `json:"sealed"`
}

func check(groups []Group) error {
	if len(groups) == 0 {
		return errors.New("an envelope with no groups would open for anybody")
	}
	names, holders := map[string]bool{}, map[string]string{}
	for _, g := range groups {
		if names[g.Name] {
			return fmt.Errorf("group %s is there twice", g.Name)
		}
		names[g.Name] = true
		if g.Need < 1 || g.Need > len(g.Members) {
			return fmt.Errorf("group %s needs %d of %d members", g.Name, g.Need, len(g.Members))
		}
		for _, m := range g.Members {
			for name, key := range holders {
				if name == m.Name {
					return fmt.Errorf("group %s: %s is in it twice, or in another group", g.Name, m.Name)
				}
				if key == string(m.Key) {
					return fmt.Errorf("group %s: the key of %s is another holder's as well", g.Name, name)
				}
			}
			holders[m.Name] = string(m.Key)
		}
	}
	return nil
}

// Seal splits a fresh key between the groups, and encrypts secret with it.
func Seal(header Header, groups []Group, secret []byte) (*Envelope, error) {
	if err := check(groups); err != nil {
		return nil, err
	}
	e := &Envelope{Header: header, Suite: Suite}
	total := field.NewScalar()
	// The commitments are part of what shares are bound to, so they come first.
	plain := make([][]secretsharing.Share, len(groups))
	for i, g := range groups {
		part := field.RandomNonZeroScalar(rand.Reader)
		total.Add(total, part)
		sharing := secretsharing.New(rand.Reader, uint(g.Need-1), part)
		sealed := SealedGroup{Name: g.Name, Need: g.Need}
		for _, element := range sharing.CommitSecret() {
			commitment, err := element.MarshalBinary()
			if err != nil {
				return nil, fmt.Errorf("group %s: %w", g.Name, err)
			}
			sealed.Commitments = append(sealed.Commitments, commitment)
		}
		plain[i] = sharing.Share(uint(len(g.Members)))
		for j, m := range g.Members {
			sealed.Shares = append(sealed.Shares, SealedShare{Holder: m.Name, Index: uint64(j + 1)})
		}
		e.Groups = append(e.Groups, sealed)
	}
	for i, g := range groups {
		for j, m := range g.Members {
			value, err := plain[i][j].Value.MarshalBinary()
			if err != nil {
				return nil, fmt.Errorf("the share of %s: %w", m.Name, err)
			}
			if err := e.sealShare(i, j, m, value); err != nil {
				return nil, err
			}
			clear(value)
		}
	}
	aead, aad, err := e.cipher(total)
	if err != nil {
		return nil, err
	}
	e.Nonce = make([]byte, aead.NonceSize())
	if _, err := rand.Read(e.Nonce); err != nil {
		return nil, err
	}
	e.Ciphertext = aead.Seal(nil, e.Nonce, secret, aad)
	return e, nil
}

// sealShare seals a share to its holder, once everything that it is bound to is there.
func (e *Envelope) sealShare(group, share int, m Member, value []byte) error {
	info, err := e.info(shareInfo, m.Name, nil)
	if err != nil {
		return err
	}
	if e.Groups[group].Shares[share].Sealed, err = SealTo(m.Key, info, value); err != nil {
		return fmt.Errorf("the share of %s: %w", m.Name, err)
	}
	return nil
}

// bound is everything about an envelope but its ciphertexts, which each of them
// is bound to.
func (e *Envelope) bound() ([]byte, error) {
	groups := make([]SealedGroup, len(e.Groups))
	for i, g := range e.Groups {
		shares := make([]SealedShare, len(g.Shares))
		for j, share := range g.Shares {
			shares[j] = SealedShare{Holder: share.Holder, Index: share.Index}
		}
		g.Shares = shares
		groups[i] = g
	}
	text, err := json.Marshal(Envelope{Header: e.Header, Suite: e.Suite, PublicKey: e.PublicKey, Groups: groups})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(text)
	return sum[:], nil
}

func (e *Envelope) info(purpose, holder string, request []byte) ([]byte, error) {
	bound, err := e.bound()
	if err != nil {
		return nil, err
	}
	return json.Marshal([]any{purpose, bound, holder, request})
}

func (e *Envelope) cipher(total group.Scalar) (aead cipher.AEAD, aad []byte, err error) {
	if aad, err = e.bound(); err != nil {
		return nil, nil, err
	}
	scalar, err := total.MarshalBinary()
	if err != nil {
		return nil, nil, err
	}
	defer clear(scalar)
	key, err := hkdf.Key(sha256.New, scalar, aad, secretInfo, 32)
	if err != nil {
		return nil, nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aead, err = cipher.NewGCM(block)
	return aead, aad, err
}

func (e *Envelope) find(holder string) (*SealedGroup, *SealedShare) {
	for i := range e.Groups {
		for j := range e.Groups[i].Shares {
			if e.Groups[i].Shares[j].Holder == holder {
				return &e.Groups[i], &e.Groups[i].Shares[j]
			}
		}
	}
	return nil, nil
}

// decode reads a share, if it is the one that was committed to.
func (g *SealedGroup) decode(index uint64, value []byte) (secretsharing.Share, error) {
	share := secretsharing.Share{ID: field.NewScalar().SetUint64(index), Value: field.NewScalar()}
	if err := share.Value.UnmarshalBinary(value); err != nil {
		return share, err
	}
	commitment := make(secretsharing.SecretCommitment, len(g.Commitments))
	for i, encoded := range g.Commitments {
		commitment[i] = field.NewElement()
		if err := commitment[i].UnmarshalBinary(encoded); err != nil {
			return share, fmt.Errorf("commitment %d: %w", i, err)
		}
	}
	if g.Need < 1 || !secretsharing.Verify(uint(g.Need-1), share, commitment) {
		return share, errors.New("it is not the one that was committed to")
	}
	return share, nil
}

// Release opens the share of holder with its key, and seals it to executor for
// request alone.
func (e *Envelope) Release(holder string, key ecdh.KeyExchanger, executor, request []byte) (*Released, error) {
	if e.Suite != Suite {
		return nil, fmt.Errorf("the envelope is of suite %q, not %q", e.Suite, Suite)
	}
	g, sealed := e.find(holder)
	if g == nil {
		return nil, fmt.Errorf("%s holds no share of %s", holder, e.Secret)
	}
	info, err := e.info(shareInfo, holder, nil)
	if err != nil {
		return nil, err
	}
	value, err := OpenWith(key, info, sealed.Sealed)
	if err != nil {
		return nil, fmt.Errorf("the share of %s cannot be opened: %w", holder, err)
	}
	defer clear(value)
	if _, err := g.decode(sealed.Index, value); err != nil {
		return nil, fmt.Errorf("the share of %s: %w", holder, err)
	}
	if info, err = e.info(releaseInfo, holder, request); err != nil {
		return nil, err
	}
	released := &Released{Holder: holder}
	if released.Sealed, err = SealTo(executor, info, value); err != nil {
		return nil, fmt.Errorf("the executor's key: %w", err)
	}
	return released, nil
}

// Open rebuilds the secret from a quorum of every group. The caller clears it.
func (e *Envelope) Open(executor ecdh.KeyExchanger, request []byte, released []Released) ([]byte, error) {
	if e.Suite != Suite {
		return nil, fmt.Errorf("the envelope is of suite %q, not %q", e.Suite, Suite)
	}
	if len(e.Groups) == 0 {
		return nil, errors.New("the envelope has no groups")
	}
	shares, given := map[*SealedGroup][]secretsharing.Share{}, map[string]bool{}
	for _, r := range released {
		g, sealed := e.find(r.Holder)
		if g == nil {
			return nil, fmt.Errorf("%s holds no share of %s", r.Holder, e.Secret)
		}
		if given[r.Holder] {
			return nil, fmt.Errorf("%s gave its share twice", r.Holder)
		}
		given[r.Holder] = true
		info, err := e.info(releaseInfo, r.Holder, request)
		if err != nil {
			return nil, err
		}
		value, err := OpenWith(executor, info, r.Sealed)
		if err != nil {
			return nil, fmt.Errorf("the share of %s cannot be opened: %w", r.Holder, err)
		}
		share, err := g.decode(sealed.Index, value)
		clear(value)
		if err != nil {
			return nil, fmt.Errorf("the share of %s: %w", r.Holder, err)
		}
		shares[g] = append(shares[g], share)
	}
	total := field.NewScalar()
	for i := range e.Groups {
		g := &e.Groups[i]
		if len(shares[g]) < g.Need {
			return nil, fmt.Errorf("group %s has %d of the %d shares it needs", g.Name, len(shares[g]), g.Need)
		}
		part, err := secretsharing.Recover(uint(g.Need-1), shares[g])
		if err != nil {
			return nil, fmt.Errorf("group %s: %w", g.Name, err)
		}
		total.Add(total, part)
	}
	aead, aad, err := e.cipher(total)
	if err != nil {
		return nil, err
	}
	if len(e.Nonce) != aead.NonceSize() {
		return nil, fmt.Errorf("the nonce has %d bytes, not %d", len(e.Nonce), aead.NonceSize())
	}
	secret, err := aead.Open(nil, e.Nonce, e.Ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("the secret %s cannot be opened: %w", e.Secret, err)
	}
	return secret, nil
}

// SealTo encrypts plaintext to an uncompressed P-256 point, with HPKE.
func SealTo(point, info, plaintext []byte) ([]byte, error) {
	public, err := ecdh.P256().NewPublicKey(point)
	if err != nil {
		return nil, err
	}
	recipient, err := hpke.NewDHKEMPublicKey(public)
	if err != nil {
		return nil, err
	}
	return hpke.Seal(recipient, hpke.HKDFSHA256(), hpke.AES256GCM(), info, plaintext)
}

// OpenWith decrypts what SealTo made, with a key that can be in hardware.
func OpenWith(key ecdh.KeyExchanger, info, ciphertext []byte) ([]byte, error) {
	private, err := hpke.NewDHKEMPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return hpke.Open(private, hpke.HKDFSHA256(), hpke.AES256GCM(), info, ciphertext)
}
