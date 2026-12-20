package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"9router/proxy/internal/constants"
	"9router/proxy/internal/headerquota"
	"9router/proxy/internal/log"
	"9router/proxy/internal/providers"

	"github.com/anthropics/anthropic-sdk-go"
	anthropicOption "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/openai/openai-go"
	openaiOption "github.com/openai/openai-go/option"
)

// ForwardOpenAIHeaders assembles the header set ForwardOpenAI sends to a
// provider: the auth header, the registry's static headers, the accept and
// user-agent defaults, the operator's Custom Header overrides and the
// identity pin a streamed answer needs. Exported for the Claude Code wire
// lane, which owns its TLS transport but must present exactly the same
// headers as the shared path, only written in a different order.
func ForwardOpenAIHeaders(cfg *providers.ProviderConfig, apiKey string, isStream bool) map[string]string {
	headers := map[string]string{}
	if !cfg.NoAuth {
		switch cfg.AuthScheme {
		case "bearer":
			headers[cfg.AuthHeader] = "Bearer " + apiKey
		case "raw":
			headers[cfg.AuthHeader] = apiKey
		default:
			headers["Authorization"] = "Bearer " + apiKey
		}
	}
	for k, v := range cfg.StaticHeaders {
		headers[k] = v
	}
	if isStream {
		headers["Accept"] = "text/event-stream"
	}
	// Match Node's undici global fetch (user-agent "node", accept "*/*").
	// An operator StaticHeaders value always wins, whatever its casing.
	if !hasHeaderFold(headers, "User-Agent") {
		headers["User-Agent"] = constants.DefaultClientUserAgent
	}
	if !hasHeaderFold(headers, "Accept") {
		headers["Accept"] = "*/*"
	}
	// The operator's Custom Headers are applied last so they also win over the
	// defaults set just above, which is the order upstream uses
	// (open-sse/executors/base.js:132).
	headers = providers.ApplyHeaderOverrides(headers, cfg.HeaderOverrides)
	// A streamed answer must not be gzip-compressed on the wire. Go's transport
	// advertises `Accept-Encoding: gzip` by default, and an edge or provider
	// that honours it with a buffered compressor releases the whole turn at
	// once instead of token by token — the "terputus-putus" a client sees.
	// Identity keeps the event stream flowing; an operator StaticHeader or
	// Custom Header still wins, so a lane that needs gzip can ask for it.
	if isStream && !hasHeaderFold(headers, "Accept-Encoding") {
		headers["Accept-Encoding"] = "identity"
	}
	return headers
}

// sdkDoer bridges *http.Client into the official OpenAI and Anthropic SDKs
// while preserving the router's wire contract: dead keep-alive socket retry,
// TLS/proxy replay, identity-gzip unwrapping, and bounded non-200 body reading
// that keeps the HTTP status and any partial bytes even when the upstream
// truncates the error body (the SDKs' own >=400 handler runs an unbounded
// io.ReadAll and drops partial bytes on io.ErrUnexpectedEOF).
type sdkDoer struct {
	client  *http.Client
	headers map[string]string
	body    []byte
	rawURL  string
}

func (d *sdkDoer) Do(req *http.Request) (*http.Response, error) {
	resp, err := send(d.client, req)

	switch {
	case isCertificateFailure(err):
		if strictTLSRequested() {
			break
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		log.Warn("proxy", "TLS verification failed, retrying without certificate verification", "url", d.rawURL, "error", err)
		if resp, err = replayInsecureTLS(req.Context(), proxyURLFor(d.client), req.Method, d.rawURL, d.headers, d.body); err != nil {
			return nil, fmt.Errorf("upstream request after insecure TLS retry: %w", err)
		}
	case isProxyFailure(err, resp):
		if resp != nil {
			_ = resp.Body.Close()
		}
		if strictOnly(req.Context()) || forbidsDirectReplay(d.client) || proxiesViaAssignment(d.client) {
			return nil, fmt.Errorf("assigned proxy failed, refusing to route direct (%w): %w", err, ErrStrictProxyRequired)
		}
		log.Warn("proxy", "request through the proxy failed, retrying direct", "url", d.rawURL, "error", err)
		if resp, err = replayDirect(req.Context(), req.Method, d.rawURL, d.headers, d.body); err != nil {
			return nil, fmt.Errorf("upstream request direct after proxy failure: %w", err)
		}
	}

	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil, err
	}
	activeReq := req
	if resp.Request != nil {
		activeReq = resp.Request
	}
	UnwrapIdentityGzip(activeReq, resp)
	if resp.StatusCode != http.StatusOK {
		errBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
		_ = resp.Body.Close()
		return nil, &UpstreamError{StatusCode: resp.StatusCode, Body: errBody, Header: resp.Header, ReadErr: readErr}
	}
	return resp, nil
}

// ForwardOpenAI sends a request to the provider endpoint using the official SDK client
// (Anthropic SDK for Claude endpoints, OpenAI SDK for OpenAI and OpenAI-compatible providers).
func ForwardOpenAI(ctx context.Context, client *http.Client, cfg *providers.ProviderConfig, apiKey string, body []byte, isStream bool) (*http.Response, error) {
	if client == nil {
		client = http.DefaultClient
	}
	var (
		resp *http.Response
		err  error
	)
	if IsAnthropicEndpoint(cfg) {
		resp, err = forwardAnthropicSDK(ctx, client, cfg, apiKey, body, isStream)
	} else {
		resp, err = forwardOpenAISDK(ctx, client, cfg, apiKey, body, isStream)
	}
	captureHeaderQuota(ctx, cfg, resp, err)
	return resp, err
}

// captureHeaderQuota records any header-carried quota (upstream #2137) before
// the result branches: success carries resp, and a non-200 arrives as an
// UpstreamError carrying the same headers — the daily-quota 429 is exactly the
// response whose reading matters most. Capture never fails the request; Parse
// ignores absent and malformed values.
func captureHeaderQuota(ctx context.Context, cfg *providers.ProviderConfig, resp *http.Response, err error) {
	if cfg == nil {
		return
	}
	names := cfg.QuotaHeaders
	if !names.Enabled() {
		return
	}
	connID := headerquota.ConnectionIDFromContext(ctx)
	if connID == "" {
		return
	}
	switch {
	case resp != nil:
		headerquota.Capture(connID, resp.Header, names)
	case err != nil:
		var ue *UpstreamError
		if errors.As(err, &ue) {
			headerquota.Capture(connID, ue.Header, names)
		}
	}
}

// IsAnthropicEndpoint reports whether ForwardOpenAI will use the Messages transport.
func IsAnthropicEndpoint(cfg *providers.ProviderConfig) bool {
	if cfg == nil {
		return false
	}
	if cfg.Format == providers.FormatClaude {
		return true
	}
	lower := strings.ToLower(cfg.BaseURL)
	return strings.Contains(lower, "api.anthropic.com") || strings.HasSuffix(lower, "/messages")
}

func forwardAnthropicSDK(ctx context.Context, client *http.Client, cfg *providers.ProviderConfig, apiKey string, body []byte, isStream bool) (*http.Response, error) {
	baseURL := cfg.BaseURL
	path := "/messages"
	query := ""
	if idx := strings.Index(baseURL, "?"); idx != -1 {
		query = baseURL[idx:]
		baseURL = baseURL[:idx]
	}

	for _, lane := range []string{"/v1/messages", "/messages"} {
		if strings.HasSuffix(baseURL, lane) {
			baseURL = strings.TrimSuffix(baseURL, lane)
			path = lane
			break
		}
	}
	if query != "" {
		path += query
	}

	headers := map[string]string{}
	if !cfg.NoAuth {
		switch cfg.AuthScheme {
		case "bearer":
			headers[cfg.AuthHeader] = "Bearer " + apiKey
		case "raw":
			headers[cfg.AuthHeader] = apiKey
		default:
			headers["x-api-key"] = apiKey
		}
	}
	for k, v := range cfg.StaticHeaders {
		headers[k] = v
	}
	if isStream {
		headers["Accept"] = "text/event-stream"
	}
	if !hasHeaderFold(headers, "User-Agent") {
		headers["User-Agent"] = constants.DefaultClientUserAgent
	}
	if !hasHeaderFold(headers, "Accept") {
		headers["Accept"] = "*/*"
	}
	headers = providers.ApplyHeaderOverrides(headers, cfg.HeaderOverrides)
	if isStream && !hasHeaderFold(headers, "Accept-Encoding") {
		headers["Accept-Encoding"] = "identity"
	}

	baseURL = strings.TrimRight(baseURL, "/")
	doer := &sdkDoer{client: client, headers: headers, body: body, rawURL: cfg.BaseURL}
	return retryTransientUpstream(ctx, func(c context.Context) (*http.Response, error) {
		opts := []anthropicOption.RequestOption{
			anthropicOption.WithBaseURL(baseURL),
			anthropicOption.WithHTTPClient(doer),
			anthropicOption.WithMaxRetries(0),
		}
		for k, v := range headers {
			opts = append(opts, anthropicOption.WithHeader(k, v))
		}

		sdkClient := anthropic.NewClient(opts...)
		var resp *http.Response
		err := sdkClient.Execute(c, http.MethodPost, path, bytes.NewReader(body), &resp)
		if err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			var ue *UpstreamError
			if errors.As(err, &ue) {
				return nil, ue
			}
			return nil, fmt.Errorf("anthropic sdk to %s: %w", cfg.BaseURL, err)
		}
		if resp != nil {
			return resp, nil
		}
		return nil, fmt.Errorf("anthropic sdk returned empty response")
	})
}

func forwardOpenAISDK(ctx context.Context, client *http.Client, cfg *providers.ProviderConfig, apiKey string, body []byte, isStream bool) (*http.Response, error) {
	baseURL := cfg.BaseURL
	path := ""
	query := ""
	if idx := strings.Index(baseURL, "?"); idx != -1 {
		query = baseURL[idx:]
		baseURL = baseURL[:idx]
	}

	for _, lane := range []string{"/chat/completions", "/responses", "/completions", "/messages", "/chat"} {
		if strings.HasSuffix(baseURL, lane) {
			baseURL = strings.TrimSuffix(baseURL, lane)
			path = lane
			break
		}
	}
	if path == "" {
		path = "/chat/completions"
	}
	if query != "" {
		path += query
	}

	headers := map[string]string{}
	if !cfg.NoAuth {
		switch cfg.AuthScheme {
		case "bearer":
			headers[cfg.AuthHeader] = "Bearer " + apiKey
		case "raw":
			headers[cfg.AuthHeader] = apiKey
		default:
			headers["Authorization"] = "Bearer " + apiKey
		}
	}
	for k, v := range cfg.StaticHeaders {
		headers[k] = v
	}
	if isStream {
		headers["Accept"] = "text/event-stream"
	}
	if !hasHeaderFold(headers, "User-Agent") {
		headers["User-Agent"] = constants.DefaultClientUserAgent
	}
	if !hasHeaderFold(headers, "Accept") {
		headers["Accept"] = "*/*"
	}
	headers = providers.ApplyHeaderOverrides(headers, cfg.HeaderOverrides)
	if isStream && !hasHeaderFold(headers, "Accept-Encoding") {
		headers["Accept-Encoding"] = "identity"
	}

	// Large bodies bound for api.anthropic.com go out gzip-compressed through
	// the shared helper (upstream parity); the SDK path below sends identity.
	if _, ok := shouldGzipRequest(client, cfg.BaseURL, headers, body); ok {
		resp, err := DoRequestWithGzip(ctx, client, "POST", cfg.BaseURL, headers, body)
		if err != nil {
			return nil, fmt.Errorf("forward to %s: %w", cfg.BaseURL, err)
		}
		return resp, nil
	}
	baseURL = strings.TrimRight(baseURL, "/")
	doer := &sdkDoer{client: client, headers: headers, body: body, rawURL: cfg.BaseURL}
	return retryTransientUpstream(ctx, func(c context.Context) (*http.Response, error) {
		opts := []openaiOption.RequestOption{
			openaiOption.WithBaseURL(baseURL),
			openaiOption.WithHTTPClient(doer),
			openaiOption.WithMaxRetries(0),
		}
		for k, v := range headers {
			opts = append(opts, openaiOption.WithHeader(k, v))
		}

		sdkClient := openai.NewClient(opts...)
		var resp *http.Response
		err := sdkClient.Execute(c, http.MethodPost, path, bytes.NewReader(body), &resp)
		if err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			var ue *UpstreamError
			if errors.As(err, &ue) {
				return nil, ue
			}
			return nil, fmt.Errorf("openai sdk to %s: %w", cfg.BaseURL, err)
		}
		if resp != nil {
			return resp, nil
		}
		return nil, fmt.Errorf("openai sdk returned empty response")
	})
}

// ReadBody reads and returns the response body (capped to prevent
// unbounded memory use), closing it.
func ReadBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
}

// UpstreamBody reads the body and wraps non-200 as UpstreamError.
func UpstreamBody(resp *http.Response) ([]byte, error) {
	body, err := ReadBody(resp)
	if err != nil {
		return nil, fmt.Errorf("read upstream body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &UpstreamError{StatusCode: resp.StatusCode, Body: body, Header: resp.Header}
	}
	return body, nil
}

// BuildURL joins a base URL with a path segment.
func BuildURL(base, path string) string {
	if base == "" {
		return path
	}
	if path == "" {
		return base
	}
	return fmt.Sprintf("%s/%s", base, path)
}

// hasHeaderFold reports whether headers already carries key under any casing.
func hasHeaderFold(headers map[string]string, key string) bool {
	for k := range headers {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}
