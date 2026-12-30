package log

import (
	"strings"
	"testing"
)

// redactSecretsReference runs all 4 regexes unconditionally to prove our
// fast-path pre-checks in redactSecrets produce 100% identical output.
func redactSecretsReference(line string) string {
	line = urlUserinfoPattern.ReplaceAllString(line, "://***@")
	line = urlSecretParamPattern.ReplaceAllString(line, "${1}***")
	line = secretValuePattern.ReplaceAllString(line, "${1}***")
	return bearerTokenPattern.ReplaceAllString(line, "[redacted]")
}

func FuzzRedactSecrets(f *testing.F) {
	seeds := []string{
		"POST /v1/chat/completions status=200 duration=1.2ms",
		"Authorization: Bearer sk-1234567890abcdef12345678",
		"https://user:supersecret@proxy.example.com:8080/v1?api_key=abc123&token=xyz",
		`{"api_key":"secretvalue12345","refresh_token":"rt_123456789"}`,
		`x-9r-totp=12345678 X-API-KEY: AIzaSyA12345678901234567890123456789012`,
		`ghp_123456789012345678901234 xoxb-1234567890-abcdef`,
		`https://example.com/cb?code=oauthcode\u0026client_secret=mysecret`,
		"line1\r\nFAKE LOG ENTRY\x1b[31mred\x1b[0m",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		got := redactSecrets(input)
		want := redactSecretsReference(input)
		if got != want {
			t.Fatalf("redactSecrets fast-path diverged on %q:\n got=%q\nwant=%q", input, got, want)
		}
		san := sanitizeLogText(got)
		if strings.ContainsAny(san, "\r\n") {
			t.Fatalf("sanitizeLogText left CRLF in %q", san)
		}
	})
}

func TestSecretCanaryNeverLeaksInLogs(t *testing.T) {
	const canary = "sk-canary-9router-never-leak-99999999"
	cases := []string{
		"Authorization: Bearer " + canary,
		"api_key=" + canary,
		"error calling upstream with key " + canary,
		"https://api.example.com/v1?key=" + canary,
		"https://admin:" + canary + "@proxy.internal:8080",
	}
	for _, tc := range cases {
		out := sanitizeLogText(redactSecrets(tc))
		if strings.Contains(out, canary) {
			t.Fatalf("SECRET CANARY LEAKED in log redaction for %q -> %q", tc, out)
		}
	}
}
