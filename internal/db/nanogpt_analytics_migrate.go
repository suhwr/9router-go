package db

import (
	"database/sql"
	json "encoding/json/v2"
	"fmt"
	"sort"
	"strings"
)

// sqlQueryExecer is the subset of *sql.DB/*sql.Tx the analytics rewrite needs.
type sqlQueryExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// isLegacyNanoGPTProviderID recognizes historical usage rows written under the
// old synthetic OpenAI-compatible node id (for example
// "openai-compatible-chat-nanogpt"). Those rows outlive the node deletion done
// by MigrateNanoGPTCompatibleNode and, without this rewrite, the dashboard
// topology renders a second, untranslated node whose label is the raw id.
func isLegacyNanoGPTProviderID(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	if !strings.HasPrefix(lower, "openai-compatible-") && !strings.HasPrefix(lower, "anthropic-compatible-") {
		return false
	}
	return strings.Contains(lower, "nanogpt") || strings.Contains(lower, "nano-gpt")
}

// rewriteNanoGPTLegacyAnalytics scans the analytics tables for historical
// NanoGPT compatible-node provider ids and merges them into the canonical
// "nanogpt" provider. Idempotent: once rewritten there is nothing left to find.
func rewriteNanoGPTLegacyAnalytics(db *sql.DB) error {
	if db == nil {
		return nil
	}
	ids, err := detectLegacyNanoGPTAnalyticsIDs(db)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin nanogpt analytics rewrite: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := rewriteLegacyNanoGPTAnalytics(tx, ids); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit nanogpt analytics rewrite: %w", err)
	}
	return nil
}

func detectLegacyNanoGPTAnalyticsIDs(db *sql.DB) (map[string]bool, error) {
	ids := map[string]bool{}
	for _, table := range []string{"usageHistory", "requestDetails", "compressionAnalytics"} {
		rows, err := db.Query(`SELECT DISTINCT provider FROM `+table+` WHERE provider LIKE ?`, "%-compatible-%")
		if err != nil {
			return nil, fmt.Errorf("detect legacy nanogpt ids in %s: %w", table, err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan legacy nanogpt id in %s: %w", table, err)
			}
			if isLegacyNanoGPTProviderID(id) {
				ids[id] = true
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}

	// Rows already moved to the native provider can still carry the old id in
	// their free-form payloads. Older builds only rewrote the provider column,
	// leaving request-detail attempts / requestedModel and usage history meta
	// pointing at a deleted compatible node.
	collectPayloadIDs := func(query, field string) error {
		rows, err := db.Query(query, "%-compatible-%")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var decoded map[string]any
			if json.Unmarshal([]byte(raw), &decoded) != nil {
				continue
			}
			if id, _ := decoded[field].(string); isLegacyNanoGPTProviderID(id) {
				ids[id] = true
			}
			if field == "provider" {
				collectLegacyNanoGPTStrings(decoded, func(id string) {
					if isLegacyNanoGPTProviderID(id) {
						ids[id] = true
					}
				})
			}
		}
		return rows.Err()
	}
	if err := collectPayloadIDs(`SELECT meta FROM usageHistory WHERE meta LIKE ?`, "provider"); err != nil {
		return nil, fmt.Errorf("detect legacy nanogpt ids in usageHistory meta: %w", err)
	}
	if err := collectPayloadIDs(`SELECT data FROM requestDetails WHERE data LIKE ?`, "provider"); err != nil {
		return nil, fmt.Errorf("detect legacy nanogpt ids in requestDetails data: %w", err)
	}

	kvRows, err := db.Query(`SELECT key FROM kv WHERE scope = 'disabledModels' AND (key LIKE ? OR key LIKE ?)`, "%-compatible-%", "%nano-gpt%")
	if err != nil {
		return nil, fmt.Errorf("detect legacy nanogpt ids in disabledModels: %w", err)
	}
	for kvRows.Next() {
		var id string
		if err := kvRows.Scan(&id); err != nil {
			_ = kvRows.Close()
			return nil, fmt.Errorf("scan legacy nanogpt disabledModels key: %w", err)
		}
		if isLegacyNanoGPTProviderID(id) {
			ids[id] = true
		}
	}
	if err := kvRows.Err(); err != nil {
		_ = kvRows.Close()
		return nil, err
	}
	if err := kvRows.Close(); err != nil {
		return nil, err
	}

	// Daily rollups can retain a legacy provider key after raw usageHistory has
	// been pruned. Inspect only rows whose JSON mentions a compatible id.
	rows, err := db.Query(`SELECT data FROM usageDaily WHERE data LIKE ?`, "%-compatible-%")
	if err != nil {
		return nil, fmt.Errorf("detect legacy nanogpt ids in usageDaily: %w", err)
	}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan legacy nanogpt daily row: %w", err)
		}
		var day map[string]any
		if json.Unmarshal([]byte(raw), &day) != nil {
			continue
		}
		for _, field := range []string{"byProvider", "providers"} {
			m, _ := day[field].(map[string]any)
			for id := range m {
				if isLegacyNanoGPTProviderID(id) {
					ids[id] = true
				}
			}
		}
		for _, field := range []string{"byModel", "byApiKey", "byEndpoint", "byAccount"} {
			m, _ := day[field].(map[string]any)
			for key, value := range m {
				if bucket, ok := value.(map[string]any); ok {
					if id, _ := bucket["provider"].(string); isLegacyNanoGPTProviderID(id) {
						ids[id] = true
					}
				}
				for _, id := range legacyNanoGPTIDsInString(key) {
					ids[id] = true
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return ids, nil
}

func rewriteLegacyNanoGPTAnalytics(q sqlQueryExecer, ids map[string]bool) error {
	if len(ids) == 0 {
		return nil
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		if id != "" && id != "nanogpt" {
			ordered = append(ordered, id)
		}
	}
	sort.Strings(ordered)
	if len(ordered) == 0 {
		return nil
	}

	for _, oldID := range ordered {
		// requestDetails keeps provider copies in its payload JSON (top-level
		// plus failover attempts and the requestedModel prefix). Rows already
		// moved to the native provider can still carry those old references.
		rows, err := q.Query(
			`SELECT id, data FROM requestDetails WHERE provider = ? OR data LIKE ?`,
			oldID, "%"+oldID+"%",
		)
		if err != nil {
			return fmt.Errorf("query legacy nanogpt request details: %w", err)
		}
		type detailRow struct{ id, data string }
		var details []detailRow
		for rows.Next() {
			var row detailRow
			if err := rows.Scan(&row.id, &row.data); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan legacy nanogpt request detail: %w", err)
			}
			details = append(details, row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, row := range details {
			updated := row.data
			var detail map[string]any
			if json.Unmarshal([]byte(row.data), &detail) == nil {
				detail["provider"] = "nanogpt"
				rewriteLegacyNanoGPTStrings(detail, oldID)
				if encoded, err := json.Marshal(detail); err == nil {
					updated = string(encoded)
				}
			}
			if updated == row.data {
				if _, err := q.Exec(`UPDATE requestDetails SET provider = 'nanogpt' WHERE id = ?`, row.id); err != nil {
					return fmt.Errorf("update legacy nanogpt request detail %s: %w", row.id, err)
				}
				continue
			}
			if _, err := q.Exec(`UPDATE requestDetails SET provider = 'nanogpt', data = ? WHERE id = ?`, updated, row.id); err != nil {
				return fmt.Errorf("update legacy nanogpt request detail %s: %w", row.id, err)
			}
		}

		if _, err := q.Exec(`UPDATE usageHistory SET provider = 'nanogpt' WHERE provider = ?`, oldID); err != nil {
			return fmt.Errorf("update legacy nanogpt usage history: %w", err)
		}
		if err := rewriteLegacyNanoGPTUsageMeta(q, oldID); err != nil {
			return err
		}
		if _, err := q.Exec(`UPDATE compressionAnalytics SET provider = 'nanogpt' WHERE provider = ?`, oldID); err != nil {
			return fmt.Errorf("update legacy nanogpt compression analytics: %w", err)
		}
		if err := mergeLegacyNanoGPTDisabledModels(q, oldID); err != nil {
			return err
		}
	}

	// Daily rollups: merge buckets and re-key composite entries.
	rows, err := q.Query(`SELECT dateKey, data FROM usageDaily`)
	if err != nil {
		return fmt.Errorf("query usageDaily for nanogpt rewrite: %w", err)
	}
	type dailyRow struct{ key, data string }
	var daily []dailyRow
	for rows.Next() {
		var row dailyRow
		if err := rows.Scan(&row.key, &row.data); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan usageDaily for nanogpt rewrite: %w", err)
		}
		daily = append(daily, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range daily {
		updated, changed := rewriteNanoGPTDailyJSON(row.data, ids)
		if !changed {
			continue
		}
		if _, err := q.Exec(`UPDATE usageDaily SET data = ? WHERE dateKey = ?`, updated, row.key); err != nil {
			return fmt.Errorf("update usageDaily %s for nanogpt rewrite: %w", row.key, err)
		}
	}
	return nil
}

func rewriteNanoGPTDailyJSON(raw string, ids map[string]bool) (string, bool) {
	if raw == "" {
		return raw, false
	}
	var day map[string]any
	if err := json.Unmarshal([]byte(raw), &day); err != nil || day == nil {
		return raw, false
	}
	changed := false
	legacy := func(id string) bool {
		if id == "" || id == "nanogpt" {
			return false
		}
		return ids[id] || isLegacyNanoGPTProviderID(id)
	}

	if bp, ok := day["byProvider"].(map[string]any); ok {
		for id := range ids {
			if !legacy(id) {
				continue
			}
			srcVal, exists := bp[id]
			if !exists {
				continue
			}
			src, _ := srcVal.(map[string]any)
			dst, _ := bp["nanogpt"].(map[string]any)
			if dst == nil {
				dst = map[string]any{}
			}
			if src != nil {
				mergeDailyJSONBucket(dst, src)
			}
			bp["nanogpt"] = dst
			delete(bp, id)
			changed = true
		}
	}

	if provs, ok := day["providers"].(map[string]any); ok {
		for id := range ids {
			if !legacy(id) {
				continue
			}
			srcVal, exists := provs[id]
			if !exists {
				continue
			}
			src, _ := srcVal.(map[string]any)
			dst, _ := provs["nanogpt"].(map[string]any)
			if dst == nil {
				dst = map[string]any{}
			}
			if src != nil {
				mergeDailyJSONBucket(dst, src)
			}
			provs["nanogpt"] = dst
			delete(provs, id)
			changed = true
		}
	}

	for _, field := range []string{"byModel", "byApiKey", "byEndpoint", "byAccount"} {
		m, ok := day[field].(map[string]any)
		if !ok {
			continue
		}
		keys := make([]string, 0, len(m))
		for key := range m {
			keys = append(keys, key)
		}
		for _, key := range keys {
			val, exists := m[key]
			if !exists {
				continue
			}
			bucket, ok := val.(map[string]any)
			if !ok {
				continue
			}
			newKey := key
			keyChanged := false
			for id := range ids {
				if !legacy(id) {
					continue
				}
				if suffix := "|" + id; strings.HasSuffix(key, suffix) {
					newKey = strings.TrimSuffix(key, suffix) + "|nanogpt"
					keyChanged = true
					break
				}
			}
			providerChanged := false
			if prov, _ := bucket["provider"].(string); legacy(prov) {
				bucket["provider"] = "nanogpt"
				providerChanged = true
			}
			if !keyChanged && !providerChanged {
				continue
			}
			changed = true
			if !keyChanged {
				m[key] = bucket
				continue
			}
			delete(m, key)
			if existingVal, exists := m[newKey]; exists {
				if existing, ok := existingVal.(map[string]any); ok {
					m[newKey] = mergeDailyJSONBucket(existing, bucket)
					continue
				}
			}
			m[newKey] = bucket
		}
	}

	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(day)
	if err != nil {
		return raw, false
	}
	return string(encoded), true
}

// collectLegacyNanoGPTStrings walks decoded JSON payloads and reports any
// legacy compatible-node id stored under provider/requestedModel fields.
func collectLegacyNanoGPTStrings(value any, visit func(string)) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if s, ok := child.(string); ok && (key == "provider" || key == "requestedModel") {
				visit(legacyNanoGPTPrefixID(s))
			}
			collectLegacyNanoGPTStrings(child, visit)
		}
	case []any:
		for _, child := range v {
			collectLegacyNanoGPTStrings(child, visit)
		}
	}
}

func legacyNanoGPTPrefixID(s string) string {
	trimmed := strings.TrimSpace(s)
	if i := strings.IndexByte(trimmed, '/'); i > 0 {
		return trimmed[:i]
	}
	return trimmed
}

func legacyNanoGPTIDsInString(s string) []string {
	var out []string
	for _, token := range strings.FieldsFunc(s, func(r rune) bool { return r == '|' || r == '/' || r == ' ' }) {
		if isLegacyNanoGPTProviderID(token) {
			out = append(out, token)
		}
	}
	return out
}

// rewriteLegacyNanoGPTStrings rewrites provider names and "<oldID>/<model>"
// prefixes inside a decoded request-detail payload.
func rewriteLegacyNanoGPTPrefix(s, oldID string) (string, bool) {
	if s == oldID {
		return "nanogpt", true
	}
	if strings.HasPrefix(s, oldID+"/") {
		rest := strings.TrimPrefix(s, oldID+"/")
		// The legacy compatibility layer sometimes stored a double provider
		// prefix ("<oldID>/nanogpt/<model>"); collapse it on rewrite.
		if strings.HasPrefix(rest, "nanogpt/") {
			return rest, true
		}
		return "nanogpt/" + rest, true
	}
	return s, false
}

func rewriteLegacyNanoGPTStrings(value any, oldID string) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			switch c := child.(type) {
			case string:
				if next, changed := rewriteLegacyNanoGPTPrefix(c, oldID); changed {
					v[key] = next
				}
			case map[string]any:
				rewriteLegacyNanoGPTStrings(c, oldID)
			case []any:
				rewriteLegacyNanoGPTStrings(c, oldID)
			}
		}
	case []any:
		for i, child := range v {
			switch c := child.(type) {
			case string:
				if next, changed := rewriteLegacyNanoGPTPrefix(c, oldID); changed {
					v[i] = next
				}
			case map[string]any:
				rewriteLegacyNanoGPTStrings(c, oldID)
			case []any:
				rewriteLegacyNanoGPTStrings(c, oldID)
			}
		}
	}
}

func rewriteLegacyNanoGPTUsageMeta(q sqlQueryExecer, oldID string) error {
	rows, err := q.Query(`SELECT id, meta FROM usageHistory WHERE meta LIKE ?`, "%"+oldID+"%")
	if err != nil {
		return fmt.Errorf("query legacy nanogpt usage meta: %w", err)
	}
	type metaRow struct {
		id   int64
		meta string
	}
	var metas []metaRow
	for rows.Next() {
		var row metaRow
		if err := rows.Scan(&row.id, &row.meta); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan legacy nanogpt usage meta: %w", err)
		}
		metas = append(metas, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range metas {
		var meta map[string]any
		if json.Unmarshal([]byte(row.meta), &meta) != nil {
			continue
		}
		changed := false
		if provider, _ := meta["provider"].(string); provider == oldID {
			meta["provider"] = "nanogpt"
			changed = true
		}
		before, _ := json.Marshal(meta)
		rewriteLegacyNanoGPTStrings(meta, oldID)
		after, err := json.Marshal(meta)
		if err != nil || (!changed && string(before) == string(after)) {
			continue
		}
		if _, err := q.Exec(`UPDATE usageHistory SET meta = ? WHERE id = ?`, string(after), row.id); err != nil {
			return fmt.Errorf("update legacy nanogpt usage meta %d: %w", row.id, err)
		}
	}
	return nil
}

// mergeLegacyNanoGPTDisabledModels folds the disabled-model list stored under
// the deleted compatible node id into the native provider's list. The old key
// is otherwise a persistent "compatible" shadow in the kv scope.
func mergeLegacyNanoGPTDisabledModels(q sqlQueryExecer, oldID string) error {
	var oldRaw string
	err := q.QueryRow(`SELECT value FROM kv WHERE scope = 'disabledModels' AND key = ?`, oldID).Scan(&oldRaw)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("query legacy nanogpt disabled models: %w", err)
	}
	var oldList []string
	_ = json.Unmarshal([]byte(oldRaw), &oldList)
	var currentRaw string
	currentErr := q.QueryRow(`SELECT value FROM kv WHERE scope = 'disabledModels' AND key = 'nanogpt'`).Scan(&currentRaw)
	if currentErr != nil && currentErr != sql.ErrNoRows {
		return fmt.Errorf("query native nanogpt disabled models: %w", currentErr)
	}
	var merged []string
	if currentErr == nil {
		_ = json.Unmarshal([]byte(currentRaw), &merged)
	}
	seen := make(map[string]bool, len(merged)+len(oldList))
	for _, m := range merged {
		seen[m] = true
	}
	for _, m := range oldList {
		if !seen[m] {
			seen[m] = true
			merged = append(merged, m)
		}
	}
	if merged == nil {
		merged = []string{}
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return fmt.Errorf("encode merged nanogpt disabled models: %w", err)
	}
	if _, err := q.Exec(`DELETE FROM kv WHERE scope = 'disabledModels' AND key = ?`, oldID); err != nil {
		return fmt.Errorf("delete legacy nanogpt disabled models: %w", err)
	}
	if currentErr == sql.ErrNoRows {
		_, err = q.Exec(`INSERT INTO kv (scope, key, value) VALUES ('disabledModels', 'nanogpt', ?)`, string(encoded))
	} else {
		_, err = q.Exec(`UPDATE kv SET value = ? WHERE scope = 'disabledModels' AND key = 'nanogpt'`, string(encoded))
	}
	if err != nil {
		return fmt.Errorf("write native nanogpt disabled models: %w", err)
	}
	return nil
}

// mergeDailyJSONBucket adds numeric counters and fills empty string labels from
// src into dst, recursing into nested maps such as providers[].models.
func mergeDailyJSONBucket(dst, src map[string]any) map[string]any {
	for k, v := range src {
		switch sv := v.(type) {
		case float64:
			if dv, ok := dst[k].(float64); ok {
				dst[k] = dv + sv
			} else if _, exists := dst[k]; !exists {
				dst[k] = sv
			}
		case string:
			if ds, _ := dst[k].(string); ds == "" {
				dst[k] = sv
			}
		case map[string]any:
			if dm, ok := dst[k].(map[string]any); ok {
				dst[k] = mergeDailyJSONBucket(dm, sv)
			} else if _, exists := dst[k]; !exists {
				dst[k] = sv
			}
		default:
			if _, exists := dst[k]; !exists {
				dst[k] = sv
			}
		}
	}
	return dst
}
