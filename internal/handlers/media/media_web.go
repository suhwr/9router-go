package media

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"9router/proxy/internal/handlers/chat"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/netguard"
	"9router/proxy/internal/providers"
	"9router/proxy/internal/proxy"

	"github.com/go-chi/chi/v5"
)

// HandleImageJobGet handles GET /v1/images/jobs/{id} and GET /images/jobs/{id}.
func (h *MediaHandler) HandleImageJobGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		id = chi.URLParam(r, "id")
	}
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid image job id")
		return
	}

	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = r.Header.Get("x-provider")
	}
	var nodeID string
	if provider != "" {
		nodeID = provider
	} else if h.Repo != nil {
		if node, _, err := h.Repo.GetProviderNodeByPrefix("kovapi"); err == nil && node != nil {
			nodeID = node.ID
		} else if node, _, err := h.Repo.GetProviderNodeByPrefix("nezhagate"); err == nil && node != nil {
			nodeID = node.ID
		}
	}
	if nodeID == "" {
		nodeID = "openai"
	}

	if h.ChatH != nil && !h.ChatH.EnforceModelAccess(w, r, nodeID) {
		return
	}

	conn, connData, err := h.ChatH.GetBestConnectionWithContext(r.Context(), nodeID, "", nil, "")
	if err != nil || connData == nil {
		handlerutil.WriteJSONError(w, http.StatusNotFound, "no active connection found for image provider")
		return
	}

	providerCfg, err := h.ChatH.GetProviderConfig(nodeID, connData)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "provider configuration unavailable")
		return
	}

	apiKey := chat.ExtractAPIKey(connData)
	if apiKey == "" && providerCfg != nil {
		apiKey = providerCfg.DefaultAPIKey
	}
	if apiKey == "" {
		handlerutil.WriteJSONError(w, http.StatusUnauthorized, "no API key found")
		return
	}

	client, err := h.ChatH.GetClientForConnection(connData)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadGateway, "upstream client unavailable")
		return
	}

	baseURL := strings.TrimRight(providerCfg.BaseURL, "/")
	if connData != nil && connData.BaseURL != "" {
		baseURL = strings.TrimRight(connData.BaseURL, "/")
	}
	targetURL := cleanMediaBaseURL(baseURL) + "/v1/images/jobs/" + url.PathEscape(id)

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "failed to create upstream request")
		return
	}
	for _, k := range []string{"Accept", "Accept-Language", "User-Agent"} {
		if v := r.Header.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	handlerutil.SetAuthHeader(req, apiKey, providerCfg.AuthHeader, providerCfg.AuthScheme)

	resp, err := client.Do(req)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadGateway, "failed to query image job")
		return
	}
	defer resp.Body.Close()

	copyUpstreamHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
	if conn != nil {
		_ = h.Repo.UpdateConnectionLastUsed(conn.ID)
	}
}

// defaultWebSearchModel returns "search-combo" if available, then any webSearch combo,
// then the first active search provider (including antigravity/gemini grounded search),
// falling back to built-in keyless Microsoft Bing search.
func (h *MediaHandler) defaultWebSearchModel() string {
	if h.Repo != nil {
		if combo, err := h.Repo.GetComboByName("search-combo"); err == nil && combo != nil && combo.Models != "" {
			return "search-combo"
		}
		if combos, err := h.Repo.GetCombos(); err == nil {
			for _, c := range combos {
				if c != nil && c.Kind != nil && *c.Kind == "webSearch" && c.Models != "" {
					return c.Name
				}
			}
		}
		preferredSearchProviders := []struct {
			provider string
			model    string
		}{
			{"tavily", "tavily/search"},
			{"serper", "serper/search"},
			{"brave-search", "brave-search/search"},
			{"exa", "exa/search"},
			{"searchapi", "searchapi/search"},
			{"linkup", "linkup/search"},
			{"ollama", "ollama/web_search"},
			{"antigravity", "antigravity/search"},
			{"gemini", "gemini/search"},
		}
		for _, cand := range preferredSearchProviders {
			if conns, err := h.Repo.GetProviderConnections(cand.provider, true); err == nil && len(conns) > 0 {
				return cand.model
			}
		}
	}
	return "bing/search"
}

// defaultWebFetchModel returns "fetch-combo" if available, then any webFetch combo,
// then active fetch providers, falling back to built-in keyless direct HTML fetch.
func (h *MediaHandler) defaultWebFetchModel() string {
	if h.Repo != nil {
		if combo, err := h.Repo.GetComboByName("fetch-combo"); err == nil && combo != nil && combo.Models != "" {
			return "fetch-combo"
		}
		if combos, err := h.Repo.GetCombos(); err == nil {
			for _, c := range combos {
				if c != nil && c.Kind != nil && *c.Kind == "webFetch" && c.Models != "" {
					return c.Name
				}
			}
		}
		preferredFetchProviders := []struct {
			provider string
			model    string
		}{
			{"firecrawl", "firecrawl/fetch"},
			{"tavily", "tavily/fetch"},
			{"ollama", "ollama/fetch"},
		}
		for _, cand := range preferredFetchProviders {
			if conns, err := h.Repo.GetProviderConnections(cand.provider, true); err == nil && len(conns) > 0 {
				return cand.model
			}
		}
	}
	return "direct/fetch"
}

func (h *MediaHandler) HandleSearch(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(handlerutil.WithServiceKind(r.Context(), "webSearch"))
	body, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer func() { _ = r.Body.Close() }()
	// Accept `provider` when `model` is omitted, matching /v1/web/fetch.
	var probe struct {
		Model    string `json:"model"`
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal(body, &probe); err == nil && probe.Model == "" && probe.Provider != "" {
		var rawMap map[string]any
		if err := json.Unmarshal(body, &rawMap); err == nil && rawMap != nil {
			rawMap["model"] = probe.Provider
			if rebuilt, mErr := json.Marshal(rawMap); mErr == nil {
				body = rebuilt
			}
		}
	}
	h.forwardMediaRequest(w, r, body, h.defaultWebSearchModel(), "/v1/search")
}

func (h *MediaHandler) HandleScrape(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(handlerutil.WithServiceKind(r.Context(), "webFetch"))
	body, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer func() { _ = r.Body.Close() }()

	var req struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.URL) == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing or invalid url")
		return
	}
	parsedURL, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid url format")
		return
	}
	if targetPrivate(r.Context(), parsedURL.Hostname()) {
		handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
			"error": map[string]string{"message": "private IP blocked by SSRF protection", "type": "permission_denied", "code": "address_forbidden"},
		})
		return
	}
	h.forwardMediaRequest(w, r, body, h.defaultWebFetchModel(), "/v1/scrape")
}

func (h *MediaHandler) HandleWebFetch(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(handlerutil.WithServiceKind(r.Context(), "webFetch"))
	body, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer func() { _ = r.Body.Close() }()

	var req struct {
		URL      string `json:"url"`
		Model    string `json:"model"`
		Provider string `json:"provider"`
		Format   string `json:"format"`
	}
	if err := json.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.URL) == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing or invalid url")
		return
	}

	parsedURL, err := url.Parse(req.URL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid url format")
		return
	}
	if targetPrivate(r.Context(), parsedURL.Hostname()) {
		handlerutil.WriteJSON(w, http.StatusForbidden, map[string]any{
			"error": map[string]string{"message": "private IP blocked by SSRF protection", "type": "permission_denied", "code": "address_forbidden"},
		})
		return
	}

	// A provider named without a model is the model: /v1/web/fetch carries the
	// extractor in `model`, and a caller that sent only `provider` was being
	// dispatched to the default instead of the one it named.
	if req.Model == "" && req.Provider != "" {
		var rawMap map[string]any
		if err := json.Unmarshal(body, &rawMap); err == nil && rawMap != nil {
			rawMap["model"] = req.Provider
			if rebuilt, mErr := json.Marshal(rawMap); mErr == nil {
				body = rebuilt
			}
		}
	}
	h.forwardMediaRequest(w, r, body, h.defaultWebFetchModel(), "/v1/web/fetch")
}

// lookupTargetIP is net.DefaultResolver.LookupIP, indirect so a test can supply
// answers without depending on the host's DNS.
var lookupTargetIP = func(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// targetPrivate unconditionally rejects private, loopback, link-local,
// cloud-metadata, zoned IPv6, and unresolvable hostnames for caller-supplied
// web fetch/scrape URLs — ignoring ALLOW_PRIVATE_NETWORKING so an API key
// holder can never reach IMDS or the local loopback dashboard.
func targetPrivate(ctx context.Context, host string) bool {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	if trimmed == "" {
		return true
	}
	if ip := netguard.ParseIP(trimmed); ip != nil {
		return proxy.IsPrivateIP(ip)
	}
	if err := handlerutil.AssertPublicURL("https://" + trimmed); err != nil {
		return true
	}
	ips, err := lookupTargetIP(ctx, trimmed)
	if err != nil || len(ips) == 0 {
		return true
	}
	for _, ip := range ips {
		if proxy.IsPrivateIP(ip) {
			return true
		}
	}
	return false
}

const maxRedirectHops = 10

func checkRedirectPublic(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirectHops {
		return fmt.Errorf("stopped after %d redirects", maxRedirectHops)
	}
	if err := handlerutil.AssertPublicURL(req.URL.String()); err != nil {
		return fmt.Errorf("redirect refused: %s: %w", req.URL.Redacted(), err)
	}
	return nil
}

func guardMediaRedirects(client *http.Client) *http.Client {
	clone := *client
	clone.CheckRedirect = checkRedirectPublic
	return &clone
}

// resolveSearchURL picks the search endpoint a provider dials. The provider's
// own configured base URL (registry default) is trusted as admin-controlled;
// anything else — a per-connection override stored by the dashboard, or a
// client-supplied baseUrl — is client-controlled and must be public http(s)
// only, otherwise a custom SearXNG (or any web search) base URL is an SSRF
// primitive: an attacker points it at 127.0.0.1:11434, 169.254.169.254 or a
// LAN host and the gateway fetches it on their behalf.
//
// Matches upstream resolveBaseUrl / assertPublicUrl: invalid URL, non-http(s)
// scheme, internal/private/loopback/link-local/metadata addresses are all
// refused. The guard runs here so a rejected override answers with a clear
// error instead of reaching the dialer (which under ALLOW_PRIVATE_NETWORKING=1
// — the default — lets every address class through).
func resolveSearchURL(cfg *providers.ProviderConfig, psd map[string]any, targetURL string) (string, error) {
	override := psdStr(psd, "baseUrl")
	if override != "" {
		u, err := url.Parse(override)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return "", fmt.Errorf("invalid search base URL: %q", override)
		}
		if u.Hostname() == "" {
			return "", fmt.Errorf("invalid search base URL: empty host")
		}
		if handlerutil.AssertPublicURL(override) != nil {
			return "", fmt.Errorf("search base URL is not allowed: %q", override)
		}
		return strings.TrimRight(override, "/"), nil
	}
	if cfg.SearchURL != "" {
		return cfg.SearchURL, nil
	}
	// No override and no configured search lane: keep the derived
	// targetURL (baseURL + endpoint) so generic search providers still
	// reach baseURL + /v1/search instead of an empty string.
	return targetURL, nil
}

func psdStr(psd map[string]any, keys ...string) string {
	if psd == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := psd[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
