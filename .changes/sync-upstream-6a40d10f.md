### Changed

- Synced merged `luqman-v1/9router-go` changes through `54ae12f5`, including OpenCode lane selection and hosted web tools, tool-choice fallback, stream and combo failover improvements, dashboard privilege checks, in-place OAuth reconnect, and PostgreSQL query portability. Kept the fork's per-account resilience and scoped combo exclusions, dashboard customizations, release metadata and workflow, and changelog history.

### Fixed

- Quoted the SQLite compatibility function `"json"` in PostgreSQL schema bootstrap. The existing bootstrap test failed before the change with SQLSTATE `42601` on PostgreSQL 18; the engine differential tests now pass on PostgreSQL 16 and 18.
- Routed hosted web tools through the same handlers as public requests, so model-issued fetches receive the same destination validation.
