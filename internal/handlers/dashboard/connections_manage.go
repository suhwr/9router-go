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

// HandleExportProviderKeys answers GET /api/providers/{id}/export-keys, which
// used to return raw credentials. No request gets them any more, whatever it
// signs in with: they are read on the gateway machine only.
func (h *DashboardHandler) HandleExportProviderKeys(w http.ResponseWriter, _ *http.Request) {
	handlerutil.WriteJSONError(w, http.StatusForbidden,
		"Provider keys are not available over HTTP. On the gateway machine run: 9router-go export-keys <provider>")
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
