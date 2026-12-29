Closes the holes found in a workspace security audit.

## User-visible effect

- A failed connection to Vertex no longer returns the stored provider key in the error text.
- Proxy passwords and keys inside URLs are masked in the log and in proxy errors.
- Testing a provider refuses internal addresses the chat path already refuses, also after a redirect. A caller on the gateway machine, a local-by-design provider on loopback, and a connection with private networking enabled still work. A remote operator testing a LAN address now needs `ALLOW_PRIVATE_NETWORKING=true` or the per-connection switch.
- Media and OpenDesign answers no longer relay a provider's cookies, CORS or browser policy headers.
- Login bodies are limited to 16 KB and SAML callbacks to 1 MB.
- A SAML assertion without an ID is refused, because replay protection needs one.
- The NanoGPT startup migration escapes `_` and `%` wildcards and checks errors when removing cached `kv` rows for a migrated node ID.
- Connection quota fetches (`/api/usage/{connectionId}`) refuse cloud metadata and internal `baseUrl` targets from remote callers without `ALLOW_PRIVATE_NETWORKING=true` or per-connection `allowPrivateNetworking`, block redirects to cloud metadata, and redact URL errors; OAuth userinfo transport errors no longer expose `access_token` query parameters; `POST /api/settings/proxy-test` blocks metadata redirects and redacts URL errors; Bedrock probes use the bounded safe probe client; `POST /admin/health/reset` returns a generic error while logging details server-side; `DeleteJailbreakPreset` runs in a transaction; audio voice sorting handles missing `langName` without panicking; async image job polling bounds response reads to 4 MiB; and the local MITM server sets a 30 s handshake/request read deadline.
- Patched `google.golang.org/grpc` to `v1.83.2` (`GO-2026-6443`) and `source-map-js` to `1.2.2` (`GHSA-68fv-2mgg-jv7q`).
