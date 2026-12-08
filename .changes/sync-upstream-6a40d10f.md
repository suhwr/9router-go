### Changed

- Synced merged `luqman-v1/9router-go` changes through `6a40d10f`, including OpenCode lane selection and hosted web tools, tool-choice fallback, stream and combo failover improvements, dashboard privilege checks, and PostgreSQL query portability. Kept the fork's per-account resilience and scoped combo exclusions, dashboard customizations, release metadata and workflow, and changelog history.

### Fixed

- Quoted the SQLite compatibility function `"json"` in PostgreSQL schema bootstrap. The existing bootstrap test failed before the change with SQLSTATE `42601` on PostgreSQL 18; the engine differential tests now pass on PostgreSQL 16 and 18.
