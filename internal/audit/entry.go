package audit

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf8"
)

// Entry is one stored audit row: the record the hash chain signs and the
// columns audit_log persists. It is defined here rather than in the database
// layer so the chain algorithm, the recorder and the store all sign and read
// the same shape without the audit package depending on db (db depends on
// audit, never the reverse).
//
// CreatedAt carries microsecond precision because entryHash hashes
// UnixMicro: the stored value and the hash must agree to the microsecond or
// a later Verify would report every row as modified.
type Entry struct {
	ID           string // log.record.uid
	TenantID     string
	Actor        string // user.id: dashboard session, api key id, or "system"
	ActorType    string // dashboard | api_key | system
	Action       string // event.name suffix, e.g. keys.create, auth.login
	Target       string // id of the resource acted on
	ResourceType string // keys, accounts, chains, ...
	Outcome      string // success | failure | denied
	Severity     string // INFO | WARN | ERROR
	ClientIP     string
	UserAgent    string
	HTTPMethod   string
	HTTPRoute    string
	StatusCode   int
	RequestID    string
	TraceID      string // W3C trace id (hex) from the caller's traceparent
	SpanID       string
	Detail       string // JSON object of extra attributes (never secrets)
	ChainID      string // writer instance whose hash chain holds the row
	ChainSeq     int64
	PrevHash     string
	Hash         string
	CreatedAt    time.Time
}

func newEntryID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "au_" + hex.EncodeToString(b[:])
}

// truncate shortens s to at most n bytes without splitting a multi-byte UTF-8
// rune (preventing PostgreSQL invalid-UTF-8 batch insert rejections).
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// sanitizeChainField removes the 0x1f field delimiter used by entryHash so
// untrusted request headers (User-Agent, X-Request-ID, etc.) cannot spoof
// adjacent columns in the HMAC preimage.
func sanitizeChainField(s string) string {
	if strings.ContainsRune(s, '\x1f') {
		return strings.ReplaceAll(s, "\x1f", " ")
	}
	return s
}
