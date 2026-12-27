// Package join enrols a device by three words that an administrator reads out.
// Both sides prove to each other that they know the words, through a server that
// neither trusts, and agree on keys that it does not learn.
package join

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha512"
	"encoding/binary"
	"errors"

	"github.com/bwesterb/go-ristretto"
)

// The suite CPACE-RISTR255-SHA512 of draft-irtf-cfrg-cpace-14, where the
// initiator speaks first.
const (
	dsi       = "CPaceRistretto255"
	macPrefix = "CPaceMac"
)

var errPeer = errors.New("the other side sent a key that cannot be right")

// share is what one side sends: a point, and data that both sides then agree on.
type share struct {
	Point []byte `json:"point"`
	Data  []byte `json:"data,omitempty"`
}

func (s share) bytes() []byte { return lvCat(s.Point, s.Data) }

// exchange is one side of a key exchange. It is good for one answer.
type exchange struct {
	sid    []byte
	secret ristretto.Scalar
	own    share
}

func lvCat(parts ...[]byte) (joined []byte) {
	for _, part := range parts {
		joined = append(binary.AppendUvarint(joined, uint64(len(part))), part...)
	}
	return joined
}

func generatorString(password, channel, sid []byte) []byte {
	padding := max(0, sha512.BlockSize-1-len(lvCat(password))-len(lvCat([]byte(dsi))))
	return lvCat([]byte(dsi), password, make([]byte, padding), channel, sid)
}

func generator(password, channel, sid []byte) *ristretto.Point {
	sum := sha512.Sum512(generatorString(password, channel, sid))
	var first, second ristretto.Point
	first.SetElligator((*[32]byte)(sum[:32]))
	second.SetElligator((*[32]byte)(sum[32:]))
	return first.Add(&first, &second)
}

// newExchange starts one side. Channel is what both must agree that this is for,
// and sid is of this exchange alone.
func newExchange(password, channel, sid, data []byte) *exchange {
	var secret ristretto.Scalar
	secret.Rand()
	return exchangeWith(&secret, password, channel, sid, data)
}

func exchangeWith(secret *ristretto.Scalar, password, channel, sid, data []byte) *exchange {
	var public ristretto.Point
	public.ScalarMult(generator(password, channel, sid), secret)
	return &exchange{sid: sid, secret: *secret, own: share{Point: public.Bytes(), Data: data}}
}

// multiply is scalar_mult_vfy, which refuses what is no point and the identity.
func multiply(secret *ristretto.Scalar, encoded []byte) ([]byte, error) {
	var point, product, identity ristretto.Point
	if len(encoded) != 32 || !point.SetBytes((*[32]byte)(encoded)) {
		return nil, errPeer
	}
	product.ScalarMult(&point, secret)
	if product.Equals(identity.SetZero()) {
		return nil, errPeer
	}
	return product.Bytes(), nil
}

// key is the draft's intermediate session key. It shows nothing about whether
// the other side had the same password: tags do.
func (e *exchange) key(peer share, initiator bool) ([]byte, error) {
	k, err := multiply(&e.secret, peer.Point)
	if err != nil {
		return nil, err
	}
	first, second := e.own, peer
	if !initiator {
		first, second = peer, e.own
	}
	text := append(lvCat([]byte(dsi+"_ISK"), e.sid, k), append(first.bytes(), second.bytes()...)...)
	sum := sha512.Sum512(text)
	clear(k)
	clear(text)
	e.secret.SetZero()
	return sum[:], nil
}

// tag confirms the key, by what its sender sent.
func tag(key, sid []byte, sent share) []byte {
	mac := sha512.Sum512(append(append([]byte(macPrefix), sid...), key...))
	h := hmac.New(sha512.New, mac[:])
	h.Write(sent.bytes())
	return h.Sum(nil)
}

func newSession() []byte {
	sid := make([]byte, 16)
	_, _ = rand.Read(sid)
	return sid
}
