package envelope

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

const (
	keeperInfo    = "telltale vault keeper v1 "
	keeperVersion = 1
	keeperSalt    = 32
)

// Keeper encrypts what stays on this device, with a P-256 key that can be in
// hardware. It is a keeper of commons-db, as those of cloud key services are.
//
// Unlike SealTo, nobody can make something that Decrypt accepts from the public
// half. The secret is what the key agrees on with its own public half, which only
// the key itself can compute. Otherwise whoever can write to the disk could
// replace what is there.
type Keeper struct {
	Key ecdh.KeyExchanger
	// Purpose is what it is for. What was encrypted for another is refused.
	Purpose string
}

func (k *Keeper) cipher(salt []byte) (cipher.AEAD, error) {
	shared, err := k.Key.ECDH(k.Key.PublicKey())
	if err != nil {
		return nil, fmt.Errorf("the device's key for %s: %w", k.Purpose, err)
	}
	defer clear(shared)
	secret, err := hkdf.Key(sha256.New, shared, salt, keeperInfo+k.Purpose, 32)
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Encrypt gives a version, a salt and the ciphertext.
func (k *Keeper) Encrypt(_ context.Context, plaintext []byte) ([]byte, error) {
	out := make([]byte, 1+keeperSalt)
	out[0] = keeperVersion
	if _, err := rand.Read(out[1:]); err != nil {
		return nil, err
	}
	aead, err := k.cipher(out[1:])
	if err != nil {
		return nil, err
	}
	// The salt gives each message a key of its own, so the nonce need not differ.
	return aead.Seal(out, make([]byte, aead.NonceSize()), plaintext, nil), nil
}

// Decrypt opens what Encrypt gave.
func (k *Keeper) Decrypt(_ context.Context, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < 1+keeperSalt || ciphertext[0] != keeperVersion {
		return nil, fmt.Errorf("that was not encrypted by a device's key for %s", k.Purpose)
	}
	aead, err := k.cipher(ciphertext[1 : 1+keeperSalt])
	if err != nil {
		return nil, err
	}
	plaintext, err := aead.Open(nil, make([]byte, aead.NonceSize()), ciphertext[1+keeperSalt:], nil)
	if err != nil {
		return nil, errors.New("this device's key for " + k.Purpose + " did not encrypt that, or it was changed")
	}
	return plaintext, nil
}

func (k *Keeper) Close() error { return nil }
