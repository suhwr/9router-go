### fix(kenari): import models from the live catalogue

- "Import from /models" answered `provider kenari does not support models listing`. It now reads `https://kenari.id/v1/models`, keeps the chat models, and carries their context window, output limit, vision, reasoning and free-tier flags.
- Replace the built-in Kenari list, which named models the provider no longer serves, with its current free tier and the limits it publishes.
- Use Kenari's current logo.
