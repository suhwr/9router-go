package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"9router/proxy/internal/vault"
)

// The three sealed column pairs on providerConnections.
const (
	SlotSecret  = "secret"
	SlotToken   = "token"
	SlotRefresh = "refresh"
)

var providerSpecificSecretFields = []string{
	"consoleApiKey",
	"alibabaConsoleCookie",
	"alibabaConsoleSecToken",
	"xiaomiMimoConsoleCookie",
	"qwenCloudCookie",
	"qwenCloudSecToken",
	"volcConsoleCookie",
	"volcCsrfToken",
	"ollamaUsageCookie",
	"ollamaCloudUsageCookie",
	"ollamaCloudCookie",
	"usageCookie",
	"accessToken",
	"refreshToken",
	"idToken",
	"apiKey",
	"secretAccessKey",
	"awsSecretAccessKey",
	"sessionToken",
	"awsSessionToken",
	"openCodeGoAuthCookie",
	"opencodeGoAuthCookie",
	"authCookie",
	// deepSeekCookie is the site's own session cookie for the DeepSeek Web
	// provider. It is a credential: the WAF reads it, and it decides whether
	// the site's document path answers the router or challenges it.
	"deepSeekCookie",
	"firebaseIdToken",
	// OAuth / provider-specific tokens that previously bypassed vault sealing.
	"dpopJwk",
	"clientSecret",
	"controlKey",
	"copilotToken",
	"cookie",
	"zcodeJwtToken",
	"zaiBusinessToken",
	"zaiRefreshToken",
	"oauthAccessToken",
	"webhookSecret",
	"signingKey",
	// A proxy address may carry the proxy's password.
	"connectionProxyUrl",
}

var slotFields = map[string][]string{
	SlotSecret:  {"apiKey", "clientSecret"},
	SlotToken:   {"accessToken", "authToken", "idToken"},
	SlotRefresh: {"refreshToken"},
}

var slotColumns = map[string][2]string{
	SlotSecret:  {"secretWrappedDEK", "secretCiphertext"},
	SlotToken:   {"tokenWrappedDEK", "tokenCiphertext"},
	SlotRefresh: {"refreshWrappedDEK", "refreshCiphertext"},
}

// SealedSlots is the slot order every fixed-width sealed read and write uses.
var SealedSlots = []string{SlotSecret, SlotToken, SlotRefresh}

const sealedColumns = `secretWrappedDEK, secretCiphertext, tokenWrappedDEK, tokenCiphertext, refreshWrappedDEK, refreshCiphertext`

const sealedColumnsCoalesced = `COALESCE(secretWrappedDEK, ''), COALESCE(secretCiphertext, ''), COALESCE(tokenWrappedDEK, ''), COALESCE(tokenCiphertext, ''), COALESCE(refreshWrappedDEK, ''), COALESCE(refreshCiphertext, '')`

// SetVault installs the vault and drops settings parsed without it.
func (r *Repo) SetVault(v *vault.Vault) {
	r.vault.Store(v)
	r.settingsCache.Store(nil)
	r.rawSettingsCache.Store(nil)
	r.settingsRawRow.Store(nil)
	r.connSnapCache.Store(nil)
	r.vaultOpenMu.Lock()
	r.vaultOpenCache = nil
	r.vaultOpenMu.Unlock()
}

func (r *Repo) Vault() *vault.Vault {
	v, _ := r.vault.Load().(*vault.Vault)
	if v == nil {
		return nil
	}
	return v
}

func (r *Repo) sealingEnabled() bool {
	v := r.Vault()
	return v != nil && v.Enabled()
}

func (r *Repo) GetConnectionSealed(id, field string) (wrappedDEK, ciphertext string, ok bool, err error) {
	cols, known := slotColumns[field]
	if !known {
		return "", "", false, fmt.Errorf("get connection sealed %s: unknown slot %q", id, field)
	}
	row := r.db.QueryRow(
		`SELECT `+cols[0]+`, `+cols[1]+` FROM providerConnections WHERE id = ? LIMIT 1`, id)
	if err = row.Scan(&wrappedDEK, &ciphertext); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", false, nil
		}
		return "", "", false, fmt.Errorf("get connection sealed %s: %w", id, err)
	}
	return wrappedDEK, ciphertext, wrappedDEK != "" || ciphertext != "", nil
}

func (r *Repo) SetConnectionSealed(ctx context.Context, id, field, wrappedDEK, ciphertext string) error {
	cols, known := slotColumns[field]
	if !known {
		return fmt.Errorf("set connection sealed %s: unknown slot %q", id, field)
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE providerConnections SET `+cols[0]+` = ?, `+cols[1]+` = ?, updatedAt = ? WHERE id = ?`,
		wrappedDEK, ciphertext, nowUTC(), id)
	if err != nil {
		return fmt.Errorf("set connection sealed %s/%s: %w", id, field, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("set connection sealed %s/%s: no such connection", id, field)
	}
	return nil
}

func (r *Repo) SetConnectionWrappedDEK(ctx context.Context, id, field, wrappedDEK string) error {
	cols, known := slotColumns[field]
	if !known {
		return fmt.Errorf("set connection wrapped dek %s: unknown slot %q", id, field)
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE providerConnections SET `+cols[0]+` = ?, updatedAt = ? WHERE id = ?`,
		wrappedDEK, nowUTC(), id)
	if err != nil {
		return fmt.Errorf("set connection wrapped dek %s/%s: %w", id, field, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("set connection wrapped dek %s/%s: no such connection", id, field)
	}
	return nil
}

// ConnectionSealCandidate is a row still carrying a plaintext credential with
// no sealed slot written yet.
type ConnectionSealCandidate struct {
	ID   string
	Data string
}

func (r *Repo) ListConnectionsNeedingSeal(ctx context.Context) ([]ConnectionSealCandidate, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, data FROM providerConnections`)
	if err != nil {
		return nil, fmt.Errorf("list connections needing seal: %w", err)
	}
	defer rows.Close()

	var out []ConnectionSealCandidate
	for rows.Next() {
		var c ConnectionSealCandidate
		if err = rows.Scan(&c.ID, &c.Data); err != nil {
			return nil, fmt.Errorf("list connections needing seal: scan: %w", err)
		}
		if len(connSecretFields(c.Data)) > 0 {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func (r *Repo) VaultCounts(ctx context.Context) (sealed, plaintext int, err error) {
	rows, err := r.db.QueryContext(ctx, `SELECT data, secretCiphertext, tokenCiphertext, refreshCiphertext FROM providerConnections`)
	if err != nil {
		return 0, 0, fmt.Errorf("vault counts: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var data, secretCt, tokenCt, refreshCt string
		if err = rows.Scan(&data, &secretCt, &tokenCt, &refreshCt); err != nil {
			return 0, 0, fmt.Errorf("vault counts: scan: %w", err)
		}
		hasCiphertext := secretCt != "" || tokenCt != "" || refreshCt != ""
		hasPlaintext := len(connSecretFields(data)) > 0

		if hasCiphertext && !hasPlaintext {
			sealed++
		} else if !hasCiphertext && hasPlaintext {
			plaintext++
		} else if hasCiphertext && hasPlaintext {
			// Partially sealed (e.g. top-level sealed but nested unsealed) counts as plaintext/unsealed until fully sealed
			plaintext++
		} else {
			// Neither ciphertexts nor plaintext secrets (e.g. no credentials at all)
			// Traditionally considered sealed or plain? Let's check original behavior:
			// Original: secretCiphertext == '' && tokenCiphertext == '' && refreshCiphertext == '' was isPlain = 1.
			// But wait, if there are no secrets at all, was it counted as plain or sealed?
			// Original CASE WHEN secretCiphertext = '' ... THEN 1 ELSE 0 END counted empty ciphertexts as plain.
			// Wait, let's keep exact compatibility for rows without secrets or ciphertexts, or check what existing tests expect.
			plaintext++
		}
	}
	if err = rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("vault counts: %w", err)
	}
	return sealed, plaintext, nil
}

// rewrapConnections moves the wrapped keys of every provider credential to
// newKey. The ciphertext columns are never written: writing them back would
// race a token refresh and destroy the newer credential.
func (r *Repo) rewrapConnections(ctx context.Context, tx *sql.Tx, v *vault.Vault, newKey []byte) (moved int, failures []string, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, secretWrappedDEK, tokenWrappedDEK, refreshWrappedDEK FROM providerConnections
		WHERE secretWrappedDEK <> '' OR tokenWrappedDEK <> '' OR refreshWrappedDEK <> ''`)
	if err != nil {
		return 0, nil, fmt.Errorf("rotate master key: read connections: %w", err)
	}
	type target struct{ id, slot, wrapped string }
	var targets []target
	for rows.Next() {
		var id string
		var wrapped [3]string
		if err := rows.Scan(&id, &wrapped[0], &wrapped[1], &wrapped[2]); err != nil {
			rows.Close()
			return 0, nil, fmt.Errorf("rotate master key: read connections: %w", err)
		}
		for i, slot := range SealedSlots {
			if wrapped[i] != "" {
				targets = append(targets, target{id: id, slot: slot, wrapped: wrapped[i]})
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, nil, fmt.Errorf("rotate master key: read connections: %w", err)
	}
	for _, t := range targets {
		wrapped, err := v.RewrapWithAAD(t.wrapped, newKey, connSlotAAD(t.id, t.slot))
		if err != nil {
			failures = append(failures, t.id+"/"+t.slot)
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE providerConnections SET `+slotColumns[t.slot][0]+` = ? WHERE id = ?`, wrapped, t.id); err != nil {
			return 0, nil, fmt.Errorf("rotate master key: update %s/%s: %w", t.id, t.slot, err)
		}
		moved++
	}
	return moved, failures, nil
}

// ConnectionIsSealed reports whether any credential of the row is encrypted.
func (r *Repo) ConnectionIsSealed(ctx context.Context, id string) (bool, error) {
	_, sealed, err := r.rawConnectionSnapshot(ctx, id)
	if err != nil {
		return false, err
	}
	return sealed != [6]string{}, nil
}
