// Package transform evaluates the CEL expressions of an EgressPolicy, with
// gomplate's functions, over JSON.
package transform

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"cel.dev/cel-go/cel"
	"github.com/flanksource/gomplate/v4"
	"github.com/flanksource/gomplate/v4/celscript"
)

// Evaluate is the value of expression as JSON. The error never quotes the
// variables, only the expression.
func Evaluate(expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	environment := map[string]any{}
	var names []string
	for name, raw := range variables {
		value, err := decode(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		environment[name] = value
		names = append(names, name)
	}
	// Strict, so that a field that is not there is an error and not an empty
	// value that a filter lets through.
	value, err := gomplate.RunExpression(environment, gomplate.Template{Expression: expression, Strict: true})
	if err != nil {
		if err := Check(expression, names); err != nil {
			return nil, err
		}
		return nil, errors.New("the expression failed on what it was given")
	}
	result, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return nil, errors.New("the expression's value is not JSON")
	}
	return result, nil
}

// Check compiles an expression that has these variables and no others.
func Check(expression string, variables []string) error {
	environment := map[string]any{}
	for _, name := range variables {
		environment[name] = map[string]any{}
	}
	template := gomplate.Template{Expression: expression, Strict: true}
	env, err := cel.NewEnv(gomplate.CompileEnvOptions(environment, template)...)
	if err != nil {
		return err
	}
	script, err := celscript.Transpile(expression, variables)
	if err != nil {
		return err
	}
	if script.Lowered {
		_, _, err = script.Compile(env)
		return err
	}
	_, issues := env.Compile(expression)
	return issues.Err()
}

// decode reads JSON with its integers as integers, so that an ID passes
// through an expression unchanged.
func decode(raw jsontext.Value) (any, error) {
	var value any
	err := json.Unmarshal(raw, &value, json.WithUnmarshalers(json.UnmarshalFromFunc(func(from *jsontext.Decoder, to *any) error {
		if from.PeekKind() != jsontext.KindNumber {
			return errors.ErrUnsupported
		}
		number, err := from.ReadValue()
		if err != nil {
			return err
		}
		if strings.ContainsAny(string(number), ".eE") {
			*to, err = strconv.ParseFloat(string(number), 64)
			return err
		}
		*to, err = strconv.ParseInt(string(number), 10, 64)
		return err
	})))
	if err != nil {
		return nil, errors.New("it is not JSON, or has a number that is too large")
	}
	return value, nil
}
