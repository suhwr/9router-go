package auth

import (
	"net"
	"net/http"
	"strings"

	"9router/proxy/internal/db"
)

// forwardingHeaders are set by a proxy, never by a browser or CLI talking to
// the gateway directly.
var forwardingHeaders = []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "True-Client-IP"}

func hostIP(raw string) net.IP {
	host := strings.TrimSpace(raw)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return net.ParseIP(strings.Trim(host, "[]"))
}

// RequestIsLocal reports whether the request started on this machine.
//
// A loopback socket peer alone does not prove that: Caddy and cloudflared run
// here too, so every visitor from the internet arrives from 127.0.0.1. Any
// forwarding header naming a non-loopback client, or one that does not parse,
// makes the request remote. The headers can only take locality away, so forging
// them gains nothing.
func RequestIsLocal(r *http.Request) bool {
	peer := strings.ToLower(strings.TrimSpace(r.RemoteAddr))
	if ip := hostIP(peer); ip != nil {
		if !ip.IsLoopback() {
			return false
		}
	} else if peer != "localhost" && !strings.HasPrefix(peer, "localhost:") {
		return false
	}

	// A local reverse proxy that forgets X-Forwarded-For still forwards the
	// public Host header, and DNS rebinding sets Host to the attacker's domain.
	if !loopbackHost(r.Host) {
		return false
	}

	if r.Header.Get("Forwarded") != "" {
		return false
	}
	for _, name := range forwardingHeaders {
		for _, line := range r.Header.Values(name) {
			for hop := range strings.SplitSeq(line, ",") {
				if ip := hostIP(hop); ip == nil || !ip.IsLoopback() {
					return false
				}
			}
		}
	}

	resolved := LoginClientIP(r)
	if ip := hostIP(resolved); ip != nil && !ip.IsLoopback() {
		return false
	}
	return !HidesClientBehindProxy(r, resolved)
}

// LoginRequiredFor reports whether this request needs a dashboard login.
// Turning login off opens the dashboard on the machine itself only; a caller
// from anywhere else always has to sign in. The Host check keeps a website
// that rebinds its own name to 127.0.0.1 from using the open dashboard.
func LoginRequiredFor(repo *db.Repo, r *http.Request) bool {
	return RequireLogin(repo) || !RequestIsLocal(r) || !loopbackHost(r.Host)
}

func loopbackHost(host string) bool {
	if ip := hostIP(host); ip != nil {
		return ip.IsLoopback()
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.EqualFold(host, "localhost")
}
