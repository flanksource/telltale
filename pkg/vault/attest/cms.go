package attest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/asn1"
	"errors"
	"fmt"
	"slices"
)

var (
	oidEnveloped = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 3}
	oidData      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidAES256CBC = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
	oidOAEP      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 7}
)

// element is one element of BER, which unlike DER can leave out its length.
type element struct {
	class, tag int
	content    []byte
	children   []element
}

func readBER(data []byte, depth int) (e element, rest []byte, err error) {
	malformed := errors.New("malformed BER")
	if len(data) < 2 || depth > 16 || data[0]&0x1f == 0x1f {
		return e, nil, malformed
	}
	constructed := data[0]&0x20 != 0
	e.class, e.tag = int(data[0]>>6), int(data[0]&0x1f)
	length, data := int(data[1]), data[2:]
	if length == 0x80 {
		if !constructed {
			return e, nil, malformed
		}
		for !bytes.HasPrefix(data, []byte{0, 0}) {
			var child element
			if child, data, err = readBER(data, depth+1); err != nil {
				return e, nil, err
			}
			e.children = append(e.children, child)
		}
		return e, data[2:], nil
	}
	if length > 0x80 {
		size := length & 0x7f
		if size > 3 || len(data) < size {
			return e, nil, malformed
		}
		length = 0
		for _, b := range data[:size] {
			length = length<<8 | int(b)
		}
		data = data[size:]
	}
	if len(data) < length {
		return e, nil, malformed
	}
	e.content, rest = data[:length], data[length:]
	for inner := e.content; constructed && len(inner) > 0; {
		var child element
		if child, inner, err = readBER(inner, depth+1); err != nil {
			return e, nil, err
		}
		e.children = append(e.children, child)
	}
	return e, rest, nil
}

func (e element) is(id asn1.ObjectIdentifier) bool {
	encoded, err := asn1.Marshal(id)
	return err == nil && e.class == 0 && e.tag == asn1.TagOID && bytes.Equal(encoded[2:], e.content)
}

// octets joins a string that may be in pieces.
func (e element) octets() []byte {
	if len(e.children) == 0 {
		return e.content
	}
	var all [][]byte
	for _, child := range e.children {
		all = append(all, child.octets())
	}
	return slices.Concat(all...)
}

// has reports whether the element has exactly these tags below it, of which
// those that are negative are optional context tags.
func (e element) has(tags ...int) bool {
	if len(e.children) != len(tags) {
		return false
	}
	for i, tag := range tags {
		if tag >= 0 && (e.children[i].class != 0 || e.children[i].tag != tag) {
			return false
		}
	}
	return true
}

// OpenCMS decrypts the CiphertextForRecipient that KMS gives an attested
// caller: RSA-OAEP with SHA-256 for the key, and AES-256-CBC for the content.
func OpenCMS(message []byte, key *rsa.PrivateKey) ([]byte, error) {
	malformed := errors.New("the answer of KMS is not an envelope for one recipient")
	outer, rest, err := readBER(message, 0)
	if err != nil {
		return nil, fmt.Errorf("the answer of KMS: %w", err)
	}
	const anything = -1
	if len(rest) > 0 || !outer.has(asn1.TagOID, anything) || !outer.children[0].is(oidEnveloped) || !outer.children[1].has(asn1.TagSequence) {
		return nil, malformed
	}
	enveloped := outer.children[1].children[0]
	if !enveloped.has(asn1.TagInteger, asn1.TagSet, asn1.TagSequence) || !enveloped.children[1].has(asn1.TagSequence) {
		return nil, malformed
	}
	recipient, content := enveloped.children[1].children[0], enveloped.children[2]
	if !recipient.has(asn1.TagInteger, anything, asn1.TagSequence, asn1.TagOctetString) || len(recipient.children[2].children) == 0 || !recipient.children[2].children[0].is(oidOAEP) ||
		!content.has(asn1.TagOID, asn1.TagSequence, anything) || !content.children[1].has(asn1.TagOID, asn1.TagOctetString) || !content.children[1].children[0].is(oidAES256CBC) {
		return nil, malformed
	}
	contentKey, err := rsa.DecryptOAEP(sha256.New(), nil, key, recipient.children[3].octets(), nil)
	if err != nil {
		return nil, fmt.Errorf("the answer of KMS is for another key: %w", err)
	}
	defer clear(contentKey)
	return openCBC(contentKey, content.children[1].children[1].octets(), content.children[2].octets())
}

func openCBC(key, iv, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(key) != 32 || len(iv) != aes.BlockSize || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("the content of the answer of KMS is malformed")
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	padding := int(plain[len(plain)-1])
	if padding < 1 || padding > aes.BlockSize || !bytes.Equal(plain[len(plain)-padding:], bytes.Repeat([]byte{byte(padding)}, padding)) {
		return nil, errors.New("the content of the answer of KMS is not what was encrypted")
	}
	return plain[:len(plain)-padding], nil
}
