package chat

import (
	"9router/proxy/internal/auth"
	"9router/proxy/internal/changelogfrag"
	"9router/proxy/internal/childenv"
	json "9router/proxy/internal/fastjson"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/middleware"
	"9router/proxy/internal/updater"
	"fmt"
	"io"
	"net/http"
	"time"
)

func (h *ChatHandler) HandleHealth(w http.ResponseWriter, r *http.Request) {
	handlerutil.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *ChatHandler) HandleVersion(w http.ResponseWriter, r *http.Request) {
	// The login page polls this before anyone has signed in. A visitor gets an
	// empty answer: the exact version says which known holes to try.
	if !auth.RequestIsLocal(r) && !auth.SessionValid(r) && !auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader)) {
		handlerutil.WriteJSON(w, http.StatusOK, updater.UpdateInfo{})
		return
	}
	info := updater.GetCachedInfo()
	handlerutil.WriteJSON(w, http.StatusOK, info)
}

func (h *ChatHandler) HandleVersionStatus(w http.ResponseWriter, r *http.Request) {
	status := updater.GetStatus()
	handlerutil.WriteJSON(w, http.StatusOK, status)
}

func (h *ChatHandler) HandleChangelog(w http.ResponseWriter, r *http.Request) {
	for _, dir := range changelogDirs() {
		result := changelogfrag.Assemble(dir)
		if result.Err == nil && result.Markdown != "" {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(result.Markdown))
			return
		}
	}

	urls := []string{
		"https://raw.githubusercontent.com/suhwr/9router-go/main/CHANGELOG.md",
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, u := range urls {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			const systemProbeMaxResponse = 4 << 20 // 4MB: probe JSON
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, systemProbeMaxResponse+1))
			_ = resp.Body.Close()
			if readErr == nil && len(data) <= systemProbeMaxResponse && len(data) > 0 {
				w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(data)
				return
			}
		} else if resp != nil {
			_ = resp.Body.Close()
		}
	}

	handlerutil.WriteJSONError(w, http.StatusNotFound, "changelog not found")
}

func changelogDirs() []string {
	return []string{".", "..", "../.."}
}

func (h *ChatHandler) HandleToggleAutoUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if body.Enabled && !updater.UnattendedUpdatesAllowed() {
		handlerutil.WriteJSONError(w, http.StatusConflict,
			"This build has no release signing key, so it cannot check who made an update. Install updates yourself with '9router-go update'.")
		return
	}
	updater.SetAutoUpdate(body.Enabled)
	if h.Repo != nil {
		if err := h.Repo.SetAutoUpdate(body.Enabled); err != nil {
			log.Warn("chat", "persist auto-update setting failed", "error", err)
		}
	}

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"success":           true,
		"autoUpdateEnabled": body.Enabled,
	})
}

func (h *ChatHandler) HandleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	info, err := updater.CheckUpdate(r.Context())
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadGateway, fmt.Sprintf("check update failed: %v", err))
		return
	}
	handlerutil.WriteJSON(w, http.StatusOK, info)
}

func (h *ChatHandler) HandleTriggerUpdate(w http.ResponseWriter, r *http.Request) {
	// Replacing the program and starting the new one is work for the machine's
	// owner, not for a request.
	if childenv.Check("9router-go") != nil {
		handlerutil.WriteJSONError(w, http.StatusForbidden, "Updates are installed on the server. Run '9router-go update' there and restart the service.")
		return
	}
	info, err := updater.CheckUpdate(r.Context())
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadGateway, fmt.Sprintf("check update failed: %v", err))
		return
	}
	if !info.HasUpdate {
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
			"status":  "up_to_date",
			"message": "9router-go is already on the latest version",
			"version": info.CurrentVersion,
		})
		return
	}
	if err := updater.InstallUpdate(r.Context(), info); err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, fmt.Sprintf("self-update failed: %v", err))
		return
	}

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"status":  "updated",
		"message": "Update installed successfully. Process is restarting...",
		"version": info.LatestVersion,
	})

	// Schedule process restart shortly after HTTP response is flushed
	go func() {
		time.Sleep(1 * time.Second)
		updater.RestartSelf()
	}()
}

func (h *ChatHandler) HandleCountTokens(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		middleware.WriteBodyReadError(w, r, err)
		return
	}
	defer func() { _ = r.Body.Close() }()

	inputTokens := estimateAnthropicTokens(body)
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"input_tokens": inputTokens,
	})
}

// EstimateAnthropicTokens estimates input token count from Claude-format body.
func EstimateAnthropicTokens(body []byte) int {
	return estimateAnthropicTokens(body)
}

func estimateAnthropicTokens(body []byte) int {
	var req struct {
		System   any   `json:"system"`
		Tools    []any `json:"tools"`
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return 0
	}

	var totalChars int
	if sysStr, ok := req.System.(string); ok {
		totalChars += len(sysStr)
	} else if sysArr, ok := req.System.([]any); ok {
		for _, item := range sysArr {
			totalChars += countValueChars(item)
		}
	}

	for _, m := range req.Messages {
		totalChars += messageContentChars(m.Content)
	}

	for _, t := range req.Tools {
		totalChars += countValueChars(t)
	}

	if totalChars == 0 {
		totalChars = len(body)
	}
	return (totalChars + 3) / 4
}

// CountValueChars counts text characters in a generic JSON value.
func CountValueChars(v any) int {
	return countValueChars(v)
}

func countValueChars(v any) int {
	if v == nil {
		return 0
	}
	switch val := v.(type) {
	case string:
		return len(val)
	case []byte:
		return len(val)
	case float64:
		return len(fmt.Sprintf("%v", val))
	case bool:
		if val {
			return 4
		}
		return 5
	case []any:
		n := 0
		for _, item := range val {
			n += countValueChars(item)
		}
		return n
	case map[string]any:
		n := 0
		for k, item := range val {
			n += len(k) + countValueChars(item)
		}
		return n
	}
	return 0
}

func messageContentChars(content any) int {
	if content == nil {
		return 0
	}
	switch c := content.(type) {
	case string:
		return len(c)
	case []any:
		n := 0
		for _, block := range c {
			n += contentBlockChars(block)
		}
		return n
	}
	return countValueChars(content)
}

// MessageContentChars counts characters in a message content field.
func MessageContentChars(msg any) int {
	return messageContentChars(msg)
}

// ContentBlockChars counts characters in a single content block.
func ContentBlockChars(block any) int {
	return contentBlockChars(block)
}

func contentBlockChars(block any) int {
	if block == nil {
		return 0
	}
	m, ok := block.(map[string]any)
	if !ok {
		return countValueChars(block)
	}
	switch m["type"] {
	case "text":
		return countValueChars(m["text"])
	case "tool_use":
		return countValueChars(m["name"]) + countValueChars(m["input"])
	case "tool_result":
		return countValueChars(m["content"])
	case "thinking":
		return countValueChars(m["thinking"])
	default:
		return countValueChars(block)
	}
}
