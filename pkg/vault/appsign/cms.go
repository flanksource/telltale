package appsign

import (
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"time"
)

var (
	oidData          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidSignedData    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidContentType   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidMessageDigest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidSigningTime   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 5}
	oidTimestamp     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 2, 14}

	algorithmSHA256 = pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}, Parameters: asn1.NullRawValue}
	algorithmRSA    = pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}, Parameters: asn1.NullRawValue}
)

type attribute struct {
	Type   asn1.ObjectIdentifier
	Values []asn1.RawValue `asn1:"set"`
}

type contentInfo struct {
	Type    asn1.ObjectIdentifier
	Content asn1.RawValue `asn1:"optional"`
}

type issuerAndSerial struct {
	Issuer asn1.RawValue
	Serial *big.Int
}

type signerInfo struct {
	Version         int
	Signer          issuerAndSerial
	DigestAlgorithm pkix.AlgorithmIdentifier
	Signed          asn1.RawValue
	Algorithm       pkix.AlgorithmIdentifier
	Signature       []byte
	Unsigned        asn1.RawValue `asn1:"optional"`
}

type signedData struct {
	Version          int
	DigestAlgorithms []pkix.AlgorithmIdentifier `asn1:"set"`
	Content          contentInfo
	Certificates     asn1.RawValue
	Signers          []signerInfo `asn1:"set"`
}

func newAttribute(kind asn1.ObjectIdentifier, value any) (attribute, error) {
	encoded, err := asn1.Marshal(value)
	return attribute{Type: kind, Values: []asn1.RawValue{{FullBytes: encoded}}}, err
}

// signedAttributes are what a signature of content is over: their digest is what the
// vault signs. They have the time, so the same time has to be used to embed it.
func signedAttributes(content []byte, at time.Time) ([]byte, error) {
	digest := sha256.Sum256(content)
	var attributes []attribute
	for _, a := range []struct {
		kind  asn1.ObjectIdentifier
		value any
	}{{oidContentType, oidData}, {oidSigningTime, at.UTC().Truncate(time.Second)}, {oidMessageDigest, digest[:]}} {
		made, err := newAttribute(a.kind, a.value)
		if err != nil {
			return nil, err
		}
		attributes = append(attributes, made)
	}
	return asn1.MarshalWithParams(attributes, "set")
}

// tagged gives an encoded value another tag, as IMPLICIT does.
func tagged(tag int, encoded []byte) (asn1.RawValue, error) {
	var value asn1.RawValue
	if _, err := asn1.Unmarshal(encoded, &value); err != nil {
		return value, err
	}
	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, IsCompound: true, Bytes: value.Bytes}, nil
}

// detached is the CMS signature that a program has, with a timestamp if there is one.
func detached(chain []*x509.Certificate, attributes, signature, timestamp []byte) ([]byte, error) {
	signed, err := tagged(0, attributes)
	if err != nil {
		return nil, err
	}
	signer := signerInfo{
		Version: 1, Signer: issuerAndSerial{Issuer: asn1.RawValue{FullBytes: chain[0].RawIssuer}, Serial: chain[0].SerialNumber},
		DigestAlgorithm: algorithmSHA256, Signed: signed, Algorithm: algorithmRSA, Signature: signature,
	}
	if timestamp != nil {
		encoded, err := asn1.MarshalWithParams([]attribute{{Type: oidTimestamp, Values: []asn1.RawValue{{FullBytes: timestamp}}}}, "set")
		if err != nil {
			return nil, err
		}
		if signer.Unsigned, err = tagged(1, encoded); err != nil {
			return nil, err
		}
	}
	var certificates []byte
	for _, c := range chain {
		certificates = append(certificates, c.Raw...)
	}
	data, err := asn1.Marshal(signedData{
		Version: 1, DigestAlgorithms: []pkix.AlgorithmIdentifier{algorithmSHA256}, Content: contentInfo{Type: oidData},
		Certificates: asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: certificates},
		Signers:      []signerInfo{signer},
	})
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(contentInfo{Type: oidSignedData, Content: asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: data}})
}
