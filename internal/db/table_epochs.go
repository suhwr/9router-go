package db

import (
	"database/sql"
	"strings"
	"sync"
	"sync/atomic"
)

type tableMask uint8

const (
	maskSettings tableMask = 1 << iota
	maskProviderConnections
	maskModelAccess
	maskGuardrailPolicies
	maskKV
	maskCombos
)

// TableEpochs tracks per-table write generations for a single *sql.DB handle.
// Only mutating statements that touch a tracked table bump its counter, so
// high-frequency telemetry writes (usageHistory, requestDetails, spam_requests,
// audit_logs, apiKeys) never invalidate read-mostly hot-path snapshots.
type TableEpochs struct {
	Settings            atomic.Uint64
	ProviderConnections atomic.Uint64
	ModelAccess         atomic.Uint64
	GuardrailPolicies   atomic.Uint64
	KV                  atomic.Uint64
	Combos              atomic.Uint64
}

func (e *TableEpochs) bump(mask tableMask) {
	if e == nil || mask == 0 {
		return
	}
	if mask&maskSettings != 0 {
		e.Settings.Add(1)
	}
	if mask&maskProviderConnections != 0 {
		e.ProviderConnections.Add(1)
	}
	if mask&maskModelAccess != 0 {
		e.ModelAccess.Add(1)
	}
	if mask&maskGuardrailPolicies != 0 {
		e.GuardrailPolicies.Add(1)
	}
	if mask&maskKV != 0 {
		e.KV.Add(1)
	}
	if mask&maskCombos != 0 {
		e.Combos.Add(1)
	}
}

var dbEpochsRegistry sync.Map // *sql.DB -> *TableEpochs

func registerDBEpochs(database *sql.DB, epochs *TableEpochs) {
	if database == nil || epochs == nil {
		return
	}
	dbEpochsRegistry.Store(database, epochs)
}

func lookupDBEpochs(database *sql.DB) *TableEpochs {
	if database == nil {
		return nil
	}
	v, ok := dbEpochsRegistry.Load(database)
	if !ok {
		return nil
	}
	ep, _ := v.(*TableEpochs)
	return ep
}

// GuardrailPoliciesEpoch returns the current write generation for
// guardrail_policies and true when epoch tracking is active on this Repo.
func (r *Repo) GuardrailPoliciesEpoch() (uint64, bool) {
	if r == nil || r.epochs == nil {
		return 0, false
	}
	return r.epochs.GuardrailPolicies.Load(), true
}

// classifyWriteMask returns the bitmask of tracked tables a SQL statement may
// modify. Pure read statements (SELECT, PRAGMA, EXPLAIN) return 0 immediately.
func classifyWriteMask(query string) tableMask {
	q := strings.TrimSpace(query)
	if q == "" {
		return 0
	}
	if hasASCIIPrefixFold(q, "select") || hasASCIIPrefixFold(q, "pragma") || hasASCIIPrefixFold(q, "explain") {
		return 0
	}
	var mask tableMask
	if containsASCIIFold(q, "settings") {
		mask |= maskSettings
	}
	if containsASCIIFold(q, "providerconnections") {
		mask |= maskProviderConnections
	}
	if containsASCIIFold(q, "api_key_model_access") || containsASCIIFold(q, "model_access_groups") {
		mask |= maskModelAccess
	}
	if containsASCIIFold(q, "guardrail_policies") {
		mask |= maskGuardrailPolicies
	}
	if containsWordASCIIFold(q, "kv") {
		mask |= maskKV
	}
	if containsWordASCIIFold(q, "combos") {
		mask |= maskCombos
	}
	return mask
}

func isIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func containsWordASCIIFold(s, lowerWord string) bool {
	n := len(lowerWord)
	if n == 0 || len(s) < n {
		return false
	}
	first := lowerWord[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		if i > 0 && isIdentChar(s[i-1]) {
			continue
		}
		if i+n < len(s) && isIdentChar(s[i+n]) {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			cj := s[i+j]
			if cj >= 'A' && cj <= 'Z' {
				cj += 'a' - 'A'
			}
			if cj != lowerWord[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func hasASCIIPrefixFold(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	if len(s) > len(lowerPrefix) {
		next := s[len(lowerPrefix)]
		if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || (next >= '0' && next <= '9') || next == '_' {
			return false
		}
	}
	return true
}

func containsASCIIFold(s, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 || len(s) < n {
		return false
	}
	first := lowerNeedle[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			cj := s[i+j]
			if cj >= 'A' && cj <= 'Z' {
				cj += 'a' - 'A'
			}
			if cj != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
