package ai

import (
	"github.com/flanksource/telltale/pkg/access/credential"
)

// AnthropicInstaller gives one session to Claude Code and to Anthropic's SDKs.
type AnthropicInstaller struct{}

func (AnthropicInstaller) Usage() credential.Usage {
	return credential.Usage{Gives: "ANTHROPIC_BASE_URL and ANTHROPIC_AUTH_TOKEN", Several: "One at a time"}
}

func (AnthropicInstaller) Install(issued []credential.Issued, options credential.Options) (*credential.Installation, error) {
	if err := credential.Single(issued, "Anthropic's tools"); err != nil {
		return nil, err
	}
	session, err := options.Session(issued[0])
	if err != nil {
		return nil, err
	}
	return &credential.Installation{
		// Claude Code prefers some of these, and asks before it uses a key.
		Unset: []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"},
		Set:   map[string]string{"ANTHROPIC_BASE_URL": session.Address, "ANTHROPIC_AUTH_TOKEN": session.Token},
	}, nil
}

// OpenAIInstaller gives one session to OpenAI's SDKs. Codex reads the address from
// its setting openai_base_url alone, and its key from a variable of its own.
type OpenAIInstaller struct{}

func (OpenAIInstaller) Usage() credential.Usage {
	return credential.Usage{Gives: "OPENAI_BASE_URL, OPENAI_API_KEY and CODEX_API_KEY", Several: "One at a time"}
}

func (OpenAIInstaller) Install(issued []credential.Issued, options credential.Options) (*credential.Installation, error) {
	if err := credential.Single(issued, "OpenAI's tools"); err != nil {
		return nil, err
	}
	session, err := options.Session(issued[0])
	if err != nil {
		return nil, err
	}
	return &credential.Installation{
		Unset: []string{"OPENAI_ORG_ID", "OPENAI_ORGANIZATION", "OPENAI_PROJECT_ID"},
		Set:   map[string]string{"OPENAI_BASE_URL": session.Address + "/v1", "OPENAI_API_KEY": session.Token, "CODEX_API_KEY": session.Token},
	}, nil
}
