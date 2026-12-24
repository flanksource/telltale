package httpproxy

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

// evaluate runs transforms in this process.
func evaluate(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	return transform.Evaluate(expression, variables)
}

// interceptor is the proxy's own transform, or one that changes nothing.
func (p Options) interceptor() intercept.Interceptor {
	if p.Transform == nil {
		return intercept.Interceptor{}
	}
	return intercept.Interceptor{Name: "the proxy", Request: p.Transform.Request, Response: p.Transform.Response, Evaluate: evaluate}
}

// validateTransform compiles the proxy's own transform. A connect proxy could
// not apply it to https.
func (p Options) validateTransform() error {
	if p.Transform == nil {
		return nil
	}
	if p.Mode != ModeMITM {
		return fmt.Errorf("transform applies only to mode %q: a %q tunnel cannot be read", ModeMITM, p.Mode)
	}
	return errors.Join(p.Transform.Validate(), p.Transform.Check(transform.Check))
}
