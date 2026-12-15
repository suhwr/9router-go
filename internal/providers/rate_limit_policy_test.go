package providers

import "testing"

func TestDefaultRateLimitPolicy(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		want     RateLimitMode
	}{
		{"requesty defaults to model scope", "requesty", RateLimitModeModel},
		{"requesty alias resolves too", "rq", RateLimitModeModel},
		{"unknown provider keeps account scope", "deepseek", RateLimitModeAccount},
		{"compatible node keeps account scope unless configured", "openai-compatible-chat-acme", RateLimitModeAccount},
		{"empty provider keeps account scope", "", RateLimitModeAccount},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DefaultRateLimitPolicy(tt.provider).Mode; got != tt.want {
				t.Errorf("DefaultRateLimitPolicy(%q).Mode = %q, want %q", tt.provider, got, tt.want)
			}
		})
	}
}

func TestResolveRateLimitPolicy(t *testing.T) {
	tests := []struct {
		name       string
		provider   string
		mode       string
		maxSec     int
		ignore     bool
		wantMode   RateLimitMode
		wantMaxSec int
		wantEffCap int
	}{
		{name: "requesty default model cap", provider: "requesty", wantMode: RateLimitModeModel, wantMaxSec: 0, wantEffCap: DefaultModelRateLimitCooldownSec},
		{name: "explicit account overrides requesty default", provider: "requesty", mode: "account", wantMode: RateLimitModeAccount, wantEffCap: 0},
		{name: "legacy ignore maps to off", provider: "deepseek", ignore: true, wantMode: RateLimitModeOff, wantEffCap: 0},
		{name: "explicit mode wins over legacy ignore", provider: "deepseek", mode: "model", ignore: true, wantMode: RateLimitModeModel, wantEffCap: DefaultModelRateLimitCooldownSec},
		{name: "explicit max on account", provider: "deepseek", maxSec: 30, wantMode: RateLimitModeAccount, wantMaxSec: 30, wantEffCap: 30},
		{name: "max below floor clamps", provider: "deepseek", mode: "model", maxSec: 1, wantMode: RateLimitModeModel, wantMaxSec: MinRateLimitCooldownSec, wantEffCap: MinRateLimitCooldownSec},
		{name: "max above ceiling clamps", provider: "deepseek", mode: "model", maxSec: 99999, wantMode: RateLimitModeModel, wantMaxSec: MaxRateLimitCooldownSec, wantEffCap: MaxRateLimitCooldownSec},
		{name: "invalid mode falls back to default", provider: "requesty", mode: "bogus", wantMode: RateLimitModeModel, wantEffCap: DefaultModelRateLimitCooldownSec},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveRateLimitPolicy(tt.provider, tt.mode, tt.maxSec, tt.ignore)
			if got.Mode != tt.wantMode {
				t.Errorf("Mode = %q, want %q", got.Mode, tt.wantMode)
			}
			if got.MaxCooldownSec != tt.wantMaxSec {
				t.Errorf("MaxCooldownSec = %d, want %d", got.MaxCooldownSec, tt.wantMaxSec)
			}
			if cap := got.EffectiveMaxCooldownSec(); cap != tt.wantEffCap {
				t.Errorf("EffectiveMaxCooldownSec = %d, want %d", cap, tt.wantEffCap)
			}
		})
	}
}

func TestRateLimitPolicyCapRateLimitCooldown(t *testing.T) {
	tests := []struct {
		name string
		pol  RateLimitPolicy
		sec  int
		want int
	}{
		{"model mode caps 1h to 60s", RateLimitPolicy{Mode: RateLimitModeModel}, 3600, DefaultModelRateLimitCooldownSec},
		{"model mode keeps shorter", RateLimitPolicy{Mode: RateLimitModeModel}, 5, 5},
		{"account default leaves 1h alone", RateLimitPolicy{Mode: RateLimitModeAccount}, 3600, 3600},
		{"account with explicit max caps", RateLimitPolicy{Mode: RateLimitModeAccount, MaxCooldownSec: 45}, 3600, 45},
		{"off returns zero", RateLimitPolicy{Mode: RateLimitModeOff, MaxCooldownSec: 60}, 3600, 0},
		{"zero stays zero", RateLimitPolicy{Mode: RateLimitModeModel}, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.pol.CapRateLimitCooldown(tt.sec); got != tt.want {
				t.Errorf("CapRateLimitCooldown(%d) = %d, want %d", tt.sec, got, tt.want)
			}
		})
	}
}
