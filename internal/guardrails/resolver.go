package guardrails

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"9router/proxy/internal/providers"
)

// Target identifies what a request is headed for, used to pick the most
// specific matching policy.
type Target struct {
	// Provider is the provider id the request goes to, when it is known.
	Provider string
	// Model is the id the client asked for. For a combo it is the combo's name.
	Model string
	// Upstream is the model a provider is about to serve. It differs from Model
	// for a combo member.
	Upstream string
	APIKeyID string
}

// TargetForModel is the target the requested model id already tells: the
// "openai" of "openai/gpt-4o" names the provider before any routing.
func TargetForModel(keyID, model string) Target {
	t := Target{APIKeyID: keyID, Model: model}
	if prefix, _, ok := strings.Cut(model, "/"); ok {
		t.Provider = providers.ResolveAlias(prefix)
	}
	return t
}

type policy struct {
	Config string
}

// PolicyStore is the repository capability the resolver needs.
type PolicyStore interface {
	ListGuardrailPolicies(scope, scopeID string) ([]policy, error)
}

type policyConfig struct {
	Detectors      []string        `json:"detectors"`
	Action         string          `json:"action"`
	CustomPatterns []CustomPattern `json:"customPatterns,omitempty"`
}

type sqlPolicyStore struct{ db *sql.DB }

func (s sqlPolicyStore) ListGuardrailPolicies(scope, scopeID string) ([]policy, error) {
	ctx := context.Background()
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT config FROM guardrail_policies
		 WHERE tenant_id = 'default' AND scope = ? AND scope_id = ? AND enabled = ?
		 ORDER BY id`,
		scope, scopeID, true,
	)
	if err != nil {
		return nil, fmt.Errorf("guardrails: list policies: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []policy
	for rows.Next() {
		var p policy
		if err := rows.Scan(&p.Config); err != nil {
			return nil, fmt.Errorf("guardrails: scan policy: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("guardrails: read policies: %w", err)
	}
	return out, nil
}

// NewStore returns a PolicyStore backed directly by the database handle.
func NewStore(db *sql.DB) PolicyStore { return sqlPolicyStore{db: db} }

type cachedPoliciesSnapshot struct {
	epoch    uint64
	loadedAt int64
	policies map[scopeKey][]policy
}

type cachedPolicyStore struct {
	sqlPolicyStore
	epochFn func() (uint64, bool)
	snap    atomic.Pointer[cachedPoliciesSnapshot]
}

const policyCacheSafetyTTL = int64(5 * time.Second)

// NewCachedStore returns a PolicyStore backed by db whose bulk policy lookup
// is memoized across requests as long as epochFn reports an unchanged write
// generation (within a 5s safety TTL). When epochFn reports false, it falls
// through directly to SQLite.
func NewCachedStore(db *sql.DB, epochFn func() (uint64, bool)) PolicyStore {
	if epochFn == nil {
		return sqlPolicyStore{db: db}
	}
	return &cachedPolicyStore{
		sqlPolicyStore: sqlPolicyStore{db: db},
		epochFn:        epochFn,
	}
}

func (s *cachedPolicyStore) ListAllGuardrailPolicies(ctx context.Context) (map[scopeKey][]policy, error) {
	ep, ok := s.epochFn()
	if !ok {
		return s.sqlPolicyStore.ListAllGuardrailPolicies(ctx)
	}
	now := time.Now().UnixNano()
	if c := s.snap.Load(); c != nil && c.epoch == ep && now-c.loadedAt < policyCacheSafetyTTL {
		return c.policies, nil
	}
	epBefore, _ := s.epochFn()
	all, err := s.sqlPolicyStore.ListAllGuardrailPolicies(ctx)
	if err != nil {
		return nil, err
	}
	if cur, curOK := s.epochFn(); curOK && cur == epBefore {
		s.snap.Store(&cachedPoliciesSnapshot{
			epoch:    epBefore,
			loadedAt: time.Now().UnixNano(),
			policies: all,
		})
	}
	return all, nil
}

type scopeKey struct {
	Scope   string
	ScopeID string
}

type allPolicies interface {
	ListAllGuardrailPolicies(ctx context.Context) (map[scopeKey][]policy, error)
}

func (s sqlPolicyStore) ListAllGuardrailPolicies(ctx context.Context) (map[scopeKey][]policy, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT scope, scope_id, config FROM guardrail_policies
		 WHERE tenant_id = 'default' AND enabled = ?
		 ORDER BY id`,
		true,
	)
	if err != nil {
		return nil, fmt.Errorf("guardrails: list all policies: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[scopeKey][]policy)
	for rows.Next() {
		var key scopeKey
		var p policy
		if err := rows.Scan(&key.Scope, &key.ScopeID, &p.Config); err != nil {
			return nil, fmt.Errorf("guardrails: scan all policies: %w", err)
		}
		out[key] = append(out[key], p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("guardrails: read all policies: %w", err)
	}
	return out, nil
}

// providerSpellings is a provider id with every alias a model id may carry.
func providerSpellings(id string) []string {
	out := []string{id}
	for alias, canonical := range providers.ProviderAliasMap {
		if canonical == id && alias != id {
			out = append(out, alias)
		}
	}
	slices.Sort(out)
	return out
}

// scopeChain lists the policies that may govern t, broadest first.
func scopeChain(t Target) []scopeKey {
	chain := []scopeKey{{string(ScopeGlobal), ""}}
	add := func(scope Scope, id string) {
		if id != "" {
			chain = append(chain, scopeKey{string(scope), id})
		}
	}
	add(ScopeProvider, t.Provider)
	if t.Upstream == t.Model {
		t.Upstream = ""
	}
	for _, id := range []string{t.Upstream, t.Model} {
		// "openai/gpt-4o" is governed by a policy for either spelling, and a
		// combo member arrives without the prefix the dashboard lists it with.
		if _, bare, ok := strings.Cut(id, "/"); ok {
			add(ScopeModel, bare)
		} else if id != "" && id == t.Upstream && t.Provider != "" {
			for _, prefix := range providerSpellings(t.Provider) {
				add(ScopeModel, prefix+"/"+id)
			}
		}
		add(ScopeModel, id)
	}
	add(ScopeChain, t.Model)
	add(ScopeAPIKey, t.APIKeyID)
	return chain
}

// Resolve returns the engine that applies to this target, or nil when no policy
// enables anything.
//
// Resolution is last-wins down the chain, and a more specific policy replaces a
// broader one outright rather than merging into it — an operator who narrows a
// global policy for one model should not have to restate every detector.
func Resolve(store PolicyStore, t Target) (*Engine, error) {
	return resolve(store, t)
}

type resolveMemoKey struct{}

type resolveMemo struct {
	mu       sync.Mutex // combo members may be tried in parallel
	m        map[Target]resolveResult
	policies map[scopeKey][]policy
}

type resolveResult struct {
	engine *Engine
	policy string
	err    error
}

// WithResolveMemo returns ctx carrying an empty resolution memo. It is
// idempotent: installing it over a context that already carries one returns
// the context unchanged, so the router-level middleware and the chat handler
// share one memo.
func WithResolveMemo(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(resolveMemoKey{}).(*resolveMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, resolveMemoKey{}, &resolveMemo{m: make(map[Target]resolveResult)})
}

// ResolveForRequest is Resolve with a per-request memo: the first call for a
// target queries the store, later calls for the same target in the same request
// reuse the result (including a nil engine — an install with no policies must
// not re-query on every failover attempt). Without a memo on the context it
// behaves exactly like Resolve.
func ResolveForRequest(ctx context.Context, store PolicyStore, t Target) (*Engine, error) {
	engine, _, err := ResolvePolicy(ctx, store, t)
	return engine, err
}

// ResolvePolicy is ResolveForRequest that also names the policy that won, so a
// later tap can tell whether that policy has already scanned the request.
func ResolvePolicy(ctx context.Context, store PolicyStore, t Target) (*Engine, string, error) {
	memo, _ := ctx.Value(resolveMemoKey{}).(*resolveMemo)
	if memo == nil {
		return resolveNamed(store, t, nil)
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	res, ok := memo.m[t]
	if !ok {
		res.engine, res.policy, res.err = resolveNamed(store, t, memo)
		memo.m[t] = res
	}
	return res.engine, res.policy, res.err
}

// noPolicies reports that the store holds no enabled policy at all.
func noPolicies(ctx context.Context, store PolicyStore) bool {
	memo, _ := ctx.Value(resolveMemoKey{}).(*resolveMemo)
	if memo != nil {
		memo.mu.Lock()
		defer memo.mu.Unlock()
	}
	all, err := loadPolicies(store, memo)
	return err == nil && all != nil && len(all) == 0
}

// loadPolicies reads every enabled policy in one statement, once per request.
// It is nil for a store that can only answer one scope at a time.
func loadPolicies(store PolicyStore, memo *resolveMemo) (map[scopeKey][]policy, error) {
	if memo != nil && memo.policies != nil {
		return memo.policies, nil
	}
	bulk, ok := store.(allPolicies)
	if !ok {
		return nil, nil
	}
	all, err := bulk.ListAllGuardrailPolicies(context.Background())
	if err == nil && memo != nil {
		memo.policies = all
	}
	return all, err
}

// ErrNoPolicyStore is returned when a caller asks for a policy with no store to
// read one from. It is an error rather than a panic so a missing dependency fails
// a request instead of taking the gateway down.
var ErrNoPolicyStore = errors.New("no guardrail policy store is configured")

func resolve(store PolicyStore, t Target) (*Engine, error) {
	engine, _, err := resolveNamed(store, t, nil)
	return engine, err
}

func resolveNamed(store PolicyStore, t Target, memo *resolveMemo) (*Engine, string, error) {
	// A nil store has no policies, so there is nothing to resolve. Returning the
	// error rather than dereferencing the store keeps a caller that has not
	// wired a store — a test, or a build with the feature off — from taking the
	// whole gateway down over a missing dependency.
	if store == nil {
		return nil, "", ErrNoPolicyStore
	}
	chain := scopeChain(t)

	bulk, err := loadPolicies(store, memo)
	if err != nil {
		return nil, "", err
	}

	var resolved *policyConfig
	var winner string
	for _, sc := range chain {
		policies := bulk[sc]
		if bulk == nil {
			if policies, err = store.ListGuardrailPolicies(sc.Scope, sc.ScopeID); err != nil {
				return nil, "", err
			}
		}
		for _, p := range policies {
			cfg, err := parsePolicyConfig(p.Config)
			if err != nil {
				// A malformed row must not take the whole gateway's traffic
				// down with it; skip it and keep the last good resolution.
				continue
			}
			if len(cfg.Detectors) == 0 && len(cfg.CustomPatterns) == 0 {
				continue
			}
			resolved, winner = cfg, sc.Scope+":"+sc.ScopeID
		}
	}
	if resolved == nil {
		return nil, "", nil
	}
	return NewEngineWithCustom(resolved.Detectors, Action(resolved.Action), resolved.CustomPatterns), winner, nil
}

func parsePolicyConfig(raw string) (*policyConfig, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("guardrails: empty policy config")
	}
	var cfg policyConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, fmt.Errorf("guardrails: parse policy config: %w", err)
	}
	return &cfg, nil
}
