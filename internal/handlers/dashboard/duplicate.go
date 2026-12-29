package dashboard

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/models"
	"9router/proxy/internal/providers"
)

// ConnectionIdentity is the stable identity a provider can be matched on.
// Empty means "this provider has no stable identity; do not deduplicate".
type ConnectionIdentity struct {
	// Kind names the extraction rule that produced the value, so a mismatch
	// between two rows is visible in logs and tests.
	Kind string
	// Value is the comparable identity string.
	Value string
}

// IdentityOf extracts the stable identity of a connection from its stored
// credential. Returns an empty identity for providers that have none.
func IdentityOf(provider string, data map[string]any) ConnectionIdentity {
	if data == nil {
		return ConnectionIdentity{}
	}
	canonical := providers.ResolveAlias(provider)

	switch canonical {
	case "github":
		// GitHub's numeric user id is immutable; the login and email can both
		// change. Prefer the id, fall back to the login, then the email.
		if psd, ok := data["providerSpecificData"].(map[string]any); ok {
			if id, ok := psd["githubUserId"].(string); ok && strings.TrimSpace(id) != "" {
				return ConnectionIdentity{Kind: "githubUserId", Value: strings.TrimSpace(id)}
			}
			if login, ok := psd["githubLogin"].(string); ok && strings.TrimSpace(login) != "" {
				return ConnectionIdentity{Kind: "githubLogin", Value: strings.TrimSpace(login)}
			}
			if email, ok := psd["githubEmail"].(string); ok && strings.TrimSpace(email) != "" {
				return ConnectionIdentity{Kind: "githubEmail", Value: strings.TrimSpace(email)}
			}
		}

	case "antigravity":
		// Antigravity keys off the Google account email.
		if email, ok := data["email"].(string); ok && strings.TrimSpace(email) != "" {
			return ConnectionIdentity{Kind: "googleEmail", Value: strings.TrimSpace(email)}
		}
		if psd, ok := data["providerSpecificData"].(map[string]any); ok {
			if email, ok := psd["email"].(string); ok && strings.TrimSpace(email) != "" {
				return ConnectionIdentity{Kind: "googleEmail", Value: strings.TrimSpace(email)}
			}
		}

	case "codebuddy-cn", "codebuddy-intl", "codebuddy":
		// CodeBuddy and Antigravity-style JWTs key off the `sub` claim.
		if sub := jwtSubject(accessTokenOf(data)); sub != "" {
			return ConnectionIdentity{Kind: "jwtSubject", Value: sub}
		}
		if email, ok := data["email"].(string); ok && strings.TrimSpace(email) != "" {
			return ConnectionIdentity{Kind: "email", Value: strings.TrimSpace(email)}
		}
	}

	// A JWT access token with a `sub` claim is a usable identity for any
	// provider that issues one, which covers the OAuth flows that were
	// actually producing duplicates.
	if sub := jwtSubject(accessTokenOf(data)); sub != "" {
		return ConnectionIdentity{Kind: "jwtSubject", Value: sub}
	}
	return ConnectionIdentity{}
}

func accessTokenOf(data map[string]any) string {
	if t, ok := data["accessToken"].(string); ok && strings.TrimSpace(t) != "" {
		return t
	}
	if t, ok := data["apiKey"].(string); ok && strings.TrimSpace(t) != "" {
		return t
	}
	if t, ok := data["authToken"].(string); ok && strings.TrimSpace(t) != "" {
		return t
	}
	return ""
}

// jwtSubject decodes the `sub` claim of a JWT without verifying the signature.
// The signature is the provider's business; this is a local identity check
// against a token we already stored and already send upstream.
func jwtSubject(token string) string {
	if !strings.HasPrefix(token, "eyJ") {
		return ""
	}
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		// Some encoders pad; try the standard alphabet before giving up.
		payload, err = base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			return ""
		}
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return strings.TrimSpace(claims.Sub)
}

// SameIdentity reports whether two connections belong to the same account.
// Both must have a non-empty identity of the same kind and value.
func SameIdentity(a, b ConnectionIdentity) bool {
	if a.Kind == "" || b.Kind == "" {
		return false
	}
	return a.Kind == b.Kind && a.Value == b.Value
}

func (h *DashboardHandler) findDuplicateConnection(provider string, dataMap map[string]any) (*models.ProviderConnection, map[string]any) {
	incoming := IdentityOf(provider, dataMap)
	if incoming.Kind == "" {
		return nil, nil
	}
	conns, err := h.Repo.GetProviderConnections("", false)
	if err != nil {
		return nil, nil
	}
	for _, c := range conns {
		if c == nil || c.ID == "" {
			continue
		}
		// Only compare within the same provider: two providers may legitimately
		// hold the same Google account, and they are not duplicates of each
		// other.
		if providers.ResolveAlias(c.Provider) != providers.ResolveAlias(provider) {
			continue
		}
		var existing map[string]any
		if strings.TrimSpace(c.Data) == "" {
			continue
		}
		if err := json.Unmarshal([]byte(c.Data), &existing); err != nil {
			continue
		}
		if SameIdentity(incoming, IdentityOf(c.Provider, existing)) {
			return c, existing
		}
	}
	return nil, nil
}

func apiKeyFingerprint(raw string) []byte {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(trimmed))
	return sum[:]
}

// findDuplicateAPIKeyConnection checks whether another connection belonging to
// the same canonical provider already holds the same API key (trimmed,
// compared via SHA-256 + constant-time equality). Connections of other
// providers or custom compatible nodes are never compared against each other.
func (h *DashboardHandler) findDuplicateAPIKeyConnection(provider, excludeID, apiKey string) (*models.ProviderConnection, map[string]any) {
	target := apiKeyFingerprint(apiKey)
	if len(target) == 0 || h == nil || h.Repo == nil {
		return nil, nil
	}
	wantProvider := providers.ResolveAlias(provider)
	conns, err := h.Repo.GetProviderConnections("", false)
	if err != nil {
		return nil, nil
	}
	for _, c := range conns {
		if c == nil || c.ID == "" || c.ID == excludeID {
			continue
		}
		if providers.ResolveAlias(c.Provider) != wantProvider {
			continue
		}
		if strings.TrimSpace(c.Data) == "" {
			continue
		}
		var existing map[string]any
		if err := json.Unmarshal([]byte(c.Data), &existing); err != nil {
			continue
		}
		existingKey, _ := existing["apiKey"].(string)
		existingFP := apiKeyFingerprint(existingKey)
		if len(existingFP) == 0 {
			continue
		}
		if subtle.ConstantTimeCompare(target, existingFP) == 1 {
			return c, existing
		}
	}
	return nil, nil
}

func writeDuplicateAPIKeyConflict(w http.ResponseWriter, provider string, dup *models.ProviderConnection) {
	existingName := connectionDisplayName(dup)
	handlerutil.WriteJSON(w, http.StatusConflict, map[string]any{
		"error":        `This API key is already connected to "` + existingName + `" for provider "` + provider + `".`,
		"code":         "API_KEY_DUPLICATE",
		"existingId":   dup.ID,
		"existingName": existingName,
		"duplicate": map[string]any{
			"existingId":   dup.ID,
			"existingName": existingName,
			"identityKind": "apiKey",
		},
	})
}

func connectionDisplayName(c *models.ProviderConnection) string {
	if c == nil {
		return ""
	}
	if c.Name != nil && strings.TrimSpace(*c.Name) != "" {
		return *c.Name
	}
	if c.Email != nil && strings.TrimSpace(*c.Email) != "" {
		return *c.Email
	}
	return c.Provider
}
