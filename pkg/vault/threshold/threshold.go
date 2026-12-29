// Package threshold splits an RSA key between groups of holders, who sign with
// their shares. Their partial signatures combine into one that nobody can tell from
// any other, and the key is never put together again.
//
// It is the first protocol of Shoup's "Practical Threshold Signatures", with two
// changes. The key is the sum of one part for each group, so that a quorum of every
// group is needed. And shares are integers and not remainders, with room to hide
// what they are of, so that the key need not have safe primes: GitHub makes keys
// that don't.
//
// What a holder gives is not proven to be right. Combine finds out that a signature
// is wrong, and can't say whose part of it was.
package threshold

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"

	"filippo.io/bigmod"
)

const (
	// MostMembers is how many holders a group can have. Shares grow with it.
	MostMembers = 20
	// exponent is the public one of nearly every key. Combine needs a prime that is
	// larger than any group.
	exponent = 65537
	smallest = 2048
	// hiding is by how many bits the random part of a share is longer than what it
	// hides.
	hiding = 128
)

// digestInfo is what PKCS #1 v1.5 puts before a SHA-256 digest.
var digestInfo = []byte{0x30, 0x31, 0x30, 0x0d, 0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x02, 0x01, 0x05, 0x00, 0x04, 0x20}

// Group is holders of whom Need have to sign.
type Group struct{ Need, Members int }

// Partial is what one holder makes of a digest. Index counts the members of a group
// from 1.
type Partial struct {
	Group, Index int
	Value        []byte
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

// delta is the factorial that makes every Lagrange coefficient a whole number.
func delta(groups []Group) (*big.Int, error) {
	most := 0
	for _, g := range groups {
		if g.Need < 1 || g.Need > g.Members || g.Members > MostMembers {
			return nil, fmt.Errorf("a group needs %d of %d members, and can have %d at most", g.Need, g.Members, MostMembers)
		}
		most = max(most, g.Members)
	}
	if most == 0 {
		return nil, errors.New("a key needs groups to be split between")
	}
	return new(big.Int).MulRange(1, int64(most)), nil
}

// Split gives a share to each member of each group, in their order. All shares have
// the same length, which says nothing of the key.
func Split(key *rsa.PrivateKey, groups []Group) ([][][]byte, error) {
	if len(key.Primes) != 2 {
		return nil, fmt.Errorf("the RSA key has %d primes, not 2", len(key.Primes))
	}
	if err := errors.Join(CheckKey(&key.PublicKey), key.Validate()); err != nil {
		return nil, err
	}
	factorial, err := delta(groups)
	if err != nil {
		return nil, err
	}
	// Everything is raised to a multiple of 4, so exponents count modulo a quarter of
	// (p-1)(q-1).
	one := big.NewInt(1)
	order := new(big.Int).Mul(new(big.Int).Sub(key.Primes[0], one), new(big.Int).Sub(key.Primes[1], one))
	order.Rsh(order, 2)
	last := new(big.Int).ModInverse(big.NewInt(exponent), order)
	if last == nil {
		return nil, errors.New("the RSA key cannot be split: its public exponent has no inverse")
	}
	// What a coefficient has to hide is a multiple of the factorial, less than the
	// modulus times this, and less than 2 to the number of members times as large.
	random := new(big.Int).Lsh(one, uint(key.N.BitLen()+factorial.BitLen()+MostMembers+hiding))
	bound := new(big.Int).Mul(factorial, key.N)
	for power, i := big.NewInt(MostMembers), 1; i < MostMembers; i++ {
		bound.Add(bound, new(big.Int).Mul(random, power))
		power.Mul(power, big.NewInt(MostMembers))
	}
	width := (bound.BitLen() + 7) / 8

	shares := make([][][]byte, len(groups))
	for i, g := range groups {
		part := last
		if i < len(groups)-1 {
			if part, err = rand.Int(rand.Reader, order); err != nil {
				return nil, err
			}
			last.Sub(last, part).Mod(last, order)
		}
		coefficients := []*big.Int{new(big.Int).Mul(factorial, part)}
		for len(coefficients) < g.Need {
			c, err := rand.Int(rand.Reader, random)
			if err != nil {
				return nil, err
			}
			coefficients = append(coefficients, c)
		}
		for index := 1; index <= g.Members; index++ {
			value := new(big.Int)
			for j := len(coefficients) - 1; j >= 0; j-- {
				value.Mul(value, big.NewInt(int64(index))).Add(value, coefficients[j])
			}
			shares[i] = append(shares[i], value.FillBytes(make([]byte, width)))
		}
	}
	return shares, nil
}

// pad is the number that a signature of a digest is a root of.
func pad(key *rsa.PublicKey, digest [sha256.Size]byte) []byte {
	padded := make([]byte, key.Size())
	padded[1] = 1
	end := len(padded) - len(digestInfo) - len(digest)
	for i := 2; i < end-1; i++ {
		padded[i] = 0xff
	}
	copy(padded[end:], digestInfo)
	copy(padded[end+len(digestInfo):], digest[:])
	return padded
}

// Sign makes a holder's part of an RS256 signature. How long it takes does not depend
// on the share. The key has to be the one that the share is of: with another modulus,
// what this gives could tell the share.
func Sign(key *rsa.PublicKey, share []byte, digest [sha256.Size]byte) ([]byte, error) {
	if err := CheckKey(key); err != nil {
		return nil, err
	}
	if len(share) == 0 {
		return nil, errors.New("the share is empty")
	}
	modulus, err := bigmod.NewModulus(key.N.Bytes())
	if err != nil {
		return nil, err
	}
	base, err := bigmod.NewNat().SetBytes(pad(key, digest), modulus)
	if err != nil {
		return nil, err
	}
	signed := bigmod.NewNat().Exp(base, share, modulus)
	return signed.Mul(signed, modulus).Mul(signed, modulus).Bytes(modulus), nil
}

// Combine makes a signature of the parts of a quorum of every group, and checks it.
// It uses nothing secret.
func Combine(key *rsa.PublicKey, groups []Group, partials []Partial, digest [sha256.Size]byte) ([]byte, error) {
	if err := CheckKey(key); err != nil {
		return nil, err
	}
	factorial, err := delta(groups)
	if err != nil {
		return nil, err
	}
	members := make([][]Partial, len(groups))
	for _, p := range partials {
		if p.Group < 0 || p.Group >= len(groups) || p.Index < 1 || p.Index > groups[p.Group].Members {
			return nil, fmt.Errorf("there is no member %d of group %d", p.Index, p.Group)
		}
		for _, other := range members[p.Group] {
			if other.Index == p.Index {
				return nil, fmt.Errorf("member %d of group %d signed twice", p.Index, p.Group)
			}
		}
		// More than enough would do as well, and only take longer.
		if len(members[p.Group]) < groups[p.Group].Need {
			members[p.Group] = append(members[p.Group], p)
		}
	}
	product := big.NewInt(1)
	for i, g := range groups {
		if len(members[i]) < g.Need {
			return nil, fmt.Errorf("group %d has %d of the %d partial signatures it needs", i, len(members[i]), g.Need)
		}
		for _, p := range members[i] {
			value := new(big.Int).SetBytes(p.Value)
			if value.Cmp(key.N) >= 0 || !raise(value, lagrange(factorial, members[i], p.Index), key.N) {
				return nil, fmt.Errorf("the partial signature of member %d of group %d is no number that it can be", p.Index, i)
			}
			product.Mul(product, value).Mod(product, key.N)
		}
	}
	// The product to the public exponent is the padded digest to 4 times the
	// factorial squared. That and the exponent have no factor in common, which
	// gives the root itself.
	power := new(big.Int).Mul(factorial, factorial)
	power.Lsh(power, 2)
	a, b := new(big.Int), new(big.Int)
	new(big.Int).GCD(a, b, power, big.NewInt(exponent))
	padded := new(big.Int).SetBytes(pad(key, digest))
	if !raise(product, a, key.N) || !raise(padded, b, key.N) {
		return nil, errors.New("the partial signatures do not combine")
	}
	signature := product.Mul(product, padded).Mod(product, key.N).FillBytes(make([]byte, key.Size()))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		return nil, errors.New("the partial signatures make no valid signature: at least one of them is wrong")
	}
	return signature, nil
}

// raise sets a value to its power, which can be negative. It reports false for a
// value that has no inverse.
func raise(value, power, modulus *big.Int) bool {
	return value.Sign() != 0 && value.Exp(value, power, modulus) != nil
}

// lagrange is the factorial times the coefficient of one of several points, for the
// value at 0.
func lagrange(factorial *big.Int, members []Partial, index int) *big.Int {
	above, below := new(big.Int).Set(factorial), big.NewInt(1)
	for _, other := range members {
		if other.Index != index {
			above.Mul(above, big.NewInt(int64(-other.Index)))
			below.Mul(below, big.NewInt(int64(index-other.Index)))
		}
	}
	return above.Quo(above, below)
}
