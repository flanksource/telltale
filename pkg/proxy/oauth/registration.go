// Copyright (c) 2026 Flanksource Inc
//
// Copied from flanksource/mission-control auth/oidc/dcr.go at
// 3cc3f641c5d7a41b85439d90e16e779fca30b66e. Carry security fixes both ways.

package oauth

// RFC 7591 Dynamic Client Registration.
//
// MCP clients (Claude Desktop, Codex CLI, VS Code) cannot be told a client_id —
// they discover the authorization server and register themselves. Registration
// is therefore open and unauthenticated, which rules out storing every
// registration: a bad actor could grow the table without bound.
//
// Instead the client_id *is* the client metadata, base64url encoded. Nothing is
// persisted at registration time and lookups are a pure decode. The encoding is
// deliberately unsigned: /register is open, so a hand-crafted client_id can only
// express something the same caller could have obtained by asking. To keep that
// true, Registered re-runs the exact validation performed at registration —
// anything that would have been rejected by POST /register is equally rejected
// on lookup.
//
// A client_id grants nothing on its own: a person still has to sign in, approve
// the client and be permitted by policy.
//
// MCP deprecates registration in favor of client ID metadata documents. Offer
// it only for a client that needs it.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	// RegistrationPath is the RFC 7591 client registration endpoint.
	RegistrationPath = "/register"

	dynamicClientIDPrefix = "dcr_"
	maxRegistrationBody   = 16 << 10
)

// registrationRequest is the RFC 7591 client metadata document sent by clients.
type registrationRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// registrationResponse is the RFC 7591 client information response.
type registrationResponse struct {
	ClientID                string   `json:"client_id"`
	ClientIDIssuedAt        int64    `json:"client_id_issued_at"`
	ClientName              string   `json:"client_name,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// Register answers a POST with a client ID that holds what was registered.
func Register(w http.ResponseWriter, r *http.Request) {
	var req registrationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRegistrationBody)).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_client_metadata", "request body is not valid JSON")
		return
	}

	redirectURIs, err := validateRedirectURIs(req.RedirectURIs)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
		return
	}

	// Only public clients are supported: MCP clients run on the user's machine
	// and cannot hold a secret, so no client_secret is ever issued.
	if m := req.TokenEndpointAuthMethod; m != "" && m != authMethodNone {
		WriteError(w, http.StatusBadRequest, "invalid_client_metadata",
			fmt.Sprintf("only token_endpoint_auth_method %q is supported", authMethodNone))
		return
	}

	grantTypes, err := validateGrantTypes(req.GrantTypes)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}

	for _, rt := range req.ResponseTypes {
		if rt != responseTypeCode {
			WriteError(w, http.StatusBadRequest, "invalid_client_metadata", fmt.Sprintf("unsupported response_type %q", rt))
			return
		}
	}

	name := clientName(req.ClientName)
	issued := time.Now().Unix()

	clientID, err := encodeClientID(Client{
		Name:         name,
		RedirectURIs: redirectURIs,
		IssuedAt:     issued,
		GrantTypes:   grantTypes,
	})
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_client_metadata", "client metadata is too large")
		return
	}

	writeJSON(w, http.StatusCreated, registrationResponse{
		ClientID:                clientID,
		ClientIDIssuedAt:        issued,
		ClientName:              name,
		RedirectURIs:            redirectURIs,
		GrantTypes:              grantTypes,
		ResponseTypes:           []string{responseTypeCode},
		TokenEndpointAuthMethod: authMethodNone,
	})
}

func encodeClientID(md Client) (string, error) {
	payload, err := json.Marshal(md)
	if err != nil {
		return "", err
	}

	id := dynamicClientIDPrefix + base64.RawURLEncoding.EncodeToString(payload)
	if len(id) > maxClientIDLength {
		return "", fmt.Errorf("encoded client_id exceeds %d characters", maxClientIDLength)
	}
	return id, nil
}

// Registered gives the client that a registered client_id holds, the reverse of
// encodeClientID. It re-applies registration-time
// validation so that a hand-crafted client_id can never express more than
// POST /register would have handed out.
func Registered(clientID string) (*Client, error) {
	if !strings.HasPrefix(clientID, dynamicClientIDPrefix) {
		return nil, fmt.Errorf("not a dynamically registered client")
	}
	if len(clientID) > maxClientIDLength {
		return nil, fmt.Errorf("client_id exceeds %d characters", maxClientIDLength)
	}

	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(clientID, dynamicClientIDPrefix))
	if err != nil {
		return nil, fmt.Errorf("client_id is not valid base64url")
	}

	var md Client
	if err := json.Unmarshal(payload, &md); err != nil {
		return nil, fmt.Errorf("client_id does not carry valid client metadata")
	}

	redirectURIs, err := validateRedirectURIs(md.RedirectURIs)
	if err != nil {
		return nil, err
	}
	md.RedirectURIs = redirectURIs

	if md.GrantTypes, err = validateGrantTypes(md.GrantTypes); err != nil {
		return nil, err
	}
	md.Name, md.ID = clientName(md.Name), clientID

	return &md, nil
}
