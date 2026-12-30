package chat

import (
	"context"
	"math"
	"net/http"
	"sync/atomic"
	"time"

	"9router/proxy/internal/budget"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/middleware"
	"9router/proxy/internal/policy"
	"9router/proxy/internal/pricing"
)

var budgetReservationDisabledLogged atomic.Bool

// reserveBudget measures and holds the request's estimated cost. It returns
// the hold's release hook — nil when nothing was held — and refused=true when
// an armed dimension's re-check wrote a 402 and the caller must stop.
//
// The re-check exists because the request already passed these ceilings
// upstream (the key budget in middleware, the tag and model budgets beside
// model resolution): holds taken since can have consumed the room those
// reads saw. The admission rule is LiteLLM's: admit when room >= hold; when
// some room remains but less than the hold, admit with the hold clamped to
// the remainder — budgets stay soft ceilings unless hardCutoff is set, and a
// hard ceiling with no room refuses.
//
// The release hook must be called when the turn ends (the caller defers it),
// whatever the outcome: a served turn's actual cost reaches the ledger
// through its usage row, and a failed turn settles at zero — either way the
// hold's job is done. Settle is idempotent, so an early release beside the
// defer cannot double-free.
func (h *ChatHandler) reserveBudget(ctx context.Context, w http.ResponseWriter, bodyMap map[string]any, info *ModelInfo, requested string) (func(), bool) {
	if info == nil {
		return nil, false
	}
	isCombo := len(info.ComboModels) > 0
	if bodyMap == nil || h.Repo == nil {
		return nil, false
	}
	key := middleware.AuthenticatedApiKeyFromContext(ctx)
	if key == nil || key.Key == "" {
		return nil, false
	}
	settings := h.settingsForRequest(ctx)
	if settings != nil && settings.BudgetReservationDisabled {
		if budgetReservationDisabledLogged.CompareAndSwap(false, true) {
			log.Info("budget", "budget reservation disabled by settings")
		}
		return nil, false
	}

	// Dimensions first: nothing to hold when no budget is armed, which keeps
	// an unconfigured key at one settings read and no estimate at all.
	type armedDim struct {
		dim    string
		limits budget.Limits
		spend  budget.Spend
		dec    budget.Decision
		hard   bool
		refuse func(budget.Decision)
	}
	now := time.Now()
	var dims []armedDim

	// Key budget: the same resolution the limiter's gate ran (plan, then key
	// columns), re-read here for the room it leaves.
	if pol := policy.Resolve(h.Repo, key); pol.LimitMicros > 0 {
		limits := budget.Limits{
			LimitMicros: pol.LimitMicros,
			LimitTokens: pol.LimitTokens,
			Period:      pol.Period,
			AlertPct:    pol.AlertPct,
			HardCutoff:  pol.HardCutoff,
		}
		d := budget.Check(ctx, h.Repo, key.Key, limits, now)
		if d.Refuse {
			middleware.RejectKeyBudgetExhausted(w, d)
			return nil, true
		}
		dims = append(dims, armedDim{
			dim: budget.KeyDim(key.Key), limits: limits, spend: d.Spend, dec: d,
			hard:   pol.HardCutoff,
			refuse: func(d budget.Decision) { middleware.RejectKeyBudgetExhausted(w, d) },
		})
	}

	// Tag budgets: every tag this request is measured under, the same set
	// the gate and the ledger attribution use.
	for _, tag := range effectiveTagBudgetTags(ctx) {
		if settings == nil {
			break
		}
		cfg, ok := settings.TagBudgets[tag]
		if !ok || cfg.LimitMicros <= 0 {
			continue
		}
		limits := budget.Limits{LimitMicros: cfg.LimitMicros, Period: cfg.Period, HardCutoff: true}
		d := budget.CheckTag(ctx, h.Repo, key.Key, tag, limits, now)
		if d.Refuse {
			middleware.RejectTagBudgetExhausted(w, d, tag)
			return nil, true
		}
		dims = append(dims, armedDim{
			dim: budget.TagDim(key.Key, tag), limits: limits, spend: d.Spend, dec: d, hard: true,
			refuse: func(d budget.Decision) { middleware.RejectTagBudgetExhausted(w, d, tag) },
		})
	}

	// Model budget: the resolved model's entry, skipped for a combo (combos
	// enforce per-member model budgets inside the fallback/fusion loops).
	if !isCombo && settings != nil && len(settings.ModelBudgets) > 0 {
		if _, cfg, ok := modelBudgetEntry(settings.ModelBudgets, requested, info); ok && cfg.LimitMicros > 0 {
			limits := budget.Limits{LimitMicros: cfg.LimitMicros, Period: cfg.Period, HardCutoff: true}
			d := budget.CheckModel(ctx, h.Repo, key.Key, modelBudgetLedgerSpellings(info), limits, now)
			if d.Refuse {
				middleware.RejectModelBudgetExhausted(w, d, info.Model)
				return nil, true
			}
			dims = append(dims, armedDim{
				dim:    budget.ModelDim(key.Key, modelBudgetLedgerSpellings(info)),
				limits: limits, spend: d.Spend, dec: d, hard: true,
				refuse: func(d budget.Decision) { middleware.RejectModelBudgetExhausted(w, d, info.Model) },
			})
		}
	}

	// Session budget (#2721): the key's per-session ceiling holds the same
	// estimate, so concurrent requests of one agent loop see each other's
	// cost before the settled counter (charged from logUsage) moves. The
	// settled side was measured by the session gate beside the tag budget;
	// this re-check is the same second read the key budget runs.
	if key.MaxBudgetPerSession > 0 {
		if sessionID := handlerutil.GetSessionID(ctx); sessionID != "" {
			dim := budget.SessionDim(key.Key, sessionID)
			limits := budget.Limits{LimitMicros: key.MaxBudgetPerSession, HardCutoff: true}
			u := budget.SessionUsageFor(key.Key, sessionID)
			d := budget.Decision{Spend: budget.Spend{Micros: u.Micros}, Limits: limits}
			if u.Micros+budget.HeldMicros(dim) >= key.MaxBudgetPerSession {
				middleware.RejectSessionBudgetExhausted(w, sessionID, u.Micros, key.MaxBudgetPerSession)
				return nil, true
			}
			dims = append(dims, armedDim{
				dim: dim, limits: limits, spend: d.Spend, dec: d, hard: true,
				refuse: func(d budget.Decision) {
					middleware.RejectSessionBudgetExhausted(w, sessionID, u.Micros, key.MaxBudgetPerSession)
				},
			})
		}
	}

	if len(dims) == 0 {
		return nil, false
	}

	// The estimate: prompt tokens on the same ruler the limiter charges, the
	// client's max_tokens bounded by the model's output window, priced with
	// the stored cost data. A request that states no output cap contributes
	// no output term — holding a model's whole output window per request
	// would saturate the budget against traffic that may not use it, and the
	// unheld share is bounded to requests that state no cap.
	priceProvider, priceModel := info.Provider, info.Model
	if isCombo {
		// Use the first resolvable member as the reservation estimate so
		// concurrent combo traffic still honors hard-cutoff key/tag/session holds.
		for _, entry := range info.ComboModels {
			if mi := h.resolveModelEntry(ctx, entry); mi != nil {
				priceProvider, priceModel = mi.Provider, mi.Model
				break
			}
		}
	}
	promptTokens := middleware.EstimatePromptTokensFromMap(bodyMap)
	outTokens := 0
	if n, ok := bodyMap["max_tokens"].(float64); ok && n > 0 {
		outTokens = int(n)
		if _, maxOut := modelContextLimits(priceProvider, priceModel); maxOut > 0 && outTokens > maxOut {
			outTokens = maxOut
		}
	}
	if promptTokens <= 0 && outTokens <= 0 {
		return nil, false
	}
	_, total, priceable := pricing.EstimateCostBreakdown(priceProvider, priceModel, pricing.TokenCounts{
		PromptTokens:     promptTokens,
		CompletionTokens: outTokens,
	})
	if !priceable {
		return nil, false
	}
	hold := int64(math.Round(total * 1_000_000))
	if hold <= 0 {
		return nil, false
	}

	// Atomically verify room and record the hold across every armed dimension
	// under resMu so concurrent requests cannot race past a hard ceiling.
	checks := make([]budget.DimBudgetCheck, len(dims))
	for i := range dims {
		checks[i] = budget.DimBudgetCheck{
			Dim:           dims[i].dim,
			SettledMicros: dims[i].spend.Micros,
			LimitMicros:   dims[i].limits.LimitMicros,
			Hard:          dims[i].hard,
		}
	}
	id, refusedIdx, ok := budget.CheckAndReserve(checks, hold)
	if !ok {
		dims[refusedIdx].refuse(dims[refusedIdx].dec)
		return nil, true
	}
	if id == 0 {
		return nil, false
	}
	return func() { budget.Settle(id) }, false
}
