package proxy

import (
	"bytes"
	json "encoding/json/v2"
	"fmt"
	"time"

	"9router/proxy/internal/log"
)

// StreamToolCallIDFill repairs streamed OpenAI chunks whose tool-call
// fragments are not self-describing enough for a strict OpenAI-compatible
// client.
//
// The OpenAI streaming contract puts the id and function.name on the first
// fragment of a tool call and only index + argument deltas on the rest. Two
// provider defects break that contract:
//
//   - a fragment opens a brand-new index without an id; strict clients answer
//     with "Expected 'id' to be a string" and abort the turn;
//   - a fragment opens a new index without function.name, or streams the
//     arguments before the name. OpenCode parks such a fragment in
//     pendingTools and, when finish_reason arrives before a name does, throws
//     "OpenAI Chat tool call delta is missing id or name" — the whole turn is
//     lost.
//
// The id is minted and remembered per tool-call index. A fragment that opens
// an index before its name is known is held, then merged into the fragment
// that finally carries the name (arguments preserve their arrival order). If
// the turn terminates without ever naming that index, the held fragment is
// dropped: a silently absent tool call is recoverable, a client-side decoder
// crash is not.
//
// Upstream parity: decolua/9router 95c9d03e (ensureStreamToolCallIds) for the
// id half; the name half is this repository's fix for OpenCode 2.5.
type StreamToolCallIDFill struct {
	seen map[int]string
	// next keys the no-index fragments, which upstream tracks as a JS Map
	// under the `undefined` key.
	next int
	// names records the function name announced for each tool-call index.
	names map[int]string
	// held buffers argument fragments that arrived before their name. There
	// is at most one entry per index, and its args are bounded by one turn's
	// tool-call arguments.
	held map[int]heldToolCall
}

type heldToolCall struct {
	id   string
	args string
}

// NewStreamToolCallIDFill starts a per-stream fill state. One instance per
// client stream: ids and holds must stay stable for the life of the stream,
// not the process.
func NewStreamToolCallIDFill() *StreamToolCallIDFill {
	return &StreamToolCallIDFill{
		seen:  map[int]string{},
		names: map[int]string{},
		held:  map[int]heldToolCall{},
	}
}

const streamToolCallNoIndex = -1

// isNonEmptyToolCallDelta reports whether a tool-call delta carries client-meaningful
// data (id, function name, arguments fragment), non-function tool types, or provider
// extensions. Known empty function-call placeholders are dropped before allocating ids.
func isNonEmptyToolCallDelta(tc map[string]any) bool {
	if t, ok := tc["type"].(string); ok && t != "" && t != "function" {
		return true
	}
	for k := range tc {
		if k != "index" && k != "id" && k != "type" && k != "function" {
			return true
		}
	}
	fn, _ := tc["function"].(map[string]any)
	for k := range fn {
		if k != "name" && k != "arguments" {
			return true
		}
	}
	if id, ok := tc["id"].(string); ok && id != "" {
		return true
	}
	if fn != nil {
		if name, ok := fn["name"].(string); ok && name != "" {
			return true
		}
		if args, ok := fn["arguments"].(string); ok && args != "" {
			return true
		}
	}
	return false
}

// Fill patches one OpenAI chat-completion data payload, returning the new
// payload and whether it changed. Payloads without "tool_calls" skip parsing
// entirely, so plain content chunks keep their zero-copy path; a payload that
// fails to parse is relayed untouched.
//
// A payload consisting only of a held tool-call fragment returns (nil, true):
// the caller must skip the frame. A later fragment for the same index flushes
// the held arguments in front of its own.
func (f *StreamToolCallIDFill) Fill(payload []byte) ([]byte, bool) {
	hasCalls := bytes.Contains(payload, []byte(`"tool_calls"`))
	// A terminal chunk without tool calls still closes the hold window: a
	// fragment parked for an index whose name never arrived can never be
	// emitted after finish_reason without aborting the client.
	hasFinish := bytes.Contains(payload, []byte(`"finish_reason"`))
	if !hasCalls && !hasFinish {
		return payload, false
	}
	var chunk map[string]any
	if err := json.Unmarshal(payload, &chunk); err != nil {
		return payload, false
	}
	changed := false
	held := false
	choices, _ := chunk["choices"].([]any)
	for _, c := range choices {
		choice, ok := c.(map[string]any)
		if !ok {
			continue
		}
		delta, ok := choice["delta"].(map[string]any)
		if !ok {
			continue
		}
		if fr, ok := choice["finish_reason"].(string); ok && fr != "" && fr != "length" && fr != "content_filter" {
			f.dropHeld("turn completed before the tool name arrived")
		}
		calls, ok := delta["tool_calls"].([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(calls))
		for _, raw := range calls {
			tc, ok := raw.(map[string]any)
			if !ok {
				kept = append(kept, raw)
				continue
			}
			if !isNonEmptyToolCallDelta(tc) {
				changed = true
				continue
			}
			if f.holdIfUnnamed(tc) {
				changed = true
				held = true
				continue
			}
			if merged, ok := f.mergeHeld(tc); ok {
				tc = merged
				changed = true
			}
			if f.fillID(tc) {
				changed = true
			}
			kept = append(kept, tc)
		}
		if len(kept) == 0 {
			delete(delta, "tool_calls")
		} else {
			delta["tool_calls"] = kept
		}
	}
	if !changed {
		return payload, false
	}
	if held && !chunkHasClientPayload(chunk) {
		return nil, true
	}
	out, err := json.Marshal(chunk)
	if err != nil {
		return payload, false
	}
	return out, true
}

// DiscardHeld closes the hold window without emitting anything. Call it before
// writing a terminal frame the caller synthesizes (a timeout, an [DONE]-only
// end, or an in-band error): the client must never see finish_reason while a
// name-less index is still parked, or it aborts the turn.
func (f *StreamToolCallIDFill) DiscardHeld() {
	f.held = map[int]heldToolCall{}
}

// holdIfUnnamed reports whether tc was parked. A fragment that opens an index
// with no known name is exactly the shape strict clients reject, so it waits
// for the name-bearing fragment — whether it carries an id, arguments, or both.
// Custom tool types and provider extensions are never parked: holding them
// could lose metadata a client needs, and they are not function calls.
func (f *StreamToolCallIDFill) holdIfUnnamed(tc map[string]any) bool {
	idx, hasIdx := streamToolCallIndex(tc)
	if !hasIdx {
		// Without an index the client resolves the fragment against the latest
		// opened tool, so it cannot create a nameless new index.
		return false
	}
	fn, _ := tc["function"].(map[string]any)
	if name, ok := fn["name"].(string); ok && name != "" {
		f.names[idx] = name
		return false
	}
	if f.names[idx] != "" {
		return false
	}
	if t, ok := tc["type"].(string); ok && t != "" && t != "function" {
		return false
	}
	for k := range tc {
		if k != "index" && k != "id" && k != "type" && k != "function" {
			return false
		}
	}
	h := f.held[idx]
	if fn != nil {
		for k := range fn {
			if k != "name" && k != "arguments" {
				return false
			}
		}
		if args, ok := fn["arguments"]; ok {
			a, isStr := args.(string)
			if !isStr {
				return false
			}
			h.args += a
		}
	}
	if id, ok := tc["id"].(string); ok && id != "" && h.id == "" {
		h.id = id
	}
	f.held[idx] = h
	return true
}

// mergeHeld folds the parked arguments for tc's index into the fragment that
// carries the name. Arguments keep arrival order: parked bytes precede the
// current fragment's bytes.
func (f *StreamToolCallIDFill) mergeHeld(tc map[string]any) (map[string]any, bool) {
	idx, hasIdx := streamToolCallIndex(tc)
	if !hasIdx {
		return nil, false
	}
	h, ok := f.held[idx]
	if !ok {
		return nil, false
	}
	fn, _ := tc["function"].(map[string]any)
	name, _ := fn["name"].(string)
	current, _ := fn["arguments"].(string)
	if name == "" {
		return nil, false
	}
	delete(f.held, idx)
	f.names[idx] = name
	merged := map[string]any{
		"index": idx,
		"type":  "function",
		"function": map[string]any{
			"name":      name,
			"arguments": h.args + current,
		},
	}
	if id, ok := tc["id"].(string); ok && id != "" {
		merged["id"] = id
	} else if h.id != "" {
		merged["id"] = h.id
	}
	return merged, true
}

// fillID mints an id for a fragment that opens an index without one, reusing
// a previously seen id for the same index. Reports whether tc changed.
func (f *StreamToolCallIDFill) fillID(tc map[string]any) bool {
	idx, hasIdx := streamToolCallIndex(tc)
	if id, ok := tc["id"].(string); ok && id != "" {
		if hasIdx {
			f.seen[idx] = id
		}
		return false
	}
	key := streamToolCallNoIndex
	if hasIdx {
		key = idx
	}
	id, known := f.seen[key]
	if !known {
		if hasIdx {
			id = fmt.Sprintf("call_%d_%d", idx, time.Now().UnixMilli())
		} else {
			id = fmt.Sprintf("call_%d_%d", f.next, time.Now().UnixMilli())
			f.next++
		}
		f.seen[key] = id
	}
	tc["id"] = id
	return true
}

// dropHeld discards parked fragments at the end of a turn.
func (f *StreamToolCallIDFill) dropHeld(reason string) {
	if len(f.held) == 0 {
		return
	}
	for idx, h := range f.held {
		log.Warn("sse_toolcall", "dropping tool call with no function name",
			"index", idx, "id", h.id, "args_len", len(h.args), "reason", reason)
	}
	f.held = map[int]heldToolCall{}
}

// chunkHasClientPayload reports whether a chunk still carries something the
// client must see once held or dropped tool-call fragments are removed. A
// frame that only carried the parked fragment must not be relayed as an empty
// delta; a terminal, usage, or sibling content still must.
func chunkHasClientPayload(chunk map[string]any) bool {
	if usage, ok := chunk["usage"]; ok && usage != nil {
		return true
	}
	if _, ok := chunk["error"]; ok {
		return true
	}
	choices, _ := chunk["choices"].([]any)
	for _, c := range choices {
		choice, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if reason, ok := choice["finish_reason"].(string); ok && reason != "" {
			return true
		}
		delta, _ := choice["delta"].(map[string]any)
		for key, value := range delta {
			if key == "role" {
				return true
			}
			if value == nil {
				continue
			}
			if s, ok := value.(string); ok && s == "" {
				continue
			}
			return true
		}
	}
	return false
}

func streamToolCallIndex(tc map[string]any) (int, bool) {
	switch v := tc["index"].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n, true
		}
	}
	return 0, false
}
