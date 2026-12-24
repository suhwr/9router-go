package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Failed requests never reach usageHistory: that table is the billing ledger,
// and a failure spends nothing. The only per-request trace of one used to be its
// requestDetails row, which retention cuts to the newest few thousand every six
// hours, so a "today" error total read from there dropped by hundreds whenever
// a pass ran. usageErrors is the durable count: one row per minute and
// attribution, pruned on the same cutoff as usageHistory so a success total and
// the error total beside it always describe the same window.

const usageErrorBucketLayout = "2006-01-02T15:04:00Z"

const usageErrorsBackfillKey = "migration_usage_errors_backfill_done"

// UsageErrorKey is what one failure is attributed to. The key fields hold the
// same masked forms usageHistory stores, so the two tables group alike.
type UsageErrorKey struct {
	Provider     string
	Model        string
	ConnectionID string
	APIKey       string
	ClientKey    string
	Endpoint     string
}

// Attributed reports whether the row names the request's endpoint. Rows
// backfilled from usageDaily know only provider and model, and counting them
// under "no API key" would blame local traffic for them.
func (k UsageErrorKey) Attributed() bool { return k.Endpoint != "" }

// UsageErrorRow is one attribution's failure count over a window.
type UsageErrorRow struct {
	UsageErrorKey
	Errors   int
	LastUsed string
}

// RecordUsageError counts one failed request in its minute bucket.
func (r *Repo) RecordUsageError(at time.Time, key UsageErrorKey) error {
	_, err := r.db.ExecContext(context.Background(), usageErrorUpsert,
		at.UTC().Format(usageErrorBucketLayout), key.Provider, key.Model, key.ConnectionID,
		key.APIKey, key.ClientKey, key.Endpoint, 1)
	if err != nil {
		return fmt.Errorf("record usage error: %w", err)
	}
	return nil
}

const usageErrorUpsert = `INSERT INTO usageErrors (bucket, provider, model, connectionId, apiKey, clientKey, endpoint, errors)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(bucket, provider, model, connectionId, apiKey, clientKey, endpoint)
	DO UPDATE SET errors = usageErrors.errors + excluded.errors`

const usageErrorsSinceQuery = `SELECT provider, model, connectionId, apiKey, clientKey, endpoint, SUM(errors), MAX(bucket)
	FROM usageErrors
	WHERE bucket >= ?
	GROUP BY provider, model, connectionId, apiKey, clientKey, endpoint`

// GetUsageErrorsSince returns the failures recorded at or after since, an
// RFC3339 instant or "" for all of them. The window opens on the minute since
// falls in.
func (r *Repo) GetUsageErrorsSince(ctx context.Context, since string) ([]UsageErrorRow, error) {
	rows, err := r.db.QueryContext(ctx, usageErrorsSinceQuery, usageErrorBucket(since))
	if err != nil {
		return nil, fmt.Errorf("query usage errors since %s: %w", since, err)
	}
	defer func() { _ = rows.Close() }()

	var res []UsageErrorRow
	for rows.Next() {
		var row UsageErrorRow
		if err := rows.Scan(&row.Provider, &row.Model, &row.ConnectionID, &row.APIKey,
			&row.ClientKey, &row.Endpoint, &row.Errors, &row.LastUsed); err != nil {
			return nil, fmt.Errorf("scan usage errors: %w", err)
		}
		res = append(res, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage errors: %w", err)
	}
	return res, nil
}

func usageErrorBucket(ts string) string {
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ts
	}
	return at.UTC().Format(usageErrorBucketLayout)
}

// addUsageErrors folds the window's failures into rows already grouped from
// usageHistory. A failed request is a request, so it raises both counts.
func (r *Repo) addUsageErrors(since string, rows []UsageGroupRow, byModel bool) ([]UsageGroupRow, error) {
	failures, err := r.GetUsageErrorsSince(context.Background(), since)
	if err != nil {
		return nil, err
	}
	type groupKey struct{ provider, model string }
	index := make(map[groupKey]int, len(rows))
	for i, row := range rows {
		index[groupKey{row.Provider, row.Model}] = i
	}
	for _, f := range failures {
		key := groupKey{provider: f.Provider}
		if byModel {
			key.model = f.Model
		}
		i, ok := index[key]
		if !ok {
			i = len(rows)
			index[key] = i
			rows = append(rows, UsageGroupRow{Provider: key.provider, Model: key.model})
		}
		rows[i].Requests += f.Errors
		rows[i].Errors += f.Errors
		rows[i].LastUsed = max(rows[i].LastUsed, f.LastUsed)
	}
	return rows, nil
}

func (r *Repo) addClientKeyErrors(since string, rows []UsageClientKeyRow) ([]UsageClientKeyRow, error) {
	failures, err := r.GetUsageErrorsSince(context.Background(), since)
	if err != nil {
		return nil, err
	}
	index := make(map[string]int, len(rows))
	for i, row := range rows {
		index[row.ClientKey] = i
	}
	for _, f := range failures {
		if !f.Attributed() {
			continue
		}
		i, ok := index[f.ClientKey]
		if !ok {
			i = len(rows)
			index[f.ClientKey] = i
			rows = append(rows, UsageClientKeyRow{ClientKey: f.ClientKey})
		}
		rows[i].Requests += f.Errors
		rows[i].Errors += f.Errors
		rows[i].LastUsed = max(rows[i].LastUsed, f.LastUsed)
	}
	return rows, nil
}

// renameUsageErrors moves a provider's counts to its new id. The provider is part
// of the primary key, so counts already under the new id are added to, which a
// plain UPDATE would reject.
func renameUsageErrors(tx *sql.Tx, oldID, newID string) error {
	if _, err := tx.Exec(`INSERT INTO usageErrors (bucket, provider, model, connectionId, apiKey, clientKey, endpoint, errors)
		SELECT bucket, ?, model, connectionId, apiKey, clientKey, endpoint, errors FROM usageErrors WHERE provider = ?
		ON CONFLICT(bucket, provider, model, connectionId, apiKey, clientKey, endpoint)
		DO UPDATE SET errors = usageErrors.errors + excluded.errors`, newID, oldID); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM usageErrors WHERE provider = ?`, oldID)
	return err
}

func (r *Repo) pruneUsageErrors(ctx context.Context, cutoff string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM usageErrors WHERE bucket < ?`, usageErrorBucket(cutoff)); err != nil {
		return fmt.Errorf("prune usageErrors: %w", err)
	}
	return nil
}

// BackfillUsageErrors seeds usageErrors once from the usageDaily rollup, for the
// days usageHistory still covers. Without it an upgrade would show the current
// day's error total restarting from zero.
//
// The rollup knows how many requests failed per day, provider and model, but not
// when. The count is spread evenly over the day's hours (the elapsed ones, for
// today), so calendar-day totals are exact and a sliding window over a
// backfilled day is an estimate.
func BackfillUsageErrors(ctx context.Context, conn *sql.DB, now time.Time) error {
	now = now.UTC()
	bind := func(query string) string {
		if engineOfHandle(conn) == EnginePostgres {
			return rebindQuery(query)
		}
		return query
	}

	var done string
	err := conn.QueryRowContext(ctx, bind(`SELECT value FROM _meta WHERE key = ?`), usageErrorsBackfillKey).Scan(&done)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("backfill usageErrors: read marker: %w", err)
	}

	today := now.Format(time.DateOnly)
	from := today
	var oldest string
	if err := conn.QueryRowContext(ctx, `SELECT COALESCE(MIN(timestamp), '') FROM usageHistory`).Scan(&oldest); err != nil {
		return fmt.Errorf("backfill usageErrors: read ledger start: %w", err)
	}
	if len(oldest) >= len(time.DateOnly) {
		from = min(from, oldest[:len(time.DateOnly)])
	}
	days, err := readDailyErrors(ctx, conn, bind(`SELECT dateKey, data FROM usageDaily WHERE dateKey >= ?`), from)
	if err != nil {
		return err
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("backfill usageErrors: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after a successful Commit
	for _, day := range days {
		hours := 24
		if day.date == today {
			hours = now.Hour() + 1
		}
		for hour := range hours {
			count := day.errors / hours
			if hour < day.errors%hours {
				count++
			}
			if count == 0 {
				continue
			}
			bucket := fmt.Sprintf("%sT%02d:00:00Z", day.date, hour)
			if _, err := tx.ExecContext(ctx, bind(usageErrorUpsert),
				bucket, day.provider, day.model, "", "", "", "", count); err != nil {
				return fmt.Errorf("backfill usageErrors %s: %w", day.date, err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		bind(`INSERT INTO _meta (key, value) VALUES (?, 'true') ON CONFLICT (key) DO NOTHING`), usageErrorsBackfillKey); err != nil {
		return fmt.Errorf("backfill usageErrors: write marker: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("backfill usageErrors: commit: %w", err)
	}
	return nil
}

type dailyErrors struct {
	date, provider, model string
	errors                int
}

func readDailyErrors(ctx context.Context, conn *sql.DB, query, from string) ([]dailyErrors, error) {
	rows, err := conn.QueryContext(ctx, query, from)
	if err != nil {
		return nil, fmt.Errorf("backfill usageErrors: read usageDaily: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []dailyErrors
	for rows.Next() {
		var date, data string
		if err := rows.Scan(&date, &data); err != nil {
			return nil, fmt.Errorf("backfill usageErrors: scan usageDaily: %w", err)
		}
		var day struct {
			ByModel map[string]struct {
				Errors   int    `json:"errors"`
				RawModel string `json:"rawModel"`
				Provider string `json:"provider"`
			} `json:"byModel"`
		}
		// One unreadable day costs that day's estimate, not the startup.
		if json.Unmarshal([]byte(data), &day) != nil {
			continue
		}
		for _, m := range day.ByModel {
			if m.Errors > 0 {
				out = append(out, dailyErrors{date: date, provider: m.Provider, model: m.RawModel, errors: m.Errors})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backfill usageErrors: iterate usageDaily: %w", err)
	}
	return out, nil
}
