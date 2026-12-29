package handlerutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// outboundURLPattern accepts an absolute http(s) URL with a host and no
// whitespace or control characters.
var outboundURLPattern = regexp.MustCompile(`^https?://[^\s/?#]+[^\s]*$`)

// NewOutboundRequest validates rawURL and builds the request from the checked
// value, so every upstream dial shares one outbound-URL check.
func NewOutboundRequest(ctx context.Context, method, rawURL string, body io.Reader) (*http.Request, error) {
	if !outboundURLPattern.MatchString(rawURL) {
		return nil, fmt.Errorf("outbound URL rejected: %q", rawURL)
	}
	return http.NewRequestWithContext(ctx, method, rawURL, body)
}

// RedactURLError drops the query string and login from the URL inside a
// transport error. net/http quotes the whole URL there, and some providers take
// the key as a query parameter, so the text would carry it to the client, the
// request log and the connection's last error. The error keeps its identity.
// Pass what client.Do returned: once fmt.Errorf has wrapped it, the text is fixed.
func RedactURLError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	if base, _, found := strings.Cut(urlErr.URL, "?"); found {
		urlErr.URL = base + "?***"
	}
	if scheme, rest, found := strings.Cut(urlErr.URL, "://"); found {
		host, path, hasPath := strings.Cut(rest, "/")
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = "***" + host[at:]
		}
		if hasPath {
			host += "/" + path
		}
		urlErr.URL = scheme + "://" + host
	}
	return err
}

// IsBrowserPolicyHeader reports whether a response header steers the browser on
// the gateway's own origin: its cookies, its content policy, who may read the
// answer. A provider's value must never be relayed for one of these.
func IsBrowserPolicyHeader(name string) bool {
	name = http.CanonicalHeaderKey(name)
	if strings.HasPrefix(name, "Access-Control-") || strings.HasPrefix(name, "Cross-Origin-") {
		return true
	}
	switch name {
	case "Set-Cookie", "Clear-Site-Data", "Content-Security-Policy", "Content-Security-Policy-Report-Only",
		"Permissions-Policy", "Referrer-Policy", "Refresh", "Service-Worker-Allowed",
		"Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options":
		return true
	}
	return false
}
