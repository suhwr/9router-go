package dashboard

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"encoding/json/jsontext"
	json "encoding/json/v2"

	"9router/proxy/internal/customjson"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/providers"
	"9router/proxy/internal/proxy"
)

// HandleCreateProviderNode handles POST /api/provider-nodes.
//
// Mirrors upstream src/app/api/provider-nodes/route.js, with one addition:
// the id tail is the caller's `urlSuffix` when supplied, so the provider id is
// "openai-compatible-chat-<suffix>" instead of "openai-compatible-chat-<uuid>".
// An empty suffix keeps the random id upstream generates.
func (h *DashboardHandler) HandleCreateProviderNode(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer func() { _ = r.Body.Close() }()

	var req struct {
		Name          string         `json:"name"`
		Prefix        string         `json:"prefix"`
		APIType       string         `json:"apiType"`
		BaseURL       string         `json:"baseUrl"`
		Type          string         `json:"type"`
		URLSuffix     string         `json:"urlSuffix"`
		CustomJSON    jsontext.Value `json:"customJson"`
		CustomIconURL string         `json:"customIconUrl"`
		IconURL       string         `json:"iconUrl"`
		// Node-level default rate-limit policy propagated to attached keys.
		RateLimitMode           string `json:"rateLimitMode"`
		RateLimitMaxCooldownSec int    `json:"rateLimitMaxCooldownSec"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	rateLimitMode := ""
	if strings.TrimSpace(req.RateLimitMode) != "" {
		mode, ok := providers.ParseRateLimitMode(req.RateLimitMode)
		if !ok {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "rateLimitMode must be account, model, or off")
			return
		}
		rateLimitMode = string(mode)
	}
	if req.RateLimitMaxCooldownSec != 0 &&
		(req.RateLimitMaxCooldownSec < providers.MinRateLimitCooldownSec || req.RateLimitMaxCooldownSec > providers.MaxRateLimitCooldownSec) {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "rateLimitMaxCooldownSec must be between 5 and 3600")
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Prefix = strings.TrimSpace(req.Prefix)
	req.BaseURL = strings.TrimSpace(req.BaseURL)
	if req.Name == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	nodeType := req.Type
	if nodeType == "" {
		nodeType = "openai-compatible"
	}
	// A prefix is the alias every model this node serves is published under, so
	// two owners of one prefix is not a cosmetic clash: resolution walks the
	// registry aliases first, so a node claiming `gh` shadows GitHub Copilot
	// entirely and its models answer from the wrong upstream. Refuse rather
	// than let the operator discover it from a misrouted request.
	//
	// Leaving it blank is allowed for the chat-compatible providers: the node
	// then publishes its models under its own id (models_list falls back to
	// the provider id when no prefix is registered), so nothing resolves to an
	// empty namespace. custom-embedding keeps the requirement — its catalog is
	// addressed as `<prefix>/<model>` everywhere and a blank prefix would make
	// two embedding nodes indistinguishable.
	if req.Prefix == "" && nodeType == "custom-embedding" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "prefix is required")
		return
	}
	if conflict := h.providerNodePrefixConflict(req.Prefix, ""); conflict != "" {
		handlerutil.WriteJSON(w, http.StatusConflict, map[string]any{
			"error":    "Prefix \"" + req.Prefix + "\" is already used by " + conflict + ". Choose a different prefix.",
			"code":     "PREFIX_CONFLICT",
			"prefix":   req.Prefix,
			"conflict": conflict,
		})
		return
	}

	apiType := req.APIType
	if apiType == "" {
		apiType = "chat"
	}

	_, defaultBaseURL := providerNodeLiterals(nodeType, apiType)
	if req.BaseURL == "" {
		req.BaseURL = defaultBaseURL
	}
	// Validate a custom JSON node's configuration before storing it, so a bad
	// template or header fails fast instead of being persisted.
	var customJSON jsontext.Value
	if nodeType == "openai-compatible" && apiType == customjson.APIType {
		cfg, err := customjson.Normalize(req.CustomJSON, req.BaseURL)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		customJSON = cfg.Marshal()
	}
	// The same URL gate HandleValidateProviderNode applies, and it runs after the
	// default is filled in so a body that omits baseUrl (which means "the
	// provider's own endpoint") is not refused for having none. Cloud metadata
	// is always refused. A private/LAN base URL is refused only while the
	// caller is not on this machine and ALLOW_PRIVATE_NETWORKING is off, which
	// is the default. The dial-time guard repeats the metadata check, because a
	// host name can start pointing there later.
	allowPrivate := nodeRequestIsLocal(r) || proxy.IsPrivateNetworkingAllowed()
	if !checkNodeURL(w, r, req.BaseURL, allowPrivate) || !h.requireStepUp(w, r) {
		return
	}
	rawCustomIcon := strings.TrimSpace(req.CustomIconURL)
	if rawCustomIcon == "" && !strings.HasPrefix(strings.TrimSpace(req.IconURL), "/api/provider-nodes/") {
		rawCustomIcon = strings.TrimSpace(req.IconURL)
	}
	customIconURL, err := validateCustomProviderIconURL(r.Context(), rawCustomIcon, allowPrivate)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	id, suffix, ok := h.resolveProviderNodeID(w, nodeType, apiType, req.URLSuffix, "")
	if !ok {
		return
	}
	// A blank prefix is filled only now, because the value it is filled from —
	// the URL suffix — is not settled until the id resolves above. The conflict
	// guard already ran on any prefix the operator typed; this call checks the
	// derived one, and never rewrites a prefix they chose.
	if nodeType != "custom-embedding" {
		req.Prefix = h.fillBlankPrefix(req.Prefix, suffix, "")
	}

	newData := db.ProviderNodeData{
		Prefix:                  req.Prefix,
		APIType:                 apiType,
		BaseURL:                 req.BaseURL,
		CustomJSON:              customJSON,
		IconURL:                 customIconURL,
		RateLimitMode:           rateLimitMode,
		RateLimitMaxCooldownSec: req.RateLimitMaxCooldownSec,
	}
	dataBytes, _ := json.Marshal(newData)

	node, err := h.Repo.CreateProviderNode(id, nodeType, req.Name, string(dataBytes))
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	handlerutil.WriteJSON(w, http.StatusCreated, map[string]any{
		"node": providerNodeResponseFrom(node, nodeType, req.Name, &newData, suffix, suffix == "", nil),
	})
}

// HandleUpdateProviderNode handles PUT /api/provider-nodes/{id}.
// Mirrors upstream src/app/api/provider-nodes/[id]/route.js: name and prefix
// are required, apiType is validated only for openai-compatible nodes, and the
// base URL is sanitized (strip /messages for anthropic-compatible,
// /embeddings for custom-embedding). Attached connections inherit the new
// prefix/apiType/baseUrl/nodeName into their providerSpecificData.
//
// A changed `urlSuffix` renames the provider id. Upstream cannot do this — its
// id is fixed at creation — so the rename is additive here: the response
// carries the new id and the dashboard navigates to it, because the URL the
// user is looking at stops resolving the moment the row moves.
func (h *DashboardHandler) HandleUpdateProviderNode(w http.ResponseWriter, r *http.Request) {
	id := getURLParam(r, "id")
	if id == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing node id")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer func() { _ = r.Body.Close() }()
	var req struct {
		Name                    string         `json:"name"`
		Prefix                  string         `json:"prefix"`
		APIType                 string         `json:"apiType"`
		BaseURL                 string         `json:"baseUrl"`
		URLSuffix               string         `json:"urlSuffix"`
		CustomJSON              jsontext.Value `json:"customJson"`
		CustomIconURL           *string        `json:"customIconUrl"`
		RateLimitMode           *string        `json:"rateLimitMode"`
		RateLimitMaxCooldownSec *int           `json:"rateLimitMaxCooldownSec"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}
	rateLimitModeVal := ""
	if req.RateLimitMode != nil && strings.TrimSpace(*req.RateLimitMode) != "" {
		mode, ok := providers.ParseRateLimitMode(*req.RateLimitMode)
		if !ok {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "rateLimitMode must be account, model, or off")
			return
		}
		rateLimitModeVal = string(mode)
	}
	rateLimitMaxVal := 0
	if req.RateLimitMaxCooldownSec != nil {
		n := *req.RateLimitMaxCooldownSec
		if n != 0 && (n < providers.MinRateLimitCooldownSec || n > providers.MaxRateLimitCooldownSec) {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "rateLimitMaxCooldownSec must be 0 or between 5 and 3600")
			return
		}
		rateLimitMaxVal = n
	}
	node, nodeData, err := h.Repo.GetProviderNodeByID(id)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if node == nil {
		handlerutil.WriteJSONError(w, http.StatusNotFound, "provider node not found")
		return
	}
	name := strings.TrimSpace(req.Name)
	prefix := strings.TrimSpace(req.Prefix)
	baseURL := strings.TrimSpace(req.BaseURL)
	if name == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	nodeType := ""
	if node.Type != nil {
		nodeType = *node.Type
	}
	// Same rule as create: the chat-compatible providers may leave the prefix
	// blank and publish under the node id; custom-embedding still needs one.
	if prefix == "" && nodeType == "custom-embedding" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "prefix is required")
		return
	}
	// Same rule as create: a prefix is the alias every model this node serves is
	// published under, and resolution walks the registry aliases first, so a
	// collision silently shadows the other owner. The node being edited is
	// excluded — keeping its own prefix across an unrelated edit is not a
	// conflict.
	if conflict := h.providerNodePrefixConflict(prefix, id); conflict != "" {
		handlerutil.WriteJSON(w, http.StatusConflict, map[string]any{
			"error":    "Prefix \"" + prefix + "\" is already used by " + conflict + ". Choose a different prefix.",
			"code":     "PREFIX_CONFLICT",
			"prefix":   prefix,
			"conflict": conflict,
		})
		return
	}
	if nodeType == "openai-compatible" && req.APIType != "chat" && req.APIType != "responses" && req.APIType != customjson.APIType {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid OpenAI compatible API type")
		return
	}
	if baseURL == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "base URL is required")
		return
	}
	if nodeType == "anthropic-compatible" {
		baseURL = strings.TrimSuffix(baseURL, "/")
		baseURL = strings.TrimSuffix(baseURL, "/messages")
	}
	if nodeType == "custom-embedding" {
		baseURL = strings.TrimSuffix(baseURL, "/")
		baseURL = strings.TrimSuffix(baseURL, "/embeddings")
	}
	apiType := ""
	if nodeData != nil {
		apiType = nodeData.APIType
	}
	if nodeType == "openai-compatible" {
		apiType = req.APIType
	}
	// Validate a custom JSON node's configuration before storing it, so a bad
	// template or header fails fast instead of being persisted.
	var customJSON jsontext.Value
	if nodeType == "openai-compatible" && apiType == customjson.APIType {
		cfg, err := customjson.Normalize(req.CustomJSON, baseURL)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		customJSON = cfg.Marshal()
	}

	var updatedData db.ProviderNodeData
	prevBaseURL := ""
	if nodeData != nil {
		updatedData = *nodeData
		prevBaseURL = strings.TrimSpace(nodeData.BaseURL)
	}
	// Every connection of this node sends its key to the address below.
	if baseURL != prevBaseURL && !checkNodeURL(w, r, baseURL, nodeRequestIsLocal(r) || proxy.IsPrivateNetworkingAllowed()) {
		return
	}
	if (baseURL != prevBaseURL || !bytes.Equal(customJSON, updatedData.CustomJSON)) && !h.requireStepUp(w, r) {
		return
	}
	if !sameOrigin(prevBaseURL, baseURL) {
		holdsKeys, err := h.nodeHoldsKeys(id)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if holdsKeys && !h.requireServer(w, r) {
			return
		}
	}
	if req.CustomIconURL != nil {
		allowPrivate := nodeRequestIsLocal(r) || proxy.IsPrivateNetworkingAllowed()
		validatedIcon, iErr := validateCustomProviderIconURL(r.Context(), *req.CustomIconURL, allowPrivate)
		if iErr != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, iErr.Error())
			return
		}
		updatedData.IconURL = validatedIcon
	}

	// An apiType change does not rename the node. Upstream's id is immutable,
	// so there the two simply drift apart (docs/PARITY-REMAINING.md) and every
	// reader takes the apiType from the data blob, not from the id. Keeping
	// that behaviour also keeps the suffix the user typed across the edit,
	// which is the whole point of the field.
	newID, suffix, ok := h.resolveProviderNodeID(w, nodeType, apiType, req.URLSuffix, id)
	if !ok {
		return
	}
	renamedID, ok := h.applyProviderNodeRename(w, id, newID)
	if !ok {
		return
	}
	// Same fill as create, once the suffix is settled. excludeID is the node
	// being edited: its own stored prefix must not read as a collision with
	// itself when the derived value happens to equal what it already carries.
	if nodeType != "custom-embedding" {
		prefix = h.fillBlankPrefix(prefix, suffix, id)
	}

	if renamedID != id {
		renameCachedProviderIcon(id, renamedID)
		oldPrefix := "/api/provider-nodes/" + url.PathEscape(id) + "/icon"
		if strings.HasPrefix(updatedData.DetectedIconURL, oldPrefix) {
			updatedData.DetectedIconURL = "/api/provider-nodes/" + url.PathEscape(renamedID) + "/icon" + strings.TrimPrefix(updatedData.DetectedIconURL, oldPrefix)
		}
	}
	if baseURL != prevBaseURL {
		updatedData.DetectedIconURL = ""
		updatedData.DetectedIconBaseURL = ""
		updatedData.DetectedIconCheckedAt = ""
		deleteCachedProviderIcon(renamedID)
	}

	updatedData.Prefix = prefix
	updatedData.APIType = apiType
	updatedData.BaseURL = baseURL
	updatedData.CustomJSON = customJSON
	if req.RateLimitMode != nil {
		updatedData.RateLimitMode = rateLimitModeVal
	}
	if req.RateLimitMaxCooldownSec != nil {
		updatedData.RateLimitMaxCooldownSec = rateLimitMaxVal
	}

	dataBytes, _ := json.Marshal(updatedData)
	updated, err := h.Repo.UpdateProviderNode(renamedID, name, string(dataBytes))
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	syncNodeConnections(r.Context(), h, renamedID, prefix, apiType, nodeType, baseURL, name, customJSON, updatedData.RateLimitMode, updatedData.RateLimitMaxCooldownSec)
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"node": providerNodeResponseFrom(updated, nodeType, name, &updatedData, suffix, suffix == "", nil),
	})
}

// nodeHoldsKeys reports whether accounts of this provider store a credential,
// which follows the provider to whatever address it is given.
func (h *DashboardHandler) nodeHoldsKeys(id string) (bool, error) {
	conns, err := h.Repo.GetProviderConnections(id, false)
	if err != nil {
		return false, err
	}
	for _, conn := range conns {
		data := map[string]any{}
		// An account that cannot be read may hold a key too.
		if json.Unmarshal([]byte(conn.Data), &data) != nil || db.ConnectionSecretsKept(data, data) {
			return true, nil
		}
		if sealed, err := h.Repo.ConnectionIsSealed(context.Background(), conn.ID); err != nil || sealed {
			return true, err
		}
	}
	return false, nil
}

// checkNodeURL is the address gate shared by create and update.
func checkNodeURL(w http.ResponseWriter, r *http.Request, baseURL string, allowPrivate bool) bool {
	if !isValidHTTPURL(baseURL) {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Base URL must be an absolute http(s) URL")
		return false
	}
	if handlerutil.IsCloudMetadataURL(r.Context(), baseURL) ||
		!allowPrivate && handlerutil.AssertPublicURL(baseURL) != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Base URL is not allowed")
		return false
	}
	return true
}

// syncNodeConnections propagates edited node fields into the
// providerSpecificData of every attached connection, mirroring upstream
// updateProviderConnection calls after updateProviderNode.
func syncNodeConnections(ctx context.Context, h *DashboardHandler, nodeID, prefix, apiType, nodeType, baseURL, nodeName string, customJSON jsontext.Value, rateLimitMode string, rateLimitMaxCooldownSec int) {
	conns, err := h.Repo.GetProviderConnections(nodeID, false)
	if err != nil || len(conns) == 0 {
		return
	}
	for _, conn := range conns {
		if conn == nil {
			continue
		}
		dataMap := make(map[string]any)
		if conn.Data != "" {
			_ = json.Unmarshal([]byte(conn.Data), &dataMap)
		}
		psd, _ := dataMap["providerSpecificData"].(map[string]any)
		if psd == nil {
			psd = make(map[string]any)
		}
		psd["prefix"] = prefix
		if nodeType == "openai-compatible" {
			psd["apiType"] = apiType
		} else {
			delete(psd, "apiType")
		}
		// Switching a node back to Chat Completions or Responses removes the
		// business template from every connection, not just from the node.
		if len(customJSON) == 0 {
			delete(psd, "customJson")
		} else {
			var decoded map[string]any
			if json.Unmarshal(customJSON, &decoded) != nil {
				delete(psd, "customJson")
			} else {
				psd["customJson"] = decoded
			}
		}
		psd["baseUrl"] = baseURL
		psd["nodeName"] = nodeName
		dataMap["providerSpecificData"] = psd
		if rateLimitMode != "" {
			dataMap["rateLimitMode"] = rateLimitMode
			if rateLimitMode == string(providers.RateLimitModeOff) {
				dataMap["ignoreRateLimit"] = true
			} else {
				delete(dataMap, "ignoreRateLimit")
			}
		} else {
			delete(dataMap, "rateLimitMode")
		}
		if rateLimitMaxCooldownSec > 0 {
			dataMap["rateLimitMaxCooldownSec"] = rateLimitMaxCooldownSec
		} else {
			delete(dataMap, "rateLimitMaxCooldownSec")
		}
		dataBytes, err := json.Marshal(dataMap)
		if err != nil {
			continue
		}
		_ = h.Repo.UpdateConnectionData(ctx, conn.ID, string(dataBytes))
	}
}
