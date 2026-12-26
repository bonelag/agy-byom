<p align="right">
  <a href="README.md">English README</a> · <a href="README.vi.md">Tiếng Việt</a> · <a href="README.zh-CN.md">简体中文</a> · <strong>For LLMs / AI Agents</strong>
</p>

# agy-byom — Guide for LLMs & AI Agents

> [!IMPORTANT]
> **Purpose & strict privacy / consent notice.** Many `agy-byom` users are non-technical people who do not use Git or GitHub. They rely on their AI assistant to diagnose gateway problems and, when they choose to, to format an **optional** bug report. This guide exists solely to help those users. It never asks an agent to gather personal or sensitive information.
>
> Hard rules, no exceptions:
>
> 1. **User-initiated & consent-only.** Prepare a report only when the user asks for it or explicitly agrees. Everything stays local until the user says otherwise; silent collection or transmission is forbidden.
> 2. **Zero sensitive/personal data.** API keys, OAuth access/refresh tokens, cookies, passwords, SSH keys, unrelated files or chats, personal email addresses, and private hostnames are always out of scope. Collect only the tool's own redacted diagnostics (`agy-byom doctor --json` masks every API key and token).
> 3. **Full review before sending.** Always show the complete redacted draft — recipient, subject, and body — and get explicit user approval or edits before executing `gh` or composing an email.

`agy-byom` is a local loopback gateway (`127.0.0.1:24180`) and Antigravity sidecar plugin that brings custom API keys, local LLMs, and ChatGPT/Kiro subscription accounts into Google Antigravity App 2.0, IDE, and CLI. Overview: [README.md](README.md). Internals: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Diagnostics reference

### Read-only MCP tools (prefer these when `agy-byom-telemetry` is enabled)

- `byom_status` — gateway endpoint, uptime, in-flight count, provider & circuit-breaker health, model summary, Antigravity sync state (`cli`, `hub`, `ide`, `desktopHook`), and an `update` object (`currentVersion`, `latestVersion`, `updateAvailable`, `releaseUrl`).
- `byom_stats` — request totals, cache hit rate, average latency, per-model/account breakdown, capped recent request metadata.
- `byom_routes` — active tier mappings (`flash`, `flash_lite`, `pro`), background guard, multimodal auto-route, fallback order.

### Non-interactive CLI (`--json` supported)

| Command | Purpose |
|---|---|
| `agy-byom doctor --json` | Full diagnostics: version, `build.origin`/`os`/`arch`/`vcsRevision`/`vcsModified`, sync state, live provider probes; masks every API key and token |
| `agy-byom check-update --json` | On-demand GitHub Releases update check |
| `agy-byom detect-local --add --sync --json` | Detect and add local Ollama / LM Studio / vLLM / llama.cpp |
| `agy-byom add-provider --preset <id> --api-key-env <VAR> --model <id> --sync --json` | Add a provider without putting secrets in shell history |
| `agy-byom settings --hide <provider>/<model> --fallback-on-statuses 402 --sync --json` | Hide quota-pool models from the picker, extend fallback statuses, or set `--proxy-url` |
| `agy-byom test-tools --provider <id> --model <id> --json` | Verify tool-calling compatibility |
| `agy-byom chatgpt status --json` | ChatGPT Subscription pool health and quotas |
| `agy-byom sync-antigravity` | Re-apply integration across App 2.0, IDE, and CLI |

Supported `--preset` values: `anthropic`, `openai`, `openai-responses`, `openrouter`, `aimlapi`, `undersky`, `deepseek`, `groq`, `together`, `fireworks`, `gemini`, `qwen`, `zai`, `kimi`, `kiro`, `ollama`, `lmstudio`, `chatgpt`.

## Bug-report playbook (5 steps, strictly opt-in)

Run this only when the user wants to report a bug. Each step ends with a checkable condition; do not skip ahead.

### Step 1 — Confirm it is an `agy-byom` bug

File only for gateway/proxy/translator errors, Antigravity sync/hook breakage, plugin/sidecar/MCP bugs, install/update failures, routing/circuit-breaker bugs, or native-model interference. When the root cause is external — provider billing limit or quota exhaustion, wrong/expired API key, direct upstream provider outage, local internet disconnect — explain the cause and its fix instead of filing. Done when the failure is attributed to `agy-byom` itself.

### Step 2 — Check for updates first

Read `update.updateAvailable` from `byom_status`, or run `agy-byom check-update --json`. When a newer release exists, recommend updating and retesting before filing: an outdated build is the cheapest fix. Done when the user is on the latest release or explicitly declines to update.

### Step 3 — Inspect environment & install origin

Collect on your own from redacted tool output, without asking the user for secrets:

- OS and architecture (e.g. `macOS 14.7 arm64`, `Ubuntu 24.04 x86_64`), and whether the user runs the Antigravity **Desktop App** or the Antigravity **IDE**.
- `agy-byom doctor --json`: `build.origin` (`release` vs `source`), `build.os`, `build.arch`, `build.vcsRevision`, `build.vcsModified`, sync state, probe results.
- The relevant `byom_stats` / `byom_routes` output for the failing request, and the exact error text (the Studio **Copy debug info** payload when available).

**Source-built or cloned installs:** when `build.origin == "source"`, `build.vcsModified == true`, or a local repo clone is found, inspect the source: `git rev-parse HEAD`, `git status --short`, `git log --oneline origin/main..HEAD`, and a redacted `git diff`. Analyze and explicitly explain **why** this machine's code differs from upstream (local patch, agent workaround, uncommitted edits) — the local modification may itself be the bug. Done when the environment and any local divergence are accounted for.

### Step 4 — Ask the user, redact, get approval

Ask the user to describe the exact scenario in detail: what they were doing, which model/provider failed, when it started, consistent vs intermittent, and any **Copy debug info** payload. Redact everything on the zero-data list above (keys, tokens, cookies, personal emails, private hostnames/paths, unrelated content). Then present the **full draft** — recipient, subject, body — and let the user review, edit, and explicitly approve it. Done only on explicit approval of the exact text that will be sent.

### Step 5 — Deliver (user-approved text only)

- **Priority 1 — `gh` CLI**, when installed and authenticated per `gh auth status`. After approval:
  ```bash
  gh issue create --repo minhdevtry/agy-byom --title "<title>" --body "<body>"
  ```
  With git but no `gh`, hand the user the same title and body for the [bug report template](https://github.com/minhdevtry/agy-byom/issues/new?template=bug_report.md).
- **Priority 2 — Email fallback** for non-dev / no-git users. Prepare an opt-in draft:
  - **To:** `minhdevtry+bug@gmail.com`
  - **Subject:** `[agy-byom][bug] <short summary> (v<version>, <os>/<arch>)`
  - **Body:** first line `Repository: minhdevtry/agy-byom`, then User Scenario; Environment & Install Origin (OS/arch, App vs IDE, version, `release` vs `source`, plus redacted `git diff` and the reason analysis when modified); Redacted Diagnostics (`doctor --json`, `byom_status`/`byom_stats`, exact error / debug info); Steps to Reproduce.

  Offer copy-paste text or a saved local redacted `.txt` file. Use a connected email/Gmail tool to send or draft only after the user explicitly confirms the full draft.

Done means: the issue is filed — or the email is sent, drafted, or handed over as ready-to-copy text — with redacted diagnostics and reproducible steps, after explicit user approval, and the user knows what happens next.

## Related docs

- Human-facing reporting guide: [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md)
- Agent skill (bundled with the plugin): [plugin/skills/agy-byom/SKILL.md](plugin/skills/agy-byom/SKILL.md)
- Architecture & security controls: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) · Cross-platform notes: [docs/CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md) · macOS issues: [docs/TROUBLESHOOTING_MACOS.md](docs/TROUBLESHOOTING_MACOS.md)