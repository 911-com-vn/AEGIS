package eval

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var ulidRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// NewID returns "<prefix>_<26-char Crockford Base32 ULID>".
// Callers may pass the prefix with or without its trailing underscore.
func NewID(prefix string) (string, error) {
	u, err := newULID(time.Now().UTC())
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(prefix, "_") + "_" + u, nil
}

func newULID(t time.Time) (string, error) {
	ms := uint64(t.UnixMilli())
	var raw [16]byte
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	if _, err := rand.Read(raw[6:]); err != nil {
		return "", fmt.Errorf("ulid entropy: %w", err)
	}
	var out [26]byte
	out[0] = crockfordAlphabet[(raw[0]&224)>>5]
	out[1] = crockfordAlphabet[raw[0]&31]
	out[2] = crockfordAlphabet[(raw[1]&248)>>3]
	out[3] = crockfordAlphabet[((raw[1]&7)<<2)|((raw[2]&192)>>6)]
	out[4] = crockfordAlphabet[((raw[2] & 62) >> 1)]
	out[5] = crockfordAlphabet[((raw[2]&1)<<4)|((raw[3]&240)>>4)]
	out[6] = crockfordAlphabet[((raw[3]&15)<<1)|((raw[4]&128)>>7)]
	out[7] = crockfordAlphabet[(raw[4]&124)>>2]
	out[8] = crockfordAlphabet[((raw[4]&3)<<3)|((raw[5]&224)>>5)]
	out[9] = crockfordAlphabet[raw[5]&31]
	out[10] = crockfordAlphabet[(raw[6]&248)>>3]
	out[11] = crockfordAlphabet[((raw[6]&7)<<2)|((raw[7]&192)>>6)]
	out[12] = crockfordAlphabet[((raw[7] & 62) >> 1)]
	out[13] = crockfordAlphabet[((raw[7]&1)<<4)|((raw[8]&240)>>4)]
	out[14] = crockfordAlphabet[((raw[8]&15)<<1)|((raw[9]&128)>>7)]
	out[15] = crockfordAlphabet[(raw[9]&124)>>2]
	out[16] = crockfordAlphabet[((raw[9]&3)<<3)|((raw[10]&224)>>5)]
	out[17] = crockfordAlphabet[raw[10]&31]
	out[18] = crockfordAlphabet[(raw[11]&248)>>3]
	out[19] = crockfordAlphabet[((raw[11]&7)<<2)|((raw[12]&192)>>6)]
	out[20] = crockfordAlphabet[((raw[12] & 62) >> 1)]
	out[21] = crockfordAlphabet[((raw[12]&1)<<4)|((raw[13]&240)>>4)]
	out[22] = crockfordAlphabet[((raw[13]&15)<<1)|((raw[14]&128)>>7)]
	out[23] = crockfordAlphabet[(raw[14]&124)>>2]
	out[24] = crockfordAlphabet[((raw[14]&3)<<3)|((raw[15]&224)>>5)]
	out[25] = crockfordAlphabet[raw[15]&31]
	return string(out[:]), nil
}

// IsValidPrefixedID validates "<prefix>_<ULID26>".
func IsValidPrefixedID(id, prefix string) bool {
	if !strings.HasPrefix(id, prefix+"_") {
		return false
	}
	return ulidRe.MatchString(strings.TrimPrefix(id, prefix+"_"))
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// AutoDedupeKey implements §3 invariant:
// sha256(factory_id|scorer_slug|subject_kind|subject_id|scorer_sha256|definition_snapshot_id).
func AutoDedupeKey(factoryID, scorerSlug, subjectKind, subjectID, scorerSHA, snapshotID string) string {
	return sha256Hex(strings.Join([]string{factoryID, scorerSlug, subjectKind, subjectID, scorerSHA, snapshotID}, "|"))
}

// BudgetTaskID computes the isolated 'scor:' budget key (B5, R24).
func BudgetTaskID(workItemID, runID, benchmarkRunID string) string {
	if benchmarkRunID != "" {
		return "scor:brun:" + benchmarkRunID
	}
	if workItemID != "" {
		return "scor:" + workItemID
	}
	return "scor:" + runID
}
