//go:build js && wasm

package cfworker

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/syumai/workers-go/cloudflare"
	"github.com/syumai/workers-go/cloudflare/fetch"
)

// Transformation is what a gateway asks the Worker with gomplate, and Value or
// Error what it answers. gomplate is in a Worker of its own because a program
// with it takes three times the memory, for as long as a request lasts.
type Transformation struct {
	Expression string                    `json:"expression"`
	Variables  map[string]jsontext.Value `json:"variables,omitempty"`
	// Check has the expression only compiled, with these variables.
	Check []string `json:"check,omitempty"`
}

type Transformed struct {
	Value jsontext.Value `json:"value,omitzero"`
	Error string         `json:"error,omitempty"`
}

// Transform evaluates expression in the Worker bound as TRANSFORMS.
func Transform(ctx context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	return ask(ctx, Transformation{Expression: expression, Variables: variables})
}

// CheckTransform compiles expression there, with these variables and no others.
func CheckTransform(ctx context.Context, expression string, variables []string) error {
	_, err := ask(ctx, Transformation{Expression: expression, Check: variables})
	return err
}

func ask(ctx context.Context, asked Transformation) (jsontext.Value, error) {
	binding := cloudflare.GetBinding("TRANSFORMS")
	if binding.IsUndefined() {
		return nil, errors.New("TRANSFORMS is not bound")
	}
	question, err := json.Marshal(asked)
	if err != nil {
		return nil, err
	}
	// The host is for the library alone: a binding goes nowhere else.
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://transforms.invalid/", bytes.NewReader(question))
	if err != nil {
		return nil, err
	}
	response, err := fetch.NewClient(fetch.WithBinding(binding)).HTTPClient(fetch.RedirectModeManual).Transport.RoundTrip(request)
	if err != nil {
		return nil, fmt.Errorf("TRANSFORMS: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TRANSFORMS answered %d; see its log", response.StatusCode)
	}
	var answer Transformed
	if err := json.UnmarshalRead(response.Body, &answer); err != nil {
		return nil, errors.New("TRANSFORMS answered something else than a value")
	}
	if answer.Error != "" {
		return nil, errors.New(answer.Error)
	}
	return answer.Value, nil
}
