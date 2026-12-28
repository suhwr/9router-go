package dashboard

import (
	json "encoding/json/v2"
	"io"
	"net/http"

	"9router/proxy/internal/config"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/vault"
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

// HandleRotateVault handles POST /api/vault/rotate.
//
// It re-wraps every stored data-encryption key under a new master key. The
// secret ciphertext is never touched — that is the whole point of envelope
// encryption — so this is cheap regardless of how many connections hold
// credentials.
//
// When one row cannot follow, its name is returned and the key stays as it was.
func (h *DashboardHandler) HandleRotateVault(w http.ResponseWriter, r *http.Request) {
	v := h.Repo.Vault()
	if v == nil || !v.Enabled() {
		handlerutil.WriteJSONError(
			w, http.StatusBadRequest,
			"Credential vault is disabled. Set ROUTER_MASTER_KEY before rotating.",
		)
		return
	}

	var req struct {
		MasterKey string `json:"masterKey"`
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer r.Body.Close()
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}

	newKey, err := vault.DecodeMasterKey(req.MasterKey)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Rotation replaces the only key that opens every credential, so a session
	// alone is not enough.
	if !h.requireStepUp(w, r) {
		return
	}
	rewrapped, failures, err := h.Repo.RotateMasterKey(r.Context(), newKey)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(failures) > 0 {
		handlerutil.WriteJSON(w, http.StatusConflict, map[string]any{
			"error":    "Some stored credentials do not open with the current key. The key was not changed.",
			"failures": failures,
		})
		return
	}
	backups, err := RewrapBackupFiles(v, config.ResolveDataDir(), newKey)
	if err != nil {
		log.Warn("vault", "some backups still need the previous master key", "error", err)
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"rewrapped": rewrapped,
		"backups":   backups,
		"failures":  []string{},
	})
}
