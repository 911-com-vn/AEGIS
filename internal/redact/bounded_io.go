package redact

import (
	"errors"
	"fmt"
	"io"
)

// ErrBodyTooLarge is returned by ReadBounded when a stream exceeds maxBytes
// while reading (DF-19 / DIFY-SEC-08: never buffer unbounded input before checking size).
var ErrBodyTooLarge = errors.New("body_too_large")

// ReadBounded reads at most maxBytes from r. It reads cap+1 bytes via
// io.LimitReader so oversized payloads are rejected immediately without
// allocating unbounded memory.
func ReadBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, fmt.Errorf("invalid maxBytes %d", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrBodyTooLarge
	}
	return data, nil
}
