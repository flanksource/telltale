package access

import (
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// PassClaim is the claim with a Pass, which only the broker's tokens for a gateway
// have.
const PassClaim = "telltale_pass"

// Pass is what a gateway learns from the broker: who may use which role.
type Pass struct {
	Role string `json:"role"`
	// Digest is that of the role as the broker granted it.
	Digest string `json:"digest"`
	// Rules is the RulesDigest of the broker's policy. It is empty from v0.0.52 and
	// before, whose passes say nothing of the rules.
	Rules string `json:"rules,omitempty"`
	// The caller, as they came to the broker.
	Issuer  string         `json:"issuer"`
	Subject string         `json:"subject"`
	Client  string         `json:"client,omitempty"`
	Claims  map[string]any `json:"claims,omitempty"`
}

// Gateway is one that trusts the broker's passes.
type Gateway struct {
	Signer *issuer.Issuer
	// Address is its own, such as https://access-gateway.example.com.
	Address string
}

// NewGateway refuses an address that no pass could be sent to safely.
func NewGateway(signer *issuer.Issuer, address string) (*Gateway, error) {
	if u, err := url.Parse(address); err != nil || u.Scheme != "https" || u.Host == "" || "https://"+u.Host != address {
		return nil, fmt.Errorf("the address of an access gateway must be https and a host alone, such as https://access-gateway.example.com, not %q", address)
	}
	return &Gateway{Signer: signer, Address: address}, nil
}

// pass signs that a caller may use a role until a moment, for this gateway alone.
func (g *Gateway) pass(want Wanted) (*credential.Session, error) {
	role, holder := want.Role, want.Holder
	if want.Rules == "" {
		return nil, errors.New("a pass must say which rules it was given by")
	}
	opens, err := role.Digest()
	if err != nil {
		return nil, err
	}
	subject, err := issuer.Subject(role.Name, holder)
	if err != nil {
		return nil, err
	}
	signed, err := g.Signer.Sign(issuer.Token{Subject: subject, Audience: g.Address, Until: want.Until, Claims: map[string]any{
		PassClaim: Pass{Role: role.Name, Digest: opens, Rules: want.Rules, Issuer: holder.Provider, Subject: holder.Subject, Client: holder.Client, Claims: holder.Claims},
	}})
	if err != nil {
		return nil, err
	}
	session := &credential.Session{Address: g.Address + "/" + role.Name, Token: signed}
	if role.Cloudflare != nil {
		session.Account = role.Cloudflare.Account
	}
	return session, nil
}

// ReadPass is the pass in a token of the broker's that has been verified, and who
// it is for.
func ReadPass(verified *identity.Caller) (*Pass, *identity.Caller, error) {
	text, err := json.Marshal(verified.Claims[PassClaim])
	if err != nil {
		return nil, nil, err
	}
	var pass Pass
	if err := json.Unmarshal(text, &pass); err != nil || pass.Role == "" || pass.Digest == "" || pass.Issuer == "" || pass.Subject == "" {
		return nil, nil, errors.New("the token is not one for a role")
	}
	return &pass, &identity.Caller{Provider: pass.Issuer, Subject: pass.Subject, Client: pass.Client, Claims: jwt.MapClaims(pass.Claims), ExpiresAt: verified.ExpiresAt}, nil
}

// Digest is what people agree to when they approve a role: what it opens, and who
// had to agree. Another encoder would give every grant there is another one.
func (r *Role) Digest() (string, error) {
	return digest(r.Target, r.Privileged, r.Emergency, r.Approval, r.Approvers)
}

// RulesDigest is that of the rules and expressions that a role of the policy is held
// to: its own and those of every role. Unlike Digest, a grant outlives a change of it.
func (p *AccessPolicy) RulesDigest(role *Role) (string, error) {
	return digest(p.Spec.Policy, p.Spec.Transform, role.Policy, role.Transform)
}

func digest(of ...any) (string, error) {
	text, err := jsonv1.Marshal(of)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:]), nil
}
