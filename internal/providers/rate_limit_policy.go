package providers

import "strings"

// RateLimitMode controls what an upstream rate-limit/quota failure cools down.
//
//   - account: the historical default — lock the requested model and park the
//     whole connection (rateLimitedUntil).
//   - model: lock only the requested provider/model; sibling models on the same
//     connection keep serving. This is the right mode for aggregators whose
//     limits are per-model (Requesty) and for compatible endpoints whose
//     operator knows the window is model-scoped.
//   - off: write no rate-limit cooldowns at all; the failure is recorded for
//     the dashboard and the connection is excluded for the current turn only.
//
// Credential failures (401 auth), OAuth reauth parks and account bans stay
// account-wide in every mode because no model-scoped reading is true for them.
type RateLimitMode string

const (
	RateLimitModeAccount RateLimitMode = "account"
	RateLimitModeModel   RateLimitMode = "model"
	RateLimitModeOff     RateLimitMode = "off"
)

const (
	// DefaultModelRateLimitCooldownSec caps a per-model cooldown when the
	// connection did not configure its own ceiling. A model limit is usually a
	// short window; honouring a one-hour quota rule or a long Retry-After on a
	// single model would bench it far longer than the upstream actually needs.
	DefaultModelRateLimitCooldownSec = 60
	MinRateLimitCooldownSec          = 5
	MaxRateLimitCooldownSec          = 3600
)

// RateLimitPolicy is the effective cooldown policy of one connection.
type RateLimitPolicy struct {
	Mode           RateLimitMode
	MaxCooldownSec int
}

// providerRateLimitDefaults is the data-driven provider default. It is consulted
// only when neither the connection nor the compatible node carries an explicit
// mode, so an operator override always wins. Requesty is an aggregator whose
// limits are per upstream model/variant, so a 429 there must not freeze the
// whole API key.
var providerRateLimitDefaults = map[string]RateLimitPolicy{
	"requesty": {Mode: RateLimitModeModel},
	"nanogpt":  {Mode: RateLimitModeModel},
}

// ParseRateLimitMode validates a stored/request mode. An empty or unknown value
// is reported false so callers can fall back to the default.
func ParseRateLimitMode(raw string) (RateLimitMode, bool) {
	mode := RateLimitMode(strings.ToLower(strings.TrimSpace(raw)))
	switch mode {
	case RateLimitModeAccount, RateLimitModeModel, RateLimitModeOff:
		return mode, true
	default:
		return "", false
	}
}

// DefaultRateLimitPolicy is the provider-level policy before connection/node
// overrides. Unknown providers keep the historical account-wide behaviour.
func DefaultRateLimitPolicy(provider string) RateLimitPolicy {
	canonical := ResolveAlias(strings.TrimSpace(provider))
	if pol, ok := providerRateLimitDefaults[canonical]; ok {
		return pol
	}
	return RateLimitPolicy{Mode: RateLimitModeAccount}
}

// ResolveRateLimitPolicy merges a connection/node override onto the provider
// default. The legacy ignoreRateLimit boolean still means "off" when no explicit
// mode is stored, keeping existing rows and API clients working.
func ResolveRateLimitPolicy(provider, mode string, maxCooldownSec int, ignoreRateLimit bool) RateLimitPolicy {
	pol := DefaultRateLimitPolicy(provider)
	if parsed, ok := ParseRateLimitMode(mode); ok {
		pol.Mode = parsed
	} else if ignoreRateLimit {
		pol.Mode = RateLimitModeOff
	}
	if maxCooldownSec > 0 {
		if maxCooldownSec < MinRateLimitCooldownSec {
			maxCooldownSec = MinRateLimitCooldownSec
		}
		if maxCooldownSec > MaxRateLimitCooldownSec {
			maxCooldownSec = MaxRateLimitCooldownSec
		}
		pol.MaxCooldownSec = maxCooldownSec
	}
	return pol
}

// EffectiveMaxCooldownSec is the ceiling applied to rate-limit/quota cooldowns.
// Zero means "no additional cap" (the historical provider ceilings still apply).
func (p RateLimitPolicy) EffectiveMaxCooldownSec() int {
	if p.MaxCooldownSec > 0 {
		return p.MaxCooldownSec
	}
	if p.Mode == RateLimitModeModel {
		return DefaultModelRateLimitCooldownSec
	}
	return 0
}

// CapRateLimitCooldown clamps a rate-limit/quota cooldown according to the
// policy. In off mode it returns 0 so callers skip the lock entirely.
func (p RateLimitPolicy) CapRateLimitCooldown(sec int) int {
	if sec <= 0 {
		return sec
	}
	if p.Mode == RateLimitModeOff {
		return 0
	}
	if max := p.EffectiveMaxCooldownSec(); max > 0 && sec > max {
		sec = max
	}
	return sec
}
