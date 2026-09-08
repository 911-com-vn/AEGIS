package capability

import (
	"bytes"
	"encoding/base64"
)

// bytesSplit splits s on every occurrence of sep and returns the
// resulting substrings. An empty sep returns s wrapped in a single
// element. Adjacent separators produce empty elements (matching
// strings.Split semantics). Used to crack a JWS compact serialization
// into its three dot-separated segments.
func bytesSplit(s, sep []byte) [][]byte {
	if len(sep) == 0 {
		return [][]byte{s}
	}
	return bytes.Split(s, sep)
}

// base64URLDecode decodes a base64url-encoded string (RFC 4648 §5)
// without padding. JWS compact serialization uses this variant for
// the header and payload segments; signatures use the same encoding.
func base64URLDecode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(s)
}
