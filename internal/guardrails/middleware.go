package guardrails

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"io"
	"net/http"
	"strings"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/middleware"
)

const maxScanBody = 8 << 20 // 8 MiB

type joinReadCloser struct {
	io.Reader
	io.Closer
}

// Audit records a decision that was taken. Implementations must be
// non-blocking: an audit sink that stalls cannot stall the gateway.
type Audit func(Decision, Target)

// Inbound scans the request body for policy violations before the handler
// sees it.
//
// It is a no-op unless a policy resolves to an enabled engine for this key and
// model, so an install that never configured guardrails pays one policy lookup
// and nothing else. When it does act, it either rejects the request or hands
// the next handler a rewritten body — the rewrite is the point of a mask
// action, so the body must be replaced rather than merely inspected.
func Inbound(store PolicyStore, audit Audit, sw Switch) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !sw.Enabled(r.Context()) {
				next.ServeHTTP(w, r)
				return
			}
			if r.Body == nil || r.ContentLength == 0 || noPolicies(r.Context(), store) {
				next.ServeHTTP(w, r)
				return
			}
			keyID := apiKeyID(r)

			// An oversized body cannot be read for its model. A policy that
			// holds whatever the model is refuses it, so padding is no way
			// around it; a narrower one scans it at dispatch.
			tooLarge := func() bool {
				engine, err := ResolveForRequest(r.Context(), store, Target{APIKeyID: keyID})
				if err == nil && engine.Enabled() {
					handlerutil.WriteJSONError(w, http.StatusRequestEntityTooLarge, "Request body exceeds guardrail scan limit.")
					return true
				}
				return false
			}
			if r.ContentLength > maxScanBody {
				if !tooLarge() {
					next.ServeHTTP(w, r)
				}
				return
			}

			original := r.Body
			body, err := io.ReadAll(io.LimitReader(original, maxScanBody+1))
			if err != nil {
				// An unreadable body is not this middleware's error to define;
				// let the real handler reject it.
				next.ServeHTTP(w, r)
				return
			}
			if int64(len(body)) > maxScanBody {
				if tooLarge() {
					_ = original.Close()
					return
				}
				r.Body = joinReadCloser{io.MultiReader(bytes.NewReader(body), original), original}
				next.ServeHTTP(w, r)
				return
			}
			_ = original.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))

			// The model decides which policy governs, so decode only the model
			// field first and avoid allocating a full map[string]any when no
			// policy is active for this key/model.
			var modelProbe struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(body, &modelProbe); err != nil {
				// Non-JSON body (a proxy relay, a raw upload) has no text
				// structure to walk; the handler owns it.
				next.ServeHTTP(w, r)
				return
			}

			target := TargetForModel(keyID, modelProbe.Model)
			engine, governing, err := ResolvePolicy(r.Context(), store, target)
			if err != nil || !engine.Enabled() {
				next.ServeHTTP(w, r)
				return
			}
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				next.ServeHTTP(w, r)
				return
			}
			r = r.WithContext(withScannedBy(r.Context(), governing))

			scanned, decision := engine.ScanJSON(payload)
			if decision.Action == ActionAllow {
				r.Body = io.NopCloser(bytes.NewReader(body))
				next.ServeHTTP(w, r)
				return
			}

			if audit != nil {
				audit(*decision, target)
			}
			if decision.Blocked() {
				handlerutil.WriteJSONError(
					w, http.StatusBadRequest,
					"Request blocked by a configured guardrail policy.",
				)
				return
			}
			// The masked originals travel on the request context: the response
			// tap restores exactly these values when the provider echoes one
			// back, instead of masking the agent's own input a second time
			// (#2189). A value the provider produced on its own is not in the
			// set and stays masked.
			if len(decision.Masked) > 0 {
				allow := make(map[string]struct{}, len(decision.Masked))
				for _, v := range decision.Masked {
					allow[v] = struct{}{}
				}
				r = r.WithContext(WithMaskAllow(r.Context(), allow))
			}
			if len(decision.Restore) > 0 {
				if sess := handlerutil.ExtractSessionID(r); sess != "" {
					keyID := ""
					if k := middleware.AuthenticatedApiKeyFromContext(r.Context()); k != nil {
						keyID = k.ID
					}
					RecordMaskRestoreForTenant(keyID, sess, decision.Restore)
				}
			}
			if !decision.WasMutated() {
				// A log_only or warn policy fires without changing any value, and
				// re-marshalling an unchanged payload is not free: the JSON is
				// re-encoded from a Go map, so key order follows map iteration and
				// the provider receives a body that differs from the client's byte
				// for byte even though nothing was masked.
				r.Body = io.NopCloser(bytes.NewReader(body))
				next.ServeHTTP(w, r)
				return
			}

			rewritten, err := json.Marshal(scanned)
			if err != nil {
				// Fail closed when a masking policy mutated the payload and
				// could not re-encode it, rather than forwarding unmasked secrets.
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Guardrail policy failed to encode redacted request.")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(rewritten))
			r.ContentLength = int64(len(rewritten))
			r.Header.Set("Content-Length", itoa(len(rewritten)))
			next.ServeHTTP(w, r)
		})
	}
}

type scannedByKey struct{}

// withScannedBy records which policy already scanned this request.
func withScannedBy(ctx context.Context, policy string) context.Context {
	return context.WithValue(ctx, scannedByKey{}, policy)
}

// ScanDispatch applies the policy that only becomes known once a provider is
// chosen: one scoped to that provider, or to the model a combo picked. It is a
// no-op when the inbound tap already applied the same policy.
//
// It returns the body to send, and blocked when the policy refuses it.
func ScanDispatch(ctx context.Context, store PolicyStore, audit Audit, sw Switch, t Target, body []byte) (_ context.Context, _ []byte, blocked bool) {
	if !sw.Enabled(ctx) || noPolicies(ctx, store) {
		return ctx, body, false
	}
	engine, governing, err := ResolvePolicy(ctx, store, t)
	if err != nil || !engine.Enabled() {
		return ctx, body, false
	}
	if done, _ := ctx.Value(scannedByKey{}).(string); done == governing {
		return ctx, body, false
	}
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil {
		return ctx, body, false
	}
	scanned, decision := engine.ScanJSON(payload)
	if decision.Action == ActionAllow {
		return ctx, body, false
	}
	if audit != nil {
		audit(*decision, t)
	}
	if decision.Blocked() {
		return ctx, body, true
	}
	if !decision.WasMutated() {
		return ctx, body, false
	}
	rewritten, err := json.Marshal(scanned)
	if err != nil {
		return ctx, body, true
	}
	allow := make(map[string]struct{}, len(decision.Masked))
	for value := range MaskAllowFrom(ctx) {
		allow[value] = struct{}{}
	}
	for _, value := range decision.Masked {
		allow[value] = struct{}{}
	}
	return WithMaskAllow(ctx, allow), rewritten, false
}

func apiKeyID(r *http.Request) string {
	if k := middleware.GetAuthenticatedApiKey(r); k != nil {
		return k.ID
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// ExtractContent pulls the human-visible text out of a decoded chat message,
// so the outbound tap can scan the same shape the inbound tap rewrites.
func ExtractContent(m map[string]any) string {
	var b strings.Builder
	content, ok := m["content"].(string)
	if ok {
		b.WriteString(content)
	}
	parts, ok := m["content"].([]any)
	if !ok {
		return b.String()
	}
	for _, part := range parts {
		pm, ok := part.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := pm["text"].(string); ok {
			b.WriteString(text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
