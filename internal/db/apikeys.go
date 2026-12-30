package db

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/keikey"
	"9router/proxy/internal/models"
)

var errNoSuchApiKey = errors.New("no such api key")

func (r *Repo) ValidateApiKey(key string) (bool, error) {
	return r.ValidateApiKeyContext(context.Background(), key)
}

func (r *Repo) ValidateApiKeyContext(ctx context.Context, key string) (bool, error) {
	row, err := r.GetApiKeyByKeyContext(ctx, key)
	if err != nil || row == nil {
		return false, err
	}
	return row.IsActive == 1, nil
}

const apiKeyColumns = `SELECT id, key, name, machineId, isActive, createdAt,
	rateLimitRPM, rateLimitTPM, rateLimitConcurrency,
	tokenQuota, queueTimeoutMs, contextLimit,
	keyHash, lookupHash, keyDisplay,
	expiresAt, lastUsedAt, usedCount, metadata, planId,
	limitMicros, limitTokens, budgetPeriod, alertPct, hardCutoff,
	rateLimitRPH, rateLimitRPD, note, defaultTag,
	maxBudgetPerSession, maxIterations, requireSessionID,
	tempBudgetIncreaseMicros, tempBudgetExpiry`

const apiKeyColumnsLegacy = `SELECT id, key, name, machineId, isActive, createdAt,
	rateLimitRPM, rateLimitTPM, rateLimitConcurrency,
	tokenQuota, queueTimeoutMs,
	keyHash, lookupHash, keyDisplay,
	expiresAt, lastUsedAt, usedCount, metadata, planId`

func (r *Repo) additiveColumnsPresent() bool {
	if r == nil || r.db == nil {
		return false
	}
	r.budgetColsOnce.Do(func() {
		hasBudget, hasContextLimit := r.probeAdditiveColumns()
		// A mid-iteration failure would otherwise leave the probe answering
		// "no additive columns" for a database that has them, which silently
		// degrades every key read to the legacy query.
		r.budgetCols = hasBudget && hasContextLimit
	})
	return r.budgetCols
}

func (r *Repo) probeAdditiveColumns() (hasBudget, hasContextLimit bool) {
	if engineOf(r.db) == EnginePostgres {
		return r.probeAdditiveColumnsPG()
	}
	return r.probeAdditiveColumnsSQLite()
}

func (r *Repo) probeAdditiveColumnsSQLite() (hasBudget, hasContextLimit bool) {
	rows, err := r.db.QueryContext(context.Background(), `PRAGMA table_info(apiKeys)`)
	if err != nil {
		return false, false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return false, false
		}
		switch name {
		case "limitMicros":
			hasBudget = true
		case "contextLimit":
			hasContextLimit = true
		}
	}
	if rows.Err() != nil {
		return false, false
	}
	return hasBudget, hasContextLimit
}

func (r *Repo) probeAdditiveColumnsPG() (hasBudget, hasContextLimit bool) {
	var count int
	err := r.db.QueryRowContext(context.Background(),
		`SELECT COUNT(1) FROM information_schema.columns
		 WHERE lower(table_name) = 'apikeys' AND lower(column_name) IN ('limitmicros', 'contextlimit')`,
	).Scan(&count)
	if err != nil {
		return false, false
	}
	// count is 0, 1, or 2 — both present means budget and contextLimit both exist.
	return count == 2, count == 2
}

func (r *Repo) apiKeyColumnsFor() string {
	if r.additiveColumnsPresent() {
		return apiKeyColumns
	}
	return apiKeyColumnsLegacy
}

func apiKeyScan(k *models.APIKey, withAdditive bool) (dest []any, apply func()) {
	var nameVal, machineVal sql.NullString
	var rateRPM, rateTPM, rateConc sql.NullInt64
	var rateRPH, rateRPD sql.NullInt64
	var tokenQuota, queueTimeout, contextLimit sql.NullInt64
	var keyHash, lookupHash, keyDisplay sql.NullString
	var expiresAt, lastUsedAt, metadata sql.NullString
	var usedCount sql.NullInt64
	var planID sql.NullString
	var defaultTag sql.NullString
	// #2721 per-session caps. maxBudgetPerSession is plain int64 like
	// limitMicros (0 is the meaningful "not set"); the other two are INTEGER
	// 0/1-style columns read as counts/flags.
	var sessBudgetMicros int64
	var sessMaxIters, sessRequireID int
	// #2723 temporary top-up: the same "0 is not set" convention as the
	// session budget, with the expiry stored verbatim RFC3339 ('' = none).
	var tempRaiseMicros int64
	var tempExpiry string
	// F-2 per-period budget. limitMicros and limitTokens are plain int64 on
	// the model rather than pointers: 0 is the meaningful "not set" value, so
	// there is no NULL to preserve.
	var limitMicros, limitTokens int64
	var budgetPeriod string
	var isActive any
	var alertPct, hardCutoff int
	var noteVal sql.NullString
	dest = []any{&k.ID, &k.Key, &nameVal, &machineVal, &isActive, &k.CreatedAt,
		&rateRPM, &rateTPM, &rateConc, &tokenQuota, &queueTimeout}
	if withAdditive {
		dest = append(dest, &contextLimit)
	}
	dest = append(dest, &keyHash, &lookupHash, &keyDisplay,
		&expiresAt, &lastUsedAt, &usedCount, &metadata, &planID)
	if withAdditive {
		dest = append(dest, &limitMicros, &limitTokens, &budgetPeriod, &alertPct, &hardCutoff)
		// The hourly and daily ceilings ride with the budget columns: they are
		// added by the same EnsureAdditiveColumns pass, so a database that has
		// one has all of them. Appending them here keeps the destination count
		// equal to apiKeyColumns' column count.
		dest = append(dest, &rateRPH, &rateRPD)
		// The note column is added by the same pass (issue #2318).
		dest = append(dest, &noteVal)
		// The per-key default tag rides the same additive pass (#2716).
		dest = append(dest, &defaultTag)
		// The per-session caps ride the same additive pass (#2721).
		dest = append(dest, &sessBudgetMicros, &sessMaxIters, &sessRequireID)
		// The temporary top-up rides the same additive pass (#2723).
		dest = append(dest, &tempRaiseMicros, &tempExpiry)
	}
	apply = func() {
		switch v := isActive.(type) {
		case bool:
			if v {
				k.IsActive = 1
			} else {
				k.IsActive = 0
			}
		case int64:
			k.IsActive = int(v)
		}
		applyApiKeyNulls(k, nameVal, machineVal, rateRPM, rateTPM, rateConc, tokenQuota, queueTimeout, usedCount,
			keyHash, lookupHash, keyDisplay, expiresAt, lastUsedAt, metadata, planID)
		if withAdditive {
			if contextLimit.Valid {
				v := int(contextLimit.Int64)
				k.ContextLimit = &v
			}
			if rateRPH.Valid {
				v := int(rateRPH.Int64)
				k.RateLimitRPH = &v
			}
			if rateRPD.Valid {
				v := int(rateRPD.Int64)
				k.RateLimitRPD = &v
			}
			if noteVal.Valid {
				k.Note = &noteVal.String
			}
			k.LimitMicros = limitMicros
			k.LimitTokens = limitTokens
			k.BudgetPeriod = budgetPeriod
			k.AlertPct = alertPct
			k.HardCutoff = hardCutoff != 0
			if defaultTag.Valid {
				k.DefaultTag = defaultTag.String
			}
			k.MaxBudgetPerSession = sessBudgetMicros
			k.MaxIterations = sessMaxIters
			k.RequireSessionID = sessRequireID != 0
			k.TempBudgetIncreaseMicros = tempRaiseMicros
			k.TempBudgetExpiry = tempExpiry
		}
	}
	return dest, apply
}

func applyApiKeyNulls(k *models.APIKey, nameVal, machineVal sql.NullString,
	rateRPM, rateTPM, rateConc, tokenQuota, queueTimeout, usedCount sql.NullInt64,
	keyHash, lookupHash, keyDisplay sql.NullString,
	expiresAt, lastUsedAt, metadata, planID sql.NullString) {
	if nameVal.Valid {
		k.Name = &nameVal.String
	}
	if machineVal.Valid {
		k.MachineID = &machineVal.String
	}
	if rateRPM.Valid {
		v := int(rateRPM.Int64)
		k.RateLimitRPM = &v
	}
	if rateTPM.Valid {
		v := int(rateTPM.Int64)
		k.RateLimitTPM = &v
	}
	if rateConc.Valid {
		v := int(rateConc.Int64)
		k.RateLimitConcurrency = &v
	}
	if tokenQuota.Valid {
		v := int(tokenQuota.Int64)
		k.TokenQuota = &v
	}
	if queueTimeout.Valid {
		v := int(queueTimeout.Int64)
		k.QueueTimeoutMs = &v
	}
	if keyHash.Valid {
		k.KeyHash = &keyHash.String
	}
	if lookupHash.Valid {
		k.LookupHash = &lookupHash.String
	}
	if keyDisplay.Valid {
		k.KeyDisplay = &keyDisplay.String
	}
	if expiresAt.Valid {
		k.ExpiresAt = &expiresAt.String
	}
	if lastUsedAt.Valid {
		k.LastUsedAt = &lastUsedAt.String
	}
	if usedCount.Valid {
		v := int(usedCount.Int64)
		k.UsedCount = &v
	}
	if metadata.Valid {
		k.Metadata = &metadata.String
	}
	if planID.Valid {
		k.PlanID = &planID.String
	}
}

func (r *Repo) GetApiKeyByKey(key string) (*models.APIKey, error) {
	return r.GetApiKeyByKeyContext(context.Background(), key)
}

func (r *Repo) GetApiKeyByKeyContext(ctx context.Context, key string) (*models.APIKey, error) {
	// The stored form is not a credential: accepting it would let anyone holding
	// a copy of the database sign in with the hash.
	if key == "" || strings.HasPrefix(key, hashedKeyPrefix) {
		return nil, nil
	}
	row, err := r.queryApiKeyContext(ctx, "FROM apiKeys WHERE key = ? LIMIT 1", key)
	if err != nil || row != nil {
		return row, err
	}
	return r.FindApiKeyByLookupContext(ctx, keikey.LookupHash(key))
}

func (r *Repo) FindApiKeyByLookup(lookupHash string) (*models.APIKey, error) {
	return r.FindApiKeyByLookupContext(context.Background(), lookupHash)
}

func (r *Repo) FindApiKeyByLookupContext(ctx context.Context, lookupHash string) (*models.APIKey, error) {
	if lookupHash == "" {
		return nil, nil
	}
	return r.queryApiKeyContext(ctx, "FROM apiKeys WHERE lookupHash = ? LIMIT 1", lookupHash)
}

func (r *Repo) queryApiKey(whereClause string, arg string) (*models.APIKey, error) {
	return r.queryApiKeyContext(context.Background(), whereClause, arg)
}

func (r *Repo) queryApiKeyContext(ctx context.Context, whereClause string, arg string) (*models.APIKey, error) {
	var apiKey models.APIKey
	withAdditive := r.additiveColumnsPresent()
	dest, apply := apiKeyScan(&apiKey, withAdditive)
	err := r.db.QueryRowContext(ctx, r.apiKeyColumnsFor()+" "+whereClause, arg).Scan(dest...)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get api key: %w", err)
	}
	apply()
	return &apiKey, nil
}

const hashedKeyPrefix = handlerutil.HashedKeyPrefix

func hashedKeySentinel(lookupHash string) string {
	return hashedKeyPrefix + lookupHash
}

// storedKey is what the `key` column holds instead of the secret: the SHA-256
// used to find the row, then the masked form the usage ledger records. The mask
// is there because every quota and budget read matches ledger rows by it, and
// without it a hashed key would spend without limit.
func storedKey(plaintext string) string {
	return hashedKeySentinel(keikey.LookupHash(plaintext)) + ":" + handlerutil.MaskAPIKey(plaintext)
}

// StoredKeyParts normalises a key from a backup, which holds a secret on an old
// export and the stored form on a new one.
func StoredKeyParts(key string) (stored, lookupHash string) {
	if rest, hashed := strings.CutPrefix(key, hashedKeyPrefix); hashed {
		lookup, _, _ := strings.Cut(rest, ":")
		return key, lookup
	}
	return storedKey(key), keikey.LookupHash(key)
}

// storedKeyOf returns the `key` column value for a secret or a stored form.
func storedKeyOf(key string) string {
	stored, _ := StoredKeyParts(key)
	return stored
}

// IsHashedKeyRow reports whether the row's `key` column holds the stored form
// rather than a secret, so the plaintext cannot be shown again.
func IsHashedKeyRow(k *models.APIKey) bool {
	return k != nil && strings.HasPrefix(k.Key, hashedKeyPrefix)
}

// HashedKeyHasNoMask reports a row hashed before the ledger mask was kept: its
// usage cannot be found in the ledger.
func HashedKeyHasNoMask(k *models.APIKey) bool {
	return IsHashedKeyRow(k) && !strings.Contains(strings.TrimPrefix(k.Key, hashedKeyPrefix), ":")
}

// HashPlaintextApiKeys replaces every secret still stored in the clear with its
// hash. The keys themselves are unchanged and keep authenticating.
func (r *Repo) HashPlaintextApiKeys(ctx context.Context) (int, error) {
	keys, err := r.GetApiKeys()
	if err != nil {
		return 0, fmt.Errorf("hash plaintext api keys: %w", err)
	}
	hashed := 0
	for _, k := range keys {
		if k == nil || k.Key == "" || IsHashedKeyRow(k) {
			continue
		}
		display := keikey.Mask(k.Key)
		if k.KeyDisplay != nil && *k.KeyDisplay != "" {
			display = *k.KeyDisplay
		}
		stored, lookup := StoredKeyParts(k.Key)
		if err := r.hashApiKeyRowTx(ctx, k.ID, k.Key, stored, lookup, display); err != nil {
			return hashed, fmt.Errorf("hash api key row %s: %w", k.ID, err)
		}
		hashed++
	}
	return hashed, nil
}

// hashApiKeyRowTx swaps the secret for its hash, and for its mask in the ledger
// rows that upstream wrote with the full key. Those rows would otherwise keep
// the secret readable and stop counting toward the key's quota.
func (r *Repo) hashApiKeyRowTx(ctx context.Context, id, secret, stored, lookup, display string) error {
	keyHash, err := keikey.Hash(secret)
	if err != nil {
		return fmt.Errorf("argon2id hash api key %s: %w", id, err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Guarded on the old value so a concurrent rotation is never undone.
	if _, err := tx.ExecContext(ctx,
		`UPDATE apiKeys SET key = ?, lookupHash = ?, keyHash = ?, keyDisplay = ? WHERE id = ? AND key = ?`,
		stored, lookup, keyHash, display, id, secret,
	); err != nil {
		return err
	}
	mask := handlerutil.MaskAPIKey(secret)
	for _, column := range []string{"apiKey", "clientKey"} {
		if _, err := tx.ExecContext(ctx,
			`UPDATE usageHistory SET `+column+` = ? WHERE `+column+` = ?`, mask, secret,
		); err != nil {
			return fmt.Errorf("mask ledger %s: %w", column, err)
		}
	}
	if err := maskKeyInDailyUsage(ctx, tx, secret, mask); err != nil {
		return fmt.Errorf("mask daily usage: %w", err)
	}
	return tx.Commit()
}

func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// maskKeyInDailyUsage does the same for the per-day rollups, where the key is
// part of the object names inside a JSON document.
func maskKeyInDailyUsage(ctx context.Context, tx *sql.Tx, secret, mask string) error {
	rows, err := tx.QueryContext(ctx, `SELECT dateKey, data FROM usageDaily WHERE data LIKE ? ESCAPE '\'`, "%"+escapeLikePattern(secret)+"%")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	updated := map[string]string{}
	for rows.Next() {
		var day, data string
		if err := rows.Scan(&day, &data); err != nil {
			return err
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(data), &doc); err != nil {
			return fmt.Errorf("day %s: %w", day, err)
		}
		encoded, err := json.Marshal(maskKeyInJSON(doc, secret, mask))
		if err != nil {
			return err
		}
		updated[day] = string(encoded)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for day, data := range updated {
		if _, err := tx.ExecContext(ctx, `UPDATE usageDaily SET data = ? WHERE dateKey = ?`, data, day); err != nil {
			return err
		}
	}
	return nil
}

func maskKeyInJSON(value any, secret, mask string) any {
	switch v := value.(type) {
	case string:
		return strings.ReplaceAll(v, secret, mask)
	case []any:
		for i := range v {
			v[i] = maskKeyInJSON(v[i], secret, mask)
		}
		return v
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, item := range v {
			name, item = strings.ReplaceAll(name, secret, mask), maskKeyInJSON(item, secret, mask)
			if existing, ok := out[name]; ok {
				item = sumUsage(existing, item)
			}
			out[name] = item
		}
		return out
	}
	return value
}

// sumUsage joins two buckets of one day that turn out to be the same key, one
// recorded in full and one masked.
func sumUsage(a, b any) any {
	switch x := a.(type) {
	case float64:
		if y, ok := b.(float64); ok {
			return x + y
		}
	case map[string]any:
		if y, ok := b.(map[string]any); ok {
			for name, item := range y {
				if existing, found := x[name]; found {
					item = sumUsage(existing, item)
				}
				x[name] = item
			}
		}
	}
	return a
}

func (r *Repo) HashApiKeyRow(id, keyHash, lookupHash, keyDisplay string) error {
	res, err := r.db.Exec(
		`UPDATE apiKeys SET key = ?, keyHash = ?, lookupHash = ?, keyDisplay = ? WHERE id = ?`,
		hashedKeySentinel(lookupHash), keyHash, lookupHash, keyDisplay, id,
	)
	if err != nil {
		return fmt.Errorf("hash api key row %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("hash api key row %s: %w", id, errNoSuchApiKey)
	}
	return nil
}

func (r *Repo) GetApiKeyByID(id string) (*models.APIKey, error) {
	return r.queryApiKey("FROM apiKeys WHERE id = ? LIMIT 1", id)
}

func (r *Repo) RotateApiKeySecret(id, plaintext, keyDisplay string) error {
	stored, lookup := StoredKeyParts(plaintext)
	var keyHash string
	if plaintext != "" && !strings.HasPrefix(plaintext, hashedKeyPrefix) {
		var err error
		keyHash, err = keikey.Hash(plaintext)
		if err != nil {
			return fmt.Errorf("rotate api key secret %s: %w", id, err)
		}
	}
	res, err := r.db.Exec(
		`UPDATE apiKeys SET key = ?, keyDisplay = ?, keyHash = ?, lookupHash = ? WHERE id = ?`,
		stored, keyDisplay, keyHash, lookup, id,
	)
	if err != nil {
		return fmt.Errorf("rotate api key secret %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("rotate api key secret %s: %w", id, errNoSuchApiKey)
	}
	keikey.DefaultAuthCache().Clear()
	return nil
}

func (r *Repo) SetApiKeyDisplay(id, keyDisplay string) error {
	res, err := r.db.Exec(`UPDATE apiKeys SET keyDisplay = ? WHERE id = ?`, keyDisplay, id)
	if err != nil {
		return fmt.Errorf("set api key display %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("set api key display %s: %w", id, errNoSuchApiKey)
	}
	return nil
}
