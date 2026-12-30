package chat

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

var (
	routeHeadersEnabledOnce sync.Once
	routeHeadersEnabledVal  bool
)

// isRouteHeadersEnabled checks if route response headers are enabled via NINEROUTER_ROUTE_HEADERS.
// Defaults to true. Returns false if set to "0" or "false" (case-insensitive).
// Cached after the first lookup to avoid per-request os.Getenv overhead.
func isRouteHeadersEnabled() bool {
	routeHeadersEnabledOnce.Do(func() {
		val := os.Getenv("NINEROUTER_ROUTE_HEADERS")
		if val == "" {
			routeHeadersEnabledVal = true
			return
		}
		low := strings.ToLower(val)
		routeHeadersEnabledVal = low != "0" && low != "false"
	})
	return routeHeadersEnabledVal
}

// resetRouteHeadersConfigForTesting allows unit tests to re-evaluate NINEROUTER_ROUTE_HEADERS.
func resetRouteHeadersConfigForTesting() {
	routeHeadersEnabledOnce = sync.Once{}
}

var smallAttemptHeaderVals = [17][]string{
	[]string{"0"}[:1:1], []string{"1"}[:1:1], []string{"2"}[:1:1], []string{"3"}[:1:1], []string{"4"}[:1:1],
	[]string{"5"}[:1:1], []string{"6"}[:1:1], []string{"7"}[:1:1], []string{"8"}[:1:1], []string{"9"}[:1:1],
	[]string{"10"}[:1:1], []string{"11"}[:1:1], []string{"12"}[:1:1], []string{"13"}[:1:1], []string{"14"}[:1:1],
	[]string{"15"}[:1:1], []string{"16"}[:1:1],
}

// injectRouteHeaders sets informational response headers indicating which provider,
// model, combo, and attempt count successfully served the request.
func injectRouteHeaders(w http.ResponseWriter, provider, model, combo string, attempts int) {
	if !isRouteHeadersEnabled() {
		return
	}
	h := w.Header()
	var vals [3]string
	n := 0
	if provider != "" {
		vals[n] = provider
		h["X-9router-Provider"] = vals[n : n+1 : n+1]
		n++
	}
	if model != "" {
		vals[n] = model
		h["X-9router-Model"] = vals[n : n+1 : n+1]
		n++
	}
	if combo != "" {
		vals[n] = combo
		h["X-9router-Combo"] = vals[n : n+1 : n+1]
		n++
	}
	if attempts <= 0 {
		attempts = 1
	}
	if attempts < len(smallAttemptHeaderVals) {
		h["X-9router-Attempts"] = smallAttemptHeaderVals[attempts]
	} else {
		h["X-9router-Attempts"] = []string{strconv.Itoa(attempts)}
	}
}

// clearRouteHeaders removes route metadata headers from w. Used when a dispatch
// attempt fails so that headers from an unserved attempt do not leak into error responses.
func clearRouteHeaders(w http.ResponseWriter) {
	if w == nil {
		return
	}
	h := w.Header()
	delete(h, "X-9router-Provider")
	delete(h, "X-9router-Model")
	delete(h, "X-9router-Combo")
	delete(h, "X-9router-Attempts")
	h.Del(antiFlakyRetryHeader)
	clearContextHeaders(w)
}

// attemptCount returns the number of fallback attempts recorded so far on ctx,
// plus one for the current (about-to-be-dispatched) attempt.
func attemptCount(ctx context.Context) int {
	rec := FallbackAttemptRecorderFrom(ctx)
	if rec == nil {
		return 1
	}
	snap := rec.Snapshot()
	return len(snap) + 1
}
