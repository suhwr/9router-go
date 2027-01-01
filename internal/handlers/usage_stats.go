package handlers

import (
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/translator"
	"9router/proxy/internal/usagetracker"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type usagePeriod struct {
	// daily reports whether the window is aggregated from usageDaily rows. The
	// sub-day windows instead scan raw usageHistory, because a daily rollup
	// cannot express "since 14:00 yesterday".
	daily bool
	// days is the usageDaily row limit for a rolling daily window.
	days int
	// sinceDateKey anchors a daily window to a calendar date (YYYY-MM-DD),
	// used by month-to-date so all days from the 1st through today are included
	// from usageDaily even after usageHistory's 7-day retention prune.
	sinceDateKey string
	// since is the usageHistory cutoff for a raw-history window (and fallback
	// cutoff if usageDaily has no rows for an anchored window).
	since time.Time
	// shape names the window for the aggregate cache. It is decided here because
	// this is where the difference is actually known: `today` starts at midnight
	// and every poll in that day shares one start, while `24h` and `<n>h` are
	// measured back from now and move on every request. Deriving it later from
	// the instant alone cannot tell those apart.
	shape windowShape
}

const allUsageDays = 3650

func resolveUsagePeriod(raw string, now time.Time) usagePeriod {
	if raw == "" {
		raw = "today"
	}

	switch raw {
	case "today":
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		return usagePeriod{since: day, shape: anchoredShape(day)}
	case "24h":
		return usagePeriod{since: now.Add(-24 * time.Hour), shape: slidingShape(24 * time.Hour)}
	case "month":
		// Month-to-date: the window opens on the 1st of the calendar month and
		// reads from usageDaily (which is updated live on every request, including
		// today) so totals stay complete past usageHistory's 7-day retention window.
		monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		return usagePeriod{
			daily:        true,
			days:         now.Day(),
			sinceDateKey: monthStart.Format("2006-01-02"),
			since:        monthStart,
			shape:        anchoredShape(monthStart),
		}
	case "all":
		return usagePeriod{daily: true, days: allUsageDays}
	}

	if n, ok := usagePeriodCount(raw, "d"); ok {
		return usagePeriod{daily: true, days: n}
	}
	if n, ok := usagePeriodCount(raw, "h"); ok {
		span := time.Duration(n) * time.Hour
		return usagePeriod{since: now.Add(-span), shape: slidingShape(span)}
	}

	// Unrecognized input falls back to the 7-day window rather than erroring: the
	// dashboard keeps working against an older gateway that does not know a
	// period, which is the common case when the SPA is newer than the server.
	return usagePeriod{daily: true, days: 7}
}

func usagePeriodCount(raw, unit string) (int, bool) {
	digits, ok := strings.CutSuffix(raw, unit)
	if !ok || digits == "" {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

type ProviderUsageItem struct {
	Requests         int     `json:"requests"`
	Errors           int     `json:"errors,omitempty"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	CachedTokens     int64   `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	// LastUsed is the newest request timestamp in the bucket. A daily window
	// cannot fill it (a usageDaily row is keyed by date and carries no time),
	// so the dashboard renders it blank there rather than inventing midnight.
	LastUsed string `json:"lastUsed,omitempty"`
}

type KindUsageItem struct {
	Requests         int     `json:"requests"`
	Errors           int     `json:"errors,omitempty"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	CachedTokens     int64   `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	LastUsed         string  `json:"lastUsed,omitempty"`
}
type ModelUsageItem struct {
	Requests         int      `json:"requests"`
	Errors           int      `json:"errors,omitempty"`
	PromptTokens     int64    `json:"promptTokens"`
	CompletionTokens int64    `json:"completionTokens"`
	CachedTokens     int64    `json:"cachedTokens"`
	Cost             float64  `json:"cost"`
	RawModel         string   `json:"rawModel"`
	Provider         string   `json:"provider"`
	LastUsed         string   `json:"lastUsed"`
	AvgTps           *float64 `json:"avgTps,omitempty"`
	AvgSpeed         *float64 `json:"avgSpeed,omitempty"`
}

type AccountUsageItem struct {
	Requests         int     `json:"requests"`
	Errors           int     `json:"errors,omitempty"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	CachedTokens     int64   `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	RawModel         string  `json:"rawModel"`
	Provider         string  `json:"provider"`
	ConnectionID     string  `json:"connectionId"`
	AccountName      string  `json:"accountName"`
	LastUsed         string  `json:"lastUsed"`
}

type ApiKeyUsageItem struct {
	Requests         int     `json:"requests"`
	Errors           int     `json:"errors,omitempty"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	CachedTokens     int64   `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	RawModel         string  `json:"rawModel"`
	Provider         string  `json:"provider"`
	ApiKeyMasked     string  `json:"apiKeyMasked,omitempty"`
	KeyName          string  `json:"keyName"`
	ApiKeyKey        string  `json:"apiKeyKey"`
	LastUsed         string  `json:"lastUsed"`
}

type EndpointUsageItem struct {
	Requests         int     `json:"requests"`
	Errors           int     `json:"errors,omitempty"`
	PromptTokens     int64   `json:"promptTokens"`
	CompletionTokens int64   `json:"completionTokens"`
	CachedTokens     int64   `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	Endpoint         string  `json:"endpoint"`
	RawModel         string  `json:"rawModel"`
	Provider         string  `json:"provider"`
	LastUsed         string  `json:"lastUsed"`
}

type UsageStatsResponse struct {
	TotalRequests         int                          `json:"totalRequests"`
	TotalErrors           int                          `json:"totalErrors"`
	SuccessRate           *float64                     `json:"successRate"`
	TotalPromptTokens     int64                        `json:"totalPromptTokens"`
	TotalCompletionTokens int64                        `json:"totalCompletionTokens"`
	TotalCachedTokens     int64                        `json:"totalCachedTokens"`
	TotalCost             float64                      `json:"totalCost"`
	ByProvider            map[string]ProviderUsageItem `json:"byProvider"`
	ByKind                map[string]KindUsageItem     `json:"byKind"`
	LLMTotals             KindUsageItem                `json:"llmTotals"`
	MediaTotals           KindUsageItem                `json:"mediaTotals"`
	ByModel               map[string]ModelUsageItem    `json:"byModel"`
	ByCombo               map[string]ModelUsageItem    `json:"byCombo"`
	ByAccount             map[string]AccountUsageItem  `json:"byAccount"`
	ByApiKey              map[string]ApiKeyUsageItem   `json:"byApiKey"`
	ByEndpoint            map[string]EndpointUsageItem `json:"byEndpoint"`
	ActiveRequests        []usagetracker.ActiveRequest `json:"activeRequests"`
	RecentRequests        []usagetracker.RecentRequest `json:"recentRequests"`
	ErrorProvider         string                       `json:"errorProvider"`
	Pending               usagetracker.PendingState    `json:"pending"`
}

// HandleUsageStats aggregates usage over the window named by ?period. Besides the
// dashboard presets ("today", "24h", "7d", "30d", "60d", "all") it accepts any
// <n>d or <n>h window, so the selector is not limited to a fixed set.
// safeAPIKeyBucketID returns a non-secret, collision-resistant identifier for
// JSON map keys in byApiKey so two keys sharing a prefix never collapse while
// raw legacy keys are never leaked in API responses.
func safeAPIKeyBucketID(rawKey string) string {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" || trimmed == "***" || trimmed == "local-no-key" {
		return "local-no-key"
	}
	if strings.Contains(trimmed, "***") {
		return trimmed
	}
	masked := maskAPIKeyForStats(trimmed)
	if masked == "" {
		masked = "***"
	}
	sum := sha256.Sum256([]byte(trimmed))
	return masked + "#" + hex.EncodeToString(sum[:4])
}

// maskAPIKeyForStats masks an API key for usage stats display and grouping.
// Keys <= 12 characters mask to firstChar + "***" to prevent leaking the raw
// key in apiKeyMasked, keyName, and apiKeyKey (upstream usageRepo.js parity).
func maskAPIKeyForStats(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || trimmed == "local-no-key" || trimmed == "***" {
		return ""
	}
	if handlerutil.RuneCount(trimmed) <= 12 {
		return handlerutil.RunePrefix(trimmed, 1) + "***"
	}
	return handlerutil.MaskAPIKey(trimmed)
}

type usageStatsViews struct {
	provider bool
	model    bool
	account  bool
	apiKey   bool
	endpoint bool
}

var allUsageStatsViews = usageStatsViews{provider: true, model: true, account: true, apiKey: true, endpoint: true}

// parseUsageStatsViews reads the comma-separated ?views= list. An empty value
// keeps the default. Unknown names are ignored rather than rejected: the
// endpoint is a display feed, and a typo should cost a missing table, not a
// failed read. byProvider is always built because the totals are summed from
// it, so asking for it is redundant but harmless.
func (v usageStatsViews) hasBreakdowns() bool {
	return v.model || v.account || v.apiKey || v.endpoint
}
func parseUsageStatsViews(raw string) usageStatsViews {
	if strings.TrimSpace(raw) == "" {
		return allUsageStatsViews
	}
	var v usageStatsViews
	v.provider = true
	for _, name := range strings.Split(raw, ",") {
		switch strings.TrimSpace(name) {
		case "none":
			// Totals only. The dashboard's five-second poll uses this: the
			// KPI row and the live pulse read totals, activeRequests and
			// recentRequests, and none of the four per-model maps — which are
			// 98% of a 415 KB payload at 411 models. The breakdown table is
			// refreshed on its own, slower schedule.
			return usageStatsViews{provider: true}
		case "model":
			v.model = true
		case "account":
			v.account = true
		case "apiKey":
			v.apiKey = true
		case "endpoint":
			v.endpoint = true
		}
	}
	return v
}

func usageTimestampSecond(ts string) string {
	if len(ts) >= 19 {
		return ts[:19]
	}
	return ts
}

// enrichRecentRequests fills latency for rows written before tokens carried
// latency_ms/ttft_ms, and merges recent failed requests from requestDetails
// (LogFailure intentionally writes only diagnostics, not usageHistory). Runs
// only on a full breakdown load, not the five-second totals poll.
func enrichRecentRequests(repo *db.Repo, rows []usagetracker.RecentRequest, views usageStatsViews) []usagetracker.RecentRequest {
	if repo == nil || !views.hasBreakdowns() {
		return rows
	}
	details, err := repo.GetRecentRequestDetails(60)
	if err != nil || len(details) == 0 {
		return rows
	}
	byKey := make(map[string]db.RecentRequestDetailRow, len(details))
	for _, row := range details {
		key := row.Provider + "|" + row.Model + "|" + usageTimestampSecond(row.Timestamp)
		if _, exists := byKey[key]; !exists {
			byKey[key] = row
		}
	}
	seen := make(map[string]bool, len(rows))
	for i := range rows {
		if rows[i].LatencyMs == 0 {
			key := rows[i].Provider + "|" + rows[i].Model + "|" + usageTimestampSecond(rows[i].Timestamp)
			if row, ok := byKey[key]; ok {
				rows[i].LatencyMs = row.LatencyTotal
				rows[i].TtftMs = row.LatencyTTFT
			}
		}
		seen[recentRequestKey(rows[i])] = true
	}
	for _, detail := range details {
		status := detail.Status
		if status == "" || status == "success" || status == "ok" {
			continue
		}
		promptTok, complTok := translator.ResolveTokensCounts([]byte(detail.TokensJSON), 0, 0)
		cachedTok := int(translator.CachedTokensFromJSON([]byte(detail.TokensJSON)))
		item := usagetracker.RecentRequest{
			Timestamp:        detail.Timestamp,
			Model:            detail.Model,
			Provider:         detail.Provider,
			PromptTokens:     int(promptTok),
			CompletionTokens: int(complTok),
			CachedTokens:     cachedTok,
			Status:           status,
			LatencyMs:        detail.LatencyTotal,
			TtftMs:           detail.LatencyTTFT,
			Error:            detail.Error,
		}
		key := recentRequestKey(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		rows = append(rows, item)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Timestamp > rows[j].Timestamp })
	if len(rows) > 20 {
		rows = rows[:20]
	}
	return rows
}

func recentRequestKey(r usagetracker.RecentRequest) string {
	return r.Provider + "|" + r.Model + "|" + r.Status + "|" + usageTimestampSecond(r.Timestamp) + "|" +
		strconv.Itoa(r.PromptTokens) + "|" + strconv.Itoa(r.CompletionTokens)
}

func HandleUsageStats(repo *db.Repo) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		window := resolveUsagePeriod(r.URL.Query().Get("period"), time.Now())
		views := parseUsageStatsViews(r.URL.Query().Get("views"))

		tracker := usagetracker.GetTracker()
		activeState := tracker.GetActiveState(repo)

		resp := UsageStatsResponse{
			ByProvider:     make(map[string]ProviderUsageItem),
			ByKind:         make(map[string]KindUsageItem),
			ByModel:        make(map[string]ModelUsageItem),
			ByCombo:        make(map[string]ModelUsageItem),
			ByAccount:      make(map[string]AccountUsageItem),
			ByApiKey:       make(map[string]ApiKeyUsageItem),
			ByEndpoint:     make(map[string]EndpointUsageItem),
			ActiveRequests: activeState.ActiveRequests,
			Pending:        activeState.Pending,
			ErrorProvider:  activeState.ErrorProvider,
		}

		connMap, nodeNameMap, keyNames := loadUsageStatsNames(repo)

		// addAPIKeyUsage folds one request into the byApiKey bucket. The bucket is
		// keyed by the stored key value, not by a freshly derived display mask:
		// every key an instance mints shares the same prefix, so a re-derived
		// mask collapsed a whole team key set into a single row and attributed
		// one key's usage to another (upstream v0.5.91, same class of fix).
		addAPIKeyUsage := func(apiKey, rawModel, provider, providerDisplay, timestamp string, requests, errorCount int, promptTok, complTok, cachedTok int64, cost float64) {
			trimmed := strings.TrimSpace(apiKey)
			if trimmed == "" || trimmed == "***" {
				apiKey = "local-no-key"
				trimmed = "local-no-key"
			}
			bucketKey := safeAPIKeyBucketID(apiKey) + "|" + rawModel + "|" + provider
			cur := resp.ByApiKey[bucketKey]
			cur.RawModel = rawModel
			cur.Provider = providerDisplay
			masked := maskAPIKeyForStats(apiKey)
			if masked == "" {
				masked = "local-no-key"
			}
			cur.ApiKeyMasked = masked
			cur.ApiKeyKey = masked
			switch {
			case keyNames[trimmed] != "":
				cur.KeyName = keyNames[trimmed]
			case keyNames[apiKey] != "":
				cur.KeyName = keyNames[apiKey]
			case trimmed == "local-no-key":
				cur.KeyName = "Local (No Key)"
			default:
				if masked != "local-no-key" {
					cur.KeyName = masked
				} else {
					cur.KeyName = "Local (No Key)"
				}
			}
			cur.Requests += requests
			cur.Errors += errorCount
			cur.PromptTokens += promptTok
			cur.CompletionTokens += complTok
			cur.CachedTokens += cachedTok
			cur.Cost += cost
			if timestamp > cur.LastUsed {
				cur.LastUsed = timestamp
			}
			resp.ByApiKey[bucketKey] = cur
		}

		if window.daily {
			var (
				dailyRows []string
				err       error
			)
			if window.sinceDateKey != "" {
				dailyRows, err = repo.GetUsageDailySince(window.sinceDateKey)
			} else {
				dailyRows, err = repo.GetUsageDailyRecent(window.days)
			}
			if err != nil {
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if len(dailyRows) == 0 && !window.since.IsZero() {
				// Fallback to raw usageHistory when usageDaily has not been populated
				// yet for an anchored calendar window (e.g. fresh DB or raw-only seed).
				agg, err := loadRawWindow(r.Context(), repo, window)
				if err != nil {
					handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
					return
				}
				applyRawAggregate(&resp, agg, nodeNameMap, connMap, keyNames, views)
			} else {
				for _, rowJSON := range dailyRows {
					var dayData map[string]any
					if err := json.Unmarshal([]byte(rowJSON), &dayData); err != nil {
						continue
					}
					// byKind: new daily rows carry it directly; older rows are
					// folded from byEndpoint so media stays separated even for
					// days written before the kind rollup existed.
					addKind := func(kind string, m map[string]any) {
						if kind == "" {
							kind = UsageKindLLM
						}
						cur := resp.ByKind[kind]
						cur.Requests += getMapInt(m, "requests")
						cur.Errors += getMapInt(m, "errors")
						cur.PromptTokens += getMapInt64(m, "promptTokens")
						cur.CompletionTokens += getMapInt64(m, "completionTokens")
						cur.CachedTokens += getMapInt64(m, "cachedTokens")
						cur.Cost += getMapFloat(m, "cost")
						resp.ByKind[kind] = cur
					}
					if bk, ok := dayData["byKind"].(map[string]any); ok && len(bk) > 0 {
						for kind, kVal := range bk {
							if km, ok := kVal.(map[string]any); ok {
								addKind(kind, km)
							}
						}
					} else if be, ok := dayData["byEndpoint"].(map[string]any); ok {
						for epKey, eVal := range be {
							em, ok := eVal.(map[string]any)
							if !ok {
								continue
							}
							endpoint, _ := em["endpoint"].(string)
							if endpoint == "" {
								endpoint = strings.Split(epKey, "|")[0]
							}
							addKind(usageKindFromEndpoint(endpoint), em)
						}
					}

					// byProvider
					if bp, ok := dayData["byProvider"].(map[string]any); ok {
						for prov, pVal := range bp {
							if pm, ok := pVal.(map[string]any); ok {
								cur := resp.ByProvider[prov]
								cur.Requests += getMapInt(pm, "requests")
								cur.Errors += getMapInt(pm, "errors")
								cur.PromptTokens += getMapInt64(pm, "promptTokens")
								cur.CompletionTokens += getMapInt64(pm, "completionTokens")
								cur.CachedTokens += getMapInt64(pm, "cachedTokens")
								cur.Cost += getMapFloat(pm, "cost")
								resp.ByProvider[prov] = cur
							}
						}
					}

					// byModel
					if bm, ok := dayData["byModel"].(map[string]any); ok && views.model {
						for mk, mVal := range bm {
							if mm, ok := mVal.(map[string]any); ok {
								rawModel, _ := mm["rawModel"].(string)
								prov, _ := mm["provider"].(string)
								if rawModel == "" {
									parts := strings.Split(mk, "|")
									rawModel = parts[0]
									if len(parts) > 1 && prov == "" {
										prov = parts[1]
									}
								}
								statsKey := rawModel
								if prov != "" {
									statsKey = rawModel + " (" + prov + ")"
								}
								displayName := prov
								if dn, ok := nodeNameMap[prov]; ok && dn != "" {
									displayName = dn
								}

								cur := resp.ByModel[statsKey]
								cur.RawModel = rawModel
								cur.Provider = displayName
								cur.Requests += getMapInt(mm, "requests")
								cur.Errors += getMapInt(mm, "errors")
								cur.PromptTokens += getMapInt64(mm, "promptTokens")
								cur.CompletionTokens += getMapInt64(mm, "completionTokens")
								cur.CachedTokens += getMapInt64(mm, "cachedTokens")
								cur.Cost += getMapFloat(mm, "cost")
								resp.ByModel[statsKey] = cur
							}
						}
					}

					// byCombo (new daily rows; legacy rows have no combo field)
					if bc, ok := dayData["byCombo"].(map[string]any); ok && views.model {
						for ck, cVal := range bc {
							if cm, ok := cVal.(map[string]any); ok {
								rawCombo, _ := cm["rawModel"].(string)
								if rawCombo == "" {
									rawCombo = strings.Split(ck, "|")[0]
								}
								statsKey := rawCombo + " (combo)"
								cur := resp.ByCombo[statsKey]
								cur.RawModel = rawCombo
								cur.Provider = "combo"
								cur.Requests += getMapInt(cm, "requests")
								cur.Errors += getMapInt(cm, "errors")
								cur.PromptTokens += getMapInt64(cm, "promptTokens")
								cur.CompletionTokens += getMapInt64(cm, "completionTokens")
								cur.CachedTokens += getMapInt64(cm, "cachedTokens")
								cur.Cost += getMapFloat(cm, "cost")
								resp.ByCombo[statsKey] = cur
							}
						}
					}
					// byAccount
					if ba, ok := dayData["byAccount"].(map[string]any); ok && views.account {
						for connID, aVal := range ba {
							if am, ok := aVal.(map[string]any); ok {
								rawModel, _ := am["rawModel"].(string)
								prov, _ := am["provider"].(string)
								accName := connMap[connID]
								if accName == "" {
									if len(connID) > 8 {
										accName = "Account " + connID[:8] + "..."
									} else {
										accName = "Account " + connID
									}
								}
								accountKey := rawModel + " (" + prov + " - " + accName + ")"
								displayName := prov
								if dn, ok := nodeNameMap[prov]; ok && dn != "" {
									displayName = dn
								}

								cur := resp.ByAccount[accountKey]
								cur.RawModel = rawModel
								cur.Provider = displayName
								cur.ConnectionID = connID
								cur.AccountName = accName
								cur.Requests += getMapInt(am, "requests")
								cur.Errors += getMapInt(am, "errors")
								cur.PromptTokens += getMapInt64(am, "promptTokens")
								cur.CompletionTokens += getMapInt64(am, "completionTokens")
								cur.CachedTokens += getMapInt64(am, "cachedTokens")
								cur.Cost += getMapFloat(am, "cost")
								resp.ByAccount[accountKey] = cur
							}
						}
					}

					// byApiKey. The daily payload carries no per-request timestamp
					// (the date is the row key), so LastUsed stays empty here — same
					// as the other daily branches.
					if bak, ok := dayData["byApiKey"].(map[string]any); ok && views.apiKey {
						for _, kVal := range bak {
							km, ok := kVal.(map[string]any)
							if !ok {
								continue
							}
							rawModel, _ := km["rawModel"].(string)
							prov, _ := km["provider"].(string)
							apiKey, _ := km["apiKey"].(string)
							displayName := prov
							if dn, ok := nodeNameMap[prov]; ok && dn != "" {
								displayName = dn
							}
							addAPIKeyUsage(
								apiKey, rawModel, prov, displayName, "",
								getMapInt(km, "requests"),
								getMapInt(km, "errors"),
								getMapInt64(km, "promptTokens"),
								getMapInt64(km, "completionTokens"),
								getMapInt64(km, "cachedTokens"),
								getMapFloat(km, "cost"),
							)
						}
					}

					// byEndpoint
					if be, ok := dayData["byEndpoint"].(map[string]any); ok && views.endpoint {
						for epKey, eVal := range be {
							if em, ok := eVal.(map[string]any); ok {
								endpoint, _ := em["endpoint"].(string)
								rawModel, _ := em["rawModel"].(string)
								prov, _ := em["provider"].(string)
								if endpoint == "" {
									parts := strings.Split(epKey, "|")
									endpoint = parts[0]
									if len(parts) > 1 && rawModel == "" {
										rawModel = parts[1]
									}
									if len(parts) > 2 && prov == "" {
										prov = parts[2]
									}
								}
								displayName := prov
								if dn, ok := nodeNameMap[prov]; ok && dn != "" {
									displayName = dn
								}

								cur := resp.ByEndpoint[epKey]
								cur.Endpoint = endpoint
								cur.RawModel = rawModel
								cur.Provider = displayName
								cur.Requests += getMapInt(em, "requests")
								cur.Errors += getMapInt(em, "errors")
								cur.PromptTokens += getMapInt64(em, "promptTokens")
								cur.CompletionTokens += getMapInt64(em, "completionTokens")
								cur.CachedTokens += getMapInt64(em, "cachedTokens")
								cur.Cost += getMapFloat(em, "cost")
								resp.ByEndpoint[epKey] = cur
							}
						}
					}
				}
			}
		} else {
			// Sub-day windows read raw history: a daily rollup cannot express
			// "since 14:00 yesterday".
			//
			// The fold is served from usageWindowCache, which builds a window's
			// aggregate once and then advances it from a delta. The first read
			// costs what the handler always cost; every poll after it reads only
			// the rows written since the previous poll.
			agg, err := loadRawWindow(r.Context(), repo, window)
			if err != nil {
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			applyRawAggregate(&resp, agg, nodeNameMap, connMap, keyNames, views)
		}

		if views.model && len(resp.ByModel) > 0 && repo != nil {
			cutoff := ""
			if !window.since.IsZero() {
				cutoff = window.since.UTC().Format("2006-01-02T15:04:05.000Z")
			} else if window.days > 0 {
				cutoff = time.Now().AddDate(0, 0, -window.days).UTC().Format("2006-01-02T15:04:05.000Z")
			}
			if tpsMap, err := repo.GetModelTPSSince(r.Context(), cutoff); err == nil && len(tpsMap) > 0 {
				for key, item := range resp.ByModel {
					if tps, ok := tpsMap[key]; ok && tps > 0 {
						item.AvgTps = &tps
						item.AvgSpeed = &tps
						resp.ByModel[key] = item
					} else if tps, ok := tpsMap[item.RawModel]; ok && tps > 0 {
						item.AvgTps = &tps
						item.AvgSpeed = &tps
						resp.ByModel[key] = item
					}
				}
			}
		}

		// Calculate total aggregates from byProvider
		applyUsageStatsTotals(&resp)

		// Build recent requests list (20 deduped from usageHistory)
		recentHistory, err := repo.GetRecentUsageHistory(60)
		if err != nil {
			handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		var dedupedRecent []usagetracker.RecentRequest
		seen := make(map[string]bool)
		for _, rh := range recentHistory {
			promptTok, complTok := translator.ResolveTokensCounts([]byte(rh.Tokens), rh.PromptTokens, rh.CompletionTokens)
			status := "ok"
			if rh.Status != "success" && rh.Status != "ok" && rh.Status != "" {
				status = rh.Status
			}
			isMedia := usageKindFromEndpoint(rh.Endpoint) != UsageKindLLM
			if !isMedia && promptTok == 0 && complTok == 0 && status == "ok" {
				continue
			}
			min := ""
			if len(rh.Timestamp) >= 16 {
				min = rh.Timestamp[:16]
			}
			k := rh.Model + "|" + rh.Provider + "|" + rh.Endpoint + "|" + strconv.FormatInt(promptTok, 10) + "|" + strconv.FormatInt(complTok, 10) + "|" + status + "|" + min
			if seen[k] {
				continue
			}
			seen[k] = true

			cachedTok := int(translator.CachedTokensFromJSON([]byte(rh.Tokens)))
			latencyMs, ttftMs := translator.RequestLatencyFromJSON([]byte(rh.Tokens))
			combo := usageComboFromMeta(rh.Meta)
			requested := combo
			if requested == "" {
				requested = rh.Model
			}

			dedupedRecent = append(dedupedRecent, usagetracker.RecentRequest{
				Timestamp:        rh.Timestamp,
				Model:            rh.Model,
				Provider:         rh.Provider,
				Endpoint:         rh.Endpoint,
				RequestedModel:   requested,
				ComboName:        combo,
				PromptTokens:     int(promptTok),
				CompletionTokens: int(complTok),
				CachedTokens:     cachedTok,
				Status:           status,
				LatencyMs:        latencyMs,
				TtftMs:           ttftMs,
			})
			if len(dedupedRecent) >= 20 {
				break
			}
		}
		dedupedRecent = enrichRecentRequests(repo, dedupedRecent, views)
		resp.RecentRequests = dedupedRecent

		handlerutil.WriteJSON(w, http.StatusOK, resp)
	}
}
