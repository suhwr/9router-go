### Hold OpenAI tool-call fragments until the function name arrives

A strict OpenAI-compatible client (OpenCode 2.5) parks a streamed tool-call
fragment in `pendingTools` when the fragment opens a new tool index without
`function.name`. If `finish_reason` arrives before a name does, the client
throws `OpenAI Chat tool call delta is missing id or name` and the whole turn
is lost. The relay already repaired id-less fragments
(`ensureStreamToolCallIds`), but never a missing name, so an upstream that
streamed arguments before the name — or only sent an id for the index — took
the client down.

`StreamToolCallIDFill` now repairs both halves of the contract:

- a fragment that opens an index before its name is known is **held** instead
  of being relayed, including an id-only opener;
- the held arguments are **merged, in arrival order**, into the fragment that
  finally carries the name, with the id preserved;
- if the turn terminates without ever naming that index, the held call is
  **dropped and logged** rather than sent as a nameless index — a missing tool
  call is recoverable, a client decoder crash is not;
- `DiscardHeld` closes the hold window before the copier's synthesized
  terminals (timeout, `[DONE]`-only end, in-band error), so those paths cannot
  emit `finish_reason` while a parked index is outstanding.

Both relay paths apply the repair: the passthrough scanner in
`internal/handlers/chat/forward_response.go` and `SSECopy`.

Verified with `go test ./...`. New tests replay the crash shape end to end:
arguments arriving before the name are merged and still carry the id, a name
that never arrives is dropped without a `tool_calls` frame, and a clean stream
keeps its ids byte-for-byte.
