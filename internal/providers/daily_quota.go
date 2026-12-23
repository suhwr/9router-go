package providers

import (
	"net/http"
	"strings"
	"time"
)

// dailyQuotaPatterns name a Google per-day request quota. The retry delay in
// the same body counts to the next minute window, which does not refill it.
var dailyQuotaPatterns = []string{
	"perdayperproject",
	"requests per day limit exceeded",
}

// IsDailyQuotaExhausted reports whether a 429 says the key has spent its
// per-day allowance for the model.
func IsDailyQuotaExhausted(statusCode int, body []byte) bool {
	if statusCode != http.StatusTooManyRequests {
		return false
	}
	text := strings.ToLower(string(body))
	if !strings.Contains(text, "generativelanguage.googleapis.com") {
		return false
	}
	for _, pattern := range dailyQuotaPatterns {
		if strings.Contains(text, pattern) {
			return true
		}
	}
	return false
}

// DailyQuotaResetSec is the wait until Google refills per-day quotas, which
// happens at midnight Pacific time. A small margin covers clock skew.
func DailyQuotaResetSec(now time.Time) int {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		loc = time.FixedZone("PST", -8*60*60)
	}
	local := now.In(loc)
	reset := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 1, 0, 0, loc)
	return int(reset.Sub(now).Seconds()) + 1
}
