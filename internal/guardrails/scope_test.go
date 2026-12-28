package guardrails

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fixedPolicies map[scopeKey][]policy

func (f fixedPolicies) ListGuardrailPolicies(scope, id string) ([]policy, error) {
	return f[scopeKey{scope, id}], nil
}

func (f fixedPolicies) ListAllGuardrailPolicies(context.Context) (map[scopeKey][]policy, error) {
	return f, nil
}

func blocking(scope Scope, id string) fixedPolicies {
	return fixedPolicies{{string(scope), id}: {{Config: `{"detectors":["pii"],"action":"block"}`}}}
}

const emailBody = `","messages":[{"role":"user","content":"mail jane.doe@example.com"}]}`

// Every scope the dashboard offers has to act on the prompt, not only a global
// or per-key policy.
func TestInboundAppliesEveryScopeTheModelTells(t *testing.T) {
	for _, tt := range []struct {
		name  string
		store fixedPolicies
		model string
		want  int
	}{
		{"model", blocking(ScopeModel, "gpt-4o"), "gpt-4o", 400},
		{"model without its provider prefix", blocking(ScopeModel, "gpt-4o"), "openai/gpt-4o", 400},
		{"model with its provider prefix", blocking(ScopeModel, "openai/gpt-4o"), "openai/gpt-4o", 400},
		{"another model", blocking(ScopeModel, "gpt-4o"), "claude", 200},
		{"provider", blocking(ScopeProvider, "openai"), "openai/gpt-4o", 400},
		{"another provider", blocking(ScopeProvider, "openai"), "claude/x", 200},
		{"combo", blocking(ScopeChain, "my-combo"), "my-combo", 400},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got = string(b)
			})
			rec := httptest.NewRecorder()
			body := `{"model":"` + tt.model + emailBody
			Inbound(tt.store, nil, nil)(next).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			if tt.want == 200 && got != body {
				t.Errorf("an unrelated policy changed the body: %s", got)
			}
		})
	}
}

// A combo names no provider, so its members' policies apply when one is chosen.
func TestDispatchAppliesThePolicyOfTheChosenProvider(t *testing.T) {
	body := []byte(`{"model":"my-combo` + emailBody)
	target := Target{Model: "my-combo", Provider: "openai", Upstream: "gpt-4o"}
	for name, store := range map[string]fixedPolicies{
		"provider": blocking(ScopeProvider, "openai"), "member model": blocking(ScopeModel, "gpt-4o"),
		"member model as listed": blocking(ScopeModel, "openai/gpt-4o"),
	} {
		if _, _, blocked := ScanDispatch(context.Background(), store, nil, nil, target, body); !blocked {
			t.Errorf("%s policy did not act", name)
		}
	}

	mask := fixedPolicies{{string(ScopeProvider), "openai"}: {{Config: `{"detectors":["pii"],"action":"mask"}`}}}
	ctx, sent, blocked := ScanDispatch(context.Background(), mask, nil, nil, target, body)
	if blocked || strings.Contains(string(sent), "jane.doe") {
		t.Errorf("the provider received %s", sent)
	}
	if _, ok := MaskAllowFrom(ctx)["jane.doe@example.com"]; !ok {
		t.Error("the reply will mask the client's own address again")
	}
}

func TestDispatchDoesNotScanTwiceAndHonoursTheSwitch(t *testing.T) {
	store := blocking(ScopeGlobal, "")
	audits := 0
	audit := func(Decision, Target) { audits++ }
	ctx := withScannedBy(context.Background(), "global:")
	if _, _, blocked := ScanDispatch(ctx, store, audit, nil, Target{Provider: "openai"}, []byte(`{"a":"x@example.com"}`)); blocked || audits != 0 {
		t.Error("the policy the inbound tap applied ran again")
	}
	off := Switch(func(context.Context) bool { return false })
	if _, _, blocked := ScanDispatch(context.Background(), store, audit, off, Target{}, []byte(`{"a":"x@example.com"}`)); blocked {
		t.Error("a paused guardrail blocked")
	}
}
