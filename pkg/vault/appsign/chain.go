package appsign

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

var (
	oidDeveloperIDCA  = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 2, 6}
	oidDeveloperIDApp = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 1, 13}
)

// readChain reads the certificates that an app is signed with, up to the root. Without
// all of them, the app would only say its identifier about who made it, which anybody
// can choose.
func readChain(data []byte, at time.Time) ([]*x509.Certificate, error) {
	var chain []*x509.Certificate
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("there is a %s with the certificates", block.Type)
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		chain = append(chain, c)
	}
	if len(chain) == 0 {
		return nil, errors.New("there is no certificate in PEM")
	}
	for i, c := range chain[:len(chain)-1] {
		if err := c.CheckSignatureFrom(chain[i+1]); err != nil {
			return nil, fmt.Errorf("%s did not issue the certificate before it: %w", chain[i+1].Subject, err)
		}
	}
	leaf, last := chain[0], chain[len(chain)-1]
	if len(chain) != 3 || !bytes.Equal(last.RawIssuer, last.RawSubject) {
		return nil, fmt.Errorf("there are %d certificates: it needs the Developer ID, the one that issued it, and so on up to the root", len(chain))
	}
	if !hasExtension(leaf, oidDeveloperIDApp) || !hasExtension(chain[1], oidDeveloperIDCA) || teamOf(leaf) == "" {
		return nil, fmt.Errorf("%s is not a Developer ID Application certificate", leaf.Subject)
	}
	if _, ok := leaf.PublicKey.(*rsa.PublicKey); !ok {
		return nil, fmt.Errorf("the key of %s is not RSA", leaf.Subject)
	}
	if at.Before(leaf.NotBefore) || at.After(leaf.NotAfter) {
		return nil, fmt.Errorf("%s is not valid at %s", leaf.Subject, at.Format(time.RFC3339))
	}
	return chain, nil
}

func hasExtension(c *x509.Certificate, id asn1.ObjectIdentifier) bool {
	for _, e := range c.Extensions {
		if e.Id.Equal(id) {
			return true
		}
	}
	return false
}

// teamOf is the Apple team that a certificate is of.
func teamOf(c *x509.Certificate) string {
	if len(c.Subject.OrganizationalUnit) == 0 {
		return ""
	}
	return c.Subject.OrganizationalUnit[0]
}
