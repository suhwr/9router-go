package dashboard

import (
	"errors"
	"net/http"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/vault"
)

var errFormHandoff = errors.New("the captured sign-in cannot be read; sign in again")

// writeCapturedLogin answers a browser sign-in with its credentials encrypted.
// The form sends them back unchanged to create the connection, so a session or
// cookie read on this machine is never readable in a browser elsewhere.
func (h *DashboardHandler) writeCapturedLogin(w http.ResponseWriter, credentials map[string]string, warning string) {
	noStore(w)
	out := map[string]any{"warning": warning}
	for name, value := range credentials {
		if value != "" {
			sealed, err := h.Repo.Vault().SealText(vault.FormHandoffPurpose, value)
			if err != nil {
				handlerutil.WriteJSONError(w, http.StatusServiceUnavailable, "captured sign-ins need the master key: "+err.Error())
				return
			}
			value = sealed
		}
		out[name] = value
	}
	handlerutil.WriteJSON(w, http.StatusOK, out)
}

// openFormHandoff returns fields with the values writeCapturedLogin sealed made
// readable again. Only the providers whose sign-in is read on this machine may:
// any other could be pointed at a server that would receive the credential.
func (h *DashboardHandler) openFormHandoff(provider string, value any) (any, error) {
	switch x := value.(type) {
	case string:
		if !vault.IsSealedText(x) {
			return x, nil
		}
		if provider != "gemini-web" && provider != "deepseek-web" && provider != "commandcode" {
			return nil, errFormHandoff
		}
		plain, err := h.Repo.Vault().OpenText(vault.FormHandoffPurpose, x)
		if err != nil {
			return nil, errFormHandoff
		}
		return plain, nil
	case map[string]any:
		for key, item := range x {
			opened, err := h.openFormHandoff(provider, item)
			if err != nil {
				return nil, err
			}
			x[key] = opened
		}
	}
	return value, nil
}

// openFormCredentials opens the credential fields of a connection form in place.
func (h *DashboardHandler) openFormCredentials(provider string, apiKey *string, specific map[string]any) error {
	opened, err := h.openFormHandoff(provider, *apiKey)
	if err != nil {
		return err
	}
	*apiKey, _ = opened.(string)
	_, err = h.openFormHandoff(provider, specific)
	return err
}
