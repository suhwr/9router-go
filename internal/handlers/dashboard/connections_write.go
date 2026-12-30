package dashboard

import (
	json "encoding/json/v2"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"9router/proxy/internal/browsercookies"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/models"
	"9router/proxy/internal/providers"
	"9router/proxy/internal/proxy"
)

// createConnectionRequest is the POST /api/connections body. Beyond the legacy
// id/provider/authType/name/apiKey/data fields it accepts what the dashboard
// add-key modal sends, mirroring upstream POST /api/providers: priority,
// providerSpecificData, testStatus and proxyPoolId.
type createConnectionRequest struct {
	ID           string `json:"id"`
	Provider     string `json:"provider"`
	AuthType     string `json:"authType"`
	Name         string `json:"name"`
	DisplayName  string `json:"displayName"`
	APIKey       string `json:"apiKey"`
	TestStatus   string `json:"testStatus"`
	ProxyPoolID  string `json:"proxyPoolId"`
	Priority     *int   `json:"priority"`
	DefaultModel string `json:"defaultModel"`
	// IgnoreRateLimit carries the operator's legacy bypass flag straight into
	// the data blob, mirroring what PUT /api/connections/{id} accepts.
	IgnoreRateLimit bool `json:"ignoreRateLimit"`
	// RateLimitMode selects account/model/off cooldown scope; empty uses the
	// provider default (requesty: model, others: account).
	RateLimitMode           string         `json:"rateLimitMode"`
	RateLimitMaxCooldownSec int            `json:"rateLimitMaxCooldownSec"`
	ProviderSpecificData    map[string]any `json:"providerSpecificData"`
	Data                    any            `json:"data"`
	// AllowOverwrite (or its legacy `overwrite` spelling) states that a
	// name collision is intended. A request carrying an id is already an
	// explicit edit and never needs the flag.
	AllowOverwrite bool `json:"allowOverwrite"`
	Overwrite      bool `json:"overwrite"`
	// Replace states that a duplicate-account collision is intended: the
	// existing connection is refreshed in place instead of a second row being
	// inserted for the same account.
	Replace                bool `json:"replace"`
	AllowPrivateNetworking bool `json:"allowPrivateNetworking"`
}

func isCompatibleNodeProviderID(providerID string) bool {
	return strings.HasPrefix(providerID, "openai-compatible-") ||
		strings.HasPrefix(providerID, "anthropic-compatible-") ||
		strings.HasPrefix(providerID, "custom-embedding-")
}

func (h *DashboardHandler) HandleCreateConnection(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer func() { _ = r.Body.Close() }()

	var req createConnectionRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}

	if req.Provider == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing provider")
		return
	}
	var rateLimitMode providers.RateLimitMode
	if strings.TrimSpace(req.RateLimitMode) != "" {
		mode, ok := providers.ParseRateLimitMode(req.RateLimitMode)
		if !ok {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "rateLimitMode must be account, model, or off")
			return
		}
		rateLimitMode = mode
	}
	if req.RateLimitMaxCooldownSec != 0 &&
		(req.RateLimitMaxCooldownSec < providers.MinRateLimitCooldownSec || req.RateLimitMaxCooldownSec > providers.MaxRateLimitCooldownSec) {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "rateLimitMaxCooldownSec must be between 5 and 3600")
		return
	}
	// An id in the body means the caller is editing a known connection; its
	// absence is what makes this a create, and a create must not quietly
	// replace an existing one.
	explicitID := req.ID != ""
	if !explicitID {
		req.ID = uuid.New().String()
	}
	if req.AuthType == "" {
		req.AuthType = "apikey"
	}
	name := req.Name
	if name == "" {
		name = req.DisplayName
	}

	dataMap, rawData := decodeConnectionData(req.Data)
	if dataMap == nil {
		dataMap = make(map[string]any)
	}

	apiKey := req.APIKey
	if apiKey == "" {
		if k, ok := dataMap["apiKey"].(string); ok {
			apiKey = k
		}
	}
	if isFormHandoffProvider(req.Provider) &&
		(len(connectionDestinationURLs(dataMap)) > 0 || len(connectionDestinationURLs(req.ProviderSpecificData)) > 0) {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "custom endpoint overrides are not allowed for this provider")
		return
	}
	if err := h.openFormCredentials(req.Provider, &apiKey, req.ProviderSpecificData); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if apiKey != "" {
		// gemini-web's credential is the whole site Cookie header, and the
		// modal hands it over as apiKey. A paste is often a Cookie-Editor JSON
		// export, so render it once here: the row, every later probe and every
		// chat turn then read the header form. A malformed export is refused at
		// the boundary rather than stored and sent to the site as a header it
		// cannot read. deepseek-web, grok-web, perplexity-web and uc-web are
		// excluded: their apiKey is a token or a single cookie value, not a
		// header, so the JSON-cookie parser must not read it.
		if req.Provider == "gemini-web" {
			normalized, err := browsercookies.NormalizeCookieHeaderInput(apiKey)
			if err != nil {
				handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			apiKey = normalized
		}
		dataMap["apiKey"] = apiKey
	}
	if len(req.ProviderSpecificData) > 0 {
		dataMap["providerSpecificData"] = req.ProviderSpecificData
	}
	if req.TestStatus != "" {
		dataMap["testStatus"] = req.TestStatus
	}
	if req.ProxyPoolID != "" {
		dataMap["proxyPoolId"] = req.ProxyPoolID
	}
	// Upstream POST /api/providers stores the compatible node's default model
	// alongside the key (AddApiKeyModal sends defaultModel for compatible nodes).
	if req.DefaultModel != "" {
		dataMap["defaultModel"] = req.DefaultModel
	}
	if req.AllowPrivateNetworking {
		dataMap["allowPrivateNetworking"] = true
	}
	if req.IgnoreRateLimit {
		dataMap["ignoreRateLimit"] = true
	}
	if rateLimitMode != "" {
		dataMap["rateLimitMode"] = string(rateLimitMode)
		if rateLimitMode == providers.RateLimitModeOff {
			dataMap["ignoreRateLimit"] = true
		} else {
			delete(dataMap, "ignoreRateLimit")
		}
	}
	if req.RateLimitMaxCooldownSec > 0 {
		dataMap["rateLimitMaxCooldownSec"] = req.RateLimitMaxCooldownSec
	}

	// Upstream POST /api/providers rebuilds providerSpecificData from the node
	// row for compatible providers: the node owns the public prefix, endpoint
	// and name. If a connection is stored without them, /v1/models falls back
	// to the internal "openai-compatible-chat-<uuid>" id, which is not a model
	// alias any client can use. Keep unrelated keys the modal sent (for example
	// assignedModel) while replacing the node-owned ones.
	if isCompatibleNodeProviderID(req.Provider) {
		node, nodeData, err := h.Repo.GetProviderNodeByID(req.Provider)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if node == nil {
			handlerutil.WriteJSONError(w, http.StatusNotFound, "Provider node not found")
			return
		}
		if nodeData == nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Provider node data is invalid")
			return
		}
		psd, _ := dataMap["providerSpecificData"].(map[string]any)
		if psd == nil {
			psd = make(map[string]any)
		}
		psd["prefix"] = nodeData.Prefix
		nodeType := ""
		if node.Type != nil {
			nodeType = *node.Type
		}
		if nodeType == "openai-compatible" {
			psd["apiType"] = nodeData.APIType
		} else {
			delete(psd, "apiType")
		}
		psd["baseUrl"] = nodeData.BaseURL
		if node.Name != nil {
			psd["nodeName"] = *node.Name
		}
		// Switching a node back to Chat Completions or Responses removes the
		// business template from the connection; a custom JSON node's template
		// is copied in from the node row, not taken from what the client sent.
		setConnCustomJSON(psd, storedCustomJSON(nodeData.APIType, nodeData.CustomJSON))
		dataMap["providerSpecificData"] = psd
		if nodeData.RateLimitMode != "" {
			dataMap["rateLimitMode"] = nodeData.RateLimitMode
			if nodeData.RateLimitMode == string(providers.RateLimitModeOff) {
				dataMap["ignoreRateLimit"] = true
			} else {
				delete(dataMap, "ignoreRateLimit")
			}
		}
		if nodeData.RateLimitMaxCooldownSec > 0 {
			dataMap["rateLimitMaxCooldownSec"] = nodeData.RateLimitMaxCooldownSec
		}
	}

	if !h.validateConnectionURLs(w, r, dataMap, nil) {
		return
	}
	if connectionAllowsPrivate(dataMap) && !nodeRequestIsLocal(r) && !proxy.IsPrivateNetworkingAllowed() {
		if !h.requireServer(w, r) {
			return
		}
	}
	if poolID := connectionProxyPoolID(dataMap); poolID != "" &&
		(h.poolIsEdgeRelay(poolID) || h.connectionUsesPlainHTTP(req.Provider, dataMap)) {
		if !h.requireServer(w, r) {
			return
		}
	}

	// A new account receives prompts, whoever owns it.
	if !h.requireStepUp(w, r) {
		return
	}

	dataStr := rawData
	if len(dataMap) > 0 {
		encoded, err := json.Marshal(dataMap)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, "failed to encode connection data")
			return
		}
		dataStr = string(encoded)
	}

	// A create that reuses a name that is already in use used to replace the
	// stored key without a word: a script naming rows "Key 1", "Key 2", … kept
	// the existing pool entries and handed back a success. A caller that means
	// "change the key behind this name" passes an id or an explicit overwrite;
	// everyone else gets a typed 409 naming the row that would have been
	// replaced. #4311
	if !explicitID && req.AuthType == "apikey" && name != "" {
		existing, err := h.Repo.GetProviderConnectionByName(req.Provider, req.AuthType, name)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if existing != nil {
			if !req.AllowOverwrite && !req.Overwrite {
				handlerutil.WriteJSON(w, http.StatusConflict, map[string]any{
					"error": "A connection named \"" + name + "\" already exists for provider \"" +
						req.Provider + "\". Pass allowOverwrite: true to replace it.",
					"code":         "PROVIDER_NAME_CONFLICT",
					"existingId":   existing.ID,
					"existingName": existing.Name,
				})
				return
			}
			// Overwriting rewrites the row in place, keeping its id and its
			// place in the rotation; adding a second row with the same name would
			// leave the account picker with two candidates it cannot tell apart.
			// Still refuse if the incoming API key already belongs to a different
			// row of this provider.
			if apiKey != "" {
				if dup, _ := h.findDuplicateAPIKeyConnection(req.Provider, existing.ID, apiKey); dup != nil {
					writeDuplicateAPIKeyConflict(w, req.Provider, dup)
					return
				}
			}
			if !h.authorizeConnectionReplacement(w, r, existing, nil, dataMap) {
				return
			}
			if err := h.Repo.ReplaceProviderConnectionPayload(r.Context(), existing.ID, name, dataStr); err != nil {
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
				"status":   "ok",
				"id":       existing.ID,
				"replaced": existing.ID,
			})
			return
		}
	}

	// Re-running an OAuth flow for an account that is already connected used to
	// insert a second row. That is not cosmetic: the account fallback logic
	// walks connections in order and locks the failing one per model, so a
	// duplicate makes the router "fall back" to the same account's quota and
	// lock it twice.
	//
	// The default is to refuse with a 409 naming the row that already holds
	// this account, so the UI can offer "update that account instead" rather
	// than dead-ending. `replace: true` refreshes the existing connection in
	// place, keeping its id and priority and clearing the model locks that
	// described the old token.
	if !explicitID {
		if dup, dupData := h.findDuplicateConnection(req.Provider, dataMap); dup != nil {
			if !req.Replace {
				handlerutil.WriteJSON(w, http.StatusConflict, map[string]any{
					"error": "This account is already connected.",
					"code":  "duplicate",
					"duplicate": map[string]any{
						"existingId":   dup.ID,
						"existingName": connectionDisplayName(dup),
						"identityKind": IdentityOf(req.Provider, dupData).Kind,
					},
				})
				return
			}
			if !h.authorizeConnectionReplacement(w, r, dup, dupData, dataMap) {
				return
			}
			// Replace in place: the old failure state described the old token,
			// so keeping it would leave a healthy account cooling down.
			if err := h.Repo.ClearConnectionModelLocks(r.Context(), dup.ID); err != nil {
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if err := h.Repo.ReplaceProviderConnectionPayload(r.Context(), dup.ID, connectionDisplayName(dup), dataStr); err != nil {
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
				"status":     "ok",
				"id":         dup.ID,
				"replaced":   true,
				"connection": sanitizeProviderConnection(dup),
			})
			return
		}
	}

	// Prevent duplicate API keys within the same provider. Checked after
	// requireStepUp above so an un-confirmed session cannot probe key existence.
	if apiKey != "" {
		excludeID := ""
		if explicitID {
			excludeID = req.ID
		}
		if dup, dupData := h.findDuplicateAPIKeyConnection(req.Provider, excludeID, apiKey); dup != nil {
			if !req.Replace {
				writeDuplicateAPIKeyConflict(w, req.Provider, dup)
				return
			}
			if !h.authorizeConnectionReplacement(w, r, dup, dupData, dataMap) {
				return
			}
			if err := h.Repo.ClearConnectionModelLocks(r.Context(), dup.ID); err != nil {
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if err := h.Repo.ReplaceProviderConnectionPayload(r.Context(), dup.ID, connectionDisplayName(dup), dataStr); err != nil {
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
				"status":     "ok",
				"id":         dup.ID,
				"replaced":   true,
				"connection": sanitizeProviderConnection(dup),
			})
			return
		}
	}

	if err := h.Repo.CreateProviderConnectionFull(r.Context(), req.ID, req.Provider, req.AuthType, name, req.Priority, dataStr); err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"id":     req.ID,
	})
}

func decodeConnectionData(data any) (map[string]any, string) {
	switch d := data.(type) {
	case nil:
		return nil, ""
	case string:
		var m map[string]any
		if err := json.Unmarshal([]byte(d), &m); err == nil {
			return m, ""
		}
		return nil, d
	case map[string]any:
		return d, ""
	default:
		encoded, err := json.Marshal(d)
		if err != nil {
			return nil, ""
		}
		var m map[string]any
		if err := json.Unmarshal(encoded, &m); err == nil {
			return m, ""
		}
		return nil, string(encoded)
	}
}

func connectionAllowsPrivate(data map[string]any) bool {
	if data == nil {
		return false
	}
	v, _ := data["allowPrivateNetworking"].(bool)
	return v
}

func connectionProxyPoolID(data map[string]any) string {
	if data == nil {
		return ""
	}
	if id, _ := data["proxyPoolId"].(string); strings.TrimSpace(id) != "" && strings.TrimSpace(id) != "__none__" {
		return strings.TrimSpace(id)
	}
	if psd, ok := data["providerSpecificData"].(map[string]any); ok {
		if id, _ := psd["proxyPoolId"].(string); strings.TrimSpace(id) != "" && strings.TrimSpace(id) != "__none__" {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

var connectionURLKeys = map[string]bool{
	"baseurl":            true,
	"base_url":           true,
	"endpoint":           true,
	"apibaseurl":         true,
	"customurl":          true,
	"azureendpoint":      true,
	"connectionproxyurl": true,
	"proxyurl":           true,
}

func connectionDestinationURLs(data map[string]any) []string {
	if data == nil {
		return nil
	}
	var out []string
	collect := func(m map[string]any) {
		if m == nil {
			return
		}
		for k, rawVal := range m {
			if !connectionURLKeys[strings.ToLower(strings.TrimSpace(k))] {
				continue
			}
			if s, ok := rawVal.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	collect(data)
	if psd, ok := data["providerSpecificData"].(map[string]any); ok {
		collect(psd)
	}
	return out
}

func (h *DashboardHandler) validateConnectionURLs(w http.ResponseWriter, r *http.Request, after, before map[string]any) bool {
	prev := map[string]bool{}
	for _, u := range connectionDestinationURLs(before) {
		prev[u] = true
	}
	allowPrivate := connectionAllowsPrivate(after) || nodeRequestIsLocal(r) || proxy.IsPrivateNetworkingAllowed()
	for _, u := range connectionDestinationURLs(after) {
		if prev[u] {
			continue
		}
		if handlerutil.IsCloudMetadataURL(r.Context(), u) {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "Base URL is not allowed")
			return false
		}
		if !allowPrivate && handlerutil.AssertPublicURL(u) != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "Base URL is not allowed")
			return false
		}
	}
	return true
}

func (h *DashboardHandler) poolIsEdgeRelay(poolID string) bool {
	if poolID == "" || h == nil || h.Repo == nil {
		return false
	}
	pool, err := h.Repo.GetProxyPool(poolID)
	return err == nil && pool != nil && pool.IsEdgeRelay()
}

// isPlainHTTPURL reports whether raw uses unencrypted http:// (where even an
// ordinary HTTP proxy sees Authorization headers in plaintext).
func isPlainHTTPURL(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "http://")
}

// connectionUsesPlainHTTP reports whether the connection (or its backing custom
// provider node) sends requests over unencrypted http://.
func (h *DashboardHandler) connectionUsesPlainHTTP(provider string, data map[string]any) bool {
	for _, u := range connectionDestinationURLs(data) {
		if isPlainHTTPURL(u) {
			return true
		}
	}
	if h != nil && h.Repo != nil && provider != "" {
		if _, nodeData, err := h.Repo.GetProviderNodeByID(provider); err == nil && nodeData != nil {
			if isPlainHTTPURL(nodeData.BaseURL) {
				return true
			}
		}
	}
	return false
}

// providerUsesPlainHTTP reports whether a provider node or any stored
// connection of that provider sends requests over unencrypted http://.
func (h *DashboardHandler) providerUsesPlainHTTP(provider string) bool {
	if h == nil || h.Repo == nil || provider == "" {
		return false
	}
	if _, nodeData, err := h.Repo.GetProviderNodeByID(provider); err == nil && nodeData != nil {
		if isPlainHTTPURL(nodeData.BaseURL) {
			return true
		}
	}
	conns, err := h.Repo.GetProviderConnections(provider, false)
	if err != nil {
		return false
	}
	for _, c := range conns {
		if c == nil || c.Data == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(c.Data), &m) == nil {
			for _, u := range connectionDestinationURLs(m) {
				if isPlainHTTPURL(u) {
					return true
				}
			}
		}
	}
	return false
}

// poolBoundToPlainHTTP reports whether any stored connection or provider
// strategy binds poolID to an unencrypted http:// destination.
func (h *DashboardHandler) poolBoundToPlainHTTP(poolID string) bool {
	if poolID == "" || h == nil || h.Repo == nil {
		return false
	}
	if conns, err := h.Repo.GetProviderConnections("", false); err == nil {
		for _, c := range conns {
			if c == nil || c.Data == "" {
				continue
			}
			var m map[string]any
			if json.Unmarshal([]byte(c.Data), &m) != nil {
				continue
			}
			if connectionProxyPoolID(m) == poolID && h.connectionUsesPlainHTTP(c.Provider, m) {
				return true
			}
		}
	}
	if settings, err := h.Repo.GetSettings(); err == nil && settings != nil {
		for provider, strat := range settings.ProviderStrategies {
			if strat.ProxyPoolID == poolID && h.providerUsesPlainHTTP(provider) {
				return true
			}
		}
	}
	return false
}

func cloneConnectionMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		if k == "providerSpecificData" {
			if psd, ok := v.(map[string]any); ok {
				cp := make(map[string]any, len(psd))
				for pk, pv := range psd {
					cp[pk] = pv
				}
				out[k] = cp
				continue
			}
		}
		out[k] = v
	}
	return out
}

// authorizeConnectionReplacement requires server approval (Tier 4) whenever
// replacing an existing connection could redirect stored credentials to a new
// destination — including payloads that omit credentials while changing baseUrl.
func (h *DashboardHandler) authorizeConnectionReplacement(w http.ResponseWriter, r *http.Request, existing *models.ProviderConnection, existingData, incoming map[string]any) bool {
	if existing == nil {
		return true
	}
	if existingData == nil {
		existingData = map[string]any{}
		if strings.TrimSpace(existing.Data) != "" {
			_ = json.Unmarshal([]byte(existing.Data), &existingData)
		}
	}
	hasSecrets := db.ConnectionSecretsKept(existingData, existingData)
	if !hasSecrets && h.Repo != nil {
		if sealed, err := h.Repo.ConnectionIsSealed(r.Context(), existing.ID); err == nil && sealed {
			hasSecrets = true
		}
	}
	if !hasSecrets {
		return true
	}
	if keepsSecretElsewhere(existingData, incoming) {
		return h.requireServer(w, r)
	}
	merged := cloneConnectionMap(incoming)
	db.CopyConnectionSecrets(merged, existingData)
	if keepsSecretElsewhere(existingData, merged) {
		return h.requireServer(w, r)
	}
	return true
}
