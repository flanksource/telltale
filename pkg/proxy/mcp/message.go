package mcp

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

const (
	// maxMessage bounds a message, all of which is read before it is judged.
	maxMessage = 4 << 20
	maxName    = 256
	callTool   = "tools/call"
	listTools  = "tools/list"
	// perRequest is the first version that mirrors a message's method and tool
	// in headers, which must then be there.
	perRequest = "2026-07-28"
)

// JSON-RPC's codes, those of MCP, and one of the gateway's own.
const (
	codeParse     = -32700
	codeInvalid   = -32600
	codeMethod    = -32601
	codeMismatch  = -32020
	codeForbidden = -32003
)

// connecting are the methods that only connect to a server and list its tools.
var connecting = []string{
	"initialize", "ping", "server/discover", listTools, "logging/setLevel", "subscriptions/listen",
	"notifications/initialized", "notifications/cancelled", "notifications/progress", "notifications/roots/list_changed",
}

// message is what a request's body asks for. raw is that body as it was
// judged, which is what is sent on.
type message struct {
	raw    []byte
	id     jsontext.Value
	method string
	params jsontext.Value
	tool   string
}

// refusal is why a request goes no further, for its caller.
type refusal struct {
	status, code int
	reason       string
}

func (r *refusal) Error() string { return r.reason }

func refuse(status, code int, format string, args ...any) *refusal {
	return &refusal{status: status, code: code, reason: fmt.Sprintf(format, args...)}
}

// readMessage reads the one message a request carries. It refuses whatever a
// server could read differently: a name given twice or in other letters, bytes
// that are not UTF-8, a batch, a field JSON-RPC does not have, and headers
// that say something else than the body.
func readMessage(r *http.Request) (message, error) {
	if kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); !strings.EqualFold(strings.TrimSpace(kind), "application/json") {
		return message{}, refuse(http.StatusUnsupportedMediaType, codeInvalid, "the body must be application/json")
	}
	if r.Header.Get("Content-Encoding") != "" {
		return message{}, refuse(http.StatusUnsupportedMediaType, codeInvalid, "the body must not be compressed")
	}
	raw, err := io.ReadAll(io.LimitReader(body(r), maxMessage+1))
	if err != nil {
		return message{}, refuse(http.StatusBadRequest, codeParse, "the body cannot be read: %s", err)
	}
	if len(raw) > maxMessage {
		return message{}, refuse(http.StatusRequestEntityTooLarge, codeInvalid, "the body is larger than %d bytes", maxMessage)
	}
	var envelope struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      jsontext.Value `json:"id"`
		Method  *string        `json:"method"`
		Params  jsontext.Value `json:"params"`
		Result  jsontext.Value `json:"result"`
		Error   jsontext.Value `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope, json.RejectUnknownMembers(true)); err != nil {
		var syntax *jsontext.SyntacticError
		if errors.As(err, &syntax) {
			// Where, but not what: an error quotes the body, and this is logged.
			return message{}, refuse(http.StatusBadRequest, codeParse, "the body is not JSON that can be read only one way, from byte %d", syntax.ByteOffset)
		}
		return message{}, refuse(http.StatusBadRequest, codeInvalid, "the body is not one JSON-RPC message, with no other fields")
	}
	m := message{raw: raw, id: envelope.ID}
	switch kind := envelope.ID.Kind(); {
	case envelope.JSONRPC != "2.0":
		return m, refuse(http.StatusBadRequest, codeInvalid, "the message is not JSON-RPC 2.0")
	case envelope.ID != nil && kind != jsontext.KindString && kind != jsontext.KindNumber:
		m.id = nil
		return m, refuse(http.StatusBadRequest, codeInvalid, "the message's id is neither a string nor a number")
	case envelope.Method == nil && envelope.ID != nil && envelope.Params == nil && (envelope.Result == nil) != (envelope.Error == nil):
		// The answer to a question a server put before 2026-07-28.
		return m, nil
	case envelope.Method == nil || envelope.Result != nil || envelope.Error != nil:
		return m, refuse(http.StatusBadRequest, codeInvalid, "the message is not a request, a notification or a response")
	}
	m.method, m.params = *envelope.Method, envelope.Params
	version, err := m.readParams(envelope.Params)
	if err != nil {
		return m, err
	}
	return m, m.matches(r.Header, version)
}

func body(r *http.Request) io.Reader {
	if r.Body == nil {
		return http.NoBody
	}
	return r.Body
}

// readParams finds the tool a call names, and the version a message says it
// is written in.
func (m *message) readParams(raw jsontext.Value) (version string, err error) {
	params := map[string]jsontext.Value{}
	if raw != nil {
		if err := json.Unmarshal(raw, &params); err != nil || params == nil {
			return "", refuse(http.StatusBadRequest, codeInvalid, "params is not an object")
		}
	}
	for name := range params {
		for _, known := range []string{"name", "_meta"} {
			if name != known && strings.EqualFold(name, known) {
				return "", refuse(http.StatusBadRequest, codeInvalid, "params has a field that could be read as %q", known)
			}
		}
	}
	if meta := params["_meta"]; meta != nil {
		var known struct {
			Version string `json:"io.modelcontextprotocol/protocolVersion"`
		}
		if err := json.Unmarshal(meta, &known); err != nil {
			return "", refuse(http.StatusBadRequest, codeInvalid, "params._meta does not state its version as text")
		}
		version = known.Version
	}
	if m.method != callTool {
		return version, nil
	}
	if err := json.Unmarshal(params["name"], &m.tool); err != nil || m.tool == "" || len(m.tool) > maxName {
		return "", refuse(http.StatusBadRequest, codeInvalid, "a call must name a tool, in at most %d bytes", maxName)
	}
	return version, nil
}

// matches refuses headers that say something else than the message, or that
// its version needs and are not there.
func (m *message) matches(header http.Header, version string) error {
	mirrored := version != "" || header.Get("Mcp-Protocol-Version") >= perRequest
	for _, check := range []struct{ name, value string }{{"Mcp-Protocol-Version", version}, {"Mcp-Method", m.method}, {"Mcp-Name", m.tool}} {
		values := header.Values(check.name)
		switch {
		case len(values) > 1:
			return refuse(http.StatusBadRequest, codeMismatch, "%s is given twice", check.name)
		case len(values) == 0 && (!mirrored || check.value == ""):
		case len(values) == 0:
			return refuse(http.StatusBadRequest, codeMismatch, "%s is missing", check.name)
		case check.name == "Mcp-Protocol-Version" && !mirrored:
			// An older version, which only the header states.
		default:
			if got, err := decodeHeader(values[0]); err != nil || got != check.value {
				return refuse(http.StatusBadRequest, codeMismatch, "%s is not what the body says", check.name)
			}
		}
	}
	return nil
}

// decodeHeader is a mirrored value, which is base64 between =?base64? and ?=
// when it does not fit a header.
func decodeHeader(value string) (string, error) {
	encoded, ok := strings.CutPrefix(value, "=?base64?")
	if !ok {
		return value, nil
	}
	if encoded, ok = strings.CutSuffix(encoded, "?="); !ok {
		return value, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	return string(decoded), err
}

// encodeHeader is the reverse of decodeHeader.
func encodeHeader(value string) string {
	plain := value == strings.TrimSpace(value) && !strings.HasPrefix(value, "=?base64?")
	for _, char := range []byte(value) {
		plain = plain && char >= ' ' && char <= '~'
	}
	if plain {
		return value
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(value)) + "?="
}

// known refuses a method that no policy decides.
func (m *message) known() error {
	if m.method == "" || m.method == callTool || slices.Contains(connecting, m.method) {
		return nil
	}
	return refuse(http.StatusNotFound, codeMethod, "the gateway does not pass this method on")
}
