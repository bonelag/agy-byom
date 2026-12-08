# Preserve cryptographic thinking signatures for Claude while allowing unsigned thinking on compatible endpoints

On the Anthropic Messages dialect, the gateway continues to require valid cryptographic thinking signatures for official Anthropic endpoints and any Claude model (including through third-party proxies), dropping unsigned thinking blocks rather than risking upstream signature-validation errors. For non-Claude Anthropic-compatible endpoints (such as DeepSeek, MiniMax, and Kimi), the gateway forwards unsigned thinking blocks and backfills a minimal placeholder thinking block on active-thinking tool-use turns whose history lacked one (for example, after a cross-model orchestrator handoff).

## Considered Options

- **Drop all unsigned thinking blocks universally**: Rejected because DeepSeek and similar Anthropic-compatible endpoints do not emit cryptographic signatures and return HTTP 400 when thinking blocks are omitted in thinking mode.
- **Require a manual per-model flag for unsigned thinking**: Rejected because non-Claude Anthropic-compatible providers fail out of the box during normal multi-turn tool loops and orchestrator-to-executor handoffs without this behavior.

## Consequences

- The gateway never emits synthetic thought signatures onto the Antigravity wire; all signature handling stays on the upstream Anthropic boundary.
- Any proxy serving a Claude model ID keeps strict signature enforcement even when its base URL is not `api.anthropic.com`.
