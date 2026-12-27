// Package ai opens the models of Anthropic and OpenAI through a gateway that
// holds the key.
package ai

import (
	"errors"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// The names of the services in Cedar actions and credentials.
const (
	Anthropic = "anthropic"
	OpenAI    = "openai"
)

// Role are the models of an AI service.
type Role struct {
	Credential string   `json:"credential" clicky:"required,title=Credential,desc=Name of the API key in the gateway"`
	Models     []string `json:"models" clicky:"required,title=Models,desc=Models by name or glob such as claude-*"`
}

func (r *Role) Validate() error {
	return errors.Join(credential.Blank("credential", r.Credential),
		credential.List{Field: "models", Values: r.Models, Valid: credential.Glob, Want: "the name of a model or a glob"}.Check())
}

func (r *Role) Supports() credential.Support {
	return credential.Support{Access: credential.GatewayOnly()}
}

func (r *Role) Upstream() credential.Upstream {
	upstream := credential.Upstream{Engine: credential.HTTP, Credential: r.Credential}
	for _, model := range r.Models {
		upstream.Targets = append(upstream.Targets, "model/"+model)
	}
	return upstream
}
