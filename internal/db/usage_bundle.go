package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// UsageBundleWrite is one request's row writes. The request's usageHistory row
// and its requestDetails row are written together, in one transaction: today
// each is its own auto-committed statement, so every logged request pays two
// prepares, two commits and two round-trips through the pool, and a crash
// between them leaves a history row with no detail beside it.
//
// Detail may be nil: request-detail logging is a settings decision, so most
// requests in a logs-off deployment write only the history row and pay nothing
// extra for the bundle.
type UsageBundleWrite struct {
	Provider       string
	Model          string
	ConnectionID   string
	APIKey         string
	Endpoint       string
	PromptTokens   int
	CompletionTkns int
	Cost           float64
	Status         string
	TotalTokens    int
	Meta           string
	TokensJSON     string
	ClientKey      string
	// Tags is the comma-joined normalized tag set the request was answered
	// under (#2716): the tag-dimension half of the budget read matches on it.
	// Empty for a request with no tags, which every pre-feature row carries.
	Tags string
	// SessionTag is the client's per-run cost tag (#2712), the verbatim value
	// of the x-omniroute-session-id header. Empty for an untagged request,
	// which every pre-feature row carries.
	SessionTag string
	// Session is the request's agent-session contribution (#2710). When set,
	// the counters upsert inside THIS transaction, so a usage row and its
	// session aggregates always move together. Nil for callers that have no
	// session attribution (migrations, fixtures).
	Session *AgentSessionUpsert
	// Spam is the request's per-request spam capture row (issue #2661). When
	// set, it inserts INSIDE this transaction, so a usage row and its capture
	// row always move together. Nil for callers with no client attribution
	// (migrations, fixtures, requests that bypassed the capture middleware).
	Spam     *SpamRequestInsert
	DetailID string
	// DetailData is the marshaled row as bytes, not a string: the caller's
	// json.Marshal returns a buffer nobody else touches, and converting it to a
	// string copied the whole row — 4.51MB of the request path in the measured
	// rig, and more in production where a detail row carries its ~20KB payload.
	// The statement casts it back to text, so the column's storage type is
	// unchanged; see TestWriteUsageBundleStoresTextNotBlob.
	DetailData []byte
	// DetailPreSealed indicates DetailData already has its sensitive fields
	// ("request", "response", "attempts") sealed under the "sealed" key in
	// single-pass encoding, so prepareBundleDetail can skip decode+re-encode.
	DetailPreSealed bool
}

func (r *Repo) prepareBundleDetail(b UsageBundleWrite) ([]byte, error) {
	detail := b.DetailData
	if b.DetailID != "" && !b.DetailPreSealed && r.sealingEnabled() {
		sealed, err := r.sealFields(detailPurpose, string(b.DetailData), detailSecretFields)
		if err != nil {
			return nil, fmt.Errorf("request detail %s: %w", b.DetailID, err)
		}
		detail = []byte(sealed)
	}
	return detail, nil
}

func writeUsageBundleTx(tx *sql.Tx, b UsageBundleWrite, detail []byte) error {
	timestamp := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.Exec(
		`INSERT INTO usageHistory (timestamp, provider, model, connectionId, apiKey, clientKey, endpoint, promptTokens, completionTokens, cost, status, tokens, meta, tags, sessionTag)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		timestamp, b.Provider, b.Model, b.ConnectionID, b.APIKey, b.ClientKey, b.Endpoint,
		b.PromptTokens, b.CompletionTkns, b.Cost, b.Status, b.TokensJSON, b.Meta, b.Tags, b.SessionTag,
	); err != nil {
		return fmt.Errorf("insert usage history: %w", err)
	}

	if b.Session != nil {
		if err := recordAgentSessionTx(context.Background(), tx, *b.Session); err != nil {
			return fmt.Errorf("insert agent session: %w", err)
		}
	}

	if b.Spam != nil {
		if err := InsertSpamRequestTx(context.Background(), tx, *b.Spam); err != nil {
			return fmt.Errorf("insert spam request: %w", err)
		}
	}

	if b.DetailID != "" {
		detailTS := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		if _, err := tx.Exec(
			// CAST is load-bearing: a []byte bound directly lands as
			// typeof(data)='blob' and stops comparing equal to a string, which
			// would break every WHERE data = ? the dashboard runs.
			`INSERT INTO requestDetails (id, timestamp, provider, model, connectionId, status, data) VALUES (?, ?, ?, ?, ?, ?, CAST(? AS TEXT)) ON CONFLICT(id) DO NOTHING`,
			b.DetailID, detailTS, b.Provider, b.Model, b.ConnectionID, b.Status, detail,
		); err != nil {
			return fmt.Errorf("insert request detail %s: %w", b.DetailID, err)
		}
	}
	return nil
}

func (r *Repo) WriteUsageBundle(b UsageBundleWrite) error {
	detail, err := r.prepareBundleDetail(b)
	if err != nil {
		return err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("begin usage bundle: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := writeUsageBundleTx(tx, b, detail); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit usage bundle: %w", err)
	}
	committed = true
	return nil
}

// usageBundleMultiRowChunk bounds multi-row INSERT statements so bind params
// stay below SQLite's historical 999-parameter ceiling (64 * 15 = 960 <= 999).
const usageBundleMultiRowChunk = 64

func execMultiRowUsageHistory(tx *sql.Tx, bundles []UsageBundleWrite, timestamp string) error {
	for start := 0; start < len(bundles); start += usageBundleMultiRowChunk {
		end := start + usageBundleMultiRowChunk
		if end > len(bundles) {
			end = len(bundles)
		}
		chunk := bundles[start:end]
		var sb strings.Builder
		sb.Grow(200 + len(chunk)*48)
		sb.WriteString(`INSERT INTO usageHistory (timestamp, provider, model, connectionId, apiKey, clientKey, endpoint, promptTokens, completionTokens, cost, status, tokens, meta, tags, sessionTag) VALUES `)
		args := make([]any, 0, len(chunk)*15)
		for i, b := range chunk {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
			args = append(args,
				timestamp, b.Provider, b.Model, b.ConnectionID, b.APIKey, b.ClientKey, b.Endpoint,
				b.PromptTokens, b.CompletionTkns, b.Cost, b.Status, b.TokensJSON, b.Meta, b.Tags, b.SessionTag,
			)
		}
		if _, err := tx.Exec(sb.String(), args...); err != nil {
			return fmt.Errorf("batch insert usage history: %w", err)
		}
	}
	return nil
}

func execMultiRowRequestDetails(tx *sql.Tx, bundles []UsageBundleWrite, details [][]byte, detailTS string) error {
	type detailItem struct {
		b      UsageBundleWrite
		detail []byte
	}
	var items []detailItem
	for i, b := range bundles {
		if b.DetailID != "" {
			if items == nil {
				items = make([]detailItem, 0, len(bundles))
			}
			items = append(items, detailItem{b: b, detail: details[i]})
		}
	}
	if len(items) == 0 {
		return nil
	}
	for start := 0; start < len(items); start += usageBundleMultiRowChunk {
		end := start + usageBundleMultiRowChunk
		if end > len(items) {
			end = len(items)
		}
		chunk := items[start:end]
		var sb strings.Builder
		sb.Grow(160 + len(chunk)*36)
		sb.WriteString(`INSERT INTO requestDetails (id, timestamp, provider, model, connectionId, status, data) VALUES `)
		args := make([]any, 0, len(chunk)*7)
		for i, it := range chunk {
			if i > 0 {
				sb.WriteByte(',')
			}
			// CAST is load-bearing: keep typeof(data)='text' rather than blob.
			sb.WriteString(`(?,?,?,?,?,?,CAST(? AS TEXT))`)
			args = append(args, it.b.DetailID, detailTS, it.b.Provider, it.b.Model, it.b.ConnectionID, it.b.Status, it.detail)
		}
		sb.WriteString(` ON CONFLICT(id) DO NOTHING`)
		if _, err := tx.Exec(sb.String(), args...); err != nil {
			return fmt.Errorf("batch insert request details: %w", err)
		}
	}
	return nil
}

// WriteUsageBundles writes a batch of usage bundles inside a single SQLite
// transaction to amortize fsync/WAL commit overhead under high throughput,
// using multi-row INSERTs for usageHistory and requestDetails to cut per-row
// driver argument and VDBE step overhead.
// If the batch transaction fails, it falls back to per-bundle writes so one
// malformed bundle never discards healthy sibling rows.
func (r *Repo) WriteUsageBundles(bundles []UsageBundleWrite) error {
	if len(bundles) == 0 {
		return nil
	}
	if len(bundles) == 1 {
		return r.WriteUsageBundle(bundles[0])
	}
	details := make([][]byte, len(bundles))
	for i, b := range bundles {
		d, err := r.prepareBundleDetail(b)
		if err != nil {
			// Fall back to individual writes so valid bundles still land.
			var firstErr error
			for _, item := range bundles {
				if wErr := r.WriteUsageBundle(item); wErr != nil && firstErr == nil {
					firstErr = wErr
				}
			}
			return firstErr
		}
		details[i] = d
	}

	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("begin usage bundle batch: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	fallback := func() error {
		_ = tx.Rollback()
		committed = true
		var firstErr error
		for _, item := range bundles {
			if wErr := r.WriteUsageBundle(item); wErr != nil && firstErr == nil {
				firstErr = wErr
			}
		}
		return firstErr
	}

	nowUTC := time.Now().UTC()
	timestamp := nowUTC.Format(time.RFC3339)
	detailTS := nowUTC.Format("2006-01-02T15:04:05.000Z")

	if err := execMultiRowUsageHistory(tx, bundles, timestamp); err != nil {
		return fallback()
	}
	for _, b := range bundles {
		if b.Session != nil {
			if err := recordAgentSessionTx(context.Background(), tx, *b.Session); err != nil {
				return fallback()
			}
		}
		if b.Spam != nil {
			if err := InsertSpamRequestTx(context.Background(), tx, *b.Spam); err != nil {
				return fallback()
			}
		}
	}
	if err := execMultiRowRequestDetails(tx, bundles, details, detailTS); err != nil {
		return fallback()
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit usage bundle batch: %w", err)
	}
	committed = true
	return nil
}
