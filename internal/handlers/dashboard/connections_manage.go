package dashboard

import (
	json "encoding/json/v2"
	"io"
	"net/http"
	"strings"

	"9router/proxy/internal/connlimit"
	"9router/proxy/internal/handlerutil"
)

func (h *DashboardHandler) HandleReorderConnection(w http.ResponseWriter, r *http.Request) {
	id := getURLParam(r, "id")
	if id == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing connection id")
		return
	}

	raw, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	var body struct {
		Direction string `json:"direction"`
		TargetID  string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	// The status-tab chevrons name the visible neighbour explicitly: the pool's
	// own next row can be a hidden error/banned row the tab does not show
	// (#2905). A request with targetId swaps exactly those two rows; the
	// direction form stays as the fallback for callers that predate it.
	if targetID := strings.TrimSpace(body.TargetID); targetID != "" {
		conn, err := h.Repo.GetProviderConnectionByID(id)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if conn == nil {
			handlerutil.WriteJSONError(w, http.StatusNotFound, "connection not found")
			return
		}
		target, err := h.Repo.GetProviderConnectionByID(targetID)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if target == nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "target connection not found")
			return
		}
		if target.Provider != conn.Provider {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "target connection belongs to another provider")
			return
		}
		if err := h.Repo.ReorderProviderConnectionsBetween(conn.Provider, id, targetID); err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		conns, err := h.Repo.GetProviderConnections(conn.Provider, false)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		safe := make([]map[string]any, 0, len(conns))
		for _, c := range conns {
			safe = append(safe, sanitizeProviderConnection(c))
		}
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "id": id, "connections": safe})
		return
	}

	direction := 0
	switch strings.ToLower(strings.TrimSpace(body.Direction)) {
	case "up":
		direction = -1
	case "down":
		direction = 1
	default:
		handlerutil.WriteJSONError(w, http.StatusBadRequest, `direction must be "up" or "down"`)
		return
	}

	conn, err := h.Repo.GetProviderConnectionByID(id)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if conn == nil {
		handlerutil.WriteJSONError(w, http.StatusNotFound, "connection not found")
		return
	}

	if err := h.Repo.ReorderProviderConnections(conn.Provider, id, direction); err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	conns, err := h.Repo.GetProviderConnections(conn.Provider, false)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	safe := make([]map[string]any, 0, len(conns))
	for _, c := range conns {
		safe = append(safe, sanitizeProviderConnection(c))
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "id": id, "connections": safe})
}

func mergeMapField(target map[string]any, key string, source map[string]any) {
	existing, _ := target[key].(map[string]any)
	if existing == nil {
		existing = make(map[string]any)
	}
	for k, v := range source {
		existing[k] = v
	}
	target[key] = existing
}

// HandleExportProviderKeys handles GET /api/providers/{id}/export-keys.
// Returns all stored connections for a given provider with unmasked raw credentials.
// Matches upstream decolua/9router#4889 exportProviderKeys contract.
//
// The whole payload is raw provider credentials, so it takes the CLI token,
// which can only be derived from files on this machine. A browser session is not
// enough: one stolen cookie would hand over every upstream account.
func (h *DashboardHandler) HandleExportProviderKeys(w http.ResponseWriter, r *http.Request) {
	if !trustedRequest(r) {
		handlerutil.WriteJSONError(w, http.StatusForbidden,
			"Raw provider keys can only be exported on the gateway machine: 9router-go export-keys <provider>")
		return
	}

	providerID := getURLParam(r, "id")
	if providerID == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Provider ID required")
		return
	}

	conns, err := h.Repo.GetProviderConnections(providerID, false)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	type exportedKey struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		AuthType string `json:"authType"`
		Key      string `json:"key"`
	}

	exported := make([]exportedKey, 0, len(conns))
	for _, c := range conns {
		if c == nil {
			continue
		}
		var data map[string]any
		if c.Data != "" {
			_ = json.Unmarshal([]byte(c.Data), &data)
		}
		key := ""
		if data != nil {
			if k, ok := data["apiKey"].(string); ok && k != "" {
				key = k
			} else if tok, ok := data["accessToken"].(string); ok && tok != "" {
				key = tok
			}
		}

		name := ""
		if c.Name != nil && *c.Name != "" {
			name = *c.Name
		} else if c.Email != nil && *c.Email != "" {
			name = *c.Email
		} else {
			name = c.ID
		}

		exported = append(exported, exportedKey{
			ID:       c.ID,
			Name:     name,
			AuthType: c.AuthType,
			Key:      key,
		})
	}

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"connections": exported,
	})
}

func (h *DashboardHandler) HandleDeleteConnection(w http.ResponseWriter, r *http.Request) {
	id := getURLParam(r, "id")
	if id == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing connection id")
		return
	}

	provider, remaining, err := h.Repo.DeleteProviderConnectionWithCount(r.Context(), id)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	connlimit.Close(id) // release breaker/backoff state so nothing leaks
	liveModelsCatalog.invalidate(id)
	if provider != "" && remaining == 0 {
		h.pruneDeletedProviderFromCombosBestEffort(r.Context(), provider)
	}

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "id": id})
}
