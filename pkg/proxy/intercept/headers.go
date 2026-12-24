package intercept

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"

	"github.com/flanksource/telltale/internal/jsonvalue"
)

// framing are the headers that belong to one connection or say how a message is
// packed. The proxy keeps them itself.
var framing = []string{
	"connection", "content-encoding", "content-length", "expect", "host", "keep-alive", "proxy-authenticate",
	"proxy-connection", "te", "trailer", "transfer-encoding", "upgrade", "accept-encoding",
}

// digests are the headers that are wrong once a body has changed.
var digests = []string{"content-digest", "content-md5", "digest", "repr-digest"}

// Credential reports whether a header holds a credential, by its name: those
// that a recording blanks. Expressions neither see nor set them.
func Credential(name string) bool {
	name = strings.ToLower(name)
	for _, prefix := range []string{"authorization", "bearer", "session"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	for _, suffix := range []string{"cookie", "token", "-secret", "-key"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return strings.Contains(name, "sessionid") || strings.Contains(name, "sessid") ||
		slices.Contains([]string{"proxy-authorization", "password", "passwd", "pwd"}, name)
}

func (i Interceptor) hides(name string) bool {
	return Credential(name) || slices.Contains(framing, strings.ToLower(name)) ||
		slices.ContainsFunc(i.Credentials, func(other string) bool { return strings.EqualFold(name, other) })
}

// applyHeaders makes the headers what an expression made of those it was given.
// One that it left alone keeps its lines as they were.
func (i Interceptor) applyHeaders(headers http.Header, given, made object) error {
	wanted, err := made.several("headers")
	if err != nil {
		return err
	}
	var before map[string]jsontext.Value
	if err := json.Unmarshal(given["headers"], &before); err != nil {
		return err
	}
	seen := map[string]bool{}
	for name, values := range wanted {
		lower := strings.ToLower(name)
		switch {
		case !httpguts.ValidHeaderFieldName(name) || seen[lower]:
			return errors.New("it has a header whose name cannot be sent, or is there twice")
		case i.hides(name):
			return fmt.Errorf("it sets %s, which the proxy keeps to itself", lower)
		case slices.ContainsFunc(values, func(value string) bool { return !httpguts.ValidHeaderFieldValue(value) }):
			return fmt.Errorf("its value of %s cannot be sent", lower)
		}
		seen[lower] = true
		if old, ok := before[lower]; ok && jsonvalue.Same(old, list(values)) {
			continue
		}
		remove(headers, lower)
		headers[http.CanonicalHeaderKey(name)] = values
	}
	for lower := range before {
		if !seen[lower] {
			remove(headers, lower)
		}
	}
	return nil
}

// remove deletes a header however its name is written.
func remove(headers http.Header, name string) {
	for each := range headers {
		if strings.EqualFold(each, name) {
			delete(headers, each)
		}
	}
}

// object is a request or response as an expression has it.
type object map[string]jsontext.Value

func (o object) write() jsontext.Value {
	raw, err := json.Marshal(o, json.Deterministic(true))
	if err != nil {
		panic(err) // each value was written or read as JSON
	}
	return raw
}

func (o object) only(names ...string) error {
	for name := range o {
		if !slices.Contains(names, name) {
			return fmt.Errorf("its value has more than %s", strings.Join(names, ", "))
		}
	}
	return nil
}

func (o object) text(name string) (string, error) {
	var value string
	if err := json.Unmarshal(o[name], &value); err != nil {
		return "", fmt.Errorf("its value has no %s, or one that is not text", name)
	}
	return value, nil
}

// several reads a field that several wrote. Numbers and booleans stand for
// their text, and null for nothing.
func (o object) several(name string) (map[string][]string, error) {
	wrong := fmt.Errorf("its value has no %s, or one that is not an object of texts", name)
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(o[name], &fields); err != nil || fields == nil {
		return nil, wrong
	}
	read := map[string][]string{}
	for field, raw := range fields {
		each := []jsontext.Value{raw}
		if raw.Kind() == jsontext.KindBeginArray {
			if err := json.Unmarshal(raw, &each); err != nil {
				return nil, wrong
			}
		}
		for _, one := range each {
			switch one.Kind() {
			case jsontext.KindNull:
			case jsontext.KindString:
				var value string
				if err := json.Unmarshal(one, &value); err != nil {
					return nil, wrong
				}
				read[field] = append(read[field], value)
			case jsontext.KindNumber, jsontext.KindTrue, jsontext.KindFalse:
				read[field] = append(read[field], string(one))
			default:
				return nil, wrong
			}
		}
	}
	return read, nil
}

// several writes headers or a query: the names of headers in lowercase, each
// with its text, or a list of texts when it is there more than once.
func several(values map[string][]string, hidden func(string) bool) jsontext.Value {
	joined := map[string][]string{}
	for name, each := range values {
		if hidden != nil {
			if hidden(name) {
				continue
			}
			name = strings.ToLower(name)
		}
		joined[name] = append(joined[name], each...)
	}
	fields := object{}
	for name, each := range joined {
		if len(each) > 0 {
			fields[name] = list(each)
		}
	}
	return fields.write()
}

func list(values []string) jsontext.Value {
	if len(values) == 1 {
		return text(values[0])
	}
	texts := make([]jsontext.Value, len(values))
	for n, value := range values {
		texts[n] = text(value)
	}
	raw, _ := json.Marshal(texts)
	return raw
}

// text is value as JSON, with what is not UTF-8 replaced.
func text(value string) jsontext.Value {
	raw, _ := jsontext.AppendQuote(nil, strings.ToValidUTF8(value, "\ufffd"))
	return raw
}

func number(value int) jsontext.Value { return jsontext.Value(strconv.Itoa(value)) }
