package oauth

import (
	"net/http"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/vault"
)

// sealForForm encrypts credentials read on this machine before a form carries
// them back. Empty values stay empty. It answers the request itself when there
// is no master key, because sending them readable is not an option.
func (h *OAuthHandler) sealForForm(w http.ResponseWriter, values ...string) ([]string, bool) {
	var v *vault.Vault
	if h.Repo != nil {
		v = h.Repo.Vault()
	}
	out := make([]string, len(values))
	for i, value := range values {
		if value == "" {
			continue
		}
		sealed, err := v.SealText(vault.FormHandoffPurpose, value)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusServiceUnavailable, "importing a sign-in needs the master key: "+err.Error())
			return nil, false
		}
		out[i] = sealed
	}
	w.Header().Set("Cache-Control", "no-store")
	return out, true
}
