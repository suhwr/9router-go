package db

import (
	"bytes"
	"encoding/base64"
	"slices"
	"strings"

	"9router/proxy/internal/audit"
	"9router/proxy/internal/vault"
)

func (r *Repo) SetAuditRecorder(rec *audit.Recorder) {
	if rec == nil {
		r.auditRecorder.Store((*audit.Recorder)(nil))
		return
	}
	// Store a non-nil *audit.Recorder pointer. Storing the typed nil directly
	// is indistinguishable from a missing value on Load, so the nil case goes
	// through the explicit branch above.
	r.auditRecorder.Store(rec)
}

func (r *Repo) AuditRecorder() *audit.Recorder {
	v, _ := r.auditRecorder.Load().(*audit.Recorder)
	return v
}

// AuditRetentionKey is the setting that says after how many days audit rows are
// deleted.
const AuditRetentionKey = "audit_retention_days"

func (r *Repo) GetAuditRetentionDays() int {
	raw, err := r.GetSettingsRaw()
	if err != nil || raw == nil {
		return 0
	}
	switch v := raw[AuditRetentionKey].(type) {
	case int:
		if v < 0 {
			return 0
		}
		return v
	case int64:
		if v < 0 {
			return 0
		}
		return int(v)
	case float64:
		if v < 0 {
			return 0
		}
		return int(v)
	}
	return 0
}

func (r *Repo) AuditChainKey() ([]byte, bool) {
	raw, err := r.GetSettingsRaw()
	if err != nil || raw == nil {
		return nil, false
	}
	s, ok := raw["audit_chain_key"].(string)
	if !ok || s == "" {
		return nil, false
	}
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(key) != vault.KeySize {
		return nil, false
	}
	return key, true
}

func (r *Repo) SetAuditChainKey(key []byte) error {
	return r.UpdateSettingsRaw(map[string]any{
		"audit_chain_key": base64.StdEncoding.EncodeToString(key),
	})
}

const retiredAuditKeysKey = "audit_retired_keys"

// RetiredAuditKeys returns the audit keys derived from earlier master keys,
// oldest first. Rows written before a change of the master key verify with them.
func (r *Repo) RetiredAuditKeys() [][]byte {
	raw, err := r.GetSettingsRaw()
	if err != nil {
		return nil
	}
	stored, _ := raw[retiredAuditKeysKey].(string)
	var keys [][]byte
	for part := range strings.FieldsSeq(stored) {
		if key, err := base64.StdEncoding.DecodeString(part); err == nil && len(key) > 0 {
			keys = append(keys, key)
		}
	}
	return keys
}

// RetireAuditKey keeps key for verifying the rows it signed.
func (r *Repo) RetireAuditKey(key []byte) error {
	keys := r.RetiredAuditKeys()
	if slices.ContainsFunc(keys, func(k []byte) bool { return bytes.Equal(k, key) }) {
		return nil
	}
	var parts []string
	for _, k := range append(keys, key) {
		parts = append(parts, base64.StdEncoding.EncodeToString(k))
	}
	return r.UpdateSettingsRaw(map[string]any{retiredAuditKeysKey: strings.Join(parts, " ")})
}
