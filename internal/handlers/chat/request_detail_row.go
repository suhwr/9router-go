package chat

import (
	"bytes"
	json "encoding/json/v2"

	"9router/proxy/internal/db"
	"9router/proxy/internal/guardrails"
	"9router/proxy/internal/vault"
)

type requestDetailRow struct {
	ID             string `json:"id"`
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	RequestedModel string `json:"requestedModel"`
	ConnectionID   string `json:"connectionId"`
	ConnName       string `json:"connName"`
	ConnEmail      string `json:"connEmail"`
	Account        string `json:"account"`
	// APIKey is the masked connection key. It is a fixed literal-free field, so
	// the secret gate can splice it out of the bytes it reads.
	APIKey      string                `json:"apiKey"`
	Combo       string                `json:"combo"`
	Protocol    string                `json:"protocol"`
	CacheSource string                `json:"cacheSource"`
	Status      string                `json:"status"`
	Timestamp   string                `json:"timestamp"`
	StartedAt   string                `json:"startedAt"`
	EndedAt     string                `json:"endedAt"`
	Latency     requestDetailLatency  `json:"latency"`
	Tokens      requestDetailTokens   `json:"tokens"`
	Cost        float64               `json:"cost"`
	Request     requestDetailMessages `json:"request"`
	Response    requestDetailResponse `json:"response"`
	Anomalies   any                   `json:"anomalies,omitempty"`
	Attempts    any                   `json:"attempts,omitempty"`
	// Decision carries the request's recorded routing factors (issue #2709).
	// Recorded once at dispatch/log time; the explain endpoint replays them
	// verbatim and must never recompute them.
	Decision any `json:"routeDecision,omitempty"`
}

type requestDetailLatency struct {
	Ttft  int64 `json:"ttft"`
	Total int64 `json:"total"`
}

// requestDetailTokens is the row's tokens object. The five base keys are always
// present, at zero included, exactly as the map literal emitted them; the rest
// are present only when the upstream or the compressor reported them, which is
// what the map's conditional inserts gave.
//
// NOTE: json/v2's omitempty does NOT drop a zero int — it keeps the member,
// unlike encoding/json v1 — so an optional numeric key must carry omitzero. A
// struct here replaced a 5-to-11-entry map that was built and marshaled on every
// logged request: 768 B/op and 11 allocs for the pair against 576 B/op and 3
// allocs for the structs.
type requestDetailTokens struct {
	PromptTokens          int `json:"prompt_tokens"`
	CompletionTokens      int `json:"completion_tokens"`
	CachedTokens          int `json:"cached_tokens"`
	CacheCreationInTokens int `json:"cache_creation_input_tokens"`
	ReasoningTokens       int `json:"reasoning_tokens"`
	CacheCreation5mIn     int `json:"cache_creation_5m_input_tokens,omitzero"`
	CacheCreation1hIn     int `json:"cache_creation_1h_input_tokens,omitzero"`
	OriginalInputTokens   int `json:"original_input_tokens,omitzero"`
	CompressedInputTokens int `json:"compressed_input_tokens,omitzero"`
	SavedTokens           int `json:"saved_tokens,omitzero"`
	SavedPercent          int `json:"saved_percent,omitzero"`
}

type requestDetailMessages struct {
	Messages []loggedMessage `json:"messages"`
}

type loggedMessage struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	ToolCalls string `json:"tool_calls,omitempty"`
}

type requestDetailResponse struct {
	// Content is a string, or the image reference object an oversized inline
	// image compacts to — the same value the map-based row stored either way.
	Content any `json:"content"`
}

type requestDetailSecretPart struct {
	Request  requestDetailMessages `json:"request"`
	Response requestDetailResponse `json:"response"`
	Attempts any                   `json:"attempts,omitempty"`
}

type sealedRequestDetailRow struct {
	ID             string               `json:"id"`
	Provider       string               `json:"provider"`
	Model          string               `json:"model"`
	RequestedModel string               `json:"requestedModel"`
	ConnectionID   string               `json:"connectionId"`
	ConnName       string               `json:"connName"`
	ConnEmail      string               `json:"connEmail"`
	Account        string               `json:"account"`
	APIKey         string               `json:"apiKey"`
	Combo          string               `json:"combo"`
	Protocol       string               `json:"protocol"`
	CacheSource    string               `json:"cacheSource"`
	Status         string               `json:"status"`
	Timestamp      string               `json:"timestamp"`
	StartedAt      string               `json:"startedAt"`
	EndedAt        string               `json:"endedAt"`
	Latency        requestDetailLatency `json:"latency"`
	Tokens         requestDetailTokens  `json:"tokens"`
	Cost           float64              `json:"cost"`
	Anomalies      any                  `json:"anomalies,omitempty"`
	Decision       any                  `json:"routeDecision,omitempty"`
	Sealed         string               `json:"sealed"`
}

// encodeAndRedactDetailRow marshals row, redacts any pasted secrets/PII, and
// when repo has an active Vault, seals ("request", "response", "attempts") in
// a single pass into the "sealed" field — matching db.sealFields bit-for-bit
// while eliminating the full JSON decode + map[string]any + re-marshal cycle.
func encodeAndRedactDetailRow(repo *db.Repo, row *requestDetailRow) (data []byte, preSealed bool, err error) {
	if repo != nil && repo.SealingEnabled() {
		secretBytes, mErr := json.Marshal(requestDetailSecretPart{
			Request:  row.Request,
			Response: row.Response,
			Attempts: row.Attempts,
		})
		if mErr != nil {
			return nil, false, mErr
		}
		if masked, changed := redactStoredDetailBytes(secretBytes); changed {
			vault.ZeroBytes(secretBytes)
			secretBytes = masked
		}
		sealed, sErr := repo.SealDetailPayload(secretBytes)
		vault.ZeroBytes(secretBytes)
		if sErr != nil {
			return nil, false, sErr
		}
		outer := sealedRequestDetailRow{
			ID:             row.ID,
			Provider:       row.Provider,
			Model:          row.Model,
			RequestedModel: row.RequestedModel,
			ConnectionID:   row.ConnectionID,
			ConnName:       row.ConnName,
			ConnEmail:      row.ConnEmail,
			Account:        row.Account,
			APIKey:         row.APIKey,
			Combo:          row.Combo,
			Protocol:       row.Protocol,
			CacheSource:    row.CacheSource,
			Status:         row.Status,
			Timestamp:      row.Timestamp,
			StartedAt:      row.StartedAt,
			EndedAt:        row.EndedAt,
			Latency:        row.Latency,
			Tokens:         row.Tokens,
			Cost:           row.Cost,
			Anomalies:      row.Anomalies,
			Decision:       row.Decision,
			Sealed:         sealed,
		}
		out, oErr := json.Marshal(outer)
		if oErr != nil {
			return nil, false, oErr
		}
		return out, true, nil
	}
	reqData, mErr := json.Marshal(row)
	if mErr != nil {
		return nil, false, mErr
	}
	if masked, changed := redactStoredDetailBytes(reqData); changed {
		reqData = masked
	}
	return reqData, false, nil
}

var apiKeyMemberNeedle = []byte(`"apiKey":`)

func redactStoredDetailBytes(row []byte) ([]byte, bool) {
	if redacted, changed := redactStoredPIIRow(row); changed {
		return redacted, true
	}
	if !hasSecretShapeOutsideAPIKey(row) {
		return row, false
	}
	var generic map[string]any
	if err := json.Unmarshal(row, &generic); err != nil {
		return row, false
	}
	mutated, _ := storedSecretEngine.ScanJSON(generic)
	compacted := compactOversizedImages(mutated)
	out, err := json.Marshal(compacted)
	if err != nil {
		return row, false
	}
	return out, true
}

// hasSecretShapeOutsideAPIKey checks row for secret shapes while skipping the
// fixed masked "apiKey":"..." member without allocating a spliced copy of row.
func hasSecretShapeOutsideAPIKey(b []byte) bool {
	start, end, ok := findJSONStringMemberSpan(b, apiKeyMemberNeedle)
	if !ok {
		return guardrails.HasSecretShape(b)
	}
	return guardrails.HasSecretShape(b[:start]) || guardrails.HasSecretShape(b[end:])
}

func findJSONStringMemberSpan(b, needle []byte) (int, int, bool) {
	i := bytes.Index(b, needle)
	if i < 0 {
		return 0, 0, false
	}
	j := i + len(needle)
	if j >= len(b) || b[j] != '"' {
		return 0, 0, false
	}
	// The value must hold no escape: a backslash would make the first quote we
	// find the wrong one, and a mangled object is worse than no splice.
	for k := j + 1; k < len(b); k++ {
		switch b[k] {
		case '\\':
			return 0, 0, false
		case '"':
			end := k + 1
			if end < len(b) && b[end] == ',' {
				end++
			} else if i > 0 && b[i-1] == ',' {
				i--
			}
			return i, end, true
		}
	}
	return 0, 0, false
}

func stripJSONMember(b []byte, key string) []byte {
	start, end, ok := findJSONStringMemberSpan(b, []byte(`"`+key+`":`))
	if !ok {
		return b
	}
	out := make([]byte, 0, len(b)-(end-start))
	out = append(out, b[:start]...)
	return append(out, b[end:]...)
}
