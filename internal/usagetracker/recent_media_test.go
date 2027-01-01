package usagetracker

import "testing"

func TestRecentMediaEndpointMatch(t *testing.T) {
	for _, ok := range []string{
		"/v1/images/generations",
		"/v1/images/edits",
		"/v1/audio/transcriptions",
		"/v1/audio/speech",
		"/v1/audio/music",
		"/v1/audio/sound-generation",
		"/v1/moderations",
		"/v1/embeddings",
		"/v1/rerank",
		"/v1/videos/generations",
		"/v1/search",
		"/v1/web/fetch",
		"/v1/systemone",
		"/api/v1/moderations?x=1",
	} {
		if !recentMediaEndpoint(ok) {
			t.Errorf("recentMediaEndpoint(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"", "/v1/chat/completions", "/v1/responses", "/v1/messages"} {
		if recentMediaEndpoint(no) {
			t.Errorf("recentMediaEndpoint(%q) = true, want false", no)
		}
	}
}
