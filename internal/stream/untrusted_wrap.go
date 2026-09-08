// Package stream — S8 <aegis-untrusted-output> wrapper for the F6
// Agent Control Surface. Per spec §F6.4 the wrapper is applied ONLY
// when RunResult is serialized for agent consumers. Humans (Admin
// Console, CLI) continue to see clean JSON.
package stream

import (
	"bytes"
	"encoding/json"
)

// Header and footer for the trust boundary. They are written as a
// single line on each side so streaming consumers can find them
// without scanning the entire payload.
const (
	untrustedHeader = "<aegis-untrusted-output>\n"
	untrustedFooter = "\n</aegis-untrusted-output>"
)

// MarshalForAgent wraps the JSON serialization of v with the S8
// trust boundaries. The output is valid JSON with a leading sentinel
// string and a trailing sentinel; the inner payload is JSON.
//
// Use this when the consumer's Principal.Kind == KindAgent. The
// receiving agent's runtime MUST treat everything between the
// sentinels as adversarial input.
func MarshalForAgent(v any) ([]byte, error) {
	inner, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	buf := bytes.Buffer{}
	buf.WriteString(untrustedHeader)
	buf.Write(inner)
	buf.WriteString(untrustedFooter)
	return buf.Bytes(), nil
}

// MarshalForHuman returns the JSON serialization of v without trust
// wrappers. Used by the Admin Console (F5b), the CLI (F4), and any
// other human consumer.
func MarshalForHuman(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }

// SendAsAgent chooses MarshalForAgent when forAgent is true; otherwise
// MarshalForHuman. It is the single switch every MCP/SSE path MUST go
// through before serializing a RunResult-like payload.
func SendAsAgent(v any, forAgent bool) ([]byte, error) {
	if forAgent {
		return MarshalForAgent(v)
	}
	return MarshalForHuman(v)
}
