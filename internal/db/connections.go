package db

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"9router/proxy/internal/models"
)

const providerConnectionColumns = `id, provider, authType, name, email, priority, isActive, data, lastUsedAt, consecutiveUseCount, createdAt, updatedAt, expiresAt, expiryType, alertDays, lastChecked, note`

const connectionSortOrder = `ORDER BY CASE WHEN priority IS NULL THEN 999999 ELSE priority END ASC, updatedAt DESC`

func scanConnection(scan func(dest ...any) error, conn *models.ProviderConnection) error {
	var isActive any
	var expiresAtVal, expiryTypeVal, lastCheckedVal, noteVal sql.NullString
	var alertDaysVal sql.NullInt64
	err := scan(
		&conn.ID, &conn.Provider, &conn.AuthType, &conn.Name, &conn.Email,
		&conn.Priority, &isActive, &conn.Data, &conn.LastUsedAt, &conn.ConsecutiveUseCount,
		&conn.CreatedAt, &conn.UpdatedAt,
		&expiresAtVal, &expiryTypeVal, &alertDaysVal, &lastCheckedVal, &noteVal,
	)
	if err != nil {
		return err
	}
	switch v := isActive.(type) {
	case bool:
		if v {
			conn.IsActive = 1
		} else {
			conn.IsActive = 0
		}
	case int64:
		conn.IsActive = int(v)
	case float64:
		conn.IsActive = int(v)
	case nil:
		conn.IsActive = 0
	}
	applyConnectionExpiryScan(conn, expiresAtVal, expiryTypeVal, alertDaysVal, lastCheckedVal, noteVal)
	return nil
}

func scanConnectionWithSealed(scan func(dest ...any) error, conn *models.ProviderConnection, sealed *[6]string) error {
	var isActive any
	var expiresAtVal, expiryTypeVal, lastCheckedVal, noteVal sql.NullString
	var alertDaysVal sql.NullInt64
	err := scan(
		&conn.ID, &conn.Provider, &conn.AuthType, &conn.Name, &conn.Email,
		&conn.Priority, &isActive, &conn.Data, &conn.LastUsedAt, &conn.ConsecutiveUseCount,
		&conn.CreatedAt, &conn.UpdatedAt,
		&expiresAtVal, &expiryTypeVal, &alertDaysVal, &lastCheckedVal, &noteVal,
		&sealed[0], &sealed[1], &sealed[2], &sealed[3], &sealed[4], &sealed[5],
	)
	if err != nil {
		return err
	}
	switch v := isActive.(type) {
	case bool:
		if v {
			conn.IsActive = 1
		} else {
			conn.IsActive = 0
		}
	case int64:
		conn.IsActive = int(v)
	case float64:
		conn.IsActive = int(v)
	case nil:
		conn.IsActive = 0
	}
	applyConnectionExpiryScan(conn, expiresAtVal, expiryTypeVal, alertDaysVal, lastCheckedVal, noteVal)
	return nil
}

func applyConnectionExpiryScan(conn *models.ProviderConnection, expiresAtVal, expiryTypeVal sql.NullString, alertDaysVal sql.NullInt64, lastCheckedVal, noteVal sql.NullString) {
	if expiresAtVal.Valid && expiresAtVal.String != "" {
		conn.ExpiresAt = &expiresAtVal.String
	}
	if expiryTypeVal.Valid {
		conn.ExpiryType = expiryTypeVal.String
	}
	if alertDaysVal.Valid {
		days := int(alertDaysVal.Int64)
		conn.AlertDays = &days
	}
	if lastCheckedVal.Valid && lastCheckedVal.String != "" {
		conn.LastChecked = &lastCheckedVal.String
	}
	if noteVal.Valid && noteVal.String != "" {
		conn.Note = &noteVal.String
	}
}

func (r *Repo) CreateProviderConnection(ctx context.Context, id, provider, authType, name string, apiKey string) error {
	data, err := json.Marshal(map[string]string{"apiKey": apiKey})
	if err != nil {
		return fmt.Errorf("marshal provider connection data: %w", err)
	}
	// Seal before INSERT so plaintext credentials never land in SQLite/WAL.
	prepared, err := r.prepareSeal(id, string(data))
	if err != nil {
		return err
	}
	now := nowUTC()
	if _, err = r.db.ExecContext(ctx,
		`INSERT INTO providerConnections (id, provider, authType, name, isActive, data, `+sealedColumns+`, createdAt, updatedAt) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, provider, authType, name, true, prepared.data,
		prepared.sealedPair[0], prepared.sealedPair[1], prepared.sealedPair[2], prepared.sealedPair[3], prepared.sealedPair[4], prepared.sealedPair[5],
		now, now,
	); err != nil {
		return fmt.Errorf("create provider connection: %w", err)
	}
	return nil
}

// CreateProviderConnectionFull inserts a provider connection with an explicit
// priority and a full data payload (apiKey + providerSpecificData + testStatus
// + proxyPoolId, as the dashboard add-key modal sends them). A nil priority
// falls back to max(existing priority for the provider) + 1, matching upstream
// connectionsRepo when the caller omits priority.
func (r *Repo) CreateProviderConnectionFull(ctx context.Context, id, provider, authType, name string, priority *int, dataJSON string) error {
	if dataJSON == "" {
		dataJSON = "{}"
	}
	priorityVal := 1
	if priority != nil {
		priorityVal = *priority
	} else if next, err := r.NextConnectionPriority(ctx, provider); err == nil && next > 0 {
		priorityVal = next
	}
	// Seal before INSERT so plaintext credentials never land in SQLite/WAL.
	prepared, err := r.prepareSeal(id, dataJSON)
	if err != nil {
		return err
	}
	now := nowUTC()
	_, err = r.db.ExecContext(ctx,
		`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, `+sealedColumns+`, createdAt, updatedAt) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, provider, authType, name, priorityVal, true, prepared.data,
		prepared.sealedPair[0], prepared.sealedPair[1], prepared.sealedPair[2], prepared.sealedPair[3], prepared.sealedPair[4], prepared.sealedPair[5],
		now, now,
	)
	if err != nil {
		return fmt.Errorf("create provider connection: %w", err)
	}
	return nil
}

func (r *Repo) ResolveDefaultPriority(ctx context.Context, provider string) int {
	if r == nil || r.db == nil {
		return 1
	}
	if next, err := r.NextConnectionPriority(ctx, provider); err == nil && next > 0 {
		return next
	}
	return 1
}

func (r *Repo) NextConnectionPriority(ctx context.Context, provider string) (int, error) {
	var maxPriority sql.NullInt64
	if err := r.db.QueryRowContext(ctx,
		`SELECT MAX(priority) FROM providerConnections WHERE provider = ?`, provider,
	).Scan(&maxPriority); err != nil {
		return 0, fmt.Errorf("next connection priority for %s: %w", provider, err)
	}
	if !maxPriority.Valid {
		return 1, nil
	}
	return int(maxPriority.Int64) + 1, nil
}

func (r *Repo) GetProviderConnectionByName(provider, authType, name string) (*models.ProviderConnection, error) {
	if name == "" {
		return nil, nil
	}
	if snap, ok := r.loadConnectionsSnapshot(); ok {
		for _, c := range snap.byProv[provider] {
			if c.AuthType == authType && c.Name != nil && *c.Name == name {
				cp := *c
				return &cp, nil
			}
		}
		return nil, nil
	}
	var conn models.ProviderConnection
	if r.sealingEnabled() {
		var sealed [6]string
		err := scanConnectionWithSealed(r.db.QueryRowContext(context.Background(),
			`SELECT `+providerConnectionColumns+`, `+sealedColumnsCoalesced+` FROM providerConnections
			 WHERE provider = ? AND authType = ? AND name = ? LIMIT 1`,
			provider, authType, name,
		).Scan, &conn, &sealed)
		if isNoRows(err) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("get provider connection by name for %s: %w", provider, err)
		}
		conn.Data = r.openConnectionData(conn.ID, conn.Data, sealed)
		return &conn, nil
	}
	err := scanConnection(r.db.QueryRowContext(context.Background(),
		`SELECT `+providerConnectionColumns+` FROM providerConnections
		 WHERE provider = ? AND authType = ? AND name = ? LIMIT 1`,
		provider, authType, name,
	).Scan, &conn)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get provider connection by name for %s: %w", provider, err)
	}
	return &conn, nil
}

func (r *Repo) GetProviderConnectionByID(id string) (*models.ProviderConnection, error) {
	if snap, ok := r.loadConnectionsSnapshot(); ok {
		c, found := snap.byID[id]
		if !found || c == nil {
			return nil, nil
		}
		cp := *c
		return &cp, nil
	}
	var conn models.ProviderConnection
	if r.sealingEnabled() {
		var sealed [6]string
		err := scanConnectionWithSealed(r.db.QueryRow(
			`SELECT `+providerConnectionColumns+`, `+sealedColumnsCoalesced+` FROM providerConnections WHERE id = ? LIMIT 1`,
			id,
		).Scan, &conn, &sealed)
		if isNoRows(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		conn.Data = r.openConnectionData(conn.ID, conn.Data, sealed)
		return &conn, nil
	}
	err := scanConnection(r.db.QueryRow(
		`SELECT `+providerConnectionColumns+` FROM providerConnections WHERE id = ? LIMIT 1`,
		id,
	).Scan, &conn)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &conn, nil
}

func (r *Repo) ResolveConnectionRoutingByPrefix(prefix string) (provider string, connID string, ok bool) {
	if r == nil || r.db == nil || prefix == "" {
		return "", "", false
	}
	normPrefix := strings.ToLower(strings.ReplaceAll(prefix, " ", "-"))
	var p, id string
	// 1. Direct ID lookup
	err := r.db.QueryRowContext(
		context.Background(),
		`SELECT provider, id FROM providerConnections WHERE id = ? AND isActive = TRUE LIMIT 1`,
		prefix,
	).Scan(&p, &id)
	if err == nil && id != "" {
		return p, id, true
	}
	// 2. Name lookup (case-insensitive, exact or space-to-dash normalized)
	// lower() on both sides rather than SQLite's `COLLATE NOCASE`: PostgreSQL
	// has no nocase collation (SQLSTATE 42704), so name routing silently
	// returned ok=false there. lower() exists on both engines and compares
	// case-insensitively on each.
	err = r.db.QueryRowContext(
		context.Background(),
		`SELECT provider, id FROM providerConnections
		 WHERE isActive = TRUE AND (lower(name) = lower(?) OR lower(replace(name, ' ', '-')) = lower(?))
		 LIMIT 1`,
		prefix, normPrefix,
	).Scan(&p, &id)
	if err == nil && id != "" {
		return p, id, true
	}
	return "", "", false
}

func (r *Repo) ReplaceProviderConnectionPayload(ctx context.Context, id, name, dataJSON string) error {
	// Seal first using full-replacement semantics: every slot present in
	// dataJSON is freshly sealed and any slot omitted from dataJSON is cleared,
	// so overwriting a row can never silently resurrect old Vault credentials.
	sealed, err := r.replaceSealConnectionData(ctx, id, dataJSON)
	if err != nil {
		return err
	}
	now := nowUTC()
	res, err := r.db.ExecContext(ctx,
		`UPDATE providerConnections SET name = ?, data = ?, updatedAt = ? WHERE id = ?`,
		name, sealed, now, id,
	)
	if err != nil {
		return fmt.Errorf("replace provider connection %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("replace provider connection %s: no such connection", id)
	}
	return nil
}

func (r *Repo) MergeReconnectOAuthData(ctx context.Context, id, provider, authType, identity string, fields map[string]any) error {
	snapshot, snapshotPair, err := r.rawConnectionSnapshot(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("connection %s no longer exists", id)
		}
		return fmt.Errorf("merge reconnect %s: snapshot: %w", id, err)
	}
	data := make(map[string]any)
	if err := json.Unmarshal([]byte(snapshot), &data); err != nil {
		return fmt.Errorf("merge reconnect %s: decode data: %w", id, err)
	}
	for _, name := range []string{"email", "accessToken", "apiKey", "idToken", "expiresAt", "refreshToken"} {
		if value, ok := fields[name]; ok && value != nil {
			data[name] = value
		}
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("merge reconnect %s: marshal: %w", id, err)
	}
	// prepareSeal performs no writes: the plaintext merged payload never
	// reaches the database before the guarded statement runs.
	prepared, err := r.prepareSeal(id, string(encoded))
	if err != nil {
		return err
	}
	pair := prepared.sealedPair
	res, err := r.db.ExecContext(ctx,
		`UPDATE providerConnections SET data = ?, `+sealedColumnsUpdate+`, updatedAt = ?
			WHERE id = ? AND data = ? AND lower(trim(json_extract(data, '$.email'))) = ?
			  AND provider = ? AND authType = ?
			  AND COALESCE(secretWrappedDEK, '') = ? AND COALESCE(secretCiphertext, '') = ?
			  AND COALESCE(tokenWrappedDEK, '') = ? AND COALESCE(tokenCiphertext, '') = ?
			  AND COALESCE(refreshWrappedDEK, '') = ? AND COALESCE(refreshCiphertext, '') = ?`,
		prepared.data, pair[0], pair[1], pair[2], pair[3], pair[4], pair[5],
		nowUTC(), id, snapshot, strings.ToLower(strings.TrimSpace(identity)), provider, authType,
		snapshotPair[0], snapshotPair[1], snapshotPair[2], snapshotPair[3], snapshotPair[4], snapshotPair[5],
	)
	if err != nil {
		return fmt.Errorf("merge reconnect %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("connection %s changed while signing in (or its account no longer matches); nothing was written", id)
	}
	return nil
}

func (r *Repo) GetConnectedProviders(ctx context.Context) (map[string]struct{}, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT DISTINCT provider FROM providerConnections")
	if err != nil {
		return nil, fmt.Errorf("get connected providers: %w", err)
	}
	defer rows.Close()

	out := make(map[string]struct{})
	for rows.Next() {
		var provider string
		if err := rows.Scan(&provider); err != nil {
			return nil, fmt.Errorf("get connected providers: scan: %w", err)
		}
		if provider != "" {
			out[provider] = struct{}{}
		}
	}
	return out, rows.Err()
}

func (r *Repo) GetProviderConnections(provider string, activeOnly bool) ([]*models.ProviderConnection, error) {
	if snap, ok := r.loadConnectionsSnapshot(); ok {
		switch {
		case provider != "" && activeOnly:
			return cloneConnections(snap.activeBy[provider]), nil
		case provider != "":
			return cloneConnections(snap.byProv[provider]), nil
		case activeOnly:
			return cloneConnections(snap.active), nil
		default:
			return cloneConnections(snap.all), nil
		}
	}
	return r.queryProviderConnections(provider, activeOnly)
}

func (r *Repo) queryProviderConnections(provider string, activeOnly bool) ([]*models.ProviderConnection, error) {
	cols := providerConnectionColumns
	withSealed := r.sealingEnabled()
	if withSealed {
		cols = providerConnectionColumns + ", " + sealedColumnsCoalesced
	}
	query := "SELECT " + cols + " FROM providerConnections "
	var args []any

	switch {
	case provider != "" && activeOnly:
		query += "WHERE provider = ? AND isActive = TRUE "
		args = append(args, provider)
	case provider != "":
		query += "WHERE provider = ? "
		args = append(args, provider)
	case activeOnly:
		query += "WHERE isActive = TRUE "
	}
	query += connectionSortOrder

	if !withSealed {
		return r.listProviderConnections(query, args)
	}
	return r.listProviderConnectionsSealed(query, args)
}

func (r *Repo) loadConnectionsSnapshot() (*providerConnsSnapshot, bool) {
	if r == nil || r.epochs == nil {
		return nil, false
	}
	ep := r.epochs.ProviderConnections.Load()
	now := time.Now().UnixNano()
	if s := r.connSnapCache.Load(); s != nil && s.epoch == ep && now-s.loadedAt < epochCacheSafetyTTL {
		return s, true
	}
	epBefore := r.epochs.ProviderConnections.Load()
	all, err := r.queryProviderConnections("", false)
	if err != nil {
		return nil, false
	}
	snap := buildConnectionsSnapshot(epBefore, time.Now().UnixNano(), all)
	if r.epochs.ProviderConnections.Load() == epBefore {
		r.connSnapCache.Store(snap)
	}
	return snap, true
}

func buildConnectionsSnapshot(epoch uint64, loadedAt int64, all []*models.ProviderConnection) *providerConnsSnapshot {
	snap := &providerConnsSnapshot{
		epoch:    epoch,
		loadedAt: loadedAt,
		all:      all,
		active:   make([]*models.ProviderConnection, 0, len(all)),
		byID:     make(map[string]*models.ProviderConnection, len(all)),
		byProv:   make(map[string][]*models.ProviderConnection, 16),
		activeBy: make(map[string][]*models.ProviderConnection, 16),
		health:   make(map[string]connHealthMeta, len(all)),
	}
	for _, c := range all {
		if c == nil {
			continue
		}
		snap.byID[c.ID] = c
		snap.byProv[c.Provider] = append(snap.byProv[c.Provider], c)
		if c.IsActive != 0 {
			snap.active = append(snap.active, c)
			snap.activeBy[c.Provider] = append(snap.activeBy[c.Provider], c)
		}
		snap.health[c.ID] = parseConnHealthMeta(c.Data)
	}
	return snap
}

func isJSONEmptyValue(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	return false
}

func parseConnHealthMeta(rawData string) connHealthMeta {
	raw, ok := parseConnData(rawData)
	if !ok {
		return connHealthMeta{hasBackoff: true}
	}
	status, _ := raw["status"].(string)
	backoff, _ := raw["backoffLevel"].(float64)
	banCount, _ := raw["accountBanFailureCount"].(float64)
	meta := connHealthMeta{
		cleanRateLimit: status == "active" && isJSONEmptyValue(raw["rateLimitedUntil"]) && raw["lastError"] == nil && backoff == 0,
		cleanBanLock:   isJSONEmptyValue(raw["accountLockedUntil"]) && banCount == 0,
		hasBackoff:     backoff != 0,
	}
	for k, v := range raw {
		if strings.HasPrefix(k, modelLockPrefix) && !isJSONEmptyValue(v) {
			if meta.modelLocks == nil {
				meta.modelLocks = make(map[string]struct{}, 4)
			}
			meta.modelLocks[strings.TrimPrefix(k, modelLockPrefix)] = struct{}{}
		} else if strings.HasPrefix(k, modelBackoffPrefix) {
			if f, ok := v.(float64); ok && f != 0 {
				if meta.modelLocks == nil {
					meta.modelLocks = make(map[string]struct{}, 4)
				}
				meta.modelLocks[strings.TrimPrefix(k, modelBackoffPrefix)] = struct{}{}
			}
		}
	}
	return meta
}

func (r *Repo) listProviderConnectionsSealed(query string, args []any) ([]*models.ProviderConnection, error) {
	rows, err := r.db.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var connections []*models.ProviderConnection
	for rows.Next() {
		var conn models.ProviderConnection
		var sealed [6]string
		if err := scanConnectionWithSealed(rows.Scan, &conn, &sealed); err != nil {
			return nil, err
		}
		conn.Data = r.openConnectionData(conn.ID, conn.Data, sealed)
		connections = append(connections, &conn)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return connections, nil
}

func (r *Repo) listProviderConnections(query string, args []any) ([]*models.ProviderConnection, error) {
	rows, err := r.db.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var connections []*models.ProviderConnection
	for rows.Next() {
		var conn models.ProviderConnection
		if err := scanConnection(rows.Scan, &conn); err != nil {
			return nil, err
		}
		connections = append(connections, &conn)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return connections, nil
}

// IsConnectionMediaActive reports whether a connection payload permits media routing.
// When serviceKind is provided, it also checks against disabledKinds.
func IsConnectionMediaActive(dataJSON string, serviceKind ...string) bool {
	return models.IsConnectionMediaActive(dataJSON, serviceKind...)
}

func (r *Repo) SetConnectionMediaEnabled(id string, mediaEnabled bool) error {
	conn, err := r.GetProviderConnectionByID(id)
	if err != nil {
		return err
	}
	if conn == nil {
		return fmt.Errorf("connection %s not found", id)
	}
	dataMap := make(map[string]any)
	if conn.Data != "" {
		_ = json.Unmarshal([]byte(conn.Data), &dataMap)
	}
	dataMap["mediaEnabled"] = mediaEnabled
	dataMap["isMediaActive"] = mediaEnabled
	encoded, err := json.Marshal(dataMap)
	if err != nil {
		return fmt.Errorf("marshal connection data: %w", err)
	}
	// The payload was read hydrated, so it has to be sealed again on the way in.
	return r.UpdateConnectionData(context.Background(), id, string(encoded))
}

func (r *Repo) SetConnectionDisabledKinds(id string, disabledKinds []string) error {
	conn, err := r.GetProviderConnectionByID(id)
	if err != nil {
		return err
	}
	if conn == nil {
		return fmt.Errorf("connection %s not found", id)
	}
	dataMap := make(map[string]any)
	if conn.Data != "" {
		_ = json.Unmarshal([]byte(conn.Data), &dataMap)
	}
	psd := make(map[string]any)
	if existingPSD, ok := dataMap["providerSpecificData"].(map[string]any); ok && existingPSD != nil {
		psd = existingPSD
	}
	psd["disabledKinds"] = disabledKinds
	dataMap["providerSpecificData"] = psd
	encoded, err := json.Marshal(dataMap)
	if err != nil {
		return fmt.Errorf("marshal connection data: %w", err)
	}
	// The payload was read hydrated, so it has to be sealed again on the way in.
	return r.UpdateConnectionData(context.Background(), id, string(encoded))
}

func (r *Repo) GetMediaConnections(provider string, activeOnly bool, serviceKind ...string) ([]*models.ProviderConnection, error) {
	conns, err := r.GetProviderConnections(provider, activeOnly)
	if err != nil {
		return nil, err
	}
	var eligible []*models.ProviderConnection
	for _, c := range conns {
		if c != nil && c.IsMediaActive(serviceKind...) {
			eligible = append(eligible, c)
		}
	}
	return eligible, nil
}
