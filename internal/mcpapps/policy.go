// Package mcpapps holds the host-side policy for MCP App views: how an
// untrusted view is framed, what it may load, and which postMessage JSON-RPC
// requests the host will answer.
package mcpapps

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// Sandbox is the only sandbox attribute the host ever gives a view. It omits
// allow-same-origin on purpose: "allow-scripts allow-same-origin" would let a
// frame remove its own sandbox and reach the host document.
const Sandbox = "allow-scripts"

// MaxMessageBytes bounds one inbound postMessage payload.
const MaxMessageBytes = 256 << 10

var (
	ErrTooLarge         = errors.New("mcpapps: message too large")
	ErrMalformed        = errors.New("mcpapps: malformed JSON-RPC request")
	ErrMethodNotAllowed = errors.New("mcpapps: method not allowed")
	ErrUnsafeLink       = errors.New("mcpapps: link must be https")
)

// AllowedMethods is the closed set of JSON-RPC methods a view may call. The
// host answers these by proxying to its own MCP client (after consent); every
// other method is refused, so a view cannot reach arbitrary host powers.
var AllowedMethods = map[string]bool{
	"ui/initialize":                 true,
	"ui/notifications/initialized":  true,
	"ui/notifications/size-changed": true,
	"ui/message":                    true,
	"ui/open-link":                  true,
	"ui/request-display-mode":       true,
	"ui/update-model-context":       true,
	"tools/call":                    true,
	"ping":                          true,
}

// CSP is the view document's default-deny Content-Security-Policy. Inline
// script and style are needed for a srcdoc document (it has no origin to
// fetch from); everything else — network, frames, objects, forms — is closed.
// The view talks to the host only through postMessage.
func CSP() string {
	return "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src data:; font-src data:; media-src data:; connect-src 'none'; frame-src 'none'; " +
		"object-src 'none'; base-uri 'none'; form-action 'none'"
}

// Request is one validated inbound postMessage JSON-RPC request.
type Request struct {
	JSONRPC string
	ID      json.RawMessage
	Method  string
	Params  json.RawMessage
}

// ParseRequest validates an inbound message against the host allowlist.
func ParseRequest(raw []byte) (Request, error) {
	if len(raw) > MaxMessageBytes {
		return Request{}, ErrTooLarge
	}
	var envelope struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Request{}, ErrMalformed
	}
	if envelope.JSONRPC != "2.0" || envelope.Method == "" {
		return Request{}, ErrMalformed
	}
	if !AllowedMethods[envelope.Method] {
		return Request{}, ErrMethodNotAllowed
	}
	// Requests expect a response, so they must carry an ID. Notifications
	// (ui/notifications/*, initialized) must not.
	notification := strings.HasPrefix(envelope.Method, "ui/notifications/") || envelope.Method == "ui/notifications/initialized"
	if notification && len(envelope.ID) != 0 && string(envelope.ID) != "null" {
		return Request{}, ErrMalformed
	}
	if !notification && (len(envelope.ID) == 0 || string(envelope.ID) == "null") {
		return Request{}, ErrMalformed
	}
	return Request{JSONRPC: envelope.JSONRPC, ID: envelope.ID, Method: envelope.Method, Params: envelope.Params}, nil
}

// Result builds a JSON-RPC 2.0 success response for request.
func Result(request Request, result any) ([]byte, error) {
	return json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{JSONRPC: "2.0", ID: request.ID, Result: result})
}

// ErrorResponse builds a JSON-RPC 2.0 error response for a request id that
// failed validation or policy.
func ErrorResponse(id json.RawMessage, code int, message string) ([]byte, error) {
	return json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{JSONRPC: "2.0", ID: id, Error: struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{Code: code, Message: message}})
}

// SafeLink validates a ui/open-link target: an absolute https URL without
// credentials. The host opens it in the system browser, never in the view.
func SafeLink(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", ErrUnsafeLink
	}
	return parsed.String(), nil
}
