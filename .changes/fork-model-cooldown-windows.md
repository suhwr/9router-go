### Fixed

- A gateway fault (500–504, e.g. "server busy, please retry") no longer locks the failed connection's model for the full five minutes; it gets a 30-second window and the account backoff still escalates repeats. A 404 keeps the five-minute model cooldown. Previously one busy moment walked every key of a multi-key provider into a five-minute model lock.
- A provider-wide `model_temporarily_paused` locks every key on that model for 90 seconds instead of five minutes, and skips connections flagged to ignore rate limits. Fork-only behaviour, not decolua parity.
