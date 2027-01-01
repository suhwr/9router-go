package media

import (
	"context"
	"net/http/httptest"
	"testing"

	"9router/proxy/internal/usagetracker"
)

func pendingTotal() int {
	st := usagetracker.GetTracker().GetActiveState(nil)
	n := 0
	for _, r := range st.ActiveRequests {
		n += r.Count
	}
	return n
}

// A combo resolves with no concrete provider; switching to the serving target
// must still close the initially opened bucket.
func TestRecordMediaPendingTargetClosesEmptyProviderBucket(t *testing.T) {
	h := &MediaHandler{}
	base := pendingTotal()
	pk := &mediaPendingContext{}
	r := httptest.NewRequest("POST", "/v1/search", nil)
	r = r.WithContext(context.WithValue(r.Context(), mediaPendingContextKey{}, pk))
	pk.set("", "shrn-search", "")
	h.trackMediaPending(r, "", "shrn-search", "", true, false)
	h.recordMediaPendingTarget(r, "bing", "search", "c1")
	p, m, c := pk.snapshot()
	h.trackMediaPending(r, p, m, c, false, false)
	if got := pendingTotal(); got != base {
		t.Fatalf("pending leaked: base=%d got=%d", base, got)
	}
}
