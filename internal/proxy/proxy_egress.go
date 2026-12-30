package proxy

import (
	"net/http"
	"net/url"
	"reflect"
)

// proxiesViaAssignment reports whether the caller's client routes through a proxy
// the operator deliberately chose, rather than one picked up from the ambient
// environment.
//
// The distinction decides whether a failed attempt may be re-sent direct. A proxy
// inherited from HTTP_PROXY — or a local sandbox the operator never asked for —
// refusing the tunnel is noise to route around, and going direct is the intended
// escape. A proxy pool assigned to the connection is the operator's stated egress
// path: re-dialing direct answers the request from the host's real IP, which is
// exactly what the assignment exists to prevent, so the failure must surface.
//
// The two are told apart by identity rather than by configuration: Go forbids
// comparing funcs, so the pointer of the transport's Proxy field is compared
// against http.ProxyFromEnvironment, the only proxy value the environment
// installs on its own.
func proxiesViaAssignment(client *http.Client) bool {
	if client == nil {
		return false
	}
	return transportProxyIsAssigned(client.Transport)
}

func transportProxyIsAssigned(rt http.RoundTripper) bool {
	// An edge relay transport is always an explicitly assigned proxy path: a
	// failure must never silently fall back to the host's direct IP.
	for cur := rt; cur != nil; {
		switch t := cur.(type) {
		case *relayTransport:
			return true
		case forbidDirectReplayTransport:
			cur = t.base
		case *FallbackTransport:
			cur = t.Base
		case connectBudgetTransport:
			cur = t.base
		default:
			cur = nil
		}
	}
	tr := unwrapHTTPTransport(rt)
	if tr == nil {
		return false
	}
	return proxyFuncIsAssigned(tr.Proxy)
}

func proxyFuncIsAssigned(proxy func(*http.Request) (*url.URL, error)) bool {
	if proxy == nil {
		return false
	}
	ambient := reflect.ValueOf(http.ProxyFromEnvironment).Pointer()
	return reflect.ValueOf(proxy).Pointer() != ambient
}
