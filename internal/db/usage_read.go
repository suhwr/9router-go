package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

const usageHistoryColumns = `SELECT timestamp, COALESCE(provider, ''), COALESCE(model, ''), COALESCE(connectionId, ''),
	       COALESCE(apiKey, ''), COALESCE(endpoint, ''), COALESCE(promptTokens, 0),
	       COALESCE(completionTokens, 0), COALESCE(cost, 0.0), COALESCE(status, 'ok'), COALESCE(tokens, '{}'),
	       COALESCE(meta, '{}')
		FROM usageHistory`

const (
	usageHistorySinceQuery = usageHistoryColumns + `
		WHERE timestamp >= ?
		ORDER BY timestamp DESC
	`
	usageHistoryBetweenQuery = usageHistoryColumns + `
		WHERE timestamp >= ? AND timestamp < ? AND id <= ?
		ORDER BY timestamp ASC
	`
	usageHistoryAppendedQuery = usageHistoryColumns + `
		WHERE id > ? AND id <= ? AND timestamp >= ?
		ORDER BY timestamp ASC
	`
	usageHistoryRecentQuery = usageHistoryColumns + `
		ORDER BY timestamp DESC
		LIMIT ?
	`
)

// UsageHistoryRow represents a record from the usageHistory table.
type UsageHistoryRow struct {
	Timestamp        string
	Provider         string
	Model            string
	ConnectionID     string
	APIKey           string
	Endpoint         string
	PromptTokens     int
	CompletionTokens int
	Cost             float64
	Status           string
	Tokens           string
	Meta             string
}

func (r *Repo) GetUsageDailyRecent(limit int) ([]string, error) {
	rows, err := r.db.QueryContext(context.Background(), `SELECT data FROM usageDaily ORDER BY dateKey DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent usageDaily: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var res []string
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, fmt.Errorf("scan usageDaily recent: %w", err)
		}
		res = append(res, data)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageDaily recent: %w", err)
	}
	return res, nil
}

// GetUsageDailySince returns all daily usage records with dateKey >= sinceDateKey
// (inclusive, YYYY-MM-DD), ordered newest first.
func (r *Repo) GetUsageDailySince(sinceDateKey string) ([]string, error) {
	rows, err := r.db.QueryContext(context.Background(), `SELECT data FROM usageDaily WHERE dateKey >= ? ORDER BY dateKey DESC`, sinceDateKey)
	if err != nil {
		return nil, fmt.Errorf("query usageDaily since %s: %w", sinceDateKey, err)
	}
	defer func() { _ = rows.Close() }()

	var res []string
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, fmt.Errorf("scan usageDaily since %s: %w", sinceDateKey, err)
		}
		res = append(res, data)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageDaily since %s: %w", sinceDateKey, err)
	}
	return res, nil
}

// UsageDailyRow is one usageDaily row: the local date key plus its aggregate
// payload. The chart endpoint needs the key (the existing
// GetUsageDailyRecent drops it), so this keeps both.
type UsageDailyRow struct {
	DateKey string
	Data    string
}

func (r *Repo) GetUsageDailyRange(limit int) ([]UsageDailyRow, error) {
	rows, err := r.db.Query(`SELECT dateKey, data FROM usageDaily ORDER BY dateKey DESC LIMIT ?`, limit) //nolint:noctx
	if err != nil {
		return nil, fmt.Errorf("query usageDaily range: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var res []UsageDailyRow
	for rows.Next() {
		var row UsageDailyRow
		if err := rows.Scan(&row.DateKey, &row.Data); err != nil {
			return nil, fmt.Errorf("scan usageDaily range: %w", err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageDaily range: %w", err)
	}
	return res, nil
}

// UsageChartRow is one usageHistory row as the chart needs it: the bucket
// timestamp, the model the family split is derived from, and the token and
// cost totals. The chart reads no other column — in particular not the tokens
// JSON — so it gets its own projection instead of the wide one the stats
// readers share.
type UsageChartRow struct {
	Timestamp        string
	Model            string
	PromptTokens     int
	CompletionTokens int
	Cost             float64
}

const usageChartSinceQuery = `SELECT timestamp, COALESCE(model, ''),
	       COALESCE(promptTokens, 0), COALESCE(completionTokens, 0), COALESCE(cost, 0.0)
	FROM usageHistory
	WHERE timestamp >= ?`

func (r *Repo) GetUsageHistoryChartSince(cutoff string) ([]UsageChartRow, error) {
	rows, err := r.db.Query(usageChartSinceQuery, cutoff) //nolint:noctx
	if err != nil {
		return nil, fmt.Errorf("query usageHistory chart since %s: %w", cutoff, err)
	}
	defer func() { _ = rows.Close() }()
	var res []UsageChartRow
	for rows.Next() {
		var row UsageChartRow
		if err := rows.Scan(&row.Timestamp, &row.Model, &row.PromptTokens,
			&row.CompletionTokens, &row.Cost); err != nil {
			return nil, fmt.Errorf("scan usageHistory chart since %s: %w", cutoff, err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageHistory chart since %s: %w", cutoff, err)
	}
	return res, nil
}

// UsageChartBucketRow is a SQL-grouped bucket (UTC hour prefix "YYYY-MM-DDTHH"
// or UTC day prefix "YYYY-MM-DD") and model aggregate served directly off the
// covering idx_uh_analytics index without scanning raw rows into Go memory.
type UsageChartBucketRow struct {
	Bucket           string
	Model            string
	PromptTokens     int64
	CompletionTokens int64
	Cost             float64
}

const usageChartHourlyGroupedQuery = `SELECT substr(timestamp, 1, 13), COALESCE(model, ''),
	       COALESCE(SUM(promptTokens), 0), COALESCE(SUM(completionTokens), 0), COALESCE(SUM(cost), 0.0)
	FROM usageHistory
	WHERE timestamp >= ?
	GROUP BY substr(timestamp, 1, 13), COALESCE(model, '')`

const usageChartDailyGroupedQuery = `SELECT substr(timestamp, 1, 10), COALESCE(model, ''),
	       COALESCE(SUM(promptTokens), 0), COALESCE(SUM(completionTokens), 0), COALESCE(SUM(cost), 0.0)
	FROM usageHistory
	WHERE timestamp >= ?
	GROUP BY substr(timestamp, 1, 10), COALESCE(model, '')`

func (r *Repo) queryUsageChartBuckets(query, cutoff, label string) ([]UsageChartBucketRow, error) {
	rows, err := r.db.Query(query, cutoff) //nolint:noctx
	if err != nil {
		return nil, fmt.Errorf("query usageHistory chart %s since %s: %w", label, cutoff, err)
	}
	defer func() { _ = rows.Close() }()
	var res []UsageChartBucketRow
	for rows.Next() {
		var row UsageChartBucketRow
		if err := rows.Scan(&row.Bucket, &row.Model, &row.PromptTokens, &row.CompletionTokens, &row.Cost); err != nil {
			return nil, fmt.Errorf("scan usageHistory chart %s since %s: %w", label, cutoff, err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageHistory chart %s since %s: %w", label, cutoff, err)
	}
	return res, nil
}

// GetUsageHistoryChartHourlySince returns UTC hour-grouped totals for rows at
// or after cutoff (RFC3339 UTC).
func (r *Repo) GetUsageHistoryChartHourlySince(cutoff string) ([]UsageChartBucketRow, error) {
	return r.queryUsageChartBuckets(usageChartHourlyGroupedQuery, cutoff, "hourly")
}

// GetUsageHistoryChartDailySince returns UTC day-grouped totals for rows at or
// after cutoff (RFC3339 UTC).
func (r *Repo) GetUsageHistoryChartDailySince(cutoff string) ([]UsageChartBucketRow, error) {
	return r.queryUsageChartBuckets(usageChartDailyGroupedQuery, cutoff, "daily")
}

func (r *Repo) GetUsageHistorySince(cutoff string) ([]UsageHistoryRow, error) {
	rows, err := r.db.QueryContext(context.Background(), usageHistorySinceQuery, cutoff)
	if err != nil {
		return nil, fmt.Errorf("query usageHistory since %s: %w", cutoff, err)
	}
	defer func() { _ = rows.Close() }()

	var res []UsageHistoryRow
	for rows.Next() {
		var row UsageHistoryRow
		if err := rows.Scan(
			&row.Timestamp, &row.Provider, &row.Model, &row.ConnectionID,
			&row.APIKey, &row.Endpoint, &row.PromptTokens, &row.CompletionTokens,
			&row.Cost, &row.Status, &row.Tokens, &row.Meta,
		); err != nil {
			return nil, fmt.Errorf("scan usageHistory since %s: %w", cutoff, err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageHistory since %s: %w", cutoff, err)
	}
	return res, nil
}

// GetUsageHistoryIDBounds returns the lowest and highest ledger row id, both 0
// when the ledger is empty.
func (r *Repo) GetUsageHistoryIDBounds() (lowest, highest int64, err error) {
	if err := r.db.QueryRowContext(context.Background(),
		`SELECT COALESCE((SELECT MIN(id) FROM usageHistory), 0), COALESCE((SELECT MAX(id) FROM usageHistory), 0)`,
	).Scan(&lowest, &highest); err != nil {
		return 0, 0, fmt.Errorf("read usageHistory id bounds: %w", err)
	}
	return lowest, highest, nil
}

// GetUsageHistoryBetween returns the rows timestamped in [from, until) whose id
// is at most throughID, oldest first.
func (r *Repo) GetUsageHistoryBetween(from, until string, throughID int64) ([]UsageHistoryRow, error) {
	return r.queryUsageHistory(usageHistoryBetweenQuery, from, until, throughID)
}

// GetUsageHistoryAppended returns the rows written after afterID, up to and
// including throughID, that are timestamped at or after cutoff, oldest first.
//
// It pages by id because a timestamp cannot: the ledger stores whole seconds, so
// "newer than the last timestamp seen" skips every row that lands later in the
// same second.
func (r *Repo) GetUsageHistoryAppended(afterID, throughID int64, cutoff string) ([]UsageHistoryRow, error) {
	return r.queryUsageHistory(usageHistoryAppendedQuery, afterID, throughID, cutoff)
}

func (r *Repo) queryUsageHistory(query string, args ...any) ([]UsageHistoryRow, error) {
	rows, err := r.db.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query usageHistory: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var res []UsageHistoryRow
	for rows.Next() {
		var row UsageHistoryRow
		if err := rows.Scan(&row.Timestamp, &row.Provider, &row.Model, &row.ConnectionID,
			&row.APIKey, &row.Endpoint, &row.PromptTokens, &row.CompletionTokens,
			&row.Cost, &row.Status, &row.Tokens, &row.Meta); err != nil {
			return nil, fmt.Errorf("scan usageHistory: %w", err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageHistory: %w", err)
	}
	return res, nil
}

// RecentRequestDetailRow is one recent requestDetails row reduced to the
// fields Recent Requests needs: status, latency, tokens and error message.
type RecentRequestDetailRow struct {
	Timestamp    string
	Provider     string
	Model        string
	Status       string
	LatencyTTFT  int64
	LatencyTotal int64
	TokensJSON   string
	Error        string
}

// GetRecentRequestDetails reads the newest requestDetails rows in one indexed
// pass (idx_rd_ts). It enriches old usageHistory rows with latency and lets
// failed requests — which intentionally do not write usageHistory — appear in
// the Recent Requests history.
func (r *Repo) GetRecentRequestDetails(limit int) ([]RecentRequestDetailRow, error) {
	if limit <= 0 {
		limit = 60
	}
	rows, err := r.db.QueryContext(context.Background(), `
		SELECT timestamp, COALESCE(provider, ''), COALESCE(model, ''), COALESCE(status, ''),
		       CAST(COALESCE(CAST(json_extract(data, '$.latency.ttft') AS INTEGER), 0) AS INTEGER),
		       CAST(COALESCE(CAST(json_extract(data, '$.latency.total') AS INTEGER), 0) AS INTEGER),
		       COALESCE(json_extract(data, '$.tokens'), '{}'),
		       COALESCE(json_extract(data, '$.response.error'), COALESCE(json_extract(data, '$.error'), ''))
		FROM requestDetails
		ORDER BY timestamp DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent request details: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var res []RecentRequestDetailRow
	for rows.Next() {
		var row RecentRequestDetailRow
		if err := rows.Scan(&row.Timestamp, &row.Provider, &row.Model, &row.Status,
			&row.LatencyTTFT, &row.LatencyTotal, &row.TokensJSON, &row.Error); err != nil {
			return nil, fmt.Errorf("scan recent request detail: %w", err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recent request details: %w", err)
	}
	return res, nil
}

// GetRecentUsageHistory returns the latest N usage history records.
func (r *Repo) GetRecentUsageHistory(limit int) ([]UsageHistoryRow, error) {
	rows, err := r.db.QueryContext(context.Background(), usageHistoryRecentQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent usageHistory: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var res []UsageHistoryRow
	for rows.Next() {
		var row UsageHistoryRow
		if err := rows.Scan(
			&row.Timestamp, &row.Provider, &row.Model, &row.ConnectionID,
			&row.APIKey, &row.Endpoint, &row.PromptTokens, &row.CompletionTokens,
			&row.Cost, &row.Status, &row.Tokens, &row.Meta,
		); err != nil {
			return nil, fmt.Errorf("scan recent usageHistory: %w", err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recent usageHistory: %w", err)
	}
	return res, nil
}

// UsageByRunRow is one usageHistory call tagged with the queried run id
// (#2712). The token splits come off the row's tokens JSON, the same payload
// the dashboard bills from; RequestID is the ledger row's own id, the
// per-request correlation key this fork's single ledger carries.
type UsageByRunRow struct {
	Timestamp           string
	Provider            string
	Model               string
	TokensInput         int
	TokensOutput        int
	TokensCacheRead     int
	TokensCacheCreation int
	TokensReasoning     int
	AmountUSD           float64
	RequestID           string
}

const usageByRunQuery = `SELECT id, timestamp, COALESCE(provider, ''), COALESCE(model, ''),
       COALESCE(promptTokens, 0), COALESCE(completionTokens, 0), COALESCE(cost, 0.0), COALESCE(tokens, '{}')
	FROM usageHistory
	WHERE sessionTag = ?
	ORDER BY timestamp DESC, id DESC`

func (r *Repo) GetUsageByRunTag(runTag string) ([]UsageByRunRow, error) {
	if runTag == "" {
		return nil, nil
	}
	rows, err := r.db.Query(usageByRunQuery, runTag) //nolint:noctx
	if err != nil {
		return nil, fmt.Errorf("query usageHistory by run tag: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var res []UsageByRunRow
	for rows.Next() {
		var (
			row      UsageByRunRow
			id       int64
			tokensJS string
		)
		if err := rows.Scan(&id, &row.Timestamp, &row.Provider, &row.Model,
			&row.TokensInput, &row.TokensOutput, &row.AmountUSD, &tokensJS); err != nil {
			return nil, fmt.Errorf("scan usageHistory by run tag: %w", err)
		}
		row.RequestID = strconv.FormatInt(id, 10)
		row.TokensCacheRead = extractCachedTokens(tokensJS)
		row.TokensCacheCreation, row.TokensReasoning = tokenSplitExtras(tokensJS)
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usageHistory by run tag: %w", err)
	}
	return res, nil
}

func tokenSplitExtras(raw string) (cacheCreation, reasoning int) {
	if raw == "" {
		return 0, 0
	}
	var tokens struct {
		CacheCreation *float64 `json:"cache_creation_input_tokens"`
		Reasoning     *float64 `json:"reasoning_tokens"`
	}
	if json.Unmarshal([]byte(raw), &tokens) != nil {
		return 0, 0
	}
	if tokens.CacheCreation != nil && *tokens.CacheCreation > 0 {
		cacheCreation = int(*tokens.CacheCreation)
	}
	if tokens.Reasoning != nil && *tokens.Reasoning > 0 {
		reasoning = int(*tokens.Reasoning)
	}
	return cacheCreation, reasoning
}

func extractCachedTokens(raw string) int {
	if raw == "" {
		return 0
	}
	var usage struct {
		CachedTokens          *float64 `json:"cached_tokens"`
		CacheReadInputTokens  *float64 `json:"cache_read_input_tokens"`
		PromptEvalCachedCount *float64 `json:"prompt_eval_cached_count"`
		PromptTokensDetails   *struct {
			CachedTokens *float64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		InputTokensDetails *struct {
			CachedTokens *float64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	}
	if json.Unmarshal([]byte(raw), &usage) != nil {
		return 0
	}
	var promptCached *float64
	if usage.PromptTokensDetails != nil {
		promptCached = usage.PromptTokensDetails.CachedTokens
	}
	var inputCached *float64
	if usage.InputTokensDetails != nil {
		inputCached = usage.InputTokensDetails.CachedTokens
	}
	for _, candidate := range []*float64{
		usage.CachedTokens,
		usage.CacheReadInputTokens,
		promptCached,
		inputCached,
		usage.PromptEvalCachedCount,
	} {
		if candidate != nil && *candidate >= 0 {
			return int(*candidate)
		}
	}
	return 0
}

func getMapIntVal(m map[string]any, key string) int {
	if v, ok := m[key]; ok {
		if n, ok := v.(float64); ok {
			return int(n)
		}
		if n, ok := v.(int); ok {
			return n
		}
	}
	return 0
}

func getMapFloatVal(m map[string]any, key string) float64 {
	if v, ok := m[key]; ok {
		if n, ok := v.(float64); ok {
			return n
		}
		if n, ok := v.(int); ok {
			return float64(n)
		}
	}
	return 0
}

func getNestedMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key]; ok {
		if sub, ok := v.(map[string]any); ok {
			return sub
		}
	}
	return make(map[string]any)
}
