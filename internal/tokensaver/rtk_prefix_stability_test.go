package tokensaver

import (
	json "encoding/json/v2"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// conversationWithToolResults builds an OpenAI-format body with n tool
// round-trips, each carrying a long, compressible shell output.
func conversationWithToolResults(n int) []byte {
	var npm strings.Builder
	for i := range 80 {
		fmt.Fprintf(&npm, "npm http fetch GET 200 https://registry.npmjs.org/pkg-%d 12ms (cache hit)\n", i)
	}
	msgs := []map[string]any{{"role": "user", "content": "install and test the project"}}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("call_%d", i)
		msgs = append(msgs,
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
				"id": id, "type": "function",
				"function": map[string]any{"name": "bash", "arguments": `{"command":"npm install"}`},
			}}},
			map[string]any{"role": "tool", "tool_call_id": id, "content": npm.String() + fmt.Sprintf("added %d packages", i)},
		)
	}
	body, _ := json.Marshal(map[string]any{"model": "m", "messages": msgs})
	return body
}

// TestRTKKeepsEarlierTurnsStable pins the property the upstream prompt cache
// depends on: compressing turn N+1 must leave every message turn N already
// had exactly as compressing turn N left it. A filter that treated the newest
// tool result differently (kept verbatim now, compressed next turn) would
// change the prefix every turn and make every turn a cache miss.
func TestRTKKeepsEarlierTurnsStable(t *testing.T) {
	cfg := DefaultRTKConfig()
	decode := func(body []byte) []any {
		t.Helper()
		var req struct {
			Messages []any `json:"messages"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return req.Messages
	}

	for turn := 1; turn <= 4; turn++ {
		before, changed := CompressMessagesWithConfig(conversationWithToolResults(turn), cfg)
		if !changed {
			t.Fatalf("turn %d: fixture was not compressed, the test would prove nothing", turn)
		}
		after, _ := CompressMessagesWithConfig(conversationWithToolResults(turn+1), cfg)
		prev, next := decode(before), decode(after)
		if len(next) <= len(prev) {
			t.Fatalf("turn %d: next turn has %d messages, want more than %d", turn, len(next), len(prev))
		}
		for i := range prev {
			if !reflect.DeepEqual(prev[i], next[i]) {
				t.Fatalf("turn %d: message %d changed when the conversation grew:\nbefore %v\nafter  %v", turn, i, prev[i], next[i])
			}
		}
	}
}
