# agy-byom Agent Guidelines

When the user asks about `agy-byom` gateway health, cache hit rate, latency, active model routing, or configured models, prefer the read-only MCP tools `byom_status`, `byom_stats`, `byom_routes`, and `byom_models` (or direct them to the **BYOM Studio** sidecar panel).

When automating provider setup, updates, or diagnostics via CLI, prefer non-interactive flags (`agy-byom presets --json`, `agy-byom doctor --json`, `agy-byom update --check --json`, `agy-byom update --yes --json`, `agy-byom detect-local --add --sync --json`, `agy-byom add-provider --api-key-env ... --sync --json`, `agy-byom test-tools --provider <id> --json`). Use `--account-id` for providers that require it, such as Workers AI. HTTP updates (`POST /api/v1/update/apply` / Studio) always use the build-time official repository (`minhdevtry/agy-byom` by default) and reject repository overrides; only explicit CLI `agy-byom update --repo owner/repo` permits overriding it (with a security warning). `export-config` exports redacted JSON or base64; `import-config` accepts merge/replace and optionally `--sync`. Credential values and local access-control flags are cleared in exports; import preserves existing secrets only for matching providers at the same origin. Never echo raw API keys in logs or replies.

When a bug persists, follow the `agy-byom` skill's bug-report playbook (full version: `LLM_GUIDE.md` at the repo root): strictly opt-in, filter out external causes, check for updates, investigate install origin, redact all secrets/personal data, and get explicit user approval on the full draft before filing a `gh` issue or the email fallback.

Do not claim to be a specific model or persona unless explicitly verified from the active session settings.
