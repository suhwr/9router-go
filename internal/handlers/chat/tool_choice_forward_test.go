package chat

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
)

func TestForwardRequest_ToolChoiceRetryFollowsUpstreamWire(t *testing.T) {
	const chatPin = `{"type":"function","function":{"name":"run"}}`
	const messagesPin = `{"type":"tool","name":"run","disable_parallel_tool_use":true}`
	for _, tt := range []struct {
		name, path, format, pin      string
		upstreamClaude, clientClaude bool
		wantChoices                  []string
	}{
		{"Chat retries once", "/v1/chat/completions", providers.FormatOpenAI, chatPin, false, false, []string{chatPin, `"auto"`}},
		{"Messages passthrough does not retry", "/v1/messages", providers.FormatClaude, messagesPin, true, true, []string{messagesPin}},
		{"Messages translation does not retry", "/v1/messages", providers.FormatClaude, messagesPin, true, false, []string{messagesPin}},
		{"Messages URL without format does not retry", "/v1/messages", "", messagesPin, false, false, []string{messagesPin}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const rejection = `{"error":{"code":"unsupported_tool_choice"}}`
			var choices []string
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				if r.URL.Path != tt.path {
					t.Errorf("upstream path = %q, want %q", r.URL.Path, tt.path)
				}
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
					Body:       io.NopCloser(strings.NewReader(rejection)),
				}, nil
			})}
			cfg := &providers.ProviderConfig{BaseURL: "https://upstream.invalid" + tt.path, Format: tt.format}
			body := []byte(`{"model":"test-model","max_tokens":32,"messages":[{"role":"user","content":"hi"}],"tool_choice":` + tt.pin + `}`)
			h := &ChatHandler{}
			err := h.forwardRequest(t.Context(), httptest.NewRecorder(), cfg, "test-key", body, false, false, nil, client, "test-provider", tt.upstreamClaude, tt.clientClaude)
			var ue *upstreamError
			if !errors.As(err, &ue) || ue.StatusCode != http.StatusBadRequest || string(ue.Body) != rejection {
				t.Errorf("forward error = %v, want original 400 unsupported_tool_choice", err)
			}
			if !slices.Equal(choices, tt.wantChoices) {
				t.Errorf("upstream tool_choice by attempt = %s, want %s", choices, tt.wantChoices)
			}
		})
	}
}

func TestForwardWithConnection_ChatCapabilityDoesNotRewriteNativeMessagesToolChoice(t *testing.T) {
	const provider, model = "opencode-zen", "claude-tool-choice-test"
	const pin = `{"type":"auto","disable_parallel_tool_use":true}`
	providers.SetCustomModelCaps(provider, model, providers.Capabilities{ForcedToolChoice: new(false)})
	t.Cleanup(providers.ClearCustomModelCaps)
	if providers.GetCapabilitiesForModel(provider, model).CanForceToolChoice() {
		t.Fatal("test model did not resolve to forcedToolChoice:false")
	}

	var captured struct {
		path   string
		choice json.RawMessage
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.path = r.URL.Path
		var req struct {
			ToolChoice json.RawMessage `json:"tool_choice"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		captured.choice = req.ToolChoice
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_test","type":"message","role":"assistant","model":"`+model+`","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	t.Cleanup(srv.Close)
	h, cleanup := setupHandlerForForward(t)
	t.Cleanup(cleanup)
	const connID = "conn-tool-choice"
	conn := seedAnthropicBetaConn(t, h, provider, connID, srv.URL, model, nil)
	body := []byte(`{"model":"` + model + `","max_tokens":32,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"run","input_schema":{"type":"object"}}],"tool_choice":` + pin + `}`)
	err := h.tryForwardWithConnection(forwardRequestParams{
		Ctx: t.Context(), W: httptest.NewRecorder(), Provider: provider, Model: model,
		ConnectionID: connID, ConnData: conn, Body: body, Endpoint: "/v1/messages",
	})
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	if captured.path != "/v1/messages" {
		t.Errorf("upstream path = %q, want /v1/messages", captured.path)
	}
	var choice struct {
		Type                   string `json:"type"`
		DisableParallelToolUse bool   `json:"disable_parallel_tool_use"`
	}
	if err := json.Unmarshal(captured.choice, &choice); err != nil || choice.Type != "auto" || !choice.DisableParallelToolUse {
		t.Errorf("Messages tool_choice = %s, want %s", captured.choice, pin)
	}
}
