package db

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"9router/proxy/internal/log"
	"9router/proxy/internal/vault"
)

// ErrWrongMasterKey means the configured master key does not open what this
// database holds. Starting anyway would lock everybody out and mix two keys.
var ErrWrongMasterKey = errors.New("the master key does not open the stored credentials")

// SealedSettingKeys are the settings encrypted at rest: credentials, and the
// addresses that carry one.
var SealedSettingKeys = []string{
	"password",
	"oidcClientSecret",
	"webhookSecret",
	"webhookUrl",
	"audit_chain_key",
	retiredAuditKeysKey,
	"mitmSudoEncrypted",
	"tunnelToken",
	"tunnelCfApiToken",
	"tailscaleAuthKey",
	"uptimeKumaPushUrl",
	"outboundProxyUrl",
	"providerOverrides",
}

const (
	vaultCheckScope = "vault"
	vaultCheckKey   = "check"
	vaultCheckValue = "9router"
	// sealedField holds the encrypted part of a JSON row whose other fields
	// stay queryable.
	sealedField = "sealed"
)

// sealedKV names the kv rows encrypted at rest, as scope or scope/key.
var sealedKV = map[string]bool{
	"totp":                       true,
	"jailbreak_sync/githubToken": true,
	vaultCheckScope:              true,
}

const sealedKVScopes = `'totp', 'jailbreak_sync', 'vault'`

func kvIsSealed(scope, key string) bool { return sealedKV[scope] || sealedKV[scope+"/"+key] }

func kvPurpose(scope, key string) string { return "kv/" + scope + "/" + key }

// AttachVault loads the master key and proves that it fits this database.
func (r *Repo) AttachVault(ctx context.Context, dataDir string) error {
	needsKey, err := r.holdsSealedValues(ctx)
	if err != nil {
		return err
	}
	v, err := vault.Load(dataDir, needsKey)
	if err != nil {
		return err
	}
	if err := r.checkMasterKey(ctx, v); err != nil {
		return err
	}
	r.SetVault(v)
	return r.SetKVContext(ctx, vaultCheckScope, vaultCheckKey, vaultCheckValue)
}

func (r *Repo) holdsSealedValues(ctx context.Context) (bool, error) {
	var found bool
	err := r.db.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM kv WHERE scope = ? AND key = ?) OR
		EXISTS(SELECT 1 FROM providerConnections WHERE secretWrappedDEK <> '' OR tokenWrappedDEK <> '' OR refreshWrappedDEK <> '')`,
		vaultCheckScope, vaultCheckKey).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("look for sealed values: %w", err)
	}
	return found, nil
}

func (r *Repo) checkMasterKey(ctx context.Context, v *vault.Vault) error {
	var stored string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE scope = ? AND key = ?`, vaultCheckScope, vaultCheckKey).Scan(&stored)
	switch {
	case err == nil:
		if _, err := v.OpenText(kvPurpose(vaultCheckScope, vaultCheckKey), stored); err != nil {
			return ErrWrongMasterKey
		}
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("read master key check: %w", err)
	}
	// A database from before the check existed: one credential that opens is
	// enough proof, and one row under a lost key must not stop the others.
	rows, err := r.db.QueryContext(ctx, `SELECT `+sealedColumns+` FROM providerConnections`)
	if err != nil {
		return fmt.Errorf("read sealed credentials: %w", err)
	}
	defer rows.Close()
	sealed := false
	for rows.Next() {
		var c [6]string
		if err := rows.Scan(&c[0], &c[1], &c[2], &c[3], &c[4], &c[5]); err != nil {
			return fmt.Errorf("read sealed credentials: %w", err)
		}
		for i := 0; i < len(c); i += 2 {
			if c[i] == "" || c[i+1] == "" {
				continue
			}
			sealed = true
			if _, err := v.Open(c[i], c[i+1]); err == nil {
				return nil
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read sealed credentials: %w", err)
	}
	if sealed {
		return ErrWrongMasterKey
	}
	return nil
}

func (r *Repo) sealText(purpose, value string) (string, error) {
	if value == "" || !r.sealingEnabled() || vault.IsSealedText(value) {
		return value, nil
	}
	return r.Vault().SealText(purpose, value)
}

// openText returns stored unchanged when it cannot be opened: the caller then
// holds something that works as no credential at all.
func (r *Repo) openText(purpose, stored string) string {
	if !vault.IsSealedText(stored) {
		return stored
	}
	plain, err := r.Vault().OpenText(purpose, stored)
	if err != nil {
		log.Warn("vault", "stored value could not be opened", "place", purpose, "error", err)
		return stored
	}
	return plain
}

// DecodeSettings parses a stored settings row and opens its secrets.
func (r *Repo) DecodeSettings(stored string) (map[string]any, error) {
	settings := map[string]any{}
	if stored == "" {
		return settings, nil
	}
	if err := json.Unmarshal([]byte(stored), &settings); err != nil {
		return nil, fmt.Errorf("unmarshal settings data: %w", err)
	}
	if settings == nil {
		return map[string]any{}, nil
	}
	for _, key := range SealedSettingKeys {
		sealed, ok := settings[key].(string)
		if !ok || !vault.IsSealedText(sealed) {
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(r.openText("settings/"+key, sealed)), &value); err == nil {
			settings[key] = value
		}
	}
	return settings, nil
}

// EncodeSettings renders settings for storage with every secret sealed.
func (r *Repo) EncodeSettings(settings map[string]any) (string, error) {
	out := settings
	if r.sealingEnabled() {
		out = make(map[string]any, len(settings))
		for key, value := range settings {
			out[key] = value
		}
		for _, key := range SealedSettingKeys {
			value, ok := out[key]
			if s, isString := value.(string); !ok || value == nil || isString && (s == "" || vault.IsSealedText(s)) {
				continue
			}
			plain, err := json.Marshal(value)
			if err != nil {
				return "", fmt.Errorf("encode setting %s: %w", key, err)
			}
			if out[key], err = r.sealText("settings/"+key, string(plain)); err != nil {
				return "", fmt.Errorf("seal setting %s: %w", key, err)
			}
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("marshal settings data: %w", err)
	}
	return string(b), nil
}

// openSettingsRow returns the settings row as plain JSON for the typed parser.
func (r *Repo) openSettingsRow(stored string) string {
	if !strings.Contains(stored, `"9rv1:`) {
		return stored
	}
	settings, err := r.DecodeSettings(stored)
	if err != nil {
		return stored
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return stored
	}
	return string(b)
}

// sealFields moves the named fields of a JSON object into one sealed field.
func (r *Repo) sealFields(purpose, data string, names []string) (string, error) {
	if !r.sealingEnabled() {
		return data, nil
	}
	fields, ok := decodeObject(data)
	if !ok {
		return data, nil
	}
	secret := map[string]any{}
	for _, name := range names {
		if value, ok := fields[name]; ok && value != nil {
			secret[name] = value
			delete(fields, name)
		}
	}
	if len(secret) == 0 {
		return data, nil
	}
	plain, err := json.Marshal(secret)
	if err != nil {
		return "", fmt.Errorf("seal %s: %w", purpose, err)
	}
	if fields[sealedField], err = r.sealText(purpose, string(plain)); err != nil {
		return "", fmt.Errorf("seal %s: %w", purpose, err)
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("seal %s: %w", purpose, err)
	}
	return string(b), nil
}

// openFields reverses sealFields.
func (r *Repo) openFields(purpose, data string) string {
	if !strings.Contains(data, `"`+sealedField+`"`) {
		return data
	}
	fields, ok := decodeObject(data)
	if !ok {
		return data
	}
	sealed, ok := fields[sealedField].(string)
	if !ok || !vault.IsSealedText(sealed) {
		return data
	}
	secret, ok := decodeObject(r.openText(purpose, sealed))
	if !ok {
		return data
	}
	delete(fields, sealedField)
	for name, value := range secret {
		fields[name] = value
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return data
	}
	return string(b)
}

const (
	poolPurpose   = "proxyPool"
	detailPurpose = "requestDetail"
	filePurpose   = "file"
	cachePurpose  = "cachedAnswer"
)

var (
	poolSecretFields = []string{"proxyUrl", "urls", "lastError"}
	// detailSecretFields is the conversation. Timings, tokens and cost stay
	// readable because the dashboard sums them in SQL.
	detailSecretFields = []string{"request", "response", "attempts"}
)

// SealingEnabled reports whether an active vault is attached to this Repo.
func (r *Repo) SealingEnabled() bool {
	return r.sealingEnabled()
}

// SealDetailPayload seals an already-encoded JSON object containing the
// sensitive requestDetail fields ("request", "response", "attempts") for
// single-pass storage under the "sealed" JSON key, avoiding a second decode
// and re-encode of the entire detail row.
func (r *Repo) SealDetailPayload(plainSecretJSON []byte) (string, error) {
	if !r.sealingEnabled() {
		return "", nil
	}
	return r.Vault().SealBytesText(detailPurpose, plainSecretJSON)
}

// SealPoolData and OpenPoolData convert the data column of proxyPools, whose
// addresses carry the proxy password.
func (r *Repo) SealPoolData(data string) (string, error) {
	return r.sealFields(poolPurpose, data, poolSecretFields)
}

func (r *Repo) OpenPoolData(data string) string { return r.openFields(poolPurpose, data) }

func (r *Repo) sealBytes(purpose string, content []byte) ([]byte, error) {
	sealed, err := r.sealText(purpose, string(content))
	return []byte(sealed), err
}

func (r *Repo) openBytes(purpose string, stored []byte) ([]byte, error) {
	if !vault.IsSealedText(string(stored[:min(len(stored), 16)])) {
		return stored, nil
	}
	plain, err := r.Vault().OpenText(purpose, string(stored))
	if err != nil {
		return nil, fmt.Errorf("open stored %s: %w", purpose, err)
	}
	return []byte(plain), nil
}

// SealCachedAnswer and OpenCachedAnswer convert the response bodies the
// semantic cache keeps on disk.
func (r *Repo) SealCachedAnswer(body []byte) ([]byte, error) { return r.sealBytes(cachePurpose, body) }

func (r *Repo) OpenCachedAnswer(stored []byte) ([]byte, error) {
	return r.openBytes(cachePurpose, stored)
}

// sealedColumn is one column whose rows are sealed as a whole or in part.
type sealedColumn struct {
	table, id, column string
	blob              bool
	seal              func(string) (string, error)
	// rewrap moves a sealed value to a new key; ok is false when the row holds
	// nothing sealed.
	rewrap func(v *vault.Vault, stored string, newKey []byte) (moved string, ok bool, err error)
}

func (r *Repo) sealedColumnList() []sealedColumn {
	fieldColumn := func(table, purpose string, names []string) sealedColumn {
		return sealedColumn{
			table: table, id: "id", column: "data",
			seal: func(s string) (string, error) { return r.sealFields(purpose, s, names) },
			rewrap: func(v *vault.Vault, stored string, newKey []byte) (string, bool, error) {
				fields, ok := decodeObject(stored)
				sealed, isString := fields[sealedField].(string)
				if !ok || !isString || !vault.IsSealedText(sealed) {
					return "", false, nil
				}
				moved, err := v.RewrapText(purpose, sealed, newKey)
				if err != nil {
					return "", true, err
				}
				fields[sealedField] = moved
				b, err := json.Marshal(fields)
				return string(b), true, err
			},
		}
	}
	blobColumn := func(table, id, column, purpose string) sealedColumn {
		return sealedColumn{
			table: table, id: id, column: column, blob: true,
			seal: func(s string) (string, error) { return r.sealText(purpose, s) },
			rewrap: func(v *vault.Vault, stored string, newKey []byte) (string, bool, error) {
				if !vault.IsSealedText(stored) {
					return "", false, nil
				}
				moved, err := v.RewrapText(purpose, stored, newKey)
				return moved, true, err
			},
		}
	}
	return []sealedColumn{
		fieldColumn("proxyPools", poolPurpose, poolSecretFields),
		fieldColumn("requestDetails", detailPurpose, detailSecretFields),
		blobColumn("files", "id", "content", filePurpose),
		blobColumn("semanticCacheEntries", "key", "responseBody", cachePurpose),
	}
}

// eachRow calls fn with every id and value of a column, a page at a time so a
// large table is never held in memory. fn may update the row it was given.
func (r *Repo) eachRow(ctx context.Context, q querier, c sealedColumn, fn func(id, value string) error) error {
	const page = 100
	last := ""
	for {
		rows, err := q.QueryContext(ctx, `SELECT `+c.id+`, `+c.column+` FROM `+c.table+` WHERE `+c.id+` > ? ORDER BY `+c.id+` LIMIT `+fmt.Sprint(page), last)
		if err != nil {
			return fmt.Errorf("read %s: %w", c.table, err)
		}
		type row struct {
			id    string
			value []byte
		}
		var batch []row
		for rows.Next() {
			var item row
			if err := rows.Scan(&item.id, &item.value); err != nil {
				rows.Close()
				return fmt.Errorf("read %s: %w", c.table, err)
			}
			batch = append(batch, item)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return fmt.Errorf("read %s: %w", c.table, err)
		}
		for _, item := range batch {
			if err := fn(item.id, string(item.value)); err != nil {
				return err
			}
		}
		if len(batch) < page {
			return nil
		}
		last = batch[len(batch)-1].id
	}
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (c sealedColumn) update(ctx context.Context, q querier, id, value string) error {
	var arg any = value
	if c.blob {
		arg = []byte(value)
	}
	if _, err := q.ExecContext(ctx, `UPDATE `+c.table+` SET `+c.column+` = ? WHERE `+c.id+` = ?`, arg, id); err != nil {
		return fmt.Errorf("update %s: %w", c.table, err)
	}
	return nil
}

// SealStoredSecrets encrypts what older versions stored in the clear and
// returns how many values it moved.
func (r *Repo) SealStoredSecrets(ctx context.Context) (int, error) {
	if !r.sealingEnabled() {
		return 0, nil
	}
	sealed := 0
	var stored string
	err := r.db.QueryRowContext(ctx, `SELECT data FROM settings WHERE id = 1`).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read settings: %w", err)
	}
	if settings, ok := decodeObject(stored); ok {
		for _, key := range SealedSettingKeys {
			value, present := settings[key]
			if s, isString := value.(string); present && value != nil && (!isString || s != "" && !vault.IsSealedText(s)) {
				sealed++
			}
		}
		if sealed > 0 {
			if err := r.updateSettings(func(map[string]any) error { return nil }); err != nil {
				return 0, err
			}
		}
	}
	err = r.eachSealedKV(ctx, r.db, func(scope, key, value string) error {
		if value == "" || vault.IsSealedText(value) {
			return nil
		}
		sealed++
		return r.SetKVContext(ctx, scope, key, value)
	})
	if err != nil {
		return sealed, err
	}
	for _, c := range r.sealedColumnList() {
		err := r.eachRow(ctx, r.db, c, func(id, value string) error {
			next, err := c.seal(value)
			if err != nil || next == value {
				return err
			}
			sealed++
			return c.update(ctx, r.db, id, next)
		})
		if err != nil {
			return sealed, err
		}
	}
	return sealed, nil
}

func (r *Repo) eachSealedKV(ctx context.Context, q querier, fn func(scope, key, value string) error) error {
	rows, err := q.QueryContext(ctx, `SELECT scope, key, value FROM kv WHERE scope IN (`+sealedKVScopes+`)`)
	if err != nil {
		return fmt.Errorf("read kv: %w", err)
	}
	var found [][3]string
	for rows.Next() {
		var item [3]string
		if err := rows.Scan(&item[0], &item[1], &item[2]); err != nil {
			rows.Close()
			return fmt.Errorf("read kv: %w", err)
		}
		if kvIsSealed(item[0], item[1]) {
			found = append(found, item)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("read kv: %w", err)
	}
	for _, item := range found {
		if err := fn(item[0], item[1], item[2]); err != nil {
			return err
		}
	}
	return nil
}

// RotateMasterKey moves every stored secret to newKey and makes it current. If
// one of them cannot be moved, its name is returned and nothing changes.
func (r *Repo) RotateMasterKey(ctx context.Context, newKey []byte) (moved int, failures []string, err error) {
	v := r.Vault()
	if !v.Enabled() {
		return 0, nil, vault.ErrDisabled
	}
	settingsWriteMu.Lock()
	defer settingsWriteMu.Unlock()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("rotate master key: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	moved, failures, err = r.rewrapConnections(ctx, tx, v, newKey)
	if err != nil {
		return 0, nil, err
	}
	tn, tfailed, err := r.rewrapThinkingCache(ctx, tx, v, newKey)
	if err != nil {
		return 0, nil, err
	}
	moved, failures = moved+tn, append(failures, tfailed...)
	n, failed, err := r.rewrapSettings(ctx, tx, v, newKey)
	if err != nil {
		return 0, nil, err
	}
	moved, failures = moved+n, append(failures, failed...)
	err = r.eachSealedKV(ctx, tx, func(scope, key, value string) error {
		if !vault.IsSealedText(value) {
			return nil
		}
		next, err := v.RewrapText(kvPurpose(scope, key), value, newKey)
		if err != nil {
			failures = append(failures, kvPurpose(scope, key))
			return nil
		}
		moved++
		_, err = tx.ExecContext(ctx, `UPDATE kv SET value = ? WHERE scope = ? AND key = ?`, next, scope, key)
		return err
	})
	if err != nil {
		return 0, nil, fmt.Errorf("rotate master key: %w", err)
	}
	for _, c := range r.sealedColumnList() {
		err := r.eachRow(ctx, tx, c, func(id, value string) error {
			next, sealed, err := c.rewrap(v, value, newKey)
			if err != nil {
				failures = append(failures, c.table+"/"+id)
				return nil
			}
			if !sealed {
				return nil
			}
			moved++
			return c.update(ctx, tx, id, next)
		})
		if err != nil {
			return 0, nil, fmt.Errorf("rotate master key: %w", err)
		}
	}
	if len(failures) > 0 {
		return 0, failures, nil
	}
	// The vault keeps the old key as its fallback, so every row stays readable
	// whether or not the commit below succeeds.
	if err := v.Rotate(newKey); err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, fmt.Errorf("rotate master key: commit: %w", err)
	}
	return moved, nil, nil
}

func (r *Repo) rewrapSettings(ctx context.Context, tx *sql.Tx, v *vault.Vault, newKey []byte) (moved int, failures []string, err error) {
	var stored string
	err = tx.QueryRowContext(ctx, `SELECT data FROM settings WHERE id = 1`).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, fmt.Errorf("rotate master key: read settings: %w", err)
	}
	settings, ok := decodeObject(stored)
	if !ok {
		return 0, nil, nil
	}
	for _, key := range SealedSettingKeys {
		sealed, isString := settings[key].(string)
		if !isString || !vault.IsSealedText(sealed) {
			continue
		}
		next, err := v.RewrapText("settings/"+key, sealed, newKey)
		if err != nil {
			failures = append(failures, "settings/"+key)
			continue
		}
		settings[key] = next
		moved++
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return 0, nil, fmt.Errorf("rotate master key: encode settings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE settings SET data = ? WHERE id = 1`, string(b)); err != nil {
		return 0, nil, fmt.Errorf("rotate master key: write settings: %w", err)
	}
	return moved, failures, nil
}
