package executor

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"9router/proxy/internal/providers"
	"9router/proxy/internal/proxy"
)

type toolChoiceRetryTransport func(*http.Request) (*http.Response, error)

func (f toolChoiceRetryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestForwardOpenAI_ToolChoiceRetryPreservesWireAndProviderHook(t *testing.T) {
	const chatPin = `{"type":"function","function":{"name":"run"}}`
	const messagesPin = `{"type":"tool","name":"run","disable_parallel_tool_use":true}`
	const chatRepair = `"none"`
	const messagesRepair = `{"type":"none"}`
	for _, tt := range []struct {
		name, path, format, pin, hookRepair string
		hook, translateMessages             bool
		wantChoices                         []string
	}{
		{"Chat provider hook takes precedence", "/v1/chat/completions", providers.FormatOpenAI, chatPin, chatRepair, true, false, []string{chatPin, chatRepair}},
		{"Chat still retries if hook declines", "/v1/chat/completions", "", chatPin, "", true, false, []string{chatPin, `"auto"`}},
		{"native Messages does not retry", "/v1", providers.FormatClaude, messagesPin, "", false, false, []string{messagesPin}},
		{"Messages URL does not retry when hook declines", "/v1/messages", "", messagesPin, "", true, false, []string{messagesPin}},
		{"translated Messages does not retry", "/v1/messages", providers.FormatClaude, messagesPin, "", false, true, []string{messagesPin}},
		{"Messages provider hook still retries", "/v1/messages", providers.FormatClaude, messagesPin, messagesRepair, true, false, []string{messagesPin, messagesRepair}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const refusal = `{"error":{"code":"unsupported_tool_choice"}}`
			const prefix = `{"model":"test-model","max_tokens":32,"messages":[{"role":"user","content":"hi"}],"tool_choice":`
			var choices []string
			client := &http.Client{Transport: toolChoiceRetryTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				var body struct {
					ToolChoice json.RawMessage `json:"tool_choice"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					return nil, err
				}
				choices = append(choices, string(body.ToolChoice))
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(refusal)),
				}, nil
			})}
			req := &Request{
				Ctx: t.Context(), Client: client,
				Config:         &providers.ProviderConfig{BaseURL: "https://upstream.invalid" + tt.path, Format: tt.format},
				APIKey:         "test-key",
				Body:           []byte(prefix + tt.pin + `}`),
				UpstreamClaude: tt.translateMessages,
			}
			hookCalls := 0
			if tt.hook {
				req.OnUpstreamError = func(status int, detail []byte) ([]byte, bool) {
					hookCalls++
					if status != http.StatusBadRequest || string(detail) != refusal {
						t.Errorf("hook got %d %s, want 400 %s", status, detail, refusal)
					}
					return []byte(prefix + tt.hookRepair + `}`), tt.hookRepair != ""
				}
			}
			err := ForwardOpenAI(httptest.NewRecorder(), req)
			var ue *proxy.UpstreamError
			if !errors.As(err, &ue) || ue.StatusCode != http.StatusBadRequest || string(ue.Body) != refusal {
				t.Errorf("forward error = %v, want 400 unsupported_tool_choice", err)
			}
			if tt.hook && hookCalls != 1 {
				t.Errorf("provider hook called %d times, want 1", hookCalls)
			}
			if !slices.Equal(choices, tt.wantChoices) {
				t.Errorf("upstream tool_choice by attempt = %s, want %s", choices, tt.wantChoices)
			}
		})
	}
}
