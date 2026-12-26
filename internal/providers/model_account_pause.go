package providers

import (
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	// ModelAccountPauseDefaultSec parks a model whose pause names no end. The
	// provider says it is temporary, and each probe of a blocked model is a
	// refused request on the account's record, so it is re-probed a few times
	// an hour rather than on every turn.
	ModelAccountPauseDefaultSec = 15 * 60
	// ModelAccountPauseMaxSec bounds an announced end, so a misread date
	// cannot retire a model for good.
	ModelAccountPauseMaxSec = 31 * 24 * 60 * 60
)

var modelAccountPauseStatuses = map[int]bool{
	http.StatusBadRequest:         true,
	http.StatusForbidden:          true,
	http.StatusTooManyRequests:    true,
	http.StatusServiceUnavailable: true,
}

var modelAccountPauseEnd = regexp.MustCompile(`(?i)\buntil (\d{1,2} [a-z]{3} \d{4}),? (\d{1,2}:\d{2}) (?:UTC|GMT)\b`)

// ModelAccountPause reports whether the upstream paused one model for the
// calling account, and for how many seconds to leave it alone.
//
// The verdict is about the account and the model, not the request: the same
// request succeeds on another account or another model. The body has to name
// both the pause and the account. The `request_blocked` code alone is not
// enough, because a provider also uses it for the one request it refused.
func ModelAccountPause(statusCode int, body []byte, now time.Time) (sec int, paused bool) {
	if !modelAccountPauseStatuses[statusCode] {
		return 0, false
	}
	text := strings.ToLower(string(body))
	if !strings.Contains(text, "for your account") && !strings.Contains(text, "for this account") {
		return 0, false
	}
	if !strings.Contains(text, "model is paused") && !strings.Contains(text, "model is temporarily unavailable") {
		return 0, false
	}
	if m := modelAccountPauseEnd.FindSubmatch(body); m != nil {
		if until, err := time.Parse("2 Jan 2006 15:04", string(m[1])+" "+string(m[2])); err == nil && until.After(now) {
			return min(int(until.Sub(now)/time.Second)+1, ModelAccountPauseMaxSec), true
		}
	}
	return ModelAccountPauseDefaultSec, true
}
