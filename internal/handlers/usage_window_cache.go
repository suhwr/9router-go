package handlers

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/translator"
)

const (
	// usageCacheTTL bounds how long an untouched entry is served. The dashboard
	// stops polling when the tab is hidden, so without this a window left open
	// through a quiet spell would pin a stale aggregate.
	usageCacheTTL = 5 * time.Minute
	// usageCacheMaxEntries bounds memory. The dashboard has one user-selected
	// window at a time; a bespoke client may cycle through many. Entries are
	// dropped wholesale at the cap rather than evicted one by one — the working
	// set is tiny and a miss is merely the old cost.
	usageCacheMaxEntries = 32
	// endOfTime sorts after every ledger timestamp.
	endOfTime = "9999"
)

type windowShape struct {
	// anchoredStart is set for a window whose start is fixed, such as `today`.
	// Every poll in that period shares the one instant, so the entry is keyed on
	// it and simply advanced.
	anchoredStart string
	// width is the span of a sliding window such as `24h` or `<n>h`. Its start
	// moves on every request, so the entry is keyed on the width instead.
	//
	// Keying on the start here was measured at 347 ms per poll against a 372 ms
	// cold read — the cache missed every time, which is the same as having no
	// cache at all.
	width time.Duration
}

func anchoredShape(start time.Time) windowShape {
	return windowShape{anchoredStart: start.UTC().Format(time.RFC3339)}
}

func slidingShape(width time.Duration) windowShape {
	return windowShape{width: width}
}

func (s windowShape) key() string {
	switch {
	case s.anchoredStart != "":
		return "anchored:" + s.anchoredStart
	case s.width > 0:
		return "sliding:" + s.width.String()
	default:
		return ""
	}
}

type rawTotals struct {
	requests         int
	errors           int
	promptTokens     int64
	completionTokens int64
	cachedTokens     int64
	cost             float64
	lastUsed         string
}

func (t *rawTotals) add(row db.UsageHistoryRow, promptTok, complTok, cachedTok int64) {
	if row.Status == "canceled" {
		return
	}
	t.requests++
	if row.Status != "ok" && row.Status != "success" && row.Status != "" {
		t.errors++
	}
	t.promptTokens += promptTok
	t.completionTokens += complTok
	t.cachedTokens += cachedTok
	t.cost += row.Cost
	if row.Timestamp > t.lastUsed {
		t.lastUsed = row.Timestamp
	}
}

type rawMeta struct {
	rawModel     string
	provider     string
	connectionID string
	apiKey       string
	endpoint     string
}

type rawAggregate struct {
	byProvider map[string]*rawTotals
	byKind     map[string]*rawTotals
	byModel    map[string]*rawTotals
	byCombo    map[string]*rawTotals
	byAccount  map[string]*rawTotals
	byAPIKey   map[string]*rawTotals
	byEndpoint map[string]*rawTotals

	providerMeta map[string]rawMeta
	modelMeta    map[string]rawMeta
	comboMeta    map[string]rawMeta
	accountMeta  map[string]rawMeta
	apiKeyMeta   map[string]rawMeta
	endpointMeta map[string]rawMeta
}

func newRawAggregate() *rawAggregate {
	return &rawAggregate{
		byProvider:   map[string]*rawTotals{},
		byKind:       map[string]*rawTotals{},
		byModel:      map[string]*rawTotals{},
		byCombo:      map[string]*rawTotals{},
		byAccount:    map[string]*rawTotals{},
		byAPIKey:     map[string]*rawTotals{},
		byEndpoint:   map[string]*rawTotals{},
		providerMeta: map[string]rawMeta{},
		modelMeta:    map[string]rawMeta{},
		comboMeta:    map[string]rawMeta{},
		accountMeta:  map[string]rawMeta{},
		apiKeyMeta:   map[string]rawMeta{},
		endpointMeta: map[string]rawMeta{},
	}
}

func bucket(m map[string]*rawTotals, key string) *rawTotals {
	t, ok := m[key]
	if !ok {
		t = &rawTotals{}
		m[key] = t
	}
	return t
}

func accountKey(model, provider, connectionID string) string {
	return model + "\x00" + provider + "\x00" + connectionID
}

func apiKeyBucketKey(apiKey string) string {
	if apiKey == "" || apiKey == "***" {
		return "local-no-key"
	}
	return apiKey
}

// foldRow folds one history row into the aggregate.
//
// Rows must arrive in ascending timestamp order. Float addition is not
// associative, so summing in a different order than the uncached handler did
// would drift the cost total in its last digits — a parity break users would
// read as a billing error.
func (a *rawAggregate) foldRow(row db.UsageHistoryRow) {
	promptTok, complTok := translator.ResolveTokensCounts([]byte(row.Tokens), row.PromptTokens, row.CompletionTokens)
	cachedTok := int64(translator.CachedTokensFromJSON([]byte(row.Tokens)))

	if row.Provider != "" {
		key := row.Provider
		bucket(a.byProvider, key).add(row, promptTok, complTok, cachedTok)
		a.providerMeta[key] = rawMeta{provider: row.Provider}
	}
	bucket(a.byKind, usageKindFromEndpoint(row.Endpoint)).add(row, promptTok, complTok, cachedTok)

	modelKey := row.Model
	if row.Provider != "" {
		modelKey = row.Model + " (" + row.Provider + ")"
	}
	bucket(a.byModel, modelKey).add(row, promptTok, complTok, cachedTok)
	a.modelMeta[modelKey] = rawMeta{rawModel: row.Model, provider: row.Provider}
	if combo := usageComboFromMeta(row.Meta); combo != "" {
		comboKey := combo + " (combo)"
		bucket(a.byCombo, comboKey).add(row, promptTok, complTok, cachedTok)
		a.comboMeta[comboKey] = rawMeta{rawModel: combo, provider: "combo"}
	}

	if row.ConnectionID != "" {
		key := accountKey(row.Model, row.Provider, row.ConnectionID)
		bucket(a.byAccount, key).add(row, promptTok, complTok, cachedTok)
		a.accountMeta[key] = rawMeta{
			rawModel:     row.Model,
			provider:     row.Provider,
			connectionID: row.ConnectionID,
		}
	}

	keyKey := apiKeyBucketKey(row.APIKey) + "|" + row.Model + "|" + row.Provider
	bucket(a.byAPIKey, keyKey).add(row, promptTok, complTok, cachedTok)
	a.apiKeyMeta[keyKey] = rawMeta{
		rawModel: row.Model,
		provider: row.Provider,
		apiKey:   apiKeyBucketKey(row.APIKey),
	}

	if row.Endpoint != "" {
		epKey := row.Endpoint + "|" + row.Model + "|" + row.Provider
		bucket(a.byEndpoint, epKey).add(row, promptTok, complTok, cachedTok)
		a.endpointMeta[epKey] = rawMeta{
			endpoint: row.Endpoint,
			rawModel: row.Model,
			provider: row.Provider,
		}
	}
}

func (a *rawAggregate) unfoldRow(row db.UsageHistoryRow) {
	promptTok, complTok := translator.ResolveTokensCounts([]byte(row.Tokens), row.PromptTokens, row.CompletionTokens)
	cachedTok := int64(translator.CachedTokensFromJSON([]byte(row.Tokens)))

	if row.Provider != "" {
		t := bucket(a.byProvider, row.Provider)
		subtractFrom(t, row, promptTok, complTok, cachedTok)
		if t.requests <= 0 {
			delete(a.byProvider, row.Provider)
			delete(a.providerMeta, row.Provider)
		} else if t.lastUsed == row.Timestamp {
			// The bucket keeps no per-row record, so the true newest timestamp
			// after this removal is not known here. Clearing it is honest —
			// "not recorded" rather than a value that may no longer exist — and
			// the next fold restores it.
			t.lastUsed = ""
		}
	}

	kindKey := usageKindFromEndpoint(row.Endpoint)
	kt := bucket(a.byKind, kindKey)
	subtractFrom(kt, row, promptTok, complTok, cachedTok)
	if kt.requests <= 0 {
		delete(a.byKind, kindKey)
	} else if kt.lastUsed == row.Timestamp {
		kt.lastUsed = ""
	}

	modelKey := row.Model
	if row.Provider != "" {
		modelKey = row.Model + " (" + row.Provider + ")"
	}
	t := bucket(a.byModel, modelKey)
	subtractFrom(t, row, promptTok, complTok, cachedTok)
	if t.requests <= 0 {
		delete(a.byModel, modelKey)
		delete(a.modelMeta, modelKey)
	} else if t.lastUsed == row.Timestamp {
		t.lastUsed = ""
	}
	if combo := usageComboFromMeta(row.Meta); combo != "" {
		comboKey := combo + " (combo)"
		ct := bucket(a.byCombo, comboKey)
		subtractFrom(ct, row, promptTok, complTok, cachedTok)
		if ct.requests <= 0 {
			delete(a.byCombo, comboKey)
			delete(a.comboMeta, comboKey)
		} else if ct.lastUsed == row.Timestamp {
			ct.lastUsed = ""
		}
	}

	if row.ConnectionID != "" {
		key := accountKey(row.Model, row.Provider, row.ConnectionID)
		t := bucket(a.byAccount, key)
		subtractFrom(t, row, promptTok, complTok, cachedTok)
		if t.requests <= 0 {
			delete(a.byAccount, key)
			delete(a.accountMeta, key)
		} else if t.lastUsed == row.Timestamp {
			t.lastUsed = ""
		}
	}

	keyKey := apiKeyBucketKey(row.APIKey) + "|" + row.Model + "|" + row.Provider
	t = bucket(a.byAPIKey, keyKey)
	subtractFrom(t, row, promptTok, complTok, cachedTok)
	if t.requests <= 0 {
		delete(a.byAPIKey, keyKey)
		delete(a.apiKeyMeta, keyKey)
	}

	if row.Endpoint != "" {
		epKey := row.Endpoint + "|" + row.Model + "|" + row.Provider
		t = bucket(a.byEndpoint, epKey)
		subtractFrom(t, row, promptTok, complTok, cachedTok)
		if t.requests <= 0 {
			delete(a.byEndpoint, epKey)
			delete(a.endpointMeta, epKey)
		} else if t.lastUsed == row.Timestamp {
			t.lastUsed = ""
		}
	}
}

func subtractFrom(t *rawTotals, row db.UsageHistoryRow, promptTok, complTok, cachedTok int64) {
	if row.Status == "canceled" {
		return
	}
	t.requests--
	if row.Status != "ok" && row.Status != "success" && row.Status != "" {
		t.errors--
	}
	t.promptTokens -= promptTok
	t.completionTokens -= complTok
	t.cachedTokens -= cachedTok
	t.cost -= row.Cost
}

// subtractOutOfWindow removes the already-folded rows a sliding window left
// behind. Rows past throughID were never folded, so they are not subtracted.
func (a *rawAggregate) subtractOutOfWindow(repo *db.Repo, oldCutoff, newCutoff string, throughID int64) error {
	if newCutoff <= oldCutoff {
		return nil
	}
	rows, err := repo.GetUsageHistoryBetween(oldCutoff, newCutoff, throughID)
	if err != nil {
		return err
	}
	// GetUsageHistoryBetween returns oldest-first; the subtraction is defined
	// newest-first.
	for i := len(rows) - 1; i >= 0; i-- {
		a.unfoldRow(rows[i])
	}
	return nil
}

// addErrors folds failed requests in. They live in their own table because the
// ledger records only what was billed.
func (a *rawAggregate) addErrors(rows []db.UsageErrorRow) {
	for _, row := range rows {
		add := func(m map[string]*rawTotals, metas map[string]rawMeta, key string, meta rawMeta) {
			t := bucket(m, key)
			t.requests += row.Errors
			t.errors += row.Errors
			t.lastUsed = max(t.lastUsed, row.LastUsed)
			metas[key] = meta
		}
		add(a.byProvider, a.providerMeta, row.Provider, rawMeta{provider: row.Provider})

		kindKey := usageKindFromEndpoint(row.Endpoint)
		kt := bucket(a.byKind, kindKey)
		kt.requests += row.Errors
		kt.errors += row.Errors
		kt.lastUsed = max(kt.lastUsed, row.LastUsed)

		meta := rawMeta{rawModel: row.Model, provider: row.Provider}
		modelKey := row.Model
		if row.Provider != "" {
			modelKey = row.Model + " (" + row.Provider + ")"
		}
		add(a.byModel, a.modelMeta, modelKey, meta)

		if row.ConnectionID != "" {
			meta := meta
			meta.connectionID = row.ConnectionID
			add(a.byAccount, a.accountMeta, accountKey(row.Model, row.Provider, row.ConnectionID), meta)
		}
		if row.Attributed() {
			keyMeta, endpointMeta := meta, meta
			keyMeta.apiKey = apiKeyBucketKey(row.APIKey)
			endpointMeta.endpoint = row.Endpoint
			add(a.byAPIKey, a.apiKeyMeta, keyMeta.apiKey+"|"+row.Model+"|"+row.Provider, keyMeta)
			add(a.byEndpoint, a.endpointMeta, row.Endpoint+"|"+row.Model+"|"+row.Provider, endpointMeta)
		}
	}
}

// loadRawWindow returns a raw-history window's billed and failed requests.
func loadRawWindow(ctx context.Context, repo *db.Repo, window usagePeriod) (*rawAggregate, error) {
	agg, err := rawWindows.getRawWindow(repo, window)
	if err != nil {
		return nil, err
	}
	failures, err := repo.GetUsageErrorsSince(ctx, window.since.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	agg.addErrors(failures)
	return agg, nil
}

type rawWindowEntry struct {
	agg *rawAggregate
	// watermark is the highest ledger row id this aggregate has folded in. It is
	// read before the fold and bounds it, so a row written meanwhile is left for
	// the next poll instead of being skipped or counted twice.
	watermark int64
	// oldestID is the ledger's lowest row id at the last fold. Retention moves
	// it, and the rows it deleted can no longer be subtracted.
	oldestID int64
	// cutoff is the window's lower bound at the time of the last fold. A sliding
	// window's bound moves forward between polls, and the rows it left behind
	// are subtracted from the aggregate rather than folded again.
	cutoff    string
	fetchedAt time.Time
}

type rawWindowCache struct {
	mu      sync.Mutex
	entries map[string]*rawWindowEntry
}

var rawWindows rawWindowCache

func (c *rawWindowCache) getRawWindow(repo *db.Repo, window usagePeriod) (*rawAggregate, error) {
	key := window.shape.key()
	if key == "" {
		return nil, fmt.Errorf("raw window cache: window %q is not a raw-history window", window.shape.key())
	}
	now := time.Now()
	cutoff := window.since.UTC().Format(time.RFC3339)

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.entries == nil || len(c.entries) >= usageCacheMaxEntries {
		c.entries = make(map[string]*rawWindowEntry, usageCacheMaxEntries)
	}

	oldestID, watermark, err := repo.GetUsageHistoryIDBounds()
	if err != nil {
		return nil, err
	}

	entry, ok := c.entries[key]
	if !ok || now.Sub(entry.fetchedAt) > usageCacheTTL ||
		// The ledger was pruned, swapped or truncated, so the cached totals may
		// describe rows that no longer exist.
		watermark < entry.watermark || oldestID != entry.oldestID ||
		// The window widened, so the cached aggregate is too narrow to advance.
		cutoff < entry.cutoff {
		// Read by timestamp, not by id: a short window over a long ledger would
		// otherwise walk every row ever written.
		rows, err := repo.GetUsageHistoryBetween(cutoff, endOfTime, watermark)
		if err != nil {
			return nil, err
		}
		entry = &rawWindowEntry{agg: newRawAggregate(), oldestID: oldestID}
		for _, row := range rows {
			entry.agg.foldRow(row)
		}
		c.entries[key] = entry
	} else {
		var rows []db.UsageHistoryRow
		if watermark > entry.watermark {
			if rows, err = repo.GetUsageHistoryAppended(entry.watermark, watermark, cutoff); err != nil {
				return nil, err
			}
		}
		if err := entry.agg.subtractOutOfWindow(repo, entry.cutoff, cutoff, entry.watermark); err != nil {
			return nil, err
		}
		for _, row := range rows {
			entry.agg.foldRow(row)
		}
	}
	entry.watermark, entry.cutoff, entry.fetchedAt = watermark, cutoff, now
	return snapshotOf(entry.agg), nil
}

func snapshotOf(a *rawAggregate) *rawAggregate {
	if a == nil {
		return nil
	}
	clone := &rawAggregate{
		byProvider:   copyBuckets(a.byProvider),
		byKind:       copyBuckets(a.byKind),
		byModel:      copyBuckets(a.byModel),
		byCombo:      copyBuckets(a.byCombo),
		byAccount:    copyBuckets(a.byAccount),
		byAPIKey:     copyBuckets(a.byAPIKey),
		byEndpoint:   copyBuckets(a.byEndpoint),
		providerMeta: maps.Clone(a.providerMeta),
		modelMeta:    maps.Clone(a.modelMeta),
		comboMeta:    maps.Clone(a.comboMeta),
		accountMeta:  maps.Clone(a.accountMeta),
		apiKeyMeta:   maps.Clone(a.apiKeyMeta),
		endpointMeta: maps.Clone(a.endpointMeta),
	}
	return clone
}

func copyBuckets(m map[string]*rawTotals) map[string]*rawTotals {
	out := make(map[string]*rawTotals, len(m))
	for k, v := range m {
		copied := *v
		out[k] = &copied
	}
	return out
}

func resetUsageWindowCache() {
	rawWindows.mu.Lock()
	rawWindows.entries = nil
	rawWindows.mu.Unlock()
}
