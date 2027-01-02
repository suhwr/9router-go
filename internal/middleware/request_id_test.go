package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestIDMiddleware_Generated(t *testing.T) {
	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := GetRequestID(r)
		if reqID == "" {
			t.Error("expected non-empty request ID from context")
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/v1/models", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	headerReqID := rec.Header().Get("X-Request-ID")
	if headerReqID == "" {
		t.Error("expected X-Request-ID header in response")
	}
}

func TestRequestIDMiddleware_Preserved(t *testing.T) {
	for _, incomingID := range []string{"custom-req-id-12345", "INJECTED-9", "a.b_c-1", strings.Repeat("a", 64)} {
		t.Run(incomingID, func(t *testing.T) {
			handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqID := GetRequestID(r)
				if reqID != incomingID {
					t.Errorf("expected request ID %s, got %s", incomingID, reqID)
				}
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest("GET", "/v1/models", nil)
			req.Header.Set("X-Request-ID", incomingID)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			headerReqID := rec.Header().Get("X-Request-ID")
			if headerReqID != incomingID {
				t.Errorf("expected X-Request-ID header %s, got %s", incomingID, headerReqID)
			}
		})
	}
}

func TestRequestIDMiddleware_RejectsInvalidAndDuplicateHeaders(t *testing.T) {
	cases := []struct {
		name   string
		values []string
	}{
		{"crlf injection", []string{"abc\r\nX-Evil: 1"}},
		{"script tag", []string{"<script>alert(1)</script>"}},
		{"colon disallowed", []string{"req:123"}},
		{"space disallowed", []string{"req 123"}},
		{"too long 65 chars", []string{strings.Repeat("a", 65)}},
		{"too long 128 chars", []string{strings.Repeat("a", 128)}},
		{"non-ascii", []string{"req-é"}},
		{"duplicate headers", []string{"first-valid", "second-valid"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ctxID string
			handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctxID = GetRequestID(r)
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			for _, v := range tc.values {
				req.Header.Add("X-Request-ID", v)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			got := rec.Header().Get("X-Request-Id")
			if !strings.HasPrefix(got, "req_") {
				t.Fatalf("expected regenerated req_* ID, got %q", got)
			}
			if ctxID != got {
				t.Fatalf("context ID %q != header ID %q", ctxID, got)
			}
		})
	}
}

func TestGetRequestID_EdgeCases(t *testing.T) {
	if got := GetRequestID(nil); got != "" {
		t.Errorf("GetRequestID(nil) = %q, want empty", got)
	}
	if got := GetRequestIDFromContext(nil); got != "" {
		t.Errorf("GetRequestIDFromContext(nil) = %q, want empty", got)
	}
}
