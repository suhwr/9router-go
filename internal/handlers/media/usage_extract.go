package media

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json/jsontext"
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
	contentEncoding   string
	textBuf           bytes.Buffer
	upstreamUsageJSON []byte
	fallbackInputText string
	totalBytes        int64
	isTextLike        bool
	checked           bool
}

// compactUpstreamUsageJSON extracts only billing/usage fields from an upstream
// JSON payload so multi-MB base64 image/audio bodies never truncate trailing
// usage or usageMetadata blocks at maxMediaUsageCaptureBytes.
func compactUpstreamUsageJSON(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '{' {
		var meta struct {
			Usage         jsontext.Value `json:"usage"`
			UsageMetadata jsontext.Value `json:"usageMetadata"`
			Meta          jsontext.Value `json:"meta"`
			Cost          float64        `json:"cost"`
			TotalCost     float64        `json:"total_cost"`
		}
		if err := json.Unmarshal(trimmed, &meta); err == nil {
			out := make(map[string]any, 5)
			if len(bytes.TrimSpace(meta.Usage)) > 0 {
				out["usage"] = meta.Usage
			}
			if len(bytes.TrimSpace(meta.UsageMetadata)) > 0 {
				out["usageMetadata"] = meta.UsageMetadata
			}
			if len(bytes.TrimSpace(meta.Meta)) > 0 {
				out["meta"] = meta.Meta
			}
			if meta.Cost > 0 {
				out["cost"] = meta.Cost
			}
			if meta.TotalCost > 0 {
				out["total_cost"] = meta.TotalCost
			}
			if len(out) > 0 {
				if encoded, err := json.Marshal(out); err == nil {
					return encoded
				}
			}
		}
	}
	if len(raw) > maxMediaUsageCaptureBytes {
		raw = raw[:maxMediaUsageCaptureBytes]
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp
}

func (c *mediaRespCapture) recordUpstreamUsageJSON(raw []byte) {
	if c == nil || len(raw) == 0 {
		return
	}
	compact := compactUpstreamUsageJSON(raw)
	if len(compact) == 0 {
		return
	}
	c.mu.Lock()
	c.upstreamUsageJSON = compact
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

func decodeCapturedBody(contentEncoding string, raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	enc := strings.ToLower(contentEncoding)
	switch {
	case strings.Contains(enc, "gzip") || (len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b):
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return raw
		}
		defer func() { _ = gr.Close() }()
		decoded, _ := io.ReadAll(io.LimitReader(gr, maxMediaUsageCaptureBytes))
		if len(decoded) > 0 {
			return decoded
		}
	case strings.Contains(enc, "deflate"):
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return raw
		}
		defer func() { _ = zr.Close() }()
		decoded, _ := io.ReadAll(io.LimitReader(zr, maxMediaUsageCaptureBytes))
		if len(decoded) > 0 {
			return decoded
		}
	}
	return raw
}

func (c *mediaRespCapture) snapshotMeta() (contentType string, textBytes, upstreamJSON []byte, fallbackInput string, totalBytes int64) {
	if c == nil {
		return "", nil, nil, "", 0
	}
	c.mu.Lock()
	out := make([]byte, c.textBuf.Len())
	copy(out, c.textBuf.Bytes())
	if len(c.upstreamUsageJSON) > 0 {
		upstreamJSON = make([]byte, len(c.upstreamUsageJSON))
		copy(upstreamJSON, c.upstreamUsageJSON)
	}
	ct := c.contentType
	ce := c.contentEncoding
	fallbackInput = c.fallbackInputText
	totalBytes = c.totalBytes
	c.mu.Unlock()
	out = decodeCapturedBody(ce, out)
	return ct, out, upstreamJSON, fallbackInput, totalBytes
}

func isBinaryMediaContentType(lowerCT string) bool {
	return strings.HasPrefix(lowerCT, "audio/") ||
		strings.HasPrefix(lowerCT, "image/") ||
		strings.HasPrefix(lowerCT, "video/") ||
		strings.HasPrefix(lowerCT, "application/octet-stream")
}

func (c *mediaRespCapture) record(ct, ce string, p []byte) {
	if len(p) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.contentType == "" && ct != "" {
		c.contentType = ct
	}
	if c.contentEncoding == "" && ce != "" {
		c.contentEncoding = ce
	}
	c.totalBytes += int64(len(p))
	if !c.checked {
		c.checked = true
		lowerCT := strings.ToLower(c.contentType)
		lowerCE := strings.ToLower(c.contentEncoding)
		isGzipMagic := len(p) >= 2 && p[0] == 0x1f && p[1] == 0x8b
		isCompressed := strings.Contains(lowerCE, "gzip") || strings.Contains(lowerCE, "deflate") || isGzipMagic
		switch {
		case isBinaryMediaContentType(lowerCT):
			c.isTextLike = false
		case strings.Contains(lowerCT, "json"),
			strings.HasPrefix(lowerCT, "text/"),
			strings.Contains(lowerCT, "application/x-subrip"),
			strings.Contains(lowerCT, "text/vtt"),
			isCompressed:
			c.isTextLike = true
		case lowerCT == "":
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
	out := make([]byte, c.textBuf.Len())
	copy(out, c.textBuf.Bytes())
	ct := c.contentType
	ce := c.contentEncoding
	totalBytes = c.totalBytes
	c.mu.Unlock()
	out = decodeCapturedBody(ce, out)
	return ct, out, totalBytes
}

type mediaCaptureResponseWriter struct {
	http.ResponseWriter
	cap *mediaRespCapture
}

func (w *mediaCaptureResponseWriter) WriteHeader(code int) {
	w.ResponseWriter.WriteHeader(code)
}

func (w *mediaCaptureResponseWriter) Write(p []byte) (int, error) {
	w.cap.record(w.Header().Get("Content-Type"), w.Header().Get("Content-Encoding"), p)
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

func dataURIDecodedLen(s string) int64 {
	if idx := strings.IndexByte(s, ','); idx >= 0 {
		s = s[idx+1:]
	}
	return base64DecodedLen([]byte(strings.TrimSpace(s)))
}

func estimateImageRefTokens(ref, detail string) int {
	d := strings.ToLower(strings.TrimSpace(detail))
	if d == "low" {
		return 85
	}
	trimmed := strings.TrimSpace(ref)
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		rawBytes := dataURIDecodedLen(trimmed)
		tok := 85 + int(rawBytes/4096)*85
		if tok < 85 {
			return 85
		}
		if tok > 1105 {
			return 1105
		}
		return tok
	}
	if d == "high" {
		return 255
	}
	return 85
}

func collectImageFieldTokens(v any, extraTokens *int) {
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			*extraTokens += estimateImageRefTokens(x, "")
		}
	case []any:
		for _, item := range x {
			collectImageFieldTokens(item, extraTokens)
		}
	case map[string]any:
		detail, _ := x["detail"].(string)
		ref := ""
		switch inner := x["image_url"].(type) {
		case string:
			ref = inner
		case map[string]any:
			if u, _ := inner["url"].(string); u != "" {
				ref = u
			}
			if d, _ := inner["detail"].(string); d != "" && detail == "" {
				detail = d
			}
		}
		if ref == "" {
			for _, k := range []string{"url", "image", "data", "b64_json"} {
				if s, _ := x[k].(string); strings.TrimSpace(s) != "" {
					ref = s
					break
				}
			}
		}
		if ref != "" {
			*extraTokens += estimateImageRefTokens(ref, detail)
		}
	}
}

func collectAudioVideoFieldTokens(v any, extraTokens *int) {
	switch x := v.(type) {
	case string:
		trimmed := strings.TrimSpace(x)
		if trimmed == "" {
			return
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
			*extraTokens += estimateAudioBytesTokens(dataURIDecodedLen(trimmed))
		} else {
			*extraTokens += 85
		}
	case []any:
		for _, item := range x {
			collectAudioVideoFieldTokens(item, extraTokens)
		}
	case map[string]any:
		if data, _ := x["data"].(string); strings.TrimSpace(data) != "" {
			*extraTokens += estimateAudioBytesTokens(dataURIDecodedLen(data))
			return
		}
		for _, k := range []string{"input_audio", "audio", "audio_url", "video", "video_url"} {
			if sub, ok := x[k]; ok {
				collectAudioVideoFieldTokens(sub, extraTokens)
				return
			}
		}
		if u, _ := x["url"].(string); strings.TrimSpace(u) != "" {
			collectAudioVideoFieldTokens(u, extraTokens)
			return
		}
		*extraTokens += 85
	}
}

func isAllJSONNumbers(items []any) bool {
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		switch item.(type) {
		case float64, int, int64:
		default:
			return false
		}
	}
	return true
}

func collectJSONInputStats(v any, textDst *strings.Builder, extraTokens *int) {
	switch x := v.(type) {
	case string:
		trimmed := strings.TrimSpace(x)
		if trimmed == "" {
			return
		}
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "data:image/"):
			*extraTokens += estimateImageRefTokens(trimmed, "")
		case strings.HasPrefix(lower, "data:audio/"), strings.HasPrefix(lower, "data:video/"):
			*extraTokens += estimateAudioBytesTokens(dataURIDecodedLen(trimmed))
		default:
			if textDst.Len() > 0 {
				textDst.WriteByte('\n')
			}
			textDst.WriteString(x)
		}
	case []any:
		if isAllJSONNumbers(x) {
			*extraTokens += len(x)
			return
		}
		for _, item := range x {
			collectJSONInputStats(item, textDst, extraTokens)
		}
	case map[string]any:
		partType, _ := x["type"].(string)
		switch strings.ToLower(strings.TrimSpace(partType)) {
		case "image_url", "input_image", "image":
			collectImageFieldTokens(x, extraTokens)
			return
		case "input_audio", "audio", "audio_url", "video", "video_url", "input_video":
			collectAudioVideoFieldTokens(x, extraTokens)
			return
		}
		for _, key := range []string{"image_url", "image", "images", "input_image", "input_reference"} {
			if sub, ok := x[key]; ok {
				collectImageFieldTokens(sub, extraTokens)
			}
		}
		for _, key := range []string{"audio_url", "audio", "input_audio", "video_url", "video", "input_video"} {
			if sub, ok := x[key]; ok {
				collectAudioVideoFieldTokens(sub, extraTokens)
			}
		}
		for _, key := range []string{"text", "content", "markdown", "prompt", "input", "query", "snippet", "description", "title", "messages"} {
			if sub, ok := x[key]; ok {
				collectJSONInputStats(sub, textDst, extraTokens)
			}
		}
	}
}

func extractJSONRequestTokens(reqBody []byte) int {
	trimmed := bytes.TrimSpace(reqBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0
	}
	var doc map[string]any
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return 0
	}
	var sb strings.Builder
	extraTokens := 0
	for _, key := range []string{"input", "prompt", "text", "query", "documents", "urls", "url", "questions", "fields", "messages"} {
		if v, ok := doc[key]; ok {
			collectJSONInputStats(v, &sb, &extraTokens)
		}
	}
	for _, key := range []string{"image", "images", "image_url", "input_reference"} {
		if v, ok := doc[key]; ok {
			collectImageFieldTokens(v, &extraTokens)
		}
	}
	for _, key := range []string{"audio", "video"} {
		if v, ok := doc[key]; ok {
			collectAudioVideoFieldTokens(v, &extraTokens)
		}
	}
	return estimateMediaTextTokens(sb.String()) + extraTokens
}

func extractMultipartRequestStats(endpoint, contentType string, reqBody []byte) (promptText string, audioBytes int64, imageParts int, imageBytes int64) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return "", 0, 0, 0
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
		} else if part.FileName() != "" || name == "file" || name == "audio" || name == "image" || name == "mask" {
			n, _ := io.Copy(io.Discard, part)
			if partIsAudioVideo(part) || isSTTEndpoint(endpoint) {
				audioBytes += n
			} else {
				imageParts++
				imageBytes += n
			}
		}
		_ = part.Close()
	}
	return sb.String(), audioBytes, imageParts, imageBytes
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

func isModerationEndpoint(endpoint string) bool {
	return strings.Contains(strings.ToLower(endpoint), "/moderations")
}

func isVideoUsageEndpoint(endpoint string) bool {
	return strings.Contains(strings.ToLower(endpoint), "/videos")
}

func isRerankUsageEndpoint(endpoint string) bool {
	return strings.Contains(strings.ToLower(endpoint), "/rerank")
}

func isSearchOrFetchEndpoint(endpoint string) bool {
	e := strings.ToLower(endpoint)
	return e == "/v1/search" || e == "/search" || strings.Contains(e, "/web/fetch") || strings.Contains(e, "/scrape")
}

func isTextTranscriptContentType(ct string) bool {
	lower := strings.ToLower(ct)
	return strings.HasPrefix(lower, "text/") ||
		strings.Contains(lower, "application/x-subrip") ||
		strings.Contains(lower, "text/vtt")
}

func countGeneratedImages(respDoc map[string]any, trimmedResp []byte, respCT string, totalRespBytes int64) int {
	if respDoc != nil {
		if arr, ok := respDoc["data"].([]any); ok && len(arr) > 0 {
			return len(arr)
		}
		if arr, ok := respDoc["images"].([]any); ok && len(arr) > 0 {
			return len(arr)
		}
	}
	if strings.HasPrefix(strings.ToLower(respCT), "image/") && totalRespBytes > 0 {
		return 1
	}
	if len(trimmedResp) > 0 && (bytes.Contains(trimmedResp, []byte(`"b64_json"`)) || bytes.Contains(trimmedResp, []byte(`"url"`))) {
		return 1
	}
	return 0
}

func countGeneratedVideos(respDoc map[string]any, respCT string, totalRespBytes int64) int {
	if respDoc != nil {
		if arr, ok := respDoc["data"].([]any); ok && len(arr) > 0 {
			return len(arr)
		}
		if arr, ok := respDoc["videos"].([]any); ok && len(arr) > 0 {
			return len(arr)
		}
		if u, _ := respDoc["url"].(string); strings.TrimSpace(u) != "" {
			return 1
		}
	}
	if strings.HasPrefix(strings.ToLower(respCT), "video/") && totalRespBytes > 0 {
		return 1
	}
	return 0
}

// extractMediaUsage resolves real provider-reported usage from the captured
// upstream JSON response first, and falls back to content-aware text/audio/image
// token estimation only for sides the provider omitted.
func extractMediaUsage(endpoint, reqContentType string, reqBody []byte, cap *mediaRespCapture) (usage *translator.OpenAIUsage, inputReported, outputReported bool) {
	out := &translator.OpenAIUsage{}
	respCT, respBytes, upstreamJSON, fallbackInputText, totalRespBytes := cap.snapshotMeta()

	var respDoc map[string]any
	parseSource := upstreamJSON
	if len(parseSource) == 0 {
		parseSource = respBytes
	}
	trimmedResp := bytes.TrimSpace(respBytes)
	trimmedParse := bytes.TrimSpace(parseSource)
	if len(trimmedParse) > 0 && trimmedParse[0] == '{' {
		_ = json.Unmarshal(trimmedParse, &respDoc)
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

	// 2. Fallback input token estimation from text/audio/image content (never raw binary as text).
	if out.PromptTokens == 0 {
		if strings.Contains(strings.ToLower(reqContentType), "multipart/form-data") {
			promptText, audioBytes, imageParts, imageBytes := extractMultipartRequestStats(endpoint, reqContentType, reqBody)
			toks := estimateMediaTextTokens(promptText)
			if isSTTEndpoint(endpoint) {
				if respDoc != nil {
					if dur := jsonFloatField(respDoc, "duration"); dur > 0 {
						toks += max(1, int(math.Ceil(dur*16)))
					} else if audioBytes > 0 {
						toks += estimateAudioBytesTokens(audioBytes)
					}
				} else if audioBytes > 0 {
					toks += estimateAudioBytesTokens(audioBytes)
				}
			} else {
				if audioBytes > 0 {
					toks += estimateAudioBytesTokens(audioBytes)
				}
				if imageParts > 0 {
					imgTok := imageParts*85 + int(imageBytes/4096)*85
					toks += max(imageParts*85, min(imageParts*1105, imgTok))
				}
			}
			out.PromptTokens = toks
		} else {
			out.PromptTokens = extractJSONRequestTokens(reqBody)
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
			} else if len(trimmedResp) > 0 && isTextTranscriptContentType(respCT) {
				out.CompletionTokens = estimateMediaTextTokens(string(trimmedResp))
			}
		case isAudioOutputEndpoint(endpoint):
			if totalRespBytes > 0 {
				out.CompletionTokens = estimateAudioBytesTokens(totalRespBytes)
			}
		case isModerationEndpoint(endpoint):
			if len(trimmedResp) > 0 {
				out.CompletionTokens = estimateMediaTextTokens(string(trimmedResp))
			}
		case isImageEndpoint(endpoint):
			if n := countGeneratedImages(respDoc, trimmedResp, respCT, totalRespBytes); n > 0 {
				out.CompletionTokens = n * 1024
			}
		case isVideoUsageEndpoint(endpoint):
			if n := countGeneratedVideos(respDoc, respCT, totalRespBytes); n > 0 {
				out.CompletionTokens = n * 1024
			} else if len(trimmedResp) > 0 {
				out.CompletionTokens = estimateMediaTextTokens(string(trimmedResp))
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
		case isRerankUsageEndpoint(endpoint):
			if !inputReported && len(trimmedResp) > 0 {
				out.CompletionTokens = estimateMediaTextTokens(string(trimmedResp))
			}
		}
	}

	return out, inputReported, outputReported
}
