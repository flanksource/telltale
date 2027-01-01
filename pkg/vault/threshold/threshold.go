// Package threshold splits an RSA key between holders, some of whom sign with their
// shares. Their partial signatures combine into one that nobody can tell from any other,
// and the key is never put together again.
//
// All of the mathematics is Cloudflare's, in github.com/cloudflare/circl/tss/rsa. This
// package only says how it is used: with RS256, with blinding, and with a key that is
// checked before and a signature that is checked after.
package threshold

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"fmt"

	tss "github.com/cloudflare/circl/tss/rsa"
)

const (
	// FewestNeeded is how many holders have to sign at least. If one were enough, the
	// share of each would be the key itself.
	FewestNeeded = 2
	// MostMembers is how many holders there can be.
	MostMembers = 20
	// exponent is the public one of nearly every key. Combining needs a prime that is
	// larger than the number of holders.
	exponent = 65537
	smallest = 2048
)

// Quorum is how many of its members have to sign.
type Quorum struct{ Need, Members int }

// Check refuses a quorum that a key can't be split for.
func (q Quorum) Check() error {
	if q.Need < FewestNeeded {
		return fmt.Errorf("%d can sign, and it takes %d or more: otherwise each holder has the whole key", q.Need, FewestNeeded)
	}
	if q.Members < q.Need || q.Members > MostMembers {
		return fmt.Errorf("%d of %d members can't sign: there can be %d at most", q.Need, q.Members, MostMembers)
	}
	return nil
}

// Partial is what one holder makes of a digest. Index counts the members from 1.
type Partial struct {
	Index int
	Value []byte
}

// CheckKey refuses a public key that this package cannot use.
func CheckKey(key *rsa.PublicKey) error {
	if key.N.BitLen() < smallest || key.N.BitLen()%8 != 0 || key.N.Bit(0) == 0 {
		return fmt.Errorf("an RSA key of %d bits cannot be used: it takes %d or more, in whole bytes", key.N.BitLen(), smallest)
	}
	if key.E != exponent {
		return fmt.Errorf("the RSA key has the public exponent %d, and only %d can be used", key.E, exponent)
	}
	return nil
}

// Split gives a share to each member, in their order.
func Split(key *rsa.PrivateKey, quorum Quorum) ([][]byte, error) {
	if err := errors.Join(CheckKey(&key.PublicKey), key.Validate(), quorum.Check()); err != nil {
		return nil, err
	}
	dealt, err := tss.Deal(rand.Reader, uint(quorum.Members), uint(quorum.Need), key, false)
	if err != nil {
		return nil, err
	}
	shares := make([][]byte, len(dealt))
	for i := range dealt {
		if shares[i], err = dealt[i].MarshalBinary(); err != nil {
			return nil, err
		}
	}
	return shares, nil
}

// pad is the number that a signature of a digest is a root of.
func pad(key *rsa.PublicKey, digest [sha256.Size]byte) ([]byte, error) {
	return tss.PKCS1v15Padder{}.Pad(key, crypto.SHA256, digest[:])
}

// Sign makes a holder's part of an RS256 signature. The key has to be the one that the
// share is of: with another modulus, what this gives could tell the share.
//
// The arithmetic is not constant-time. It is blinded instead, with a new random number
// each time.
func Sign(key *rsa.PublicKey, share []byte, digest [sha256.Size]byte) ([]byte, error) {
	if err := CheckKey(key); err != nil {
		return nil, err
	}
	var own tss.KeyShare
	if err := own.UnmarshalBinary(share); err != nil {
		return nil, errors.New("the share cannot be read")
	}
	padded, err := pad(key, digest)
	if err != nil {
		return nil, err
	}
	signed, err := own.Sign(rand.Reader, key, padded, true)
	if err != nil {
		return nil, err
	}
	return signed.MarshalBinary()
}

// Combine makes a signature of the parts of a quorum, and checks it. It uses nothing
// secret.
func Combine(key *rsa.PublicKey, quorum Quorum, partials []Partial, digest [sha256.Size]byte) ([]byte, error) {
	if err := errors.Join(CheckKey(key), quorum.Check()); err != nil {
		return nil, err
	}
	if len(partials) < quorum.Need {
		return nil, fmt.Errorf("there are %d of the %d partial signatures it needs", len(partials), quorum.Need)
	}
	seen := map[int]bool{}
	signed := make([]tss.SignShare, len(partials))
	for i, p := range partials {
		if p.Index < 1 || p.Index > quorum.Members {
			return nil, fmt.Errorf("there is no member %d", p.Index)
		}
		if seen[p.Index] {
			return nil, fmt.Errorf("member %d signed twice", p.Index)
		}
		seen[p.Index] = true
		// Few bytes more than the modulus: longer ones only take time.
		if len(p.Value) > key.Size()+16 {
			return nil, fmt.Errorf("the partial signature of member %d is too long", p.Index)
		}
		if err := signed[i].UnmarshalBinary(p.Value); err != nil {
			return nil, fmt.Errorf("the partial signature of member %d cannot be read", p.Index)
		}
		if signed[i].Index != uint(p.Index) {
			return nil, fmt.Errorf("the partial signature of member %d says that it is of member %d", p.Index, signed[i].Index)
		}
	}
	padded, err := pad(key, digest)
	if err != nil {
		return nil, err
	}
	signature, err := tss.CombineSignShares(key, uint(quorum.Members), uint(quorum.Need), signed, padded)
	if err == nil {
		err = rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature)
	}
	if err != nil {
		return nil, fmt.Errorf("the partial signatures make no valid signature: at least one of them is wrong: %w", err)
	}
	return signature, nil
}
