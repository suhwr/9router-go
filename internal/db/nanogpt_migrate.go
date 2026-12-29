package db

import (
	"database/sql"
	json "encoding/json/v2"
	"fmt"
	"strings"
	"time"
)

// MigrateNanoGPTCompatibleNode moves an operator-created OpenAI-compatible node
// that points at NanoGPT onto the native "nanogpt" provider.
//
// The legacy setup stores the gateway as a providerNodes row
// (id "openai-compatible-chat-nanogpt", prefix "nanogpt"), its API key as a
// providerConnections row under that same compatible-node id, and combos that
// already address models as "nanogpt/<model>". After this migration:
//   - connections belong to the native "nanogpt" provider with authType apikey,
//   - combo model ids stay on the "nanogpt/" prefix with the legacy ":caching"
//     suffix removed (the native executor injects caching=true itself),
//   - the obsolete compatible node and its cached catalog rows are removed.
//
// It is idempotent: once the node is gone the query finds nothing to do.
func MigrateNanoGPTCompatibleNode(db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("migrate nanogpt node: nil db")
	}
	rows, err := db.Query(`SELECT id, COALESCE(name, ''), data FROM providerNodes`)
	if err != nil {
		return fmt.Errorf("query provider nodes: %w", err)
	}
	var nodeIDs []string
	for rows.Next() {
		var id, name, rawData string
		if err := rows.Scan(&id, &name, &rawData); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan provider node: %w", err)
		}
		if !isNanoGPTCompatibleNode(id, name, rawData) {
			continue
		}
		nodeIDs = append(nodeIDs, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, oldID := range nodeIDs {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := migrateNanoGPTNode(db, oldID, now); err != nil {
			return err
		}
	}
	// Rewrite historical analytics recorded under the legacy compatible node id
	// (usageHistory, requestDetails, usageDaily, compressionAnalytics) so the
	// dashboard topology and usage tables show one canonical NanoGPT provider.
	// This also runs when the node is already gone (an upgraded database).
	return rewriteNanoGPTLegacyAnalytics(db)
}

func isNanoGPTCompatibleNode(id, name, rawData string) bool {
	if strings.EqualFold(id, "openai-compatible-chat-nanogpt") {
		return true
	}
	if !strings.HasPrefix(id, "openai-compatible-") {
		return false
	}
	var data struct {
		Prefix  string `json:"prefix"`
		BaseURL string `json:"baseUrl"`
	}
	if rawData != "" {
		_ = json.Unmarshal([]byte(rawData), &data)
	}
	prefix := strings.ToLower(strings.TrimSpace(data.Prefix))
	base := strings.ToLower(strings.TrimSpace(data.BaseURL))
	if prefix == "nanogpt" || strings.Contains(base, "nano-gpt.com") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(name), "nanogpt") ||
		strings.EqualFold(strings.TrimSpace(name), "nano gpt")
}

func migrateNanoGPTNode(db *sql.DB, oldID, now string) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin nanogpt migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Move connections, preserving credentials, locks, and connection id.
	if _, err := tx.Exec(
		`UPDATE providerConnections SET provider = 'nanogpt', authType = 'apikey', updatedAt = ? WHERE provider = ?`,
		now, oldID,
	); err != nil {
		return fmt.Errorf("move nanogpt connection: %w", err)
	}

	// Normalize combo entries that used the old node id or carried the legacy
	// caching suffix. Existing "nanogpt/<model>" entries need only suffix cleanup.
	rows, err := tx.Query(`SELECT id, models FROM combos`)
	if err != nil {
		return fmt.Errorf("query combos: %w", err)
	}
	type comboRow struct {
		id     string
		models string
	}
	var combos []comboRow
	for rows.Next() {
		var id, models string
		if err := rows.Scan(&id, &models); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan combo: %w", err)
		}
		combos = append(combos, comboRow{id: id, models: models})
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, combo := range combos {
		var models []string
		if err := json.Unmarshal([]byte(combo.models), &models); err != nil {
			continue
		}
		changed := false
		for i, entry := range models {
			next := entry
			if strings.HasPrefix(next, oldID+"/") {
				next = "nanogpt/" + strings.TrimPrefix(next, oldID+"/")
			}
			if strings.HasPrefix(next, "nanogpt/") {
				next = stripLegacyCachingSuffix(next)
			}
			if next != entry {
				models[i] = next
				changed = true
			}
		}
		if !changed {
			continue
		}
		encoded, err := json.Marshal(models)
		if err != nil {
			continue
		}
		if _, err := tx.Exec(`UPDATE combos SET models = ?, updatedAt = ? WHERE id = ?`, string(encoded), now, combo.id); err != nil {
			return fmt.Errorf("update combo %s: %w", combo.id, err)
		}
	}

	// Drop the legacy compatible node and its cached catalog entries so the
	// native provider is the only NanoGPT surface left.
	if _, err := tx.Exec(`DELETE FROM providerNodes WHERE id = ?`, oldID); err != nil {
		return fmt.Errorf("delete nanogpt node: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM kv WHERE key LIKE ? ESCAPE '\'`, escapeLike(oldID)+"|%"); err != nil {
		return fmt.Errorf("delete nanogpt kv: %w", err)
	}

	// Keep historical analytics attached to the native provider id rather than
	// the deleted compatible node. Doing this in the same transaction avoids a
	// half-migrated state where connections moved but topology rows did not.
	if err := rewriteLegacyNanoGPTAnalytics(tx, map[string]bool{oldID: true}); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit nanogpt migration: %w", err)
	}
	return nil
}

func stripLegacyCachingSuffix(model string) string {
	for {
		lower := strings.ToLower(model)
		stripped := false
		for _, suffix := range []string{":caching", ":cache", ":cached"} {
			if strings.HasSuffix(lower, suffix) {
				model = strings.TrimSpace(model[:len(model)-len(suffix)])
				stripped = true
				break
			}
		}
		if !stripped {
			return model
		}
	}
}
