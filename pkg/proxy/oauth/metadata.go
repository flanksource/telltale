// Copyright (c) 2026 Flanksource Inc
//
// Adapted from flanksource/mission-control auth/oidc/oauth.go and resource.go at
// 3cc3f641c5d7a41b85439d90e16e779fca30b66e. Carry security fixes both ways.
// Telltale serves several resources, and knows its own address: it does not take
// one from the request's headers.

package oauth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

const (
	// ServerMetadataPath is the RFC 8414 document of the authorization server.
	ServerMetadataPath = "/.well-known/oauth-authorization-server"
	// ResourceMetadataPath prefixes the path of each resource (RFC 9728).
	ResourceMetadataPath = "/.well-known/oauth-protected-resource"

	AuthorizationPath = "/authorize"
	TokenPath         = "/token"
)

// ServerMetadata describes the authorization server to clients.
type ServerMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	ResponseTypes         []string `json:"response_types_supported"`
	GrantTypes            []string `json:"grant_types_supported"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
	// Claude reads client documents only from a server that also lists "none".
	TokenAuthMethods  []string `json:"token_endpoint_auth_methods_supported"`
	ClientDocuments   bool     `json:"client_id_metadata_document_supported"`
	IssuerInResponses bool     `json:"authorization_response_iss_parameter_supported"`
	// ProofAlgorithms are those of the proofs that tokens need, where they are
	// bound to a key (RFC 9449).
	ProofAlgorithms []string `json:"dpop_signing_alg_values_supported,omitempty"`
}

// NewServerMetadata describes the server at issuer. It offers registration only
// when asked to.
func NewServerMetadata(issuer string, registration bool) ServerMetadata {
	issuer = strings.TrimRight(issuer, "/")
	metadata := ServerMetadata{
		Issuer:                issuer,
		AuthorizationEndpoint: issuer + AuthorizationPath,
		TokenEndpoint:         issuer + TokenPath,
		ResponseTypes:         []string{responseTypeCode},
		GrantTypes:            []string{grantTypeCode, grantTypeRefreshToken},
		CodeChallengeMethods:  []string{"S256"},
		TokenAuthMethods:      []string{authMethodNone},
		ClientDocuments:       true,
		IssuerInResponses:     true,
	}
	if registration {
		metadata.RegistrationEndpoint = issuer + RegistrationPath
	}
	return metadata
}

// ServeHTTP answers with the document.
func (m ServerMetadata) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, m)
}

// ResourceMetadata says which authorization server speaks for a resource.
type ResourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	BearerMethods        []string `json:"bearer_methods_supported"`
}

// NewResourceMetadata describes one resource, by its whole address.
func NewResourceMetadata(issuer, resource string) ResourceMetadata {
	return ResourceMetadata{
		Resource:             resource,
		AuthorizationServers: []string{strings.TrimRight(issuer, "/")},
		BearerMethods:        []string{"header"},
	}
}

// ServeHTTP answers with the document.
func (m ResourceMetadata) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, m)
}

// Challenge is the WWW-Authenticate header that leads a client from a 401 to the
// resource's metadata.
func Challenge(issuer, resourcePath string) string {
	return `Bearer resource_metadata="` + strings.TrimRight(issuer, "/") + ResourceMetadataPath + resourcePath + `"`
}

// Resource gives the one resource that a request asks for, which known must
// accept. A request that names none, or more than one, is refused: a token is
// for one server.
func Resource(form url.Values, known func(resource string) bool) (string, error) {
	resources := form["resource"]
	if len(resources) != 1 || !known(resources[0]) {
		return "", errors.New("resource must be the address of one MCP server here")
	}
	return resources[0], nil
}

// SameResource refuses to exchange a grant for another resource than it was
// given for. The parameter may be left out.
func SameResource(form url.Values, granted string) error {
	if resources, ok := form["resource"]; ok && (len(resources) != 1 || resources[0] != granted) {
		return errors.New("requested resource does not match the authorized one")
	}
	return nil
}

// CORS lets a client in any web page read the documents and exchange codes. It
// never allows cookies, so do not put it before the sign-in pages.
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Access-Control-Allow-Origin", "*")
		header.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, MCP-Protocol-Version")
		header.Set("Access-Control-Expose-Headers", "WWW-Authenticate")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Tokens are what a client gets.
type Tokens struct {
	Access string `json:"access_token"`
	// Issued is what Access is, for an exchange alone (RFC 8693).
	Issued string `json:"issued_token_type,omitempty"`
	// Type is Bearer or DPoP.
	Type string `json:"token_type"`
	// Seconds is how long Access lasts.
	Seconds int64  `json:"expires_in"`
	Refresh string `json:"refresh_token,omitempty"`
}

// How a client must send its access token: by itself, or with a proof of the key
// that it is bound to.
const (
	Bearer = "Bearer"
	DPoP   = "DPoP"
)

// The names of RFC 8693, for exchanging one token for another.
const (
	GrantTypeExchange    = "urn:ietf:params:oauth:grant-type:token-exchange"
	TokenTypeJWT         = "urn:ietf:params:oauth:token-type:jwt"
	TokenTypeAccessToken = "urn:ietf:params:oauth:token-type:access_token"
)

// RoleAudience is how the audience of an exchange with the access broker starts, before
// the name of a role.
const RoleAudience = "role:"

// WriteTokens answers with tokens.
func WriteTokens(w http.ResponseWriter, tokens Tokens) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, tokens)
}

type errorResponse struct {
	Error       string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

// WriteError answers with an OAuth error.
func WriteError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, errorResponse{Error: code, Description: description})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
