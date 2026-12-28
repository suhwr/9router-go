package dashboard

import (
	"net/http"

	"9router/proxy/internal/handlerutil"
)

// HandleGetVaultStatus handles GET /api/vault/status.
//
// It reports whether sealing is active and how many connections are sealed
// versus still holding a plaintext credential, so an operator can see the
// migration state without reading the database.
func (h *DashboardHandler) HandleGetVaultStatus(w http.ResponseWriter, r *http.Request) {
	v := h.Repo.Vault()
	sealed, plaintext, err := h.Repo.VaultCounts(r.Context())
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled":        v != nil && v.Enabled(),
		"sealedCount":    sealed,
		"plaintextCount": plaintext,
		"keyInFile":      v.KeyInFile(),
	})
}
