package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxAnswer bounds a message from a server that a transform reads.
const maxAnswer = 8 << 20

// evaluate has a transform make a new value of some variables, beside those
// that each has.
func (g *gateway) evaluate(ctx context.Context, to upstream, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	caller, err := json.Marshal(map[string]any{"issuer": to.caller.Provider, "subject": to.caller.Subject, "claims": to.caller.Claims})
	if err != nil {
		return nil, errors.New("the caller's claims are not JSON")
	}
	variables["caller"] = caller
	variables["server"], _ = json.Marshal(to.name)
	return g.Transform(ctx, expression, variables)
}

type object map[string]jsontext.Value

func readObject(raw jsontext.Value) (object, error) {
	var fields object
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("not an object")
	}
	return fields, nil
}

func (o object) write() jsontext.Value {
	raw, err := json.Marshal(o, json.Deterministic(true))
	if err != nil {
		panic(err) // it was read from JSON
	}
	return raw
}

// orEmpty is an object for what a message left out.
func orEmpty(raw jsontext.Value) jsontext.Value {
	if raw == nil {
		return jsontext.Value(`{}`)
	}
	return raw
}

// transformRequest is the message with the params that the policy's transform
// makes of them. Its _meta stays, because the headers repeat it.
func (g *gateway) transformRequest(ctx context.Context, to upstream, m message) (message, error) {
	if to.transform.Request == "" || m.id == nil || m.method == "" || m.method == listTools {
		return m, nil
	}
	refused := func(err error) error {
		return &failure{refusal: refuse(http.StatusOK, codeForbidden, "the policy of %s does not let this request through", to.name), cause: "the request transform: " + err.Error()}
	}
	method, _ := json.Marshal(m.method)
	raw, err := g.evaluate(ctx, to, to.transform.Request, map[string]jsontext.Value{"method": method, "params": orEmpty(m.params)})
	if err != nil {
		return m, refused(err)
	}
	params, err := readObject(raw)
	if err != nil {
		return m, refused(errors.New("its value is not an object"))
	}
	delete(params, "_meta")
	if given, err := readObject(orEmpty(m.params)); err == nil && given["_meta"] != nil {
		params["_meta"] = given["_meta"]
	}
	if m.params != nil || len(params) > 0 {
		m.params = params.write()
	}
	if _, err := m.readParams(m.params); err != nil {
		return m, refused(err)
	}
	m.raw, err = json.Marshal(struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      jsontext.Value `json:"id"`
		Method  string         `json:"method"`
		Params  jsontext.Value `json:"params,omitzero"`
	}{"2.0", m.id, m.method, m.params})
	if err != nil {
		return m, refused(err)
	}
	return m, nil
}

// changing makes what a caller gets of the messages in a server's answer.
type changing struct {
	id     jsontext.Value
	result func(jsontext.Value) (jsontext.Value, error)
}

// changes is what the policy does to the answer to m, or nil when nothing.
func (g *gateway) changes(ctx context.Context, to upstream, m message) *changing {
	switch {
	case m.id == nil || m.method == "":
		return nil
	case m.method == listTools && to.transform.Tools != "":
		return &changing{m.id, func(result jsontext.Value) (jsontext.Value, error) {
			fields, err := readObject(result)
			if err != nil || fields["tools"] == nil {
				return nil, errors.New("the server's answer has no tools")
			}
			tools, err := g.evaluate(ctx, to, to.transform.Tools, map[string]jsontext.Value{"tools": fields["tools"]})
			if err != nil {
				return nil, fmt.Errorf("the tools transform: %w", err)
			}
			var list []object
			if err := json.Unmarshal(tools, &list); err != nil || list == nil {
				return nil, errors.New("the tools transform: its value is not a list of tools")
			}
			fields["tools"] = tools
			return fields.forCaller(), nil
		}}
	case m.method != listTools && to.transform.Response != "":
		return &changing{m.id, func(result jsontext.Value) (jsontext.Value, error) {
			method, _ := json.Marshal(m.method)
			changed, err := g.evaluate(ctx, to, to.transform.Response, map[string]jsontext.Value{"result": result, "method": method, "params": orEmpty(m.params)})
			if err != nil {
				return nil, fmt.Errorf("the response transform: %w", err)
			}
			fields, err := readObject(changed)
			if err != nil {
				return nil, errors.New("the response transform: its value is not an object")
			}
			return fields.forCaller(), nil
		}}
	}
	return nil
}

// forCaller keeps an answer that a server lets anybody reuse to the caller it
// was changed for.
func (o object) forCaller() jsontext.Value {
	if o["cacheScope"] != nil {
		o["cacheScope"] = jsontext.Value(`"private"`)
	}
	return o.write()
}

// message changes the result in one message, and leaves errors and what a
// server asks or tells meanwhile. It refuses what it cannot read for certain,
// since a client might find a result there.
func (c *changing) message(raw []byte) ([]byte, error) {
	var envelope struct {
		JSONRPC jsontext.Value `json:"jsonrpc,omitzero"`
		ID      jsontext.Value `json:"id,omitzero"`
		Method  jsontext.Value `json:"method,omitzero"`
		Params  jsontext.Value `json:"params,omitzero"`
		Result  jsontext.Value `json:"result,omitzero"`
		Error   jsontext.Value `json:"error,omitzero"`
	}
	if err := json.Unmarshal(raw, &envelope, json.RejectUnknownMembers(true)); err != nil {
		return nil, errors.New("the server's answer is not one JSON-RPC message, with no other fields")
	}
	if envelope.Result == nil {
		return raw, nil
	}
	var err error
	if envelope.Result, err = c.result(envelope.Result); err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}

// all changes an answer that is one message.
func (c *changing) all(from io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(from, maxAnswer+1))
	if err != nil {
		return nil, fmt.Errorf("the server's answer cannot be read: %w", err)
	}
	if len(raw) > maxAnswer {
		return nil, fmt.Errorf("the server's answer is larger than %d bytes", maxAnswer)
	}
	return c.message(raw)
}

// events changes an answer that is a stream of events, each as it comes. When
// it fails, the caller gets an error in place of the rest.
func (c *changing) events(w http.ResponseWriter, from io.Reader) error {
	control := http.NewResponseController(w)
	send := func(lines ...string) error {
		_, err := io.WriteString(w, strings.Join(lines, "\n")+"\n\n")
		_ = control.Flush() // not every writer keeps anything back
		return err
	}
	stop := func(err error) error {
		told, _ := json.Marshal(struct {
			JSONRPC string         `json:"jsonrpc"`
			ID      jsontext.Value `json:"id"`
			Error   rpcError       `json:"error"`
		}{"2.0", c.id, rpcError{codeInvalid, "telltale: the server answered, but the gateway could not change its answer as the policy says"}})
		_ = send("data: " + string(told))
		return err
	}
	lines := bufio.NewScanner(from)
	lines.Buffer(nil, maxAnswer)
	lines.Split(eventLine)
	var event, data []string
	size, first := 0, true
	for lines.Scan() {
		line := lines.Text()
		if first {
			line, first = strings.TrimPrefix(line, "\ufeff"), false
		}
		if size += len(line); size > maxAnswer {
			return stop(fmt.Errorf("an event is larger than %d bytes", maxAnswer))
		}
		if line != "" {
			if name, value, _ := strings.Cut(line, ":"); name == "data" {
				data = append(data, strings.TrimPrefix(value, " "))
			} else {
				event = append(event, line)
			}
			continue
		}
		if text := strings.Join(data, "\n"); text != "" {
			changed, err := c.message([]byte(text))
			if err != nil {
				return stop(err)
			}
			data = strings.Split(string(changed), "\n")
		}
		for _, line := range data {
			event = append(event, "data: "+line)
		}
		if len(event) > 0 {
			if err := send(event...); err != nil {
				return nil // the caller left
			}
		}
		event, data, size = nil, nil, 0
	}
	if err := lines.Err(); err != nil {
		return stop(fmt.Errorf("the server's events cannot be read: %w", err))
	}
	return nil // what follows the last blank line is no event
}

// eventLine splits at the ends of lines that events may have.
func eventLine(data []byte, atEOF bool) (int, []byte, error) {
	at := bytes.IndexAny(data, "\r\n")
	switch {
	case at < 0 && atEOF && len(data) > 0:
		return len(data), data, nil
	case at < 0:
		return 0, nil, nil
	case data[at] == '\r' && at+1 == len(data) && !atEOF:
		return 0, nil, nil // a line feed may follow
	case data[at] == '\r' && at+1 < len(data) && data[at+1] == '\n':
		return at + 2, data[:at], nil
	}
	return at + 1, data[:at], nil
}
