package executor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"net/http"
	"strings"

	"9router/proxy/internal/proxy"
)

// NanoGPT's cache-aware routing has two request-level controls:
//   - caching: true routes to a provider that advertises prompt/input caching;
//   - stickyprovider: true (the default when caching is true) keeps matching
//     requests on the same upstream provider so the cache survives.
//
// Native support defaults to caching and sticky routing for every chat request
// (unless the client explicitly sets caching:false), strips the legacy
// :caching/:cache/:cached model suffix into the body flag, and requests usage
// so cached-token telemetry is always available.
//
// Some models have no cache-capable provider, and a temporary failover can be
// blocked by stickiness. The executor therefore degrades safely:
//
//	cache+sticky -> cache (non-sticky) -> plain request
//
// Only errors that specifically describe cache/fallback routing trigger the
// degradation; ordinary request/auth/content errors surface unchanged.
const (
	nanoGPTModeCacheSticky = iota
	nanoGPTModeCache
	nanoGPTModePlain
)

type nanoGPTRequest struct {
	fields             map[string]any
	model              string
	modelSuffixCaching bool
	hasCaching         bool
	cachingValue       bool
	hasSticky          bool
	stickyValue        bool
	userIdentity       string
}

func ForwardNanoGPT(w http.ResponseWriter, req *Request) error {
	if req == nil || len(req.Body) == 0 {
		return ForwardOpenAI(w, req)
	}
	prepared, ok := parseNanoGPTRequest(req.Body)
	if !ok {
		return ForwardOpenAI(w, req)
	}
	prepared.userIdentity = nanoGPTUserIdentity(req.SessionID)
	// Respect an explicit client opt-out: caching:false with no legacy suffix
	// is a deliberate non-cached request. Pass the untouched body through.
	if !prepared.modelSuffixCaching && prepared.hasCaching && !prepared.cachingValue {
		return ForwardOpenAI(w, req)
	}

	modes := []int{nanoGPTModeCacheSticky, nanoGPTModeCache, nanoGPTModePlain}
	if prepared.hasSticky && !prepared.stickyValue {
		modes = []int{nanoGPTModeCache, nanoGPTModePlain}
	}

	var lastErr error
	for idx, mode := range modes {
		body, cleanModel, ok := prepared.encode(mode)
		if !ok {
			return ForwardOpenAI(w, req)
		}
		attempt := *req
		attempt.Body = body
		if cleanModel != "" {
			attempt.ModelName = cleanModel
		}
		err := ForwardOpenAI(w, &attempt)
		if err == nil {
			return nil
		}
		lastErr = err
		if idx == len(modes)-1 || !nanoGPTShouldDegrade(err, mode) {
			return err
		}
	}
	return lastErr
}

func parseNanoGPTRequest(raw []byte) (*nanoGPTRequest, bool) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, false
	}
	r := &nanoGPTRequest{fields: fields}
	if model, ok := fields["model"].(string); ok {
		r.model = strings.TrimSpace(model)
		if base, stripped := stripNanoGPTCachingSuffix(r.model); stripped {
			r.model = base
			fields["model"] = base
			r.modelSuffixCaching = true
		}
	}
	if v, ok := fields["caching"].(bool); ok {
		r.hasCaching, r.cachingValue = true, v
	}
	if v, ok := fields["stickyprovider"].(bool); ok {
		r.hasSticky, r.stickyValue = true, v
	} else if v, ok := fields["stickyProvider"].(bool); ok {
		r.hasSticky, r.stickyValue = true, v
	}
	return r, true
}

func nanoGPTUserIdentity(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("9router-nanogpt-user:" + sessionID))
	return "9r-" + hex.EncodeToString(sum[:16])
}

func stripNanoGPTCachingSuffix(model string) (string, bool) {
	trimmed := strings.TrimSpace(model)
	changed := false
	for {
		lower := strings.ToLower(trimmed)
		stripped := false
		for _, suffix := range []string{":caching", ":cached", ":cache"} {
			if strings.HasSuffix(lower, suffix) {
				trimmed = strings.TrimSpace(trimmed[:len(trimmed)-len(suffix)])
				changed = true
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	return trimmed, changed
}

func (r *nanoGPTRequest) encode(mode int) ([]byte, string, bool) {
	fields := make(map[string]any, len(r.fields)+4)
	for k, v := range r.fields {
		fields[k] = v
	}

	// Ensure usage (including prompt_tokens_details.cached_tokens) is returned.
	if stream, _ := fields["stream"].(bool); stream {
		if opts, ok := fields["stream_options"].(map[string]any); ok {
			if _, has := opts["include_usage"]; !has {
				cloned := make(map[string]any, len(opts)+1)
				for k, v := range opts {
					cloned[k] = v
				}
				cloned["include_usage"] = true
				fields["stream_options"] = cloned
			}
		} else {
			fields["stream_options"] = map[string]any{"include_usage": true}
		}
	} else if _, has := fields["include_usage"]; !has {
		fields["include_usage"] = true
	}

	// Give NanoGPT a stable conversation identity to hash for cache-affinity
	// routing. Its OpenAI-compatible `user` field is accepted and used as the
	// session identity beside the API key; an opaque hash keeps client ids
	// private while staying byte-identical across turns of the same session.
	if preparedUser := r.userIdentity; preparedUser != "" {
		if _, has := fields["user"]; !has {
			fields["user"] = preparedUser
		}
	}

	switch mode {
	case nanoGPTModePlain:
		delete(fields, "caching")
		delete(fields, "stickyprovider")
		delete(fields, "stickyProvider")
	case nanoGPTModeCacheSticky:
		fields["caching"] = true
		if r.hasSticky {
			fields["stickyprovider"] = r.stickyValue
		} else {
			fields["stickyprovider"] = true
		}
		delete(fields, "stickyProvider")
	case nanoGPTModeCache:
		fields["caching"] = true
		fields["stickyprovider"] = false
		delete(fields, "stickyProvider")
	}

	out, err := marshalStable(fields)
	if err != nil {
		return nil, "", false
	}
	return out, r.model, true
}

func nanoGPTShouldDegrade(err error, mode int) bool {
	var ue *proxy.UpstreamError
	if !errors.As(err, &ue) {
		return false
	}
	body := strings.ToLower(string(ue.Body))
	status := ue.StatusCode
	isRoutingError := strings.Contains(body, "fallback_blocked_for_cache_consistency") ||
		strings.Contains(body, "no_fallback_available") ||
		strings.Contains(body, "all_fallbacks_failed") ||
		strings.Contains(body, "cache-capable") ||
		strings.Contains(body, "cache capable") ||
		strings.Contains(body, "no cache") ||
		strings.Contains(body, "caching")
	if !isRoutingError && !(status == http.StatusServiceUnavailable && strings.Contains(body, "cache")) &&
		!(status == http.StatusBadRequest && strings.Contains(body, "cache")) {
		return false
	}
	if mode == nanoGPTModeCacheSticky {
		// A blocked sticky/failover path or cache-routing refusal can recover by
		// dropping sticky first, then caching on the next failure.
		return true
	}
	if mode == nanoGPTModeCache {
		// Only retry plain when the error is specifically about cache routing,
		// not a generic fallback failure from the model itself.
		return strings.Contains(body, "cache-capable") ||
			strings.Contains(body, "cache capable") ||
			strings.Contains(body, "no cache") ||
			strings.Contains(body, "fallback_blocked_for_cache_consistency") ||
			strings.Contains(body, "caching")
	}
	return false
}

// Keep jsontext referenced for future NanoGPT fields that need raw JSON
// forwarding without a second unmarshal cycle.
var _ jsontext.Value
