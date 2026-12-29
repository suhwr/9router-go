---
section: Security
---
Close six defense-in-depth vulnerabilities found during adversarial source-code review:

- Block cloud metadata endpoints (`169.254.169.254`, `100.100.100.200`, `fd00:ec2::254`) unconditionally at the top of `newSafeDialer` (`internal/proxy/ssrf.go`) before `proxyAllowlist`, and refuse remote private/loopback/metadata targets in `POST /api/settings/proxy-test`.
- Restrict `allowLocalProbe` (`internal/handlers/dashboard/validate.go`) so remote callers can no longer use `provider: "ollama-local"` to probe arbitrary loopback ports.
- Normalize non-loopback IPv6 addresses to `/64` in `auth.LoginClientKey` so rotating host bits within an IPv6 `/64` subnet cannot bypass the 5-attempt login lockout.
- Enforce `EnforceBlockedIP` on unauthenticated `/api/auth/login` and `/dashboard` requests so blocking an attacker IP immediately stops brute-force login traffic, while keeping `/dashboard` and `DELETE /api/blocked-ips` accessible to an already-authenticated operator session for self-ban recovery.
- Enforce `Content-Security-Policy: default-src 'none'; sandbox` on non-`dashboard` responses from `HandleHeadroomProxy`.
- Reject cross-site `multipart/form-data` mutations on non-upload dashboard endpoints in `isSameOriginDashboardRequest`.
