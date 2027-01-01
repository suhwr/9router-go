package media

import (
	json "encoding/json/v2"
	"io"
	"net/http"
	"strings"

	"9router/proxy/internal/handlerutil"
)

// HandleModerations forwards /v1/moderations requests through the shared media
// funnel so API-key model policy, input caps, connection selection, SSRF guards
// and usage accounting apply exactly as they do for every other media lane.
func (h *MediaHandler) HandleModerations(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(handlerutil.WithServiceKind(r.Context(), "moderation"))
	body, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	defer func() { _ = r.Body.Close() }()

	var reqBody struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &reqBody); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	reqBody.Model = strings.TrimSpace(reqBody.Model)
	if reqBody.Model == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing model")
		return
	}
	h.forwardMediaRequest(w, r, body, reqBody.Model, "/v1/moderations")
}
