package log

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
)

func TestMaskSecret(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"short", "***"},
		{"sk-proj-1234567890", "sk-p...7890"},
		{"12345678", "***"},
		{"123456789", "1234...6789"},
	}

	for _, tt := range tests {
		got := MaskSecret(tt.input)
		if got != tt.want {
			t.Errorf("MaskSecret(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestJSONLogOutput(t *testing.T) {
	SetJSONFormat(true)
	defer SetJSONFormat(false)

	var buf bytes.Buffer
	log.SetOutput(&buf)

	ctx := context.WithValue(context.Background(), RequestIDKey, "req_test123")
	InfoCtx(ctx, "test", "hello JSON log", "key", "value")

	output := buf.String()
	if !strings.Contains(output, `"tag":"test"`) {
		t.Errorf("expected tag JSON in output, got: %s", output)
	}
	if !strings.Contains(output, `"req_id":"req_test123"`) {
		t.Errorf("expected req_id JSON in output, got: %s", output)
	}
}

func TestRedactSecretsMasksCredentialValues(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`{"msg":"ok"}`, `{"msg":"ok"}`},
		{`{"apiKey":"abcdef123456","model":"x"}`, `{"apiKey":"***","model":"x"}`},
		{`authorization=Bearer abcdef1234567890`, `authorization=Bearer ***`},
		{`password: "hunter2hunter2"`, `password: "***"`},
	}
	for _, tc := range cases {
		if got := redactSecrets(tc.in); got != tc.want {
			t.Errorf("redactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A proxy address carries its password as userinfo and some providers take the
// key as a query parameter. The log is readable from the dashboard, so neither
// may reach it.
func TestRedactSecretsMasksCredentialsInsideURLs(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`url=http://alice:s3cretpass@10.0.0.1:8080`, `url=http://***@10.0.0.1:8080`},
		{`url=socks5://onlytoken@proxy.example:1080`, `url=socks5://***@proxy.example:1080`},
		{`url=http://alice:p@ss#w/rd@proxy.example:1`, `url=http://***@proxy.example:1`},
		{`Post "https://h.example/v1/m:generate?key=AQ.Ab8RN6x&alt=sse": EOF`, `Post "https://h.example/v1/m:generate?key=***&alt=sse": EOF`},
		{`https://h.example/u?alt=1&access_token=ya29.a0%2Fxyz%3D end`, `https://h.example/u?alt=1&access_token=*** end`},
		{`{"url":"https://h.example/u?alt=1\u0026key=abc"}`, `{"url":"https://h.example/u?alt=1\u0026key=***"}`},
		{`url=https://h.example:8443/v1/models?page=2`, `url=https://h.example:8443/v1/models?page=2`},
		{`see https://h.example/@scope/pkg`, `see https://h.example/@scope/pkg`},
	}
	for _, tc := range cases {
		if got := redactSecrets(tc.in); got != tc.want {
			t.Errorf("redactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
