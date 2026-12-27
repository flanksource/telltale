// Package internet lets a hub answer at an address that anybody can reach.
package internet

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
)

// Place is an address to listen on.
type Place struct {
	Listen string `json:"listen"`
	// Certificate and CertificateKey are PEM files, to answer with HTTPS. Without
	// them something in front has to, which production needs.
	Certificate    string `json:"certificate,omitempty"`
	CertificateKey string `json:"certificateKey,omitempty"`
}

func (p *Place) Validate() error {
	if p.Listen == "" {
		return errors.New("internet: it needs an address to listen on")
	}
	if (p.Certificate == "") != (p.CertificateKey == "") {
		return errors.New("internet: certificate and certificateKey go together")
	}
	return nil
}

type door struct{ net.Listener }

// Caller is nobody that this door knows: requests have to be signed.
func (door) Caller(*http.Request) (*identity.Caller, error) { return nil, nil }

func (p *Place) Open(context.Context) (hub.Door, error) {
	var settings *tls.Config
	if p.Certificate != "" {
		pair, err := tls.LoadX509KeyPair(p.Certificate, p.CertificateKey)
		if err != nil {
			return nil, fmt.Errorf("internet: %w", err)
		}
		settings = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	listener, err := net.Listen("tcp", p.Listen)
	if err != nil {
		return nil, fmt.Errorf("internet: %w", err)
	}
	if settings != nil {
		listener = tls.NewListener(listener, settings)
	}
	return door{listener}, nil
}
