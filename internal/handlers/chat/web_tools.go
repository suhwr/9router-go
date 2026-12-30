package chat

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"

	json "9router/proxy/internal/fastjson"
	"9router/proxy/internal/log"
)

const (
	webToolsHeaderName      = "X-9Router-Web-Tools"
	webToolsUsedHeaderName  = "X-9Router-Web-Tools-Used"
	webToolNameSearch       = "web_search"
	webToolNameFetch        = "web_fetch"
	maxWebToolRounds        = 3
	maxWebToolCallsPerRound = 4
	webToolsSystemHint      = "\n\n[Live Internet Tools Available]: You have real-time internet access via the `web_search` and `web_fetch` tools. Use `web_search` whenever the user asks about current/recent events, live prices, weather, schedules, releases, news, or verifiable facts you are not certain about, and use `web_fetch` to read specific web URLs. Do NOT claim you lack internet access when these tools are available; call them directly and answer naturally."
)

type parsedWebToolCall struct {
	ID        string
	Name      string
	Arguments string
}

type servedRouteSinkKey struct{}

// servedRouteSink records the concrete "provider/model" entry that succeeded
// during dispatchChatBody so multi-round server-side tool loops can pin
// synthesis rounds to the same healthy candidate instead of re-walking failed
// combo members.
type servedRouteSink struct {
	entry string
}

func withServedRouteSink(ctx context.Context, sink *servedRouteSink) context.Context {
	return context.WithValue(ctx, servedRouteSinkKey{}, sink)
}

func recordServedRoute(ctx context.Context, entry string) {
	if entry == "" {
		return
	}
	if sink, ok := ctx.Value(servedRouteSinkKey{}).(*servedRouteSink); ok && sink != nil {
		sink.entry = entry
	}
}

func builtInWebToolDefs() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        webToolNameSearch,
				"description": "Search the live internet for up-to-date information, news, prices, weather, schedules, software/media releases, and factual verification.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{
							"type":        "string",
							"description": "Focused web search query.",
						},
						"max_results": map[string]any{
							"type":        "integer",
							"description": "Maximum number of results to return (1-5, default 5).",
						},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        webToolNameFetch,
				"description": "Fetch and read the text content of a specific public http:// or https:// web page URL.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{
							"type":        "string",
							"description": "Full public http:// or https:// URL to fetch.",
						},
					},
					"required": []string{"url"},
				},
			},
		},
	}
}

func isBuiltInWebTool(name string) bool {
	return name == webToolNameSearch || name == webToolNameFetch
}

// shouldActivateWebTools decides whether server-side web_search / web_fetch
// orchestration should run for this /v1/chat/completions request.
//
// Invariants:
//   - Returns false when no WebToolExecutor is wired.
//   - Returns false when the caller already passed client-side tools/functions
//     (coding agents like Claude Code, Cursor, Codex, OpenCode stay untouched).
//   - X-9Router-Web-Tools header explicitly enables ("on"/"auto"/"true"/"1")
//     or disables ("off"/"false"/"0"/"none") per request.
//   - Otherwise consults settings.comboStrategies[modelName].WebToolsEnabled.
func (h *ChatHandler) shouldActivateWebTools(r *http.Request, body []byte, modelName string) bool {
	if h == nil || h.WebTools == nil {
		return false
	}

	// Never interfere when the caller explicitly opts out via header.
	headerVal := strings.ToLower(strings.TrimSpace(r.Header.Get(webToolsHeaderName)))
	switch headerVal {
	case "off", "0", "false", "disabled", "none":
		return false
	}

	// Fast check: if the body mentions tools/functions, verify whether caller supplied any.
	if bytes.Contains(body, []byte(`"tools"`)) || bytes.Contains(body, []byte(`"functions"`)) {
		if bodyHasClientTools(body) {
			return false
		}
	}

	switch headerVal {
	case "on", "1", "true", "auto", "enabled":
		return true
	}

	if h.Repo == nil || modelName == "" {
		return false
	}
	settings := h.Repo.SettingsSharedForRequest(r.Context())
	if settings == nil || len(settings.ComboStrategies) == 0 {
		return false
	}
	if cfg, ok := settings.ComboStrategies[modelName]; ok && cfg.WebToolsEnabled {
		return true
	}
	return false
}

func bodyHasClientTools(body []byte) bool {
	var probe struct {
		Tools     []any `json:"tools"`
		Functions []any `json:"functions"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return false
	}
	return len(probe.Tools) > 0 || len(probe.Functions) > 0
}

func injectWebToolsIntoRequest(reqMap map[string]any) {
	reqMap["tools"] = builtInWebToolDefs()
	reqMap["tool_choice"] = "auto"

	rawMsgs, ok := reqMap["messages"].([]any)
	if !ok {
		return
	}

	for i, item := range rawMsgs {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		if role != "system" && role != "developer" {
			continue
		}
		switch c := m["content"].(type) {
		case string:
			if !strings.Contains(c, "[Live Internet Tools Available]") {
				m["content"] = c + webToolsSystemHint
			}
			rawMsgs[i] = m
			return
		case []any:
			m["content"] = append(c, map[string]any{
				"type": "text",
				"text": strings.TrimSpace(webToolsSystemHint),
			})
			rawMsgs[i] = m
			return
		}
	}

	sysMsg := map[string]any{
		"role":    "system",
		"content": strings.TrimSpace(webToolsSystemHint),
	}
	reqMap["messages"] = append([]any{sysMsg}, rawMsgs...)
}

func isToolUnsupportedError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity && statusCode != http.StatusNotImplemented {
		return false
	}
	lower := strings.ToLower(string(body))
	toolTerms := []string{"tool", "tools", "tool_choice", "function calling", "functions"}
	hasToolTerm := false
	for _, t := range toolTerms {
		if strings.Contains(lower, t) {
			hasToolTerm = true
			break
		}
	}
	if !hasToolTerm {
		return false
	}
	rejectTerms := []string{"not support", "unsupported", "unrecognized", "unknown field", "invalid", "not allowed", "not enabled", "cannot use"}
	for _, rt := range rejectTerms {
		if strings.Contains(lower, rt) {
			return true
		}
	}
	return false
}

// handleChatWithWebTools orchestrates server-side web_search and web_fetch
// tool calls inside 9router-go, returning a single clean OpenAI ChatCompletion
// (or SSE stream if client requested streaming) to the caller.
func (h *ChatHandler) handleChatWithWebTools(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	origBody []byte,
	requestedModel string,
	modelName string,
	clientWantsStream bool,
) {
	var workingReq map[string]any
	if err := json.Unmarshal(origBody, &workingReq); err != nil || workingReq == nil {
		h.dispatchChatBody(ctx, w, r, origBody, requestedModel, modelName, clientWantsStream)
		return
	}

	// Double-check client didn't provide tools/functions.
	if tools, ok := workingReq["tools"].([]any); ok && len(tools) > 0 {
		h.dispatchChatBody(ctx, w, r, origBody, requestedModel, modelName, clientWantsStream)
		return
	}
	if funcs, ok := workingReq["functions"].([]any); ok && len(funcs) > 0 {
		h.dispatchChatBody(ctx, w, r, origBody, requestedModel, modelName, clientWantsStream)
		return
	}

	// Run orchestration rounds non-streaming internally so tool_calls can be inspected cleanly.
	workingReq["stream"] = false
	delete(workingReq, "stream_options")
	injectWebToolsIntoRequest(workingReq)

	seenCalls := make(map[string]string) // key -> cached output
	var toolsUsed []string
	pinnedModel := ""

	for round := 0; round <= maxWebToolRounds; round++ {
		if round == maxWebToolRounds {
			// Final synthesis pass: strip tools so the model must produce a final text answer.
			delete(workingReq, "tools")
			delete(workingReq, "tool_choice")
		}

		roundBody, err := json.Marshal(workingReq)
		if err != nil {
			h.dispatchChatBody(ctx, w, r, origBody, requestedModel, modelName, clientWantsStream)
			return
		}

		sink := &servedRouteSink{}
		roundCtx := withServedRouteSink(ctx, sink)
		rec := httptest.NewRecorder()
		if round > 0 && pinnedModel != "" {
			// Pin synthesis rounds to the concrete candidate that succeeded on the
			// prior round so we don't re-walk broken combo heads or lose provider
			// mid-turn continuity (e.g. Gemini thought_signature).
			h.dispatchChatBody(roundCtx, rec, r, roundBody, pinnedModel, pinnedModel, false)
			if rec.Code >= 400 {
				log.Info("webtools", "pinned model failed on synthesis round, falling back to combo",
					"pinned", pinnedModel, "combo", modelName, "status", rec.Code)
				pinnedModel = ""
				sink = &servedRouteSink{}
				roundCtx = withServedRouteSink(ctx, sink)
				rec = httptest.NewRecorder()
				h.dispatchChatBody(roundCtx, rec, r, roundBody, requestedModel, modelName, false)
			}
		} else {
			h.dispatchChatBody(roundCtx, rec, r, roundBody, requestedModel, modelName, false)
		}

		if rec.Code >= 400 {
			// If round 0 upstream model does not support tools, transparently fall back to plain chat.
			if round == 0 && isToolUnsupportedError(rec.Code, rec.Body.Bytes()) {
				log.Info("webtools", "upstream rejected tools, retrying without web tools", "model", requestedModel, "status", rec.Code)
				h.dispatchChatBody(ctx, w, r, origBody, requestedModel, modelName, clientWantsStream)
				return
			}
			writeRecordedResponse(w, rec, toolsUsed, false)
			return
		}
		if sink.entry != "" {
			pinnedModel = sink.entry
		}

		rawResp := rec.Body.Bytes()
		assistantMsg, toolCalls := extractBuiltInToolCalls(rawResp)

		if len(toolCalls) == 0 || round == maxWebToolRounds {
			if clientWantsStream {
				writeFinalAsOpenAISSE(w, rawResp, requestedModel, toolsUsed)
				return
			}
			writeRecordedResponse(w, rec, toolsUsed, true)
			return
		}

		// Cap calls per round to keep latency bounded.
		if len(toolCalls) > maxWebToolCallsPerRound {
			toolCalls = toolCalls[:maxWebToolCallsPerRound]
		}

		// Append exact assistant message (preserves thought_signature / reasoning_content if present).
		msgs, _ := workingReq["messages"].([]any)
		if assistantMsg != nil {
			// Keep only the capped built-in tool_calls on the stored assistant message so
			// tool_call_id pairing stays 1:1 with the tool result messages appended below.
			if rawTCs, ok := assistantMsg["tool_calls"].([]any); ok && len(rawTCs) > len(toolCalls) {
				filtered := make([]any, 0, len(toolCalls))
				allowedIDs := make(map[string]bool, len(toolCalls))
				for _, tc := range toolCalls {
					allowedIDs[tc.ID] = true
				}
				for _, rtc := range rawTCs {
					if m, ok := rtc.(map[string]any); ok {
						id, _ := m["id"].(string)
						if allowedIDs[id] {
							filtered = append(filtered, rtc)
						}
					}
				}
				if len(filtered) > 0 {
					assistantMsg["tool_calls"] = filtered
				}
			}
			msgs = append(msgs, assistantMsg)
		}

		// Execute requested web tools concurrently.
		results := make([]string, len(toolCalls))
		var wg sync.WaitGroup
		var mu sync.Mutex

		for i, tc := range toolCalls {
			if !slices.Contains(toolsUsed, tc.Name) {
				toolsUsed = append(toolsUsed, tc.Name)
			}

			cacheKey := tc.Name + ":" + strings.TrimSpace(tc.Arguments)
			mu.Lock()
			cached, alreadyRan := seenCalls[cacheKey]
			mu.Unlock()
			if alreadyRan {
				results[i] = cached
				continue
			}

			wg.Add(1)
			go func(idx int, call parsedWebToolCall, key string) {
				defer wg.Done()
				out := h.executeSingleWebTool(ctx, call)
				results[idx] = out
				mu.Lock()
				seenCalls[key] = out
				mu.Unlock()
			}(i, tc, cacheKey)
		}
		wg.Wait()

		for i, tc := range toolCalls {
			msgs = append(msgs, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"name":         tc.Name,
				"content":      results[i],
			})
		}
		workingReq["messages"] = msgs
		log.Info("webtools", "executed server-side web tool round", "model", requestedModel, "round", round+1, "calls", len(toolCalls))
	}
}

func (h *ChatHandler) executeSingleWebTool(ctx context.Context, call parsedWebToolCall) string {
	switch call.Name {
	case webToolNameSearch:
		var args struct {
			Query      string `json:"query"`
			MaxResults int    `json:"max_results"`
		}
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return fmt.Sprintf("Invalid web_search arguments: %v", err)
		}
		out, err := h.WebTools.ExecuteWebSearch(ctx, args.Query, args.MaxResults)
		if err != nil {
			log.Warn("webtools", "web_search failed", "query", args.Query, "error", err)
			return fmt.Sprintf("web_search error: %v", err)
		}
		return out

	case webToolNameFetch:
		var args struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return fmt.Sprintf("Invalid web_fetch arguments: %v", err)
		}
		out, err := h.WebTools.ExecuteWebFetch(ctx, args.URL)
		if err != nil {
			log.Warn("webtools", "web_fetch failed", "url", args.URL, "error", err)
			return fmt.Sprintf("web_fetch error: %v", err)
		}
		return out

	default:
		return fmt.Sprintf("Unsupported built-in tool: %s", call.Name)
	}
}

// extractBuiltInToolCalls extracts choices[0].message and any built-in web tool_calls
// from either a standard OpenAI JSON response or an SSE-framed response.
func extractBuiltInToolCalls(raw []byte) (map[string]any, []parsedWebToolCall) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}

	if bytes.HasPrefix(trimmed, []byte("data:")) {
		return extractToolCallsFromSSE(trimmed)
	}

	var resp map[string]any
	if err := json.Unmarshal(trimmed, &resp); err != nil || resp == nil {
		return nil, nil
	}
	choices, ok := resp["choices"].([]any)
	if !ok || len(choices) == 0 {
		return nil, nil
	}
	firstChoice, ok := choices[0].(map[string]any)
	if !ok {
		return nil, nil
	}
	msgMap, ok := firstChoice["message"].(map[string]any)
	if !ok {
		return nil, nil
	}
	rawTCs, ok := msgMap["tool_calls"].([]any)
	if !ok || len(rawTCs) == 0 {
		return msgMap, nil
	}

	var calls []parsedWebToolCall
	for i, item := range rawTCs {
		tcMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fn, ok := tcMap["function"].(map[string]any)
		if !ok {
			continue
		}
		name, _ := fn["name"].(string)
		if !isBuiltInWebTool(name) {
			continue
		}
		id, _ := tcMap["id"].(string)
		if id == "" {
			id = fmt.Sprintf("call_wt_%d", i+1)
			tcMap["id"] = id
		}
		argsStr, _ := fn["arguments"].(string)
		calls = append(calls, parsedWebToolCall{
			ID:        id,
			Name:      name,
			Arguments: argsStr,
		})
	}
	return msgMap, calls
}

func extractToolCallsFromSSE(raw []byte) (map[string]any, []parsedWebToolCall) {
	type accCall struct {
		id   string
		name string
		args strings.Builder
	}
	byIdx := make(map[int]*accCall)
	var content strings.Builder

	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal(payload, &chunk); err != nil {
			continue
		}
		choices, _ := chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		c0, _ := choices[0].(map[string]any)
		delta, _ := c0["delta"].(map[string]any)
		if delta == nil {
			continue
		}
		if s, ok := delta["content"].(string); ok {
			content.WriteString(s)
		}
		tcs, _ := delta["tool_calls"].([]any)
		for _, item := range tcs {
			tm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			idx := 0
			if f, ok := tm["index"].(float64); ok {
				idx = int(f)
			}
			acc, ok := byIdx[idx]
			if !ok {
				acc = &accCall{}
				byIdx[idx] = acc
			}
			if id, ok := tm["id"].(string); ok && id != "" {
				acc.id = id
			}
			if fn, ok := tm["function"].(map[string]any); ok {
				if n, ok := fn["name"].(string); ok && n != "" {
					acc.name = n
				}
				if a, ok := fn["arguments"].(string); ok && a != "" {
					acc.args.WriteString(a)
				}
			}
		}
	}

	if len(byIdx) == 0 {
		return nil, nil
	}

	indices := make([]int, 0, len(byIdx))
	for idx := range byIdx {
		indices = append(indices, idx)
	}
	slices.Sort(indices)

	var rawTCs []any
	var calls []parsedWebToolCall
	for _, idx := range indices {
		acc := byIdx[idx]
		if !isBuiltInWebTool(acc.name) {
			continue
		}
		id := acc.id
		if id == "" {
			id = fmt.Sprintf("call_wt_%d", idx+1)
		}
		args := acc.args.String()
		rawTCs = append(rawTCs, map[string]any{
			"id":   id,
			"type": "function",
			"function": map[string]any{
				"name":      acc.name,
				"arguments": args,
			},
		})
		calls = append(calls, parsedWebToolCall{
			ID:        id,
			Name:      acc.name,
			Arguments: args,
		})
	}
	if len(calls) == 0 {
		return nil, nil
	}
	msgMap := map[string]any{
		"role":       "assistant",
		"content":    content.String(),
		"tool_calls": rawTCs,
	}
	return msgMap, calls
}

func writeRecordedResponse(w http.ResponseWriter, rec *httptest.ResponseRecorder, toolsUsed []string, includeHeader bool) {
	for k, vals := range rec.Header() {
		lower := strings.ToLower(k)
		if lower == "content-length" || lower == "transfer-encoding" {
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	if includeHeader && len(toolsUsed) > 0 {
		w.Header().Set(webToolsUsedHeaderName, strings.Join(toolsUsed, ","))
	}
	status := rec.Code
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(rec.Body.Bytes())
}

func writeFinalAsOpenAISSE(w http.ResponseWriter, rawResp []byte, fallbackModel string, toolsUsed []string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	if len(toolsUsed) > 0 {
		w.Header().Set(webToolsUsedHeaderName, strings.Join(toolsUsed, ","))
	}

	trimmed := bytes.TrimSpace(rawResp)
	if bytes.HasPrefix(trimmed, []byte("data:")) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawResp)
		return
	}

	var parsed struct {
		ID      string `json:"id"`
		Created int64  `json:"created"`
		Model   string `json:"model"`
		Choices []struct {
			Index        int    `json:"index"`
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage any `json:"usage"`
	}
	if err := json.Unmarshal(trimmed, &parsed); err != nil || len(parsed.Choices) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawResp)
		return
	}

	id := parsed.ID
	if id == "" {
		id = "chatcmpl-webtools"
	}
	model := parsed.Model
	if model == "" {
		model = fallbackModel
	}
	contentStr, _ := parsed.Choices[0].Message.Content.(string)
	finishReason := parsed.Choices[0].FinishReason
	if finishReason == "" {
		finishReason = "stop"
	}

	w.WriteHeader(http.StatusOK)
	chunk1, _ := json.Marshal(map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": parsed.Created,
		"model":   model,
		"choices": []map[string]any{
			{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": contentStr},
				"finish_reason": nil,
			},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk1)

	finalChunk := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": parsed.Created,
		"model":   model,
		"choices": []map[string]any{
			{
				"index":         0,
				"delta":         map[string]any{},
				"finish_reason": finishReason,
			},
		},
	}
	if parsed.Usage != nil {
		finalChunk["usage"] = parsed.Usage
	}
	chunk2, _ := json.Marshal(finalChunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk2)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}
