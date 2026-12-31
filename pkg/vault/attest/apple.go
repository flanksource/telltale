package attest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

var (
	nonceExtension = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 8, 2}
	aclExtension   = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 8, 6}
)

// fullSecurity is the value of a Mac's key when System Integrity Protection and
// full security mode are on. Apple documents it as is.
const fullSecurity = "MEAMAjExMDowCQwCb2uhAwEB/zAJDAJvYaEDAQH/MAsMBG9kZWyhAwEB/zAVDARvc2duoAYMBHJzZWMwBaYDAgEB"

// The categories of how an app was distributed.
const (
	// categoryUnknown is what Apple calls invalid. Devices before iOS 27 give no category.
	categoryUnknown     = 0
	categoryAppStore    = 4
	categoryDeveloperID = 6
)

// AppAttest is an attestation that has to be verified.
type AppAttest struct {
	// Object is what attestKey gave.
	Object []byte
	// AppID is the team and bundle ID.
	AppID string
	// ClientDataHash is what the app gave attestKey: here, a hash of its keys.
	ClientDataHash []byte
	Mac            bool
	// Development also accepts apps that are still being tested.
	Development bool
	At          time.Time
}

type appleObject struct {
	Format    string `cbor:"fmt"`
	Statement struct {
		Certificates [][]byte `cbor:"x5c"`
		Receipt      []byte   `cbor:"receipt"`
	} `cbor:"attStmt"`
	AuthData []byte `cbor:"authData"`
}

// Apple verifies that a genuine device runs our own app, and that the app
// vouches for ClientDataHash. It follows the steps in Apple's guide.
func Apple(a AppAttest, roots *x509.CertPool) error {
	var object appleObject
	if err := strict.Unmarshal(a.Object, &object); err != nil {
		return fmt.Errorf("the App Attest object: %w", err)
	}
	if object.Format != "apple-appattest" || len(object.Statement.Certificates) < 2 {
		return errors.New("that is not an App Attest object")
	}
	leaf, err := appleLeaf(object.Statement.Certificates, roots, a.At)
	if err != nil {
		return err
	}
	nonce := sha256.Sum256(append(bytes.Clone(object.AuthData), a.ClientDataHash...))
	if got, err := appleOctets(leaf, nonceExtension); err != nil || !bytes.Equal(got, nonce[:]) {
		return errors.New("the App Attest object is for another challenge")
	}
	if a.Mac {
		want, err := base64.StdEncoding.DecodeString(fullSecurity)
		if err != nil {
			return err
		}
		if got, err := appleOctets(leaf, aclExtension); err != nil || !bytes.Equal(got, want) {
			return errors.New("the Mac does not have full security mode and System Integrity Protection on")
		}
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return errors.New("the App Attest key is not an elliptic curve key")
	}
	point, err := key.Bytes()
	if err != nil {
		return err
	}
	return checkAuthData(object.AuthData, a, sha256.Sum256(point))
}

func appleLeaf(chain [][]byte, roots *x509.CertPool, at time.Time) (*x509.Certificate, error) {
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil {
		return nil, fmt.Errorf("the App Attest certificate: %w", err)
	}
	intermediates := x509.NewCertPool()
	for _, der := range chain[1:] {
		certificate, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("the App Attest certificate: %w", err)
		}
		intermediates.AddCert(certificate)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return nil, fmt.Errorf("the App Attest object is not from a trusted Apple root: %w", err)
	}
	return leaf, nil
}

// appleOctets is the one octet string in an extension's sequence.
func appleOctets(certificate *x509.Certificate, id asn1.ObjectIdentifier) ([]byte, error) {
	for _, extension := range certificate.Extensions {
		if !extension.Id.Equal(id) {
			continue
		}
		// Each extension has a context tag of its own around the string.
		const anything = -1
		sequence, rest, err := readBER(extension.Value, 0)
		if err != nil || len(rest) > 0 || !sequence.has(anything) || !sequence.children[0].has(asn1.TagOctetString) {
			return nil, fmt.Errorf("the extension %s is malformed", id)
		}
		return sequence.children[0].children[0].content, nil
	}
	return nil, fmt.Errorf("there is no extension %s", id)
}

func checkAuthData(data []byte, a AppAttest, keyID [32]byte) error {
	// rpIdHash 32, flags 1, counter 4, aaguid 16, length 2, credential 32.
	const fixed = 32 + 1 + 4 + 16 + 2 + 32
	if len(data) < fixed {
		return errors.New("the App Attest data is too short")
	}
	if app := sha256.Sum256([]byte(a.AppID)); !bytes.Equal(data[:32], app[:]) {
		return fmt.Errorf("the App Attest object is not of %s", a.AppID)
	}
	if binary.BigEndian.Uint32(data[33:37]) != 0 {
		return errors.New("the App Attest key was used before")
	}
	switch string(data[37:53]) {
	case "appattest\x00\x00\x00\x00\x00\x00\x00":
	case "appattestdevelop":
		if !a.Development {
			return errors.New("the App Attest object is of the development environment")
		}
	default:
		return errors.New("the App Attest object is of an unknown environment")
	}
	if binary.BigEndian.Uint16(data[53:55]) != 32 || !bytes.Equal(data[55:87], keyID[:]) {
		return errors.New("the App Attest object is of another key")
	}
	category, err := appleCategory(data[fixed:])
	if err != nil {
		return err
	}
	if a.Development {
		return nil
	}
	if category == categoryUnknown {
		return errors.New("the device doesn't say where its app is from, which production needs: update it to iOS 27 or later")
	}
	if category != categoryAppStore && category != categoryDeveloperID {
		return fmt.Errorf("the app is of distribution category %d, neither the App Store's nor Developer ID's", category)
	}
	return nil
}

func appleCategory(rest []byte) (uint32, error) {
	// The key comes first. It is the one in the certificate, already checked.
	var key map[int]any
	rest, err := strict.UnmarshalFirst(rest, &key)
	if err != nil {
		return 0, fmt.Errorf("the App Attest key: %w", err)
	}
	if len(rest) == 0 {
		return categoryUnknown, nil
	}
	var extensions struct {
		Category []byte `cbor:"apple_validation_category_01"`
	}
	if err := strict.Unmarshal(rest, &extensions); err != nil {
		return 0, fmt.Errorf("the App Attest extensions: %w", err)
	}
	if len(extensions.Category) != 4 {
		return 0, errors.New("the App Attest object has no distribution category")
	}
	return binary.LittleEndian.Uint32(extensions.Category), nil
}
