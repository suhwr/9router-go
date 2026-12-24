### fix(usage): error totals no longer drop when request details are pruned

- "Today" and the hourly windows counted errors from `requestDetails`, which retention trims to the newest few thousand rows every six hours, so the error total fell by hundreds after a pass. Failures are now counted in a new `usageErrors` table, pruned on the same cutoff as the usage ledger and seeded once from `usageDaily` on upgrade.
- Node health, per-provider and per-key request counts now include failures. They read `usageHistory`, which holds only successes, so a provider failing every request still showed 100%.
- Usage windows no longer miss requests that land in the same second as the previous poll, and drop pruned rows from their totals.
- The daily API key, account and endpoint breakdowns now include failed requests, so they add up to the day's total. The breakdown table shows the error count under Requests.
- A failed read of the day's rollup no longer overwrites that day with a single request.
- Failures of the same model in the same millisecond no longer overwrite each other in request details.
