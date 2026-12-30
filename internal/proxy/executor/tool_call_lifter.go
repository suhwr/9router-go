package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// liftedToolCall is one tool invocation recovered from raw model text.
type liftedToolCall struct {
	Name      string
	Arguments string // canonical JSON object string
}

// promptToolFallbackCache remembers (provider|model) pairs that rejected native
// `tools[]` with HTTP 400/404/422 so subsequent turns skip the wasted error
// roundtrip and preserve a stable cached system prompt.
type promptToolFallbackCache struct {
	mu      sync.RWMutex
	entries map[string]time.Time
}

const promptToolFallbackTTL = 30 * time.Minute

var defaultPromptToolFallback = &promptToolFallbackCache{
	entries: make(map[string]time.Time),
}

func (c *promptToolFallbackCache) key(provider, model string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "|" + strings.ToLower(strings.TrimSpace(model))
}

func (c *promptToolFallbackCache) has(provider, model string, now time.Time) bool {
	if provider == "" || model == "" {
		return false
	}
	k := c.key(provider, model)
	c.mu.RLock()
	exp, ok := c.entries[k]
	c.mu.RUnlock()
	return ok && now.Before(exp)
}

func (c *promptToolFallbackCache) mark(provider, model string, now time.Time) {
	if provider == "" || model == "" {
		return
	}
	k := c.key(provider, model)
	c.mu.Lock()
	if len(c.entries) >= 1024 {
		for ek, exp := range c.entries {
			if !now.Before(exp) {
				delete(c.entries, ek)
			}
		}
	}
	c.entries[k] = now.Add(promptToolFallbackTTL)
	c.mu.Unlock()
}

// extractAllowedToolNames returns the sorted set of function tool names
// declared in an OpenAI chat request body (`tools[]` or legacy `functions[]`).
func extractAllowedToolNames(body []byte) map[string]struct{} {
	if len(body) == 0 || (!bytes.Contains(body, []byte(`"tools"`)) && !bytes.Contains(body, []byte(`"functions"`))) {
		return nil
	}
	var payload struct {
		Tools []struct {
			Type     string `json:"type"`
			Function *struct {
				Name string `json:"name"`
			} `json:"function"`
			Name string `json:"name"`
		} `json:"tools"`
		Functions []struct {
			Name string `json:"name"`
		} `json:"functions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	out := make(map[string]struct{}, len(payload.Tools)+len(payload.Functions))
	for _, t := range payload.Tools {
		name := strings.TrimSpace(t.Name)
		if t.Function != nil && strings.TrimSpace(t.Function.Name) != "" {
			name = strings.TrimSpace(t.Function.Name)
		}
		if name != "" {
			out[name] = struct{}{}
		}
	}
	for _, f := range payload.Functions {
		if name := strings.TrimSpace(f.Name); name != "" {
			out[name] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// isUnsupportedToolsUpstreamError detects upstream 400/404/422 errors stating
// that the model or endpoint does not support native tool / function calling.
func isUnsupportedToolsUpstreamError(status int, detail []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity && status != http.StatusNotFound {
		return false
	}
	lower := strings.ToLower(string(detail))
	if lower == "" {
		return false
	}
	cues := []string{
		"does not support tools",
		"doesn't support tools",
		"does not support tool",
		"doesn't support tool",
		"tools is not supported",
		"tools are not supported",
		"tool calling is not supported",
		"tool_use is not supported",
		"tool use is not supported",
		"function calling is not supported",
		"function_call is not supported",
		"no endpoints found that support tool use",
		"support tool use",
		"unsupported parameter: 'tools'",
		`unsupported parameter: "tools"`,
		"unknown field \"tools\"",
		"unrecognized request argument supplied: tools",
	}
	for _, cue := range cues {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	return false
}

// InjectPromptToolsOnUnsupportedError converts a request carrying native
// `tools[]` into a prompt-injected `<tool_call>` request when the upstream
// rejects native tools, allowing non-tool models to call tools transparently.
func InjectPromptToolsOnUnsupportedError(body []byte, status int, detail []byte) ([]byte, bool) {
	if !isUnsupportedToolsUpstreamError(status, detail) {
		return nil, false
	}
	return rewriteRequestWithPromptTools(body)
}

// rewriteRequestWithPromptTools strips native `tools`/`tool_choice`/`functions`
// fields, converts any `role:"tool"` or `assistant.tool_calls` messages into
// plain text, and appends a compact `<tool_call>` schema block to the system
// prompt so non-tool models can still invoke tools.
func rewriteRequestWithPromptTools(body []byte) ([]byte, bool) {
	if len(body) == 0 {
		return nil, false
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, false
	}
	rawTools, hasTools := root["tools"].([]any)
	rawFuncs, hasFuncs := root["functions"].([]any)
	if (!hasTools || len(rawTools) == 0) && (!hasFuncs || len(rawFuncs) == 0) {
		return nil, false
	}

	// Build compact deterministic tool catalog appendix.
	type toolDoc struct {
		name   string
		desc   string
		params string
	}
	var docs []toolDoc
	for _, item := range rawTools {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fn, _ := m["function"].(map[string]any)
		if fn == nil {
			fn = m
		}
		name, _ := fn["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		desc, _ := fn["description"].(string)
		var paramStr string
		if p, ok := fn["parameters"]; ok && p != nil {
			if pb, err := json.Marshal(p); err == nil {
				paramStr = string(pb)
			}
		}
		docs = append(docs, toolDoc{name: name, desc: strings.TrimSpace(desc), params: paramStr})
	}
	for _, item := range rawFuncs {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		desc, _ := m["description"].(string)
		var paramStr string
		if p, ok := m["parameters"]; ok && p != nil {
			if pb, err := json.Marshal(p); err == nil {
				paramStr = string(pb)
			}
		}
		docs = append(docs, toolDoc{name: name, desc: strings.TrimSpace(desc), params: paramStr})
	}
	if len(docs) == 0 {
		return nil, false
	}
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].name < docs[j].name })

	var sb strings.Builder
	sb.WriteString("\n\n[Tool Calling Protocol]\n")
	sb.WriteString("When you need to invoke one of the tools below, output the exact tag:\n")
	sb.WriteString(`<tool_call>{"name":"<tool_name>","arguments":{...}}</tool_call>` + "\n")
	sb.WriteString("Only call a tool when necessary. Available tools:\n")
	for _, d := range docs {
		sb.WriteString("- ")
		sb.WriteString(d.name)
		if d.desc != "" {
			sb.WriteString(": ")
			sb.WriteString(d.desc)
		}
		if d.params != "" {
			sb.WriteString(" | parameters: ")
			sb.WriteString(d.params)
		}
		sb.WriteString("\n")
	}
	toolPrompt := sb.String()

	delete(root, "tools")
	delete(root, "tool_choice")
	delete(root, "parallel_tool_calls")
	delete(root, "functions")
	delete(root, "function_call")

	// Rewrite messages: attach toolPrompt to system message, and flatten any
	// `role: "tool"` / `assistant.tool_calls` turns into plain text turns.
	rawMsgs, _ := root["messages"].([]any)
	newMsgs := make([]any, 0, len(rawMsgs)+1)
	injectedSystem := false
	for _, rawM := range rawMsgs {
		m, ok := rawM.(map[string]any)
		if !ok {
			newMsgs = append(newMsgs, rawM)
			continue
		}
		role, _ := m["role"].(string)
		switch role {
		case "system", "developer":
			if !injectedSystem {
				if contentStr, ok := m["content"].(string); ok {
					m["content"] = contentStr + toolPrompt
					injectedSystem = true
				}
			}
			newMsgs = append(newMsgs, m)
		case "assistant":
			if tcs, ok := m["tool_calls"].([]any); ok && len(tcs) > 0 {
				var textParts []string
				if s, ok := m["content"].(string); ok && strings.TrimSpace(s) != "" {
					textParts = append(textParts, strings.TrimSpace(s))
				}
				for _, tcRaw := range tcs {
					tc, _ := tcRaw.(map[string]any)
					fn, _ := tc["function"].(map[string]any)
					if fn == nil {
						continue
					}
					fnName, _ := fn["name"].(string)
					fnArgs, _ := fn["arguments"].(string)
					if fnArgs == "" {
						fnArgs = "{}"
					}
					textParts = append(textParts, fmt.Sprintf(`<tool_call>{"name":%q,"arguments":%s}</tool_call>`, fnName, fnArgs))
				}
				delete(m, "tool_calls")
				m["content"] = strings.Join(textParts, "\n")
			}
			newMsgs = append(newMsgs, m)
		case "tool":
			toolName, _ := m["name"].(string)
			contentStr := stringifyToolContent(m["content"])
			label := "Tool Result"
			if toolName != "" {
				label = "Tool Result (" + toolName + ")"
			}
			newMsgs = append(newMsgs, map[string]any{
				"role":    "user",
				"content": fmt.Sprintf("[%s]: %s", label, contentStr),
			})
		default:
			newMsgs = append(newMsgs, m)
		}
	}
	if !injectedSystem {
		sysMsg := map[string]any{"role": "system", "content": strings.TrimSpace(toolPrompt)}
		newMsgs = append([]any{sysMsg}, newMsgs...)
	}
	root["messages"] = newMsgs

	out, err := json.Marshal(root)
	if err != nil {
		return nil, false
	}
	return out, true
}

func stringifyToolContent(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case nil:
		return ""
	default:
		b, err := json.Marshal(c)
		if err != nil {
			return fmt.Sprint(c)
		}
		return string(b)
	}
}

// --- Response-Side Universal Tool-Call Auto-Lifter ---

var (
	reXMLToolCallBlock   = regexp.MustCompile(`(?is)<tool_call>\s*(.*?)\s*</tool_call>`)
	reFencedJSONToolCall = regexp.MustCompile("(?is)```(?:json)?\\s*(\\{[\\s\\S]*?\\})\\s*```")
	reGemmaTokStrip      = regexp.MustCompile(`<\|(?:call|thought|tool_call|/tool_call)\|>`)
)

// extractLiftedToolCalls scans assistant text for raw tool-call invocations
// matching ONLY the names in allowedTools (zero false positives on ordinary
// prose). Returns recovered tool calls and the cleaned text with raw markup
// removed.
func extractLiftedToolCalls(text string, allowedTools map[string]struct{}) ([]liftedToolCall, string) {
	if len(allowedTools) == 0 || strings.TrimSpace(text) == "" {
		return nil, text
	}

	var calls []liftedToolCall
	remaining := text

	// 1. <tool_call>...</tool_call> blocks (JSON or function-call syntax inside).
	remaining = reXMLToolCallBlock.ReplaceAllStringFunc(remaining, func(full string) string {
		m := reXMLToolCallBlock.FindStringSubmatch(full)
		if len(m) < 2 {
			return full
		}
		inner := strings.TrimSpace(m[1])
		if tc, ok := parseJSONToolCall(inner, allowedTools); ok {
			calls = append(calls, tc)
			return ""
		}
		if innerCalls, _ := parseNamedFuncCalls(inner, allowedTools); len(innerCalls) > 0 {
			calls = append(calls, innerCalls...)
			return ""
		}
		return full
	})

	// 2. Direct named function calls:
	//    - Gemma brace syntax: `<|call:fn{k:<|"|>v<|"|>}|>`, `call:fn{...}`, `fn{...}`
	//    - Python call syntax: `fn(k='v', k2="v2")`
	if namedCalls, cleaned := parseNamedFuncCalls(remaining, allowedTools); len(namedCalls) > 0 {
		calls = append(calls, namedCalls...)
		remaining = cleaned
	}

	// 3. Fenced ```json {"name":"fn","arguments":{...}} ``` (only if not already matched).
	if len(calls) == 0 && strings.Contains(remaining, "```") {
		remaining = reFencedJSONToolCall.ReplaceAllStringFunc(remaining, func(full string) string {
			m := reFencedJSONToolCall.FindStringSubmatch(full)
			if len(m) < 2 {
				return full
			}
			if tc, ok := parseJSONToolCall(m[1], allowedTools); ok {
				calls = append(calls, tc)
				return ""
			}
			return full
		})
	}

	if len(calls) == 0 {
		return nil, text
	}
	remaining = reGemmaTokStrip.ReplaceAllString(remaining, "")
	remaining = strings.TrimSpace(remaining)
	return calls, remaining
}

func parseJSONToolCall(raw string, allowedTools map[string]struct{}) (liftedToolCall, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") {
		return liftedToolCall{}, false
	}
	var obj struct {
		Name       string          `json:"name"`
		Arguments  json.RawMessage `json:"arguments"`
		Parameters json.RawMessage `json:"parameters"`
	}
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return liftedToolCall{}, false
	}
	name := strings.TrimSpace(obj.Name)
	if _, ok := allowedTools[name]; !ok {
		return liftedToolCall{}, false
	}
	argsRaw := obj.Arguments
	if len(argsRaw) == 0 {
		argsRaw = obj.Parameters
	}
	argsStr := normalizeToolArgsJSON(argsRaw)
	return liftedToolCall{Name: name, Arguments: argsStr}, true
}

func normalizeToolArgsJSON(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	// If arguments was double-encoded as a JSON string, unwrap it.
	if strings.HasPrefix(trimmed, `"`) {
		var unwrapped string
		if err := json.Unmarshal([]byte(trimmed), &unwrapped); err == nil && strings.HasPrefix(strings.TrimSpace(unwrapped), "{") {
			trimmed = strings.TrimSpace(unwrapped)
		}
	}
	var check map[string]any
	if err := json.Unmarshal([]byte(trimmed), &check); err == nil {
		if b, err := json.Marshal(check); err == nil {
			return string(b)
		}
	}
	return "{}"
}

// parseNamedFuncCalls finds `<|call:fn{...}|>`, `call:fn{...}`, `fn{...}`, and
// `fn(...)` invocations for any `fn` in allowedTools.
func parseNamedFuncCalls(text string, allowedTools map[string]struct{}) ([]liftedToolCall, string) {
	names := make([]string, 0, len(allowedTools))
	for n := range allowedTools {
		names = append(names, regexp.QuoteMeta(n))
	}
	// Match longer names first to avoid prefix shadowing.
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	pattern := `(?is)(?:<\|)?(?:call\s*:\s*)?(` + strings.Join(names, "|") + `)\s*(?:\(\s*\{([^}]*)\}\s*\)|\{([^}]*)\}|\(([^)]*)\))(?:\|>|<\|call\|>)?`
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, text
	}

	var calls []liftedToolCall
	cleaned := re.ReplaceAllStringFunc(text, func(full string) string {
		m := re.FindStringSubmatch(full)
		if len(m) < 5 {
			return full
		}
		fnName := strings.TrimSpace(m[1])
		// Resolve canonical casing from allowedTools.
		canonicalName := fnName
		if _, ok := allowedTools[fnName]; !ok {
			for k := range allowedTools {
				if strings.EqualFold(k, fnName) {
					canonicalName = k
					break
				}
			}
		}
		argBody := m[2]
		if argBody == "" {
			argBody = m[3]
		}
		if argBody == "" {
			argBody = m[4]
		}
		argsJSON, ok := parseLooseKeyValueArgs(argBody)
		if !ok {
			return full
		}
		calls = append(calls, liftedToolCall{Name: canonicalName, Arguments: argsJSON})
		return ""
	})
	return calls, cleaned
}

var (
	reLooseGemmaKV  = regexp.MustCompile(`(?is)"?([a-zA-Z_][a-zA-Z0-9_-]*)"?\s*[:=]\s*<\|"\|>(.*?)<\|"\|>`)
	reLooseDoubleKV = regexp.MustCompile(`(?is)"?([a-zA-Z_][a-zA-Z0-9_-]*)"?\s*[:=]\s*"((?:\\.|[^"\\])*)"`)
	reLooseSingleKV = regexp.MustCompile(`(?is)"?([a-zA-Z_][a-zA-Z0-9_-]*)"?\s*[:=]\s*'((?:\\.|[^'\\])*)'`)
	reLooseScalarKV = regexp.MustCompile(`(?is)"?([a-zA-Z_][a-zA-Z0-9_-]*)"?\s*[:=]\s*(true|false|-?\d+(?:\.\d+)?)`)
)

// parseLooseKeyValueArgs parses JSON objects, Gemma `<|"|>` key-value syntax,
// or Python `key='value', key2=123` arguments into a canonical JSON object.
func parseLooseKeyValueArgs(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}", true
	}
	// Try strict JSON object first.
	var strict map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &strict); err == nil {
		b, _ := json.Marshal(strict)
		return string(b), true
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if err := json.Unmarshal([]byte(trimmed), &strict); err == nil {
			b, _ := json.Marshal(strict)
			return string(b), true
		}
	}

	args := make(map[string]any)
	for _, m := range reLooseGemmaKV.FindAllStringSubmatch(trimmed, -1) {
		args[m[1]] = strings.TrimSpace(m[2])
	}
	for _, m := range reLooseDoubleKV.FindAllStringSubmatch(trimmed, -1) {
		if _, exists := args[m[1]]; !exists {
			args[m[1]] = strings.ReplaceAll(m[2], `\"`, `"`)
		}
	}
	for _, m := range reLooseSingleKV.FindAllStringSubmatch(trimmed, -1) {
		if _, exists := args[m[1]]; !exists {
			args[m[1]] = strings.ReplaceAll(m[2], `\'`, `'`)
		}
	}
	for _, m := range reLooseScalarKV.FindAllStringSubmatch(trimmed, -1) {
		if _, exists := args[m[1]]; !exists {
			val := strings.ToLower(m[2])
			switch val {
			case "true":
				args[m[1]] = true
			case "false":
				args[m[1]] = false
			default:
				if f, err := strconv.ParseFloat(val, 64); err == nil {
					args[m[1]] = f
				}
			}
		}
	}
	if len(args) == 0 {
		return "", false
	}
	b, err := json.Marshal(args)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// LiftOpenAIResponseToolCalls inspects a non-streaming OpenAI chat completion
// JSON body and lifts any raw text-mode tool calls (matching allowedTools) into
// standard `choices[0].message.tool_calls` with `finish_reason: "tool_calls"`.
func LiftOpenAIResponseToolCalls(raw []byte, allowedTools map[string]struct{}) []byte {
	if len(raw) == 0 || len(allowedTools) == 0 {
		return raw
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return raw
	}
	choices, ok := root["choices"].([]any)
	if !ok || len(choices) == 0 {
		return raw
	}
	c0, ok := choices[0].(map[string]any)
	if !ok {
		return raw
	}
	msg, ok := c0["message"].(map[string]any)
	if !ok {
		return raw
	}
	// If upstream already emitted structured tool_calls, leave untouched.
	if existing, ok := msg["tool_calls"].([]any); ok && len(existing) > 0 {
		return raw
	}
	content, ok := msg["content"].(string)
	if !ok || strings.TrimSpace(content) == "" {
		return raw
	}

	lifted, cleaned := extractLiftedToolCalls(content, allowedTools)
	if len(lifted) == 0 {
		return raw
	}

	toolCalls := make([]any, 0, len(lifted))
	for i, tc := range lifted {
		toolCalls = append(toolCalls, map[string]any{
			"id":   fmt.Sprintf("call_lift_%d_%d", time.Now().UnixMilli()%100000, i),
			"type": "function",
			"function": map[string]any{
				"name":      tc.Name,
				"arguments": tc.Arguments,
			},
		})
	}
	msg["tool_calls"] = toolCalls
	if cleaned == "" {
		msg["content"] = nil
	} else {
		msg["content"] = cleaned
	}
	c0["finish_reason"] = "tool_calls"

	out, err := json.Marshal(root)
	if err != nil {
		return raw
	}
	return out
}

// textToolCallStreamPatcher lifts raw text-mode tool calls during OpenAI SSE
// streaming without delaying ordinary text. Once a chunk contains a potential
// tool-call marker (`<tool_call`, `<|call`, or an allowed tool name), it
// buffers the tail until finish_reason arrives and emits standard OpenAI
// `delta.tool_calls` + `finish_reason: "tool_calls"`.
type textToolCallStreamPatcher struct {
	allowedTools   map[string]struct{}
	sawNativeTools bool
	buffering      bool
	buf            strings.Builder
	triggers       []string
}

func newTextToolCallStreamPatcher(allowedTools map[string]struct{}) *textToolCallStreamPatcher {
	triggers := make([]string, 0, len(allowedTools)+2)
	triggers = append(triggers, "<tool_call", "<|call")
	for name := range allowedTools {
		triggers = append(triggers, strings.ToLower(name))
	}
	return &textToolCallStreamPatcher{
		allowedTools: allowedTools,
		triggers:     triggers,
	}
}

func (p *textToolCallStreamPatcher) Process(payload []byte) []byte {
	if len(p.allowedTools) == 0 || p.sawNativeTools || len(payload) == 0 {
		return payload
	}
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return payload
	}
	choices, ok := obj["choices"].([]any)
	if !ok || len(choices) == 0 {
		return payload
	}
	c0, ok := choices[0].(map[string]any)
	if !ok {
		return payload
	}
	delta, _ := c0["delta"].(map[string]any)
	if delta != nil {
		if tcs, ok := delta["tool_calls"].([]any); ok && len(tcs) > 0 {
			p.sawNativeTools = true
			return payload
		}
	}

	contentStr, hasContent := "", false
	if delta != nil {
		if s, ok := delta["content"].(string); ok && s != "" {
			contentStr = s
			hasContent = true
		}
	}
	finishReason, _ := c0["finish_reason"].(string)

	if hasContent {
		if !p.buffering {
			lower := strings.ToLower(contentStr)
			for _, trig := range p.triggers {
				if strings.Contains(lower, trig) {
					p.buffering = true
					break
				}
			}
		}
		if p.buffering {
			const maxToolCallLifterBufBytes = 1 << 20 // 1 MiB cap against unbounded buffering
			if p.buf.Len()+len(contentStr) > maxToolCallLifterBufBytes {
				// Flush buffered content directly rather than growing RAM unbounded.
				delta["content"] = p.buf.String() + contentStr
				p.buf.Reset()
				p.buffering = false
				if out, err := json.Marshal(obj); err == nil {
					return out
				}
				return payload
			}
			p.buf.WriteString(contentStr)
			if finishReason == "" {
				// Suppress this delta's content while buffering the tool call.
				delta["content"] = ""
				if out, err := json.Marshal(obj); err == nil {
					return out
				}
				return payload
			}
		}
	}

	if finishReason != "" && p.buffering {
		buffered := p.buf.String()
		p.buf.Reset()
		p.buffering = false
		lifted, cleaned := extractLiftedToolCalls(buffered, p.allowedTools)
		if delta == nil {
			delta = map[string]any{}
			c0["delta"] = delta
		}
		if len(lifted) > 0 {
			toolCalls := make([]any, 0, len(lifted))
			for i, tc := range lifted {
				toolCalls = append(toolCalls, map[string]any{
					"index": i,
					"id":    fmt.Sprintf("call_lift_%d_%d", time.Now().UnixMilli()%100000, i),
					"type":  "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				})
			}
			delta["tool_calls"] = toolCalls
			if cleaned != "" {
				delta["content"] = cleaned
			} else {
				delete(delta, "content")
			}
			c0["finish_reason"] = "tool_calls"
		} else {
			// False alarm: flush buffered text verbatim so nothing is lost.
			delta["content"] = buffered
		}
		if out, err := json.Marshal(obj); err == nil {
			return out
		}
	}
	return payload
}
