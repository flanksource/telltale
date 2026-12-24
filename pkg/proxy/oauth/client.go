// Copyright (c) 2026 Flanksource Inc
//
// Copied from flanksource/mission-control auth/oidc/metadata_client.go at
// 3cc3f641c5d7a41b85439d90e16e779fca30b66e. Carry security fixes both ways.

package oauth

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

const (
	// maxClientIDLength bounds metadata client identifiers from unauthenticated callers.
	maxClientIDLength = 4096

	maxRedirectURIs      = 10
	maxRedirectURILength = 512
	maxClientNameLength  = 128
)

const (
	authMethodNone        = "none"
	responseTypeCode      = "code"
	grantTypeCode         = "authorization_code"
	grantTypeRefreshToken = "refresh_token"
)

// Client is a public client, as its document or its registration describes it.
// Its compact field names keep registered client IDs short.
type Client struct {
	ID           string   `json:"-"`
	Name         string   `json:"n,omitempty"`
	RedirectURIs []string `json:"r"`
	IssuedAt     int64    `json:"i,omitempty"`
	GrantTypes   []string `json:"g,omitempty"`
}

// Redirects reports whether the client may be sent to uri: exactly one of its
// own, or a loopback one on any port, which a client picks as it starts
// (RFC 8252 section 7.3).
func (c Client) Redirects(uri string) bool {
	if slices.Contains(c.RedirectURIs, uri) {
		return true
	}
	asked, err := url.Parse(uri)
	if err != nil || asked.Scheme != "http" || asked.User != nil || strings.Contains(uri, "#") || !isLoopbackHost(asked.Hostname()) {
		return false
	}
	asked.Host = asked.Hostname()
	return slices.ContainsFunc(c.RedirectURIs, func(registered string) bool {
		own, err := url.Parse(registered)
		if err != nil || !isLoopbackHost(own.Hostname()) {
			return false
		}
		own.Host = own.Hostname()
		return own.String() == asked.String()
	})
}

// MayRefresh reports whether the client asked for refresh tokens.
func (c Client) MayRefresh() bool { return slices.Contains(c.GrantTypes, grantTypeRefreshToken) }

// clientName is what a consent page may show: one line, cut to a length.
func clientName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name))
	if runes := []rune(name); len(runes) > maxClientNameLength {
		name = string(runes[:maxClientNameLength])
	}
	return name
}

// validateRedirectURIs enforces the redirect URI rules for public clients:
// https anywhere, or plain http only on loopback (RFC 8252 §7.3).
func validateRedirectURIs(uris []string) ([]string, error) {
	if len(uris) == 0 {
		return nil, fmt.Errorf("redirect_uris is required")
	}
	if len(uris) > maxRedirectURIs {
		return nil, fmt.Errorf("at most %d redirect_uris are allowed", maxRedirectURIs)
	}

	validated := make([]string, 0, len(uris))
	for _, raw := range uris {
		if len(raw) > maxRedirectURILength {
			return nil, fmt.Errorf("redirect_uri exceeds %d characters", maxRedirectURILength)
		}

		u, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("redirect_uri %q is not a valid URL", raw)
		}
		if u.Fragment != "" || strings.Contains(raw, "#") {
			return nil, fmt.Errorf("redirect_uri %q must not contain a fragment", raw)
		}

		switch u.Scheme {
		case "https":
		case "http":
			if !isLoopbackHost(u.Hostname()) {
				return nil, fmt.Errorf("redirect_uri %q must use https unless it is a loopback address", raw)
			}
		default:
			return nil, fmt.Errorf("redirect_uri %q must use the https or http scheme", raw)
		}

		if u.User != nil {
			return nil, fmt.Errorf("redirect_uri %q must not contain a username or password", raw)
		}
		if u.Host == "" {
			return nil, fmt.Errorf("redirect_uri %q must include a host", raw)
		}

		validated = append(validated, raw)
	}

	return validated, nil
}

// validateGrantTypes returns the requested grant types this server supports.
// Unsupported grant types are ignored rather than rejected, because clients
// advertise grants (e.g. jwt-bearer) that this server simply never issues.
// An empty request defaults to authorization_code (RFC 7591 §2); otherwise
// authorization_code must be among the requested grants.
func validateGrantTypes(requested []string) ([]string, error) {
	if len(requested) == 0 {
		return []string{grantTypeCode}, nil
	}

	var supported []string
	hasAuthorizationCode := false
	for _, grantType := range requested {
		switch grantType {
		case grantTypeCode:
			hasAuthorizationCode = true
		case grantTypeRefreshToken:
		default:
			continue
		}
		supported = append(supported, grantType)
	}
	if !hasAuthorizationCode {
		return nil, fmt.Errorf("grant_types must include %q", grantTypeCode)
	}
	return supported, nil
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}
