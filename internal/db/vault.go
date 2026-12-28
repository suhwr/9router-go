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

func (r *Repo) SetVault(v *vault.Vault) { r.vault.Store(v) }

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

func (r *Repo) RewrapConnectionDEKs(ctx context.Context, v *vault.Vault, newMasterKey []byte) (rewrapped int, failures []string, err error) {
	if v == nil || !v.Enabled() {
		return 0, nil, vault.ErrDisabled
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, `+sealedColumns+` FROM providerConnections
		WHERE secretWrappedDEK <> '' OR tokenWrappedDEK <> '' OR refreshWrappedDEK <> ''`)
	if err != nil {
		return 0, nil, fmt.Errorf("rewrap connection DEKs: %w", err)
	}
	type target struct{ id, slot, wrapped string }
	var targets []target
	for rows.Next() {
		var (
			id                             string
			secretDEK, secretCT, tokenDEK  string
			tokenCT, refreshDEK, refreshCT string
		)
		if err = rows.Scan(&id, &secretDEK, &secretCT, &tokenDEK, &tokenCT, &refreshDEK, &refreshCT); err != nil {
			rows.Close()
			return 0, nil, fmt.Errorf("rewrap connection DEKs: scan: %w", err)
		}
		for i, wrapped := range []string{secretDEK, tokenDEK, refreshDEK} {
			if wrapped != "" {
				targets = append(targets, target{id: id, slot: SealedSlots[i], wrapped: wrapped})
			}
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, nil, fmt.Errorf("rewrap connection DEKs: %w", err)
	}
	rows.Close()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("rewrap connection DEKs: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	pending := make([]target, 0, len(targets))
	for _, t := range targets {
		wrapped, rewrapErr := v.Rewrap(t.wrapped, newMasterKey)
		if rewrapErr != nil {
			failures = append(failures, t.id+"/"+t.slot)
			continue
		}
		pending = append(pending, target{id: t.id, slot: t.slot, wrapped: wrapped})
	}
	if len(failures) > 0 {
		// Fail atomically rather than leaving half the rows under the new key
		// and half under the old key.
		return 0, failures, nil
	}
	for _, t := range pending {
		col := t.slot + "WrappedDEK"
		if _, execErr := tx.ExecContext(ctx, `UPDATE providerConnections SET `+col+` = ? WHERE id = ?`, t.wrapped, t.id); execErr != nil {
			return 0, append(failures, t.id+"/"+t.slot), fmt.Errorf("rewrap connection DEKs: update %s/%s: %w", t.id, t.slot, execErr)
		}
		rewrapped++
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, fmt.Errorf("rewrap connection DEKs: commit: %w", err)
	}
	return rewrapped, failures, nil
}

// ConnectionIsSealed reports whether any credential of the row is encrypted.
func (r *Repo) ConnectionIsSealed(ctx context.Context, id string) (bool, error) {
	_, sealed, err := r.rawConnectionSnapshot(ctx, id)
	if err != nil {
		return false, err
	}
	return sealed != [6]string{}, nil
}
