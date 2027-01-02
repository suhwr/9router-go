package providers

import (
	"net/http"
	"strings"
	"testing"
)

// #338: a combo member that cannot hold the request answers 400 with a message
// naming the model's limit. That is a fact about the model, not the account, so
// the combo must move to a larger member instead of retrying the same too-small
// model on every remaining connection.
func TestIsModelFitError(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		want       bool
	}{
		{
			name:       "openai context_length_exceeded",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"type":"invalid_request_error","message":"This model's maximum context length is 8192 tokens.","code":"context_length_exceeded"}}`,
			want:       true,
		},
		{
			name:       "anthropic prompt is too long",
			statusCode: http.StatusBadRequest,
			body:       `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`,
			want:       true,
		},
		{
			name:       "gemini input too long",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"message":"The input token count (1050000) exceeds the maximum number of tokens allowed (1048576)."}}`,
			want:       true,
		},
		{
			name:       "weize unsupported_capability 422",
			statusCode: http.StatusUnprocessableEntity,
			body:       `{"error":{"code":"unsupported_capability","message":"unsupported capability","type":"invalid_request_error"}}`,
			want:       true,
		},
		{
			name:       "weize invalid_output_budget 400",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"code":"invalid_output_budget","message":"invalid output budget","type":"invalid_request_error"}}`,
			want:       true,
		},
		{
			name:       "case and prose do not matter",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"message":"Please reduce the length of the messages."}}`,
			want:       true,
		},
		{
			name:       "422 counts as a fit failure too",
			statusCode: http.StatusUnprocessableEntity,
			body:       `{"error":{"message":"This model's maximum context length is 4096 tokens"}}`,
			want:       true,
		},
		{
			name:       "zed 403 context window exceeded",
			statusCode: http.StatusForbidden,
			body:       `{"error":{"message":"Context window exceeded: 103326 tokens exceeds the limit of 100000 tokens"}}`,
			want:       true,
		},
		{
			name:       "a 403 that is not about fit stays an account refusal",
			statusCode: http.StatusForbidden,
			body:       `{"error":{"message":"you do not have access to this model"}}`,
			want:       false,
		},
		{
			name:       "a malformed body is not a fit failure",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"message":"invalid character 'x' looking for beginning of value"}}`,
			want:       false,
		},
		{
			name:       "a 500 mentioning a context window is not a fit failure",
			statusCode: http.StatusInternalServerError,
			body:       `{"error":{"message":"context window service unavailable"}}`,
			want:       false,
		},
		{
			name:       "a 400 with no body is not a fit failure",
			statusCode: http.StatusBadRequest,
			body:       "",
			want:       false,
		},
		{
			name:       "an auth failure is never a fit failure",
			statusCode: http.StatusUnauthorized,
			body:       `{"error":{"message":"invalid api key"}}`,
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsModelFitError(tt.statusCode, []byte(tt.body)); got != tt.want {
				t.Errorf("IsModelFitError(%d, %q) = %v, want %v", tt.statusCode, tt.body, got, tt.want)
			}
		})
	}
}

// The patterns are the public list a caller can extend; pinning that they are
// matched case-insensitively keeps a provider's capitalisation from silently
// turning a fit failure back into a retry.
func TestModelFitErrorPatternsMatchRegardlessOfCase(t *testing.T) {
	for _, pattern := range ModelFitErrorPatterns {
		t.Run(pattern, func(t *testing.T) {
			upper := []byte(`{"error":{"message":"` + strings.ToUpper(pattern) + `"}}`)
			if !IsModelFitError(http.StatusBadRequest, upper) {
				t.Errorf("pattern %q is not matched when upper-cased", pattern)
			}
		})
	}
}

func TestIsModelUnavailableError(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{
			name:   "weize model_temporarily_paused 503",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"type":"service_unavailable","code":"model_temporarily_paused","message":"Model ini dijeda sementara."}}`,
			want:   true,
		},
		{
			name:   "weize regular_temporarily_paused 503",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"type":"service_unavailable","code":"regular_temporarily_paused","message":"Layanan model Reguler sedang dalam perbaikan."}}`,
			want:   true,
		},
		{
			name:   "weize reguler indonesian maintenance 503",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"message":"Seluruh model Reguler sedang dalam pemeliharaan sementara."}}`,
			want:   true,
		},
		{
			name:   "generic model currently unavailable 503",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"message":"This model is currently unavailable"}}`,
			want:   true,
		},
		{
			name:   "google gemini high demand 503 sheds one request, not the model",
			status: http.StatusServiceUnavailable,
			body:   `[{"error":{"code":503,"message":"This model is currently experiencing high demand. Spikes in demand are usually temporary. Please try again later.","status":"UNAVAILABLE"}}]`,
			want:   false,
		},
		{
			name:   "normal overloaded 503 is not model_paused",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"message":"server overloaded, please retry"}}`,
			want:   false,
		},
		{
			name:   "401 auth error is not model unavailable",
			status: http.StatusUnauthorized,
			body:   `{"error":{"code":"model_temporarily_paused"}}`,
			want:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsModelUnavailableError(tt.status, []byte(tt.body)); got != tt.want {
				t.Errorf("IsModelUnavailableError(%d, %q) = %v, want %v", tt.status, tt.body, got, tt.want)
			}
		})
	}
}

func TestIsTransientBusyError(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{
			name:   "400 wz_upstream_busy",
			status: http.StatusBadRequest,
			body:   `{"error":{"code":"wz_upstream_busy","message":"Server sedang sibuk."}}`,
			want:   true,
		},
		{
			name:   "502 generic upstream_busy",
			status: http.StatusBadGateway,
			body:   `{"error":{"code":"upstream_busy","message":"Upstream busy, please retry"}}`,
			want:   true,
		},
		{
			name:   "529 anthropic overloaded_error",
			status: 529,
			body:   `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			want:   true,
		},
		{
			name:   "503 gateway all channels busy",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"message":"No available channel for model foo"}}`,
			want:   true,
		},
		{
			name:   "503 model temporarily overloaded",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"message":"Model is currently overloaded, try again later"}}`,
			want:   true,
		},
		{
			name:   "plain 400 invalid parameter",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"invalid parameter"}}`,
			want:   false,
		},
		{
			name:   "plain 502 bad gateway without busy code",
			status: http.StatusBadGateway,
			body:   `{"error":{"message":"bad gateway","type":"upstream_error"}}`,
			want:   false,
		},
		{
			name:   "401 unauthorized ignores busy text",
			status: http.StatusUnauthorized,
			body:   `{"error":{"code":"upstream_busy","message":"invalid key"}}`,
			want:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsTransientBusyError(tt.status, []byte(tt.body)); got != tt.want {
				t.Errorf("IsTransientBusyError(%d, %q) = %v, want %v", tt.status, tt.body, got, tt.want)
			}
		})
	}
}
