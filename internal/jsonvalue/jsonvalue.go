// Package jsonvalue reads JSON the way transforms do.
package jsonvalue

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strconv"
	"strings"
)

// Decode reads JSON with its integers as integers, so that an ID passes
// through an expression unchanged.
func Decode(raw jsontext.Value) (any, error) {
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

// Encode writes a value with its fields in order.
func Encode(value any) (jsontext.Value, error) {
	return json.Marshal(value, json.Deterministic(true))
}

// Same reports whether an expression that was given one value gave it back as
// the other.
func Same(given, back jsontext.Value) bool {
	texts := [2]string{}
	for i, raw := range []jsontext.Value{given, back} {
		value, err := Decode(raw)
		if err != nil {
			return false
		}
		text, err := Encode(value)
		if err != nil {
			return false
		}
		texts[i] = string(text)
	}
	return texts[0] == texts[1]
}
