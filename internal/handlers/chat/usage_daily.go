package chat

import (
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/shared"
	"9router/proxy/internal/log"
)

type dailyUsageRow struct {
	// memoMarker is written only by the memo's tests, to prove a returned row was
	// the cached one. Unexported fields are never marshaled, so it cannot reach
	// the stored row.
	memoMarker           bool
	Requests             int                                `json:"requests"`
	PromptTokens         int                                `json:"promptTokens"`
	CompletionTokens     int                                `json:"completionTokens"`
	CachedTokens         int                                `json:"cachedTokens"`
	Cost                 float64                            `json:"cost"`
	TotalPromptTokens    int                                `json:"totalPromptTokens"`
	TotalCompletionToken int                                `json:"totalCompletionTokens"`
	TotalRequests        int                                `json:"totalRequests"`
	Errors               int                                `json:"errors,omitzero"`
	ByProvider           map[string]dailyUsageBucket        `json:"byProvider"`
	ByKind               map[string]dailyUsageBucket        `json:"byKind,omitempty"`
	ByModel              map[string]dailyUsageModelBucket   `json:"byModel"`
	ByCombo              map[string]dailyUsageModelBucket   `json:"byCombo,omitempty"`
	ByApiKey             map[string]dailyUsageApiKeyBucket  `json:"byApiKey"`
	ByEndpoint           map[string]dailyUsageBucket        `json:"byEndpoint"`
	ByAccount            map[string]dailyUsageBucket        `json:"byAccount"`
	Providers            map[string]dailyUsageProviderBlock `json:"providers"`
}

type dailyUsageBucket struct {
	Requests         int     `json:"requests"`
	PromptTokens     int     `json:"promptTokens"`
	CompletionTokens int     `json:"completionTokens"`
	CachedTokens     int     `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	Errors           int     `json:"errors,omitzero"`
	Endpoint         string  `json:"endpoint,omitempty"`
	RawModel         string  `json:"rawModel,omitempty"`
	Provider         string  `json:"provider,omitempty"`
}

type dailyUsageModelBucket struct {
	Requests         int     `json:"requests"`
	PromptTokens     int     `json:"promptTokens"`
	CompletionTokens int     `json:"completionTokens"`
	CachedTokens     int     `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	Errors           int     `json:"errors,omitzero"`
	RawModel         string  `json:"rawModel,omitempty"`
	Provider         string  `json:"provider,omitempty"`
}

type dailyUsageApiKeyBucket struct {
	Requests         int     `json:"requests"`
	PromptTokens     int     `json:"promptTokens"`
	CompletionTokens int     `json:"completionTokens"`
	CachedTokens     int     `json:"cachedTokens"`
	Cost             float64 `json:"cost"`
	Errors           int     `json:"errors,omitzero"`
	RawModel         string  `json:"rawModel"`
	Provider         string  `json:"provider"`
	APIKey           string  `json:"apiKey"`
}

type dailyUsageProviderBlock struct {
	PromptTokens     int                        `json:"promptTokens"`
	CompletionTokens int                        `json:"completionTokens"`
	Requests         int                        `json:"requests"`
	Models           map[string]dailyUsageModel `json:"models"`
}

type dailyUsageModel struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	Requests         int `json:"requests"`
}

var dailyUsageMu sync.Mutex

var (
	dailyUsageMemoRepo *db.Repo
	// dailyUsageMemoDateKey and the rest are valid only for dailyUsageMemoRepo.
	// A row cached while reading one database must never be served for another:
	// a process that opens a second database (a test's fresh file, a tenant swap,
	// a reopen after a restore) would otherwise inherit the first one's totals.
	dailyUsageMemoDateKey string
	dailyUsageMemoData    *dailyUsageRow
	dailyUsageMemoAt      time.Time
)

var dailyUsageMemoTTL = time.Second

func (h *ChatHandler) readDailyUsageForUpdate(dateKey string) *dailyUsageRow {
	if dailyUsageMemoRepo == h.Repo && dailyUsageMemoData != nil &&
		dailyUsageMemoDateKey == dateKey &&
		time.Since(dailyUsageMemoAt) < dailyUsageMemoTTL {
		return dailyUsageMemoData
	}
	existing, err := h.Repo.GetUsageDaily(dateKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		// The merge writes the whole row back, so starting from an empty one
		// here would replace the day's totals with this single request.
		log.Error("usage", "read daily usage failed, request not counted", "error", err)
		return nil
	}
	memo := parseDailyData(existing)
	dailyUsageMemoRepo = h.Repo
	dailyUsageMemoDateKey = dateKey
	dailyUsageMemoData = memo
	dailyUsageMemoAt = time.Now()
	return memo
}

func (h *ChatHandler) writeDailyUsageForUpdate(dateKey string, data *dailyUsageRow) {
	dataJSON, err := json.Marshal(data)
	if err != nil {
		log.Error("usage", "marshal daily usage failed", "error", err)
		return
	}
	if err := h.Repo.UpsertUsageDaily(dateKey, string(dataJSON)); err != nil {
		log.Error("usage", "upsert daily usage failed", "error", err)
		dropDailyUsageMemo()
		return
	}
	dailyUsageMemoRepo = h.Repo
	dailyUsageMemoDateKey = dateKey
	dailyUsageMemoData = data
	dailyUsageMemoAt = time.Now()
}

func dropDailyUsageMemo() {
	dailyUsageMemoRepo = nil
	dailyUsageMemoDateKey = ""
	dailyUsageMemoData = nil
	dailyUsageMemoAt = time.Time{}
}

type dailyUsageDelta struct {
	provider         string
	model            string
	combo            string
	endpoint         string
	connectionID     string
	apiKey           string
	promptTokens     int
	completionTokens int
	cachedTokens     int
	cost             float64
}

func (h *ChatHandler) upsertDailyUsage(provider, model, endpoint, connectionID, apiKey string, promptTokens, completionTokens, cachedTokens int, cost float64) {
	h.upsertDailyUsageBatch([]dailyUsageDelta{{
		provider:         provider,
		model:            model,
		endpoint:         endpoint,
		connectionID:     connectionID,
		apiKey:           apiKey,
		promptTokens:     promptTokens,
		completionTokens: completionTokens,
		cachedTokens:     cachedTokens,
		cost:             cost,
	}})
}

func (h *ChatHandler) upsertDailyUsageBatch(items []dailyUsageDelta) {
	if len(items) == 0 {
		return
	}
	dailyUsageMu.Lock()
	defer dailyUsageMu.Unlock()

	dateKey := time.Now().UTC().Format("2006-01-02")
	data := h.readDailyUsageForUpdate(dateKey)
	if data == nil {
		return
	}

	for _, it := range items {
		provider := it.provider
		model := it.model
		endpoint := it.endpoint
		connectionID := it.connectionID
		apiKey := it.apiKey
		promptTokens := it.promptTokens
		completionTokens := it.completionTokens
		cachedTokens := it.cachedTokens
		cost := it.cost

		data.Requests++ // byApiKey
		data.PromptTokens += promptTokens
		data.CompletionTokens += completionTokens
		data.CachedTokens += cachedTokens
		data.Cost += cost

		data.TotalPromptTokens += promptTokens
		data.TotalCompletionToken += completionTokens
		data.TotalRequests++

		// byProvider
		if data.ByProvider == nil {
			data.ByProvider = make(map[string]dailyUsageBucket)
		}
		pp := data.ByProvider[provider]
		pp.Requests++ // byApiKey
		pp.PromptTokens += promptTokens
		pp.CompletionTokens += completionTokens
		pp.CachedTokens += cachedTokens
		pp.Cost += cost
		data.ByProvider[provider] = pp

		// byKind separates LLM chat from media lanes (moderation, STT, etc.)
		// so the dashboard can evaluate each category without mixing totals.
		if data.ByKind == nil {
			data.ByKind = make(map[string]dailyUsageBucket)
		}
		kind := usageKindForDaily(endpoint)
		kb := data.ByKind[kind]
		kb.Requests++
		kb.PromptTokens += promptTokens
		kb.CompletionTokens += completionTokens
		kb.CachedTokens += cachedTokens
		kb.Cost += cost
		data.ByKind[kind] = kb

		// byModel
		modelKey := model + "|" + provider
		if data.ByModel == nil {
			data.ByModel = make(map[string]dailyUsageModelBucket)
		}
		mm := data.ByModel[modelKey]
		mm.Requests++ // byApiKey
		mm.PromptTokens += promptTokens
		mm.CompletionTokens += completionTokens
		mm.CachedTokens += cachedTokens
		mm.Cost += cost
		if mm.RawModel == "" {
			mm.RawModel = model
		}
		if mm.Provider == "" {
			mm.Provider = provider
		}
		data.ByModel[modelKey] = mm
		if combo := strings.TrimSpace(it.combo); combo != "" {
			if data.ByCombo == nil {
				data.ByCombo = make(map[string]dailyUsageModelBucket)
			}
			ck := combo + "|combo"
			cb := data.ByCombo[ck]
			cb.Requests++
			cb.PromptTokens += promptTokens
			cb.CompletionTokens += completionTokens
			cb.CachedTokens += cachedTokens
			cb.Cost += cost
			cb.RawModel = combo
			cb.Provider = "combo"
			data.ByCombo[ck] = cb
		}

		// byApiKey
		apiKeyVal := maskAPIKey(apiKey)
		if apiKeyVal == "" {
			apiKeyVal = "local-no-key"
		}
		akKey := apiKeyVal + "|" + model + "|" + provider
		if data.ByApiKey == nil {
			data.ByApiKey = make(map[string]dailyUsageApiKeyBucket)
		}
		ak := data.ByApiKey[akKey]
		ak.Requests++ // byApiKey
		ak.PromptTokens += promptTokens
		ak.CompletionTokens += completionTokens
		ak.CachedTokens += cachedTokens
		ak.Cost += cost
		ak.RawModel = model
		ak.Provider = provider
		ak.APIKey = apiKeyVal
		data.ByApiKey[akKey] = ak

		// byEndpoint
		epKey := endpoint + "|" + model + "|" + provider
		if data.ByEndpoint == nil {
			data.ByEndpoint = make(map[string]dailyUsageBucket)
		}
		ep := data.ByEndpoint[epKey]
		ep.Requests++ // byApiKey
		ep.PromptTokens += promptTokens
		ep.CompletionTokens += completionTokens
		ep.CachedTokens += cachedTokens
		ep.Cost += cost
		if ep.Endpoint == "" {
			ep.Endpoint = endpoint
		}
		if ep.RawModel == "" {
			ep.RawModel = model
		}
		if ep.Provider == "" {
			ep.Provider = provider
		}
		data.ByEndpoint[epKey] = ep

		// byAccount
		if connectionID != "" {
			if data.ByAccount == nil {
				data.ByAccount = make(map[string]dailyUsageBucket)
			}
			acc := data.ByAccount[connectionID]
			acc.Requests++ // byApiKey
			acc.PromptTokens += promptTokens
			acc.CompletionTokens += completionTokens
			acc.CachedTokens += cachedTokens
			acc.Cost += cost
			if acc.RawModel == "" {
				acc.RawModel = model
			}
			if acc.Provider == "" {
				acc.Provider = provider
			}
			data.ByAccount[connectionID] = acc
		}

		// providers (legacy nested format)
		if data.Providers == nil {
			data.Providers = make(map[string]dailyUsageProviderBlock)
		}
		pd := data.Providers[provider]
		pd.PromptTokens += promptTokens
		pd.CompletionTokens += completionTokens
		pd.Requests++
		if pd.Models == nil {
			pd.Models = make(map[string]dailyUsageModel)
		}
		md := pd.Models[model]
		md.PromptTokens += promptTokens
		md.CompletionTokens += completionTokens
		md.Requests++
		pd.Models[model] = md
		data.Providers[provider] = pd
	}

	h.writeDailyUsageForUpdate(dateKey, data)
}

func parseDailyData(raw string) *dailyUsageRow {
	if raw == "" {
		return &dailyUsageRow{}
	}
	var row dailyUsageRow
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return &dailyUsageRow{}
	}
	return &row
}

func resolveCompressionMode(ts *shared.TokenSaverConfig) string {
	hasRTK := false
	hasCaveman := false
	hasPonytail := false
	hasADHD := false
	hasHeadroom := false
	hasDedup := false
	hasCompact := false
	hasCleanup := false

	if ts != nil {
		hasRTK = ts.RTKEnabled()
		hasCaveman = ts.CavemanEnabled()
		hasPonytail = ts.PonytailEnabled()
		hasADHD = ts.ADHDEnabled()
		hasHeadroom = ts.HeadroomEnabled()
		hasDedup = ts.DedupEnabled()
		hasCompact = ts.CompactEnabled()
		hasCleanup = ts.SafeCleanupEnabled()
	}

	personaCount := 0
	if hasCaveman {
		personaCount++
	}
	if hasPonytail {
		personaCount++
	}
	if hasADHD {
		personaCount++
	}

	// "stacked" means more than one distinct stage acted on the same request:
	// RTK, dedup, headroom and the style prompts are all separate stages.
	stageCount := personaCount
	if hasRTK {
		stageCount++
	}
	if hasDedup {
		stageCount++
	}
	if hasCompact {
		stageCount++
	}
	if hasCleanup {
		stageCount++
	}
	if hasHeadroom {
		stageCount++
	}
	if stageCount > 1 {
		return "stacked"
	}
	if hasHeadroom {
		return "headroom"
	}
	if hasRTK {
		return "rtk"
	}
	if hasDedup {
		return "dedup"
	}
	if hasCompact {
		return "compact"
	}
	if hasCleanup {
		return "cleanup"
	}
	if hasCaveman {
		return "caveman"
	}
	if hasADHD {
		return "adhd"
	}
	if hasPonytail {
		return "ponytail"
	}
	// Nothing was switched on, so no stage ran. "none" rather than "rtk":
	// the old fallback claimed RTK compressed a request on an instance where
	// RTK was off, which is the one mode an operator would never question.
	return "none"
}

func (h *ChatHandler) upsertDailyUsageError(provider, model, endpoint, connectionID, apiKey, status string) {
	if status == "canceled" {
		return
	}
	dailyUsageMu.Lock()
	defer dailyUsageMu.Unlock()
	dateKey := time.Now().UTC().Format("2006-01-02")
	data := h.readDailyUsageForUpdate(dateKey)
	if data == nil {
		return
	}
	data.Requests++
	data.TotalRequests++
	data.Errors++

	if data.ByProvider == nil {
		data.ByProvider = make(map[string]dailyUsageBucket)
	}
	pp := data.ByProvider[provider]
	pp.Requests++
	pp.Errors++
	data.ByProvider[provider] = pp
	if data.ByKind == nil {
		data.ByKind = make(map[string]dailyUsageBucket)
	}
	kind := usageKindForDaily(endpoint)
	kb := data.ByKind[kind]
	kb.Requests++
	kb.Errors++
	data.ByKind[kind] = kb

	modelKey := model + "|" + provider
	if data.ByModel == nil {
		data.ByModel = make(map[string]dailyUsageModelBucket)
	}
	mm := data.ByModel[modelKey]
	mm.Requests++
	mm.Errors++
	if mm.RawModel == "" {
		mm.RawModel = model
	}
	if mm.Provider == "" {
		mm.Provider = provider
	}
	data.ByModel[modelKey] = mm

	apiKeyVal := maskAPIKey(apiKey)
	if apiKeyVal == "" {
		apiKeyVal = "local-no-key"
	}
	akKey := apiKeyVal + "|" + model + "|" + provider
	if data.ByApiKey == nil {
		data.ByApiKey = make(map[string]dailyUsageApiKeyBucket)
	}
	ak := data.ByApiKey[akKey]
	ak.Requests++
	ak.Errors++
	ak.RawModel, ak.Provider, ak.APIKey = model, provider, apiKeyVal
	data.ByApiKey[akKey] = ak

	epKey := endpoint + "|" + model + "|" + provider
	if data.ByEndpoint == nil {
		data.ByEndpoint = make(map[string]dailyUsageBucket)
	}
	data.ByEndpoint[epKey] = countDailyError(data.ByEndpoint[epKey], endpoint, model, provider)

	if connectionID != "" {
		if data.ByAccount == nil {
			data.ByAccount = make(map[string]dailyUsageBucket)
		}
		data.ByAccount[connectionID] = countDailyError(data.ByAccount[connectionID], "", model, provider)
	}

	h.writeDailyUsageForUpdate(dateKey, data)
}

func countDailyError(b dailyUsageBucket, endpoint, model, provider string) dailyUsageBucket {
	b.Requests++
	b.Errors++
	if b.Endpoint == "" {
		b.Endpoint = endpoint
	}
	if b.RawModel == "" {
		b.RawModel = model
	}
	if b.Provider == "" {
		b.Provider = provider
	}
	return b
}

// usageKindForDaily mirrors handlers.usageKindFromEndpoint for the usageDaily
// writer, which lives in the chat package and cannot import handlers.
func usageKindForDaily(endpoint string) string {
	e := strings.ToLower(strings.TrimSpace(endpoint))
	if i := strings.IndexByte(e, '?'); i >= 0 {
		e = e[:i]
	}
	switch {
	case strings.Contains(e, "/audio/transcriptions"), strings.Contains(e, "/audio/translations"):
		return "stt"
	case strings.Contains(e, "/audio/speech"), strings.Contains(e, "/audio/music"), strings.Contains(e, "/audio/sound-generation"):
		return "tts"
	case strings.Contains(e, "/images/generations"), strings.Contains(e, "/images/edits"):
		return "image"
	case strings.Contains(e, "/videos/"):
		return "video"
	case strings.Contains(e, "embeddings"), strings.Contains(e, "/rerank"):
		return "embedding"
	case strings.Contains(e, "/moderations"):
		return "moderation"
	case strings.Contains(e, "/systemone"):
		return "systemone"
	case strings.Contains(e, "/web/fetch"), strings.Contains(e, "/scrape"):
		return "webFetch"
	case strings.Contains(e, "/search"):
		return "webSearch"
	default:
		return "llm"
	}
}
