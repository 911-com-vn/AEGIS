package selfimprove

import (
	"crypto/rand"
	"time"
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID returns a 26-character Crockford base32 ULID for imp_/dev_/run_ IDs.
func NewULID(now time.Time) string {
	out := make([]byte, 26)
	ts := uint64(now.UnixMilli())
	for i := 9; i >= 0; i-- {
		out[i] = crockford[ts&0x1f]
		ts >>= 5
	}
	var b [10]byte
	_, _ = rand.Read(b[:])
	for i := 0; i < 16; i++ {
		out[10+i] = crockford[int(b[i/2])>>(4*(1-i%2))&0x1f]
	}
	return string(out)
}
