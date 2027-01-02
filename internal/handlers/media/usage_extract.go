package media

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"9router/proxy/internal/translator"
)

const maxMediaUsageCaptureBytes = 256 << 10 // 256 KiB cap for JSON/text response inspection

type mediaRespCaptureKey struct{}

// mediaRespCapture snoops a bounded prefix of JSON/text responses and tracks
// total written bytes for binary audio/image responses without buffering large
// binary payloads in memory.
type mediaRespCapture struct {
	mu                sync.Mutex
	contentType       string
	textBuf           bytes.Buffer
	upstreamUsageJSON []byte
	fallbackInputText string
	totalBytes        int64
	isTextLike        bool
	checked           bool
}

func (c *mediaRespCapture) recordUpstreamUsageJSON(raw []byte) {
	if c == nil || len(raw) == 0 {
		return
	}
	if len(raw) > maxMediaUsageCaptureBytes {
		raw = raw[:maxMediaUsageCaptureBytes]
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	c.mu.Lock()
	c.upstreamUsageJSON = cp
	c.mu.Unlock()
}

func (c *mediaRespCapture) setFallbackInputText(text string) {
	if c == nil || strings.TrimSpace(text) == "" {
		return
	}
	c.mu.Lock()
	c.fallbackInputText = text
	c.mu.Unlock()
}

func (c *mediaRespCapture) snapshotMeta() (contentType string, textBytes, upstreamJSON []byte, fallbackInput string, totalBytes int64) {
	if c == nil {
		return "", nil, nil, "", 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]byte, c.textBuf.Len())
	copy(out, c.textBuf.Bytes())
	if len(c.upstreamUsageJSON) > 0 {
		upstreamJSON = make([]byte, len(c.upstreamUsageJSON))
		copy(upstreamJSON, c.upstreamUsageJSON)
	}
	return c.contentType, out, upstreamJSON, c.fallbackInputText, c.totalBytes
}

func (c *mediaRespCapture) record(ct string, p []byte) {
	if len(p) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.contentType == "" && ct != "" {
		c.contentType = ct
	}
	c.totalBytes += int64(len(p))
	if !c.checked {
		c.checked = true
		lowerCT := strings.ToLower(c.contentType)
		if strings.Contains(lowerCT, "json") || strings.HasPrefix(lowerCT, "text/") {
			c.isTextLike = true
		} else if lowerCT == "" {
			trimmed := bytes.TrimSpace(p)
			if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
				c.isTextLike = true
			}
		}
	}
	if c.isTextLike && c.textBuf.Len() < maxMediaUsageCaptureBytes {
		rem := maxMediaUsageCaptureBytes - c.textBuf.Len()
		if len(p) > rem {
			c.textBuf.Write(p[:rem])
		} else {
			c.textBuf.Write(p)
		}
	}
}

func (c *mediaRespCapture) snapshot() (contentType string, textBytes []byte, totalBytes int64) {
	if c == nil {
		return "", nil, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]byte, c.textBuf.Len())
	copy(out, c.textBuf.Bytes())
	return c.contentType, out, c.totalBytes
}

type mediaCaptureResponseWriter struct {
	http.ResponseWriter
	cap *mediaRespCapture
}

func (w *mediaCaptureResponseWriter) WriteHeader(code int) {
	w.ResponseWriter.WriteHeader(code)
}

func (w *mediaCaptureResponseWriter) Write(p []byte) (int, error) {
	w.cap.record(w.Header().Get("Content-Type"), p)
	return w.ResponseWriter.Write(p)
}

func (w *mediaCaptureResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *mediaCaptureResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// wrapMediaResponseCapture attaches a response capture wrapper once per
// request so every media lane can inspect upstream JSON usage and output size
// without changing individual provider handler signatures.
func wrapMediaResponseCapture(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request) {
	if r == nil || w == nil {
		return w, r
	}
	if _, ok := r.Context().Value(mediaRespCaptureKey{}).(*mediaRespCapture); ok {
		return w, r
	}
	cap := &mediaRespCapture{}
	ctx := context.WithValue(r.Context(), mediaRespCaptureKey{}, cap)
	return &mediaCaptureResponseWriter{ResponseWriter: w, cap: cap}, r.WithContext(ctx)
}

func mediaRespCaptureFromRequest(r *http.Request) *mediaRespCapture {
	if r == nil {
		return nil
	}
	cap, _ := r.Context().Value(mediaRespCaptureKey{}).(*mediaRespCapture)
	return cap
}

func estimateMediaTextTokens(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n := (utf8.RuneCountInString(s) + 3) / 4
	if n < 1 {
		return 1
	}
	return n
}

func estimateAudioBytesTokens(n int64) int {
	if n <= 0 {
		return 0
	}
	tok := int((n + 1023) / 1024)
	if tok < 1 {
		return 1
	}
	return tok
}

func jsonIntField(m map[string]any, keys ...string) int {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case float64:
			if v > 0 {
				return int(math.Round(v))
			}
		case int:
			if v > 0 {
				return v
			}
		case int64:
			if v > 0 {
				return int(v)
			}
		}
	}
	return 0
}

func jsonFloatField(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case float64:
			if v > 0 {
				return v
			}
		case int:
			if v > 0 {
				return float64(v)
			}
		case int64:
			if v > 0 {
				return float64(v)
			}
		}
	}
	return 0
}

func collectTextValue(v any, dst *strings.Builder) {
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			if dst.Len() > 0 {
				dst.WriteByte('\n')
			}
			dst.WriteString(x)
		}
	case []any:
		for _, item := range x {
			collectTextValue(item, dst)
		}
	case map[string]any:
		for _, key := range []string{"text", "content", "markdown", "prompt", "input", "query", "snippet", "description", "title"} {
			if sub, ok := x[key]; ok {
				collectTextValue(sub, dst)
			}
		}
	}
}

func extractJSONRequestText(reqBody []byte) string {
	trimmed := bytes.TrimSpace(reqBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var doc map[string]any
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return ""
	}
	var sb strings.Builder
	for _, key := range []string{"input", "prompt", "text", "query", "documents", "urls", "url", "questions", "fields"} {
		if v, ok := doc[key]; ok {
			collectTextValue(v, &sb)
		}
	}
	return sb.String()
}

func extractMultipartRequestStats(contentType string, reqBody []byte) (promptText string, fileBytes int64) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return "", 0
	}
	mr := multipart.NewReader(bytes.NewReader(reqBody), params["boundary"])
	var sb strings.Builder
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		name := strings.ToLower(strings.TrimSpace(part.FormName()))
		if name == "prompt" || name == "text" || name == "input" {
			val, _ := io.ReadAll(io.LimitReader(part, 64<<10))
			if s := strings.TrimSpace(string(val)); s != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(s)
			}
		} else if part.FileName() != "" || name == "file" || name == "audio" || name == "image" {
			n, _ := io.Copy(io.Discard, part)
			fileBytes += n
		}
		_ = part.Close()
	}
	return sb.String(), fileBytes
}

func isAudioOutputEndpoint(endpoint string) bool {
	e := strings.ToLower(endpoint)
	return strings.Contains(e, "/audio/speech") ||
		strings.Contains(e, "/audio/music") ||
		strings.Contains(e, "/audio/sound")
}

func isSTTEndpoint(endpoint string) bool {
	e := strings.ToLower(endpoint)
	return strings.Contains(e, "/audio/transcriptions") || strings.Contains(e, "/audio/translations")
}

func isSearchOrFetchEndpoint(endpoint string) bool {
	e := strings.ToLower(endpoint)
	return e == "/v1/search" || e == "/search" || strings.Contains(e, "/web/fetch") || strings.Contains(e, "/scrape")
}

// extractMediaUsage resolves real provider-reported usage from the captured
// upstream JSON response first, and falls back to content-aware text/audio
// token estimation only for sides the provider omitted.
func extractMediaUsage(endpoint, reqContentType string, reqBody []byte, cap *mediaRespCapture) (usage *translator.OpenAIUsage, inputReported, outputReported bool) {
	out := &translator.OpenAIUsage{}
	respCT, respBytes, upstreamJSON, fallbackInputText, totalRespBytes := cap.snapshotMeta()

	var respDoc map[string]any
	parseSource := upstreamJSON
	if len(parseSource) == 0 {
		parseSource = respBytes
	}
	trimmedResp := bytes.TrimSpace(parseSource)
	if len(trimmedResp) > 0 && trimmedResp[0] == '{' {
		_ = json.Unmarshal(trimmedResp, &respDoc)
	}

	// 1. Extract real provider-reported usage (and USD cost) from upstream JSON response.
	if respDoc != nil {
		if u, ok := respDoc["usage"].(map[string]any); ok {
			out.PromptTokens = jsonIntField(u, "prompt_tokens", "input_tokens", "inputTokens", "promptTokens")
			out.CompletionTokens = jsonIntField(u, "completion_tokens", "output_tokens", "outputTokens", "completionTokens")
			if out.PromptTokens == 0 && out.CompletionTokens == 0 {
				if total := jsonIntField(u, "total_tokens", "totalTokens"); total > 0 {
					out.PromptTokens = total
				}
			}
			if c := jsonFloatField(u, "cost", "total_cost"); c > 0 {
				out.Cost = c
			}
		}
		if out.Cost == 0 {
			if c := jsonFloatField(respDoc, "cost", "total_cost"); c > 0 {
				out.Cost = c
			}
		}
		if out.PromptTokens == 0 && out.CompletionTokens == 0 {
			if um, ok := respDoc["usageMetadata"].(map[string]any); ok {
				out.PromptTokens = jsonIntField(um, "promptTokenCount")
				out.CompletionTokens = jsonIntField(um, "candidatesTokenCount")
			}
		}
		if out.PromptTokens == 0 && out.CompletionTokens == 0 {
			if meta, ok := respDoc["meta"].(map[string]any); ok {
				if billed, ok := meta["billed_units"].(map[string]any); ok {
					out.PromptTokens = jsonIntField(billed, "input_tokens", "search_units")
					out.CompletionTokens = jsonIntField(billed, "output_tokens")
				}
			}
		}
	}
	inputReported = out.PromptTokens > 0
	outputReported = out.CompletionTokens > 0

	// 2. Fallback input token estimation from text/audio content (never raw binary as text).
	if out.PromptTokens == 0 {
		if strings.Contains(strings.ToLower(reqContentType), "multipart/form-data") {
			promptText, fileBytes := extractMultipartRequestStats(reqContentType, reqBody)
			toks := estimateMediaTextTokens(promptText)
			if isSTTEndpoint(endpoint) {
				if respDoc != nil {
					if dur := jsonFloatField(respDoc, "duration"); dur > 0 {
						toks += max(1, int(math.Ceil(dur*16)))
					} else if fileBytes > 0 {
						toks += estimateAudioBytesTokens(fileBytes)
					}
				} else if fileBytes > 0 {
					toks += estimateAudioBytesTokens(fileBytes)
				}
			}
			out.PromptTokens = toks
		} else {
			out.PromptTokens = estimateMediaTextTokens(extractJSONRequestText(reqBody))
		}
		if out.PromptTokens == 0 && fallbackInputText != "" {
			out.PromptTokens = estimateMediaTextTokens(fallbackInputText)
		}
	}

	// 3. Fallback output token estimation when upstream omitted output usage.
	if out.CompletionTokens == 0 {
		switch {
		case isSTTEndpoint(endpoint):
			if respDoc != nil {
				if text, _ := respDoc["text"].(string); text != "" {
					out.CompletionTokens = estimateMediaTextTokens(text)
				}
			} else if len(trimmedResp) > 0 && strings.HasPrefix(strings.ToLower(respCT), "text/") {
				out.CompletionTokens = estimateMediaTextTokens(string(trimmedResp))
			}
		case isAudioOutputEndpoint(endpoint):
			if totalRespBytes > 0 {
				out.CompletionTokens = estimateAudioBytesTokens(totalRespBytes)
			}
		case isSearchOrFetchEndpoint(endpoint):
			if respDoc != nil {
				var sb strings.Builder
				for _, key := range []string{"results", "data", "content", "markdown", "text", "answer"} {
					if v, ok := respDoc[key]; ok {
						collectTextValue(v, &sb)
					}
				}
				out.CompletionTokens = estimateMediaTextTokens(sb.String())
			} else if len(trimmedResp) > 0 {
				out.CompletionTokens = estimateMediaTextTokens(string(trimmedResp))
			}
		}
	}

	return out, inputReported, outputReported
}
