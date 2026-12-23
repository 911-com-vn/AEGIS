package metrics

import (
	"crypto/rand"
	"time"
)

func NewULID(now time.Time) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	out := make([]byte, 26)
	ts := uint64(now.UnixMilli())
	for i := 9; i >= 0; i-- {
		out[i] = alphabet[ts&0x1f]
		ts >>= 5
	}
	var b [10]byte
	_, _ = rand.Read(b[:])
	for i := 0; i < 16; i++ {
		out[10+i] = alphabet[int(b[i/2])>>(4*(1-i%2))&0x1f]
	}
	return string(out)
}
