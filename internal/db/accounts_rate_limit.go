package db

// ConnectionRateLimitMode reads the operator-selected rate-limit scope from a
// connection data blob. Empty means "inherit the provider default"; callers
// validate the value through providers.ParseRateLimitMode before using it.
func ConnectionRateLimitMode(rawData string) string {
	raw, ok := parseConnData(rawData)
	if !ok {
		return ""
	}
	mode, _ := raw["rateLimitMode"].(string)
	return mode
}

// ConnectionRateLimitMaxCooldownSec reads the per-connection rate-limit
// cooldown ceiling. Missing, malformed or non-positive values report 0
// (default), never a negative cap.
func ConnectionRateLimitMaxCooldownSec(rawData string) int {
	raw, ok := parseConnData(rawData)
	if !ok {
		return 0
	}
	switch v := raw["rateLimitMaxCooldownSec"].(type) {
	case float64:
		if v > 0 {
			return int(v)
		}
	case int:
		if v > 0 {
			return v
		}
	}
	return 0
}
