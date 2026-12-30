package db

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"
)

// SpamRequestInsert is one capture row. Ts is unix micros, the audit_log
// convention, so window comparisons stay integer-side on both engines.
type SpamRequestInsert struct {
	Ts         int64
	ClientIP   string
	Country    string
	MaskedKey  string
	Status     string
	StatusCode int
}

const spamInsert = `INSERT INTO spam_requests (ts, client_ip, country, masked_key, status, status_code)
	VALUES (?, ?, ?, ?, ?, ?)`

// InsertSpamRequestTx runs INSIDE WriteUsageBundle's transaction, so a usage
// row and its capture row always move together.
func InsertSpamRequestTx(ctx context.Context, tx *sql.Tx, s SpamRequestInsert) error {
	if _, err := tx.ExecContext(ctx, spamInsert, s.Ts, s.ClientIP, s.Country, s.MaskedKey, s.Status, s.StatusCode); err != nil {
		return fmt.Errorf("insert spam request: %w", err)
	}
	return nil
}

func (r *Repo) InsertSpamRequest(s SpamRequestInsert) error {
	_, err := r.db.ExecContext(context.Background(), spamInsert, s.Ts, s.ClientIP, s.Country, s.MaskedKey, s.Status, s.StatusCode)
	if err != nil {
		return fmt.Errorf("insert spam request: %w", err)
	}
	return nil
}

// SpamPeriodWindow maps a ranking period to a start boundary in unix micros.
// "all" is 0: no lower bound.
func SpamPeriodWindow(period string, now time.Time) int64 {
	switch period {
	case "24h":
		return now.Add(-24 * time.Hour).UnixMicro()
	case "30d":
		return now.Add(-30 * 24 * time.Hour).UnixMicro()
	case "7d":
		return now.Add(-7 * 24 * time.Hour).UnixMicro()
	default: // "all" and anything the handler let through
		return 0
	}
}

// SpamIPRow is one ranked client IP: volume first, then errors, then 429s —
// the same ordering Pro's ranking uses.
type SpamIPRow struct {
	IP         string   `json:"ip"`
	Country    string   `json:"country"`
	Requests   int64    `json:"requests"`
	Errors     int64    `json:"errors"`
	Rate429    int64    `json:"rate429"`
	UniqueKeys int64    `json:"uniqueKeys"`
	Keys       []string `json:"keys"`
	FirstSeen  int64    `json:"firstSeen"`
	LastSeen   int64    `json:"lastSeen"`
}

// SpamKeyRow is one ranked masked client key.
type SpamKeyRow struct {
	MaskedKey string `json:"apiKeyMasked"`
	Requests  int64  `json:"requests"`
	Errors    int64  `json:"errors"`
	Rate429   int64  `json:"rate429"`
	UniqueIPs int64  `json:"uniqueIps"`
	FirstSeen int64  `json:"firstSeen"`
	LastSeen  int64  `json:"lastSeen"`
}

// SpamTotals is the window's headline counters.
type SpamTotals struct {
	Requests   int64 `json:"requests"`
	Errors     int64 `json:"errors"`
	Rate429    int64 `json:"rate429"`
	UniqueIPs  int64 `json:"uniqueIps"`
	UniqueKeys int64 `json:"uniqueKeys"`
}

// SpamRanking is the windowed aggregation the endpoint spreads into its
// payload: {byIp, byKey, totals} — the same shape Pro's getSpamRanking returns.
type SpamRanking struct {
	ByIP   []SpamIPRow
	ByKey  []SpamKeyRow
	Totals SpamTotals
}

// spamPairAggregate reads the window once. There are few (address, key) pairs
// however many requests they made, so the rest is added up in memory.
const spamPairAggregate = `SELECT client_ip, masked_key,
		COALESCE(MAX(country), ''),
		COUNT(*),
		SUM(CASE WHEN status <> 'success' THEN 1 ELSE 0 END),
		SUM(CASE WHEN status_code = 429 THEN 1 ELSE 0 END),
		MIN(ts), MAX(ts)
	FROM spam_requests WHERE ts >= ?
	GROUP BY client_ip, masked_key`

const maxKeysPerIP = 10

func (r *Repo) GetSpamRanking(ctx context.Context, since int64, limit int) (SpamRanking, error) {
	out := SpamRanking{}
	rows, err := r.db.QueryContext(ctx, spamPairAggregate, since)
	if err != nil {
		return out, fmt.Errorf("spam ranking: %w", err)
	}
	defer func() { _ = rows.Close() }()

	byIP := map[string]*SpamIPRow{}
	byKey := map[string]*SpamKeyRow{}
	keysOf := map[string][]keyCount{}
	for rows.Next() {
		var ip, key, country string
		var n, errs, limited, first, last int64
		if err := rows.Scan(&ip, &key, &country, &n, &errs, &limited, &first, &last); err != nil {
			return out, fmt.Errorf("spam ranking: %w", err)
		}
		i := byIP[ip]
		if i == nil {
			i = &SpamIPRow{IP: ip, Keys: []string{}, FirstSeen: first}
			byIP[ip] = i
		}
		i.Country = max(i.Country, country)
		i.Requests += n
		i.Errors += errs
		i.Rate429 += limited
		i.UniqueKeys++
		i.FirstSeen, i.LastSeen = min(i.FirstSeen, first), max(i.LastSeen, last)
		if key != "" {
			keysOf[ip] = append(keysOf[ip], keyCount{key, n})
		}

		k := byKey[key]
		if k == nil {
			k = &SpamKeyRow{MaskedKey: key, FirstSeen: first}
			byKey[key] = k
		}
		k.Requests += n
		k.Errors += errs
		k.Rate429 += limited
		k.UniqueIPs++
		k.FirstSeen, k.LastSeen = min(k.FirstSeen, first), max(k.LastSeen, last)

		out.Totals.Requests += n
		out.Totals.Errors += errs
		out.Totals.Rate429 += limited
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("spam ranking: %w", err)
	}
	out.Totals.UniqueIPs, out.Totals.UniqueKeys = int64(len(byIP)), int64(len(byKey))

	out.ByIP = topRows(byIP, limit, func(a, b SpamIPRow) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(b.Errors, a.Errors),
			cmp.Compare(b.Rate429, a.Rate429), cmp.Compare(b.LastSeen, a.LastSeen), cmp.Compare(a.IP, b.IP))
	})
	out.ByKey = topRows(byKey, limit, func(a, b SpamKeyRow) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(b.Errors, a.Errors),
			cmp.Compare(b.Rate429, a.Rate429), cmp.Compare(b.LastSeen, a.LastSeen), cmp.Compare(a.MaskedKey, b.MaskedKey))
	})
	for i := range out.ByIP {
		keys := keysOf[out.ByIP[i].IP]
		slices.SortFunc(keys, func(a, b keyCount) int {
			return cmp.Or(cmp.Compare(b.n, a.n), cmp.Compare(a.key, b.key))
		})
		for _, k := range keys[:min(len(keys), maxKeysPerIP)] {
			out.ByIP[i].Keys = append(out.ByIP[i].Keys, k.key)
		}
	}
	return out, nil
}

type keyCount struct {
	key string
	n   int64
}

func topRows[T any](rows map[string]*T, limit int, order func(a, b T) int) []T {
	out := make([]T, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	slices.SortFunc(out, order)
	return out[:min(len(out), max(limit, 0))]
}

// SpamRecentRow is one entry of the recent-request log: client IP, country and
// the masked key only — the response can never carry a full key.
type SpamRecentRow struct {
	ID         int64  `json:"id"`
	Ts         int64  `json:"ts"`
	ClientIP   string `json:"clientIp"`
	Country    string `json:"country"`
	MaskedKey  string `json:"apiKeyMasked"`
	Status     string `json:"status"`
	StatusCode int    `json:"statusCode"`
}

const spamRecentQuery = `SELECT id, ts, client_ip, country, masked_key, status, status_code
	FROM spam_requests ORDER BY id DESC LIMIT ?`

func (r *Repo) GetRecentSpamLog(ctx context.Context, limit int) ([]SpamRecentRow, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.QueryContext(ctx, spamRecentQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("spam recent log: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []SpamRecentRow{}
	for rows.Next() {
		var row SpamRecentRow
		if err := rows.Scan(&row.ID, &row.Ts, &row.ClientIP, &row.Country, &row.MaskedKey, &row.Status, &row.StatusCode); err != nil {
			return nil, fmt.Errorf("spam recent log: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// DefaultSpamRequestRetention keeps one slack window past the longest
// selectable period (30d): rows older than that can never serve a read.
const DefaultSpamRequestRetention = 35 * 24 * time.Hour

// DefaultSpamRequestMaxRows bounds total spam_requests rows so a sustained
// traffic/DDoS burst cannot fill disk before the 35-day age cutoff fires.
const DefaultSpamRequestMaxRows = 250_000

func (r *Repo) PruneSpamRequestsCap(ctx context.Context, maxRows int) (int64, error) {
	if ctx == nil {
		return 0, fmt.Errorf("spam cap prune: nil context")
	}
	if maxRows <= 0 {
		return 0, nil
	}
	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM spam_requests`).Scan(&total); err != nil {
		return 0, fmt.Errorf("spam cap prune count: %w", err)
	}
	excess := total - int64(maxRows)
	if excess <= 0 {
		return 0, nil
	}
	removed := int64(0)
	for excess > 0 {
		if err := ctx.Err(); err != nil {
			return removed, fmt.Errorf("spam cap prune: %w", err)
		}
		chunk := min(excess, int64(retentionChunkSize))
		res, err := r.db.ExecContext(ctx, `DELETE FROM spam_requests WHERE id IN (
			SELECT id FROM spam_requests ORDER BY id ASC LIMIT ?
		)`, chunk)
		if err != nil {
			return removed, fmt.Errorf("spam cap prune: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return removed, fmt.Errorf("spam cap prune rows: %w", err)
		}
		if affected == 0 {
			break
		}
		removed += affected
		excess -= affected
	}
	return removed, nil
}

func (r *Repo) PruneSpamRequests(ctx context.Context, cutoff time.Time) (int64, error) {
	if ctx == nil {
		return 0, fmt.Errorf("spam prune: nil context")
	}
	removed := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return removed, fmt.Errorf("spam prune: %w", err)
		}
		res, err := r.db.ExecContext(ctx, `DELETE FROM spam_requests WHERE id IN (
			SELECT id FROM spam_requests WHERE ts < ? LIMIT ?
		)`, cutoff.UnixMicro(), retentionChunkSize)
		if err != nil {
			return removed, fmt.Errorf("spam prune: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return removed, fmt.Errorf("spam prune: read deleted count: %w", err)
		}
		removed += affected
		if affected < int64(retentionChunkSize) {
			return removed, nil
		}
	}
}
