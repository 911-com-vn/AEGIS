// Package workspace hosts the F21 Workspace Business Systems subpackages.
// NewID generates canonical Crockford Base32 ULID-like identifiers shared by
// all F21 entities (conn_, wconn_, wtbl_, wfld_, wrec_, wbsnap_, owh_, sscan_,
// sfind_, apr_).
package workspace

import "crypto/rand"

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewID returns prefix + 26 Crockford Base32 characters derived from 128 bits
// of cryptographic randomness.
func NewID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	buf := make([]byte, 26)
	for i := 0; i < 25; i++ {
		var idx int
		bit := i * 5
		for j := 0; j < 5; j++ {
			if bit+j < 128 {
				idx = (idx << 1) | int((b[(bit+j)/8]>>(7-(bit+j)%8))&1)
			} else {
				idx <<= 1
			}
		}
		buf[i] = crockford[idx]
	}
	buf[25] = '0'
	return prefix + string(buf), nil
}
