package providers

import (
	"testing"
	"time"
)

func TestModelAccountPause(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 17, 0, 0, time.UTC)
	for _, tt := range []struct {
		name   string
		status int
		body   string
		sec    int
		paused bool
	}{
		{"dated", 400, `{"error":{"code":"request_blocked","message":"This model is paused for your account until 31 Dec 2026, 12:17 UTC (19:17 WIB) because of a blocked request."}}`, 5*86400 + 1, true},
		{"undated", 400, `{"error":{"message":"this model is temporarily unavailable for this account after a blocked request."}}`, ModelAccountPauseDefaultSec, true},
		{"end already passed", 400, `This model is paused for your account until 25 Dec 2026, 12:17 UTC`, ModelAccountPauseDefaultSec, true},
		{"unreadable end", 400, `This model is paused for your account until 45 Dec 2026, 12:17 UTC`, ModelAccountPauseDefaultSec, true},
		{"end is capped", 400, `This model is paused for your account until 31 Dec 2036, 12:17 UTC`, ModelAccountPauseMaxSec, true},
		{"only this request was blocked", 400, `{"error":{"code":"request_blocked","message":"Your request was blocked. Please revise your prompt."}}`, 0, false},
		{"provider-wide pause", 503, `{"error":{"message":"model is temporarily unavailable"}}`, 0, false},
		{"account trouble without a pause", 403, `{"error":{"message":"billing is overdue for this account"}}`, 0, false},
		{"unrelated status", 500, `This model is paused for your account`, 0, false},
		{"empty", 400, ``, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sec, paused := ModelAccountPause(tt.status, []byte(tt.body), now)
			if sec != tt.sec || paused != tt.paused {
				t.Fatalf("got %d, %v; want %d, %v", sec, paused, tt.sec, tt.paused)
			}
		})
	}
}
