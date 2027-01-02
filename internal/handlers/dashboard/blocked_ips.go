package dashboard

import (
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	jsonv2 "encoding/json/v2"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/middleware"
)

// HandleListBlockedIPs handles GET /api/blocked-ips.
// Returns both persistent manual blocklist rows (source: "manual") and
// currently active in-memory auto-bans (source: "autoban").
func (h *DashboardHandler) HandleListBlockedIPs(w http.ResponseWriter, r *http.Request) {
	entries, err := h.Repo.ListBlockedIPs()
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "failed to list blocked IPs")
		return
	}
	if entries == nil {
		entries = []db.BlockedIPEntry{}
	}
	seen := make(map[string]struct{}, len(entries))
	for i := range entries {
		if entries[i].Source == "" {
			entries[i].Source = "manual"
		}
		seen[entries[i].IP] = struct{}{}
	}
	autoBans := middleware.DefaultAutoBan().List(time.Now())
	for _, ab := range autoBans {
		ip := ab.Key
		if ip == "" {
			ip = ab.IP
		}
		if _, exists := seen[ip]; exists {
			continue
		}
		entries = append(entries, db.BlockedIPEntry{
			IP:        ip,
			BlockedAt: ab.BannedAt.UTC().Format(time.RFC3339),
			Reason:    ab.Reason,
			BlockedBy: "autoban",
			Source:    "autoban",
			ExpiresAt: ab.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"blocked":    entries,
		"autoBanned": autoBans,
	})
}

// HandleBlockIP handles POST /api/blocked-ips.
func (h *DashboardHandler) HandleBlockIP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer func() { _ = r.Body.Close() }()
	var data map[string]any
	if err := jsonv2.Unmarshal(body, &data); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ip, _ := data["ip"].(string)
	if strings.TrimSpace(ip) == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing ip")
		return
	}
	if _, err := netip.ParseAddr(strings.TrimSpace(ip)); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid ip")
		return
	}
	country, _ := data["country"].(string)
	reason, _ := data["reason"].(string)
	entry, err := h.Repo.BlockIP(ip, country, reason, "dashboard")
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	entry.Source = "manual"
	handlerutil.WriteJSON(w, http.StatusCreated, entry)
}

// HandleUnblockIP handles DELETE /api/blocked-ips?ip=... or DELETE /api/blocked-ips?all=true.
func (h *DashboardHandler) HandleUnblockIP(w http.ResponseWriter, r *http.Request) {
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("all")), "true") {
		clearedAuto := middleware.DefaultAutoBan().ClearAll(time.Now())
		clearedManual, err := h.Repo.UnblockAllIPs()
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, "failed to clear blocked IPs")
			return
		}
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
			"unblocked":     "all",
			"clearedAuto":   clearedAuto,
			"clearedManual": clearedManual,
		})
		return
	}

	ip := strings.TrimSpace(r.URL.Query().Get("ip"))
	if ip == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "missing ip")
		return
	}
	if ip == "loopback" {
		middleware.DefaultAutoBan().Unban("loopback")
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
			"unblocked": "loopback",
		})
		return
	}
	// Support lifting an auto-banned IPv6 /64 prefix directly.
	if strings.Contains(ip, "/") {
		p, err := netip.ParsePrefix(ip)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid ip")
			return
		}
		norm := p.Masked().String()
		middleware.DefaultAutoBan().Unban(norm)
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
			"unblocked": norm,
		})
		return
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid ip")
		return
	}
	norm := addr.Unmap().String()
	middleware.DefaultAutoBan().Unban(norm)
	if err := h.Repo.UnblockIP(ip); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"unblocked": norm,
	})
}
