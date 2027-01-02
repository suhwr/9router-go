package middleware

import (
	"net/http"
	"strconv"
	"strings"
)

// isHeadExcludedSSEPath reports routes that stream Server-Sent Events and must
// never be converted from HEAD to GET (otherwise the handler would block open
// waiting for stream events).
func isHeadExcludedSSEPath(path string) bool {
	p := strings.TrimSuffix(strings.ToLower(path), "/")
	return strings.HasSuffix(p, "/stream") || strings.HasSuffix(p, "/events")
}

// HeadToGet allows standard HTTP HEAD probes on non-SSE GET endpoints by
// dispatching the request as GET, recording the exact byte length for
// Content-Length, and suppressing the response body.
func HeadToGet(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || isHeadExcludedSSEPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		cloned := r.Clone(r.Context())
		cloned.Method = http.MethodGet
		hw := &headResponseWriter{ResponseWriter: w}
		next.ServeHTTP(hw, cloned)
		hw.finish()
	})
}

type headResponseWriter struct {
	http.ResponseWriter
	status      int
	written     int
	wroteHeader bool
}

func (h *headResponseWriter) WriteHeader(code int) {
	if h.wroteHeader {
		return
	}
	h.status = code
	h.wroteHeader = true
}

func (h *headResponseWriter) Write(p []byte) (int, error) {
	if !h.wroteHeader {
		h.status = http.StatusOK
		h.wroteHeader = true
	}
	h.written += len(p)
	return len(p), nil
}

func (h *headResponseWriter) Flush() {}

func (h *headResponseWriter) finish() {
	status := h.status
	if status == 0 {
		status = http.StatusOK
	}
	hdr := h.ResponseWriter.Header()
	hdr.Del("Transfer-Encoding")
	if status != http.StatusNoContent && status != http.StatusNotModified && hdr.Get("Content-Length") == "" {
		hdr.Set("Content-Length", strconv.Itoa(h.written))
	}
	h.ResponseWriter.WriteHeader(status)
}
