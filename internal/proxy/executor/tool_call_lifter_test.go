package executor

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestLiftOpenAIResponseToolCalls_AllFormats(t *testing.T) {
	allowed := map[string]struct{}{
		"trigger_bot_action": {},
		"web_search":         {},
	}

	cases := []struct {
		name      string
		content   string
		wantName  string
		wantArg   string
		wantClean string
	}{
		{
			name:      "gemma_brace_syntax",
			content:   `Tunggu sebentar ya! trigger_bot_action{action:<|"|>image_gen<|"|>,query:<|"|>character_selfie: miku, studio<|"|>}`,
			wantName:  "trigger_bot_action",
			wantArg:   "character_selfie: miku, studio",
			wantClean: "Tunggu sebentar ya!",
		},
		{
			name:      "gemma_python_call_syntax",
			content:   `Sabar ya! trigger_bot_action(action='image_gen', query='character_selfie: miku, cafe')`,
			wantName:  "trigger_bot_action",
			wantArg:   "character_selfie: miku, cafe",
			wantClean: "Sabar ya!",
		},
		{
			name:      "xml_tool_call_tag",
			content:   `<tool_call>{"name":"web_search","arguments":{"query":"latest go release"}}</tool_call>`,
			wantName:  "web_search",
			wantArg:   "latest go release",
			wantClean: "",
		},
		{
			name:      "fenced_json_tool_call",
			content:   "```json\n{\"name\":\"web_search\",\"arguments\":{\"query\":\"jakarta weather\"}}\n```",
			wantName:  "web_search",
			wantArg:   "jakarta weather",
			wantClean: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			respObj := map[string]any{
				"id": "chatcmpl-1",
				"choices": []any{
					map[string]any{
						"index": 0,
						"message": map[string]any{
							"role":    "assistant",
							"content": tc.content,
						},
						"finish_reason": "stop",
					},
				},
			}
			raw, _ := json.Marshal(respObj)
			lifted := LiftOpenAIResponseToolCalls(raw, allowed)

			var parsed struct {
				Choices []struct {
					FinishReason string `json:"finish_reason"`
					Message      struct {
						Content   *string `json:"content"`
						ToolCalls []struct {
							ID       string `json:"id"`
							Type     string `json:"type"`
							Function struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
						} `json:"tool_calls"`
					} `json:"message"`
				} `json:"choices"`
			}
			if err := json.Unmarshal(lifted, &parsed); err != nil {
				t.Fatalf("unmarshal lifted: %v", err)
			}
			c0 := parsed.Choices[0]
			if c0.FinishReason != "tool_calls" {
				t.Fatalf("finish_reason = %q, want tool_calls", c0.FinishReason)
			}
			if len(c0.Message.ToolCalls) != 1 {
				t.Fatalf("got %d tool_calls, want 1", len(c0.Message.ToolCalls))
			}
			gotTC := c0.Message.ToolCalls[0]
			if gotTC.Function.Name != tc.wantName {
				t.Fatalf("name = %q, want %q", gotTC.Function.Name, tc.wantName)
			}
			if !strings.Contains(gotTC.Function.Arguments, tc.wantArg) {
				t.Fatalf("arguments = %q, want substring %q", gotTC.Function.Arguments, tc.wantArg)
			}
			gotContent := ""
			if c0.Message.Content != nil {
				gotContent = *c0.Message.Content
			}
			if gotContent != tc.wantClean {
				t.Fatalf("content = %q, want %q", gotContent, tc.wantClean)
			}
		})
	}
}

func TestLiftOpenAIResponseToolCalls_IgnoresUnlistedToolNames(t *testing.T) {
	allowed := map[string]struct{}{"web_search": {}}
	raw := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"call other_fn(x='1')"},"finish_reason":"stop"}]}`)
	out := LiftOpenAIResponseToolCalls(raw, allowed)
	if string(out) != string(raw) {
		t.Fatalf("should not lift unlisted tool name, got: %s", out)
	}
}

func TestInjectPromptToolsOnUnsupportedError(t *testing.T) {
	reqBody := []byte(`{
		"model": "some-no-tool-model",
		"messages": [
			{"role": "system", "content": "You are Miku."},
			{"role": "user", "content": "carikan berita terbaru"},
			{"role": "assistant", "content": "", "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "web_search", "arguments": "{\"query\":\"berita\"}"}}]},
			{"role": "tool", "tool_call_id": "c1", "name": "web_search", "content": "Hasil: ok"}
		],
		"tools": [
			{"type": "function", "function": {"name": "web_search", "description": "Search the web", "parameters": {"type": "object", "properties": {"query": {"type": "string"}}}}}
		],
		"tool_choice": "auto"
	}`)

	rewritten, ok := InjectPromptToolsOnUnsupportedError(reqBody, http.StatusBadRequest, []byte(`{"error":"This model does not support tool calling"}`))
	if !ok {
		t.Fatal("expected prompt tool injection to trigger on unsupported tools 400")
	}
	var out map[string]any
	if err := json.Unmarshal(rewritten, &out); err != nil {
		t.Fatalf("unmarshal rewritten: %v", err)
	}
	if _, exists := out["tools"]; exists {
		t.Fatal("expected native tools field removed")
	}
	if _, exists := out["tool_choice"]; exists {
		t.Fatal("expected tool_choice removed")
	}
	msgs := out["messages"].([]any)
	sysContent := msgs[0].(map[string]any)["content"].(string)
	if !strings.Contains(sysContent, "<tool_call>") || !strings.Contains(sysContent, "web_search") {
		t.Fatalf("expected <tool_call> protocol injected into system prompt: %s", sysContent)
	}
	// Verify assistant tool_calls & tool role messages were flattened cleanly.
	asstMsg := msgs[2].(map[string]any)
	if _, hasTC := asstMsg["tool_calls"]; hasTC {
		t.Fatal("expected assistant tool_calls flattened into text")
	}
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "user" || !strings.Contains(toolMsg["content"].(string), "Tool Result (web_search)") {
		t.Fatalf("expected tool message flattened into user turn, got: %+v", toolMsg)
	}
}

func TestTextToolCallStreamPatcher(t *testing.T) {
	allowed := map[string]struct{}{"trigger_bot_action": {}}
	p := newTextToolCallStreamPatcher(allowed)

	// Chunk 1: normal prose -> passes through immediately.
	c1 := p.Process([]byte(`{"choices":[{"index":0,"delta":{"content":"Halo! "},"finish_reason":null}]}`))
	if !strings.Contains(string(c1), `"Halo! "`) {
		t.Fatalf("normal chunk should pass through untouched: %s", c1)
	}

	// Chunk 2: tool call starts -> buffered.
	c2 := p.Process([]byte(`{"choices":[{"index":0,"delta":{"content":"trigger_bot_action(action='image_gen', "},"finish_reason":null}]}`))
	if strings.Contains(string(c2), "trigger_bot_action") {
		t.Fatalf("tool call prefix should be buffered: %s", c2)
	}

	// Chunk 3: tool call finishes + finish_reason="stop" -> lifted into delta.tool_calls + finish_reason="tool_calls"!
	c3 := p.Process([]byte(`{"choices":[{"index":0,"delta":{"content":"query='character_selfie: miku')"},"finish_reason":"stop"}]}`))
	if !strings.Contains(string(c3), `"tool_calls"`) || !strings.Contains(string(c3), `character_selfie: miku`) || !strings.Contains(string(c3), `"finish_reason":"tool_calls"`) {
		t.Fatalf("expected lifted streaming tool_calls, got: %s", c3)
	}
}
