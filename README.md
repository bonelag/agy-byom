<p align="right">
  <strong>English</strong> · <a href="README.vi.md">Tiếng Việt</a> · <a href="LLM_GUIDE.md">For LLMs / AI Agents</a>
</p>

<p align="center">
  <img src="docs/images/logo.png" alt="agy-byom logo" width="128" height="128" />
</p>

# agy-byom

[![CI](https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml/badge.svg)](https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/minhdevtry/agy-byom?sort=semver)](https://github.com/minhdevtry/agy-byom/releases/latest)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Stars](https://img.shields.io/github/stars/minhdevtry/agy-byom?style=social)](https://github.com/minhdevtry/agy-byom/stargazers)

A local gateway and Antigravity sidecar plugin by [minhdevtry](https://github.com/minhdevtry) that runs your own API keys, local LLMs (Ollama, LM Studio, vLLM, llama.cpp), and ChatGPT Subscription accounts (Free, Plus, Pro) directly inside the official Google Antigravity App 2.0, IDE, and CLI. Your models appear next to native Gemini and Claude in the picker, in both Orchestrator and Executor settings, and inside `/swarm` — **`agy-byom` never patches Antigravity app files (`Antigravity.app`, `app.asar`, `language_server`)**, everything stays on `127.0.0.1:24180`, and updates land cleanly as an external gateway + plugin without rebuilding the app.

<p align="center">
  <img src="docs/images/byom-studio-usage.jpg" alt="Antigravity model picker with GPT-6-Luna thinking efforts on the left and BYOM Studio Usage tab showing Minimax, Qwen, and two ChatGPT OAuth accounts with live quota bars on the right" width="840" />
  <br />
  <em>Model picker with BYOM thinking efforts (left) and BYOM Studio Usage tab with live per-account ChatGPT quotas (right).</em>
</p>

> [!TIP]
> **Found a bug?** See the [bug reporting guide](docs/BUG_REPORTING.md) — GitHub issue, email (no GitHub account needed), or just ask your AI agent. AI agents: follow [LLM_GUIDE.md](LLM_GUIDE.md) — privacy-first, strictly opt-in, full draft approval before anything is sent.

## Why agy-byom?

| Strength | What it means for you |
|---|---|
| **High update durability** | Zero binary or `app.asar` patching — a clean shell env hook plus an official sidecar plugin survive Antigravity updates without breaking code signatures or auto-updaters. |
| **Low Google ToS risk** | Google OAuth tokens are never read, stored, or extracted — only your own external models are brought *into* the official client. |
| **Broad protocols & auth** | Anthropic Messages (sliding prompt-cache breakpoints), OpenAI Chat Completions, OpenAI Responses API, a multi-account ChatGPT OAuth pool, and Kiro subscription. |
| **Full Orchestrator / Executor + `/swarm`** | Works across both CloudCode and AICode, with protocol-level tool-argument and output-limit hardening so smaller, open-source, and custom subagent models run smoothly. |
| **Lightweight & unified** | A single native binary covers Antigravity App 2.0, IDE, and CLI `agy` consistently. |

## Account safety and Antigravity Terms

Section 6 of [Antigravity's Additional Terms](https://antigravity.google/terms/) bans wrappers that extract Google OAuth tokens or piggyback on Antigravity quota from outside the official client; enforcement is scoped to Antigravity / Gemini CLI / Code Assist, not your wider Google Account. `agy-byom` runs in the opposite direction:

- You stay inside the official App 2.0 / IDE / CLI. `Antigravity.app`, `app.asar`, and `language_server` are never modified, so official updates keep working.
- Google OAuth tokens are never read, stored, or exported; native Gemini and Claude requests pass straight through with your normal session.
- It brings your own models *in* (API keys, local GPUs, ChatGPT accounts), taking load off your Google quota instead of pulling quota out.
- All traffic stays on loopback (`127.0.0.1:24180`); credentials live in a `0600` local file, prompts are never logged to disk, and `agy-byom uninstall` removes every setting it added (one-time `.agy-byom.bak` backups are kept).

## Highlights

- **Any provider protocol:** Anthropic Messages (`/v1/messages`, sliding prompt-cache breakpoints, adaptive thinking, and an unsigned-thinking boundary separating official `api.anthropic.com` / Claude from compatible non-Claude backends), OpenAI Chat Completions (with opt-in `preserveReasoning` replay), OpenAI Responses API, and cacheable leading `developer` system-prompt prefix on GPT-6.2 Codex (`gpt-6.2-astra` / `gpt-6.2-sol`).
- **Multi-account ChatGPT Subscription pool** (Free/Plus/Pro via Codex OAuth or `~/.codex/auth.json` import): Fill-First / Round-Robin rotation with a sticky cache window, automatic 429 cooldown, and live per-account quota bars with reset countdowns.
- **Kiro subscription:** browser sign-in or `kiro-cli` / Kiro IDE session reuse, with live credit usage and reset timers in Studio.
- **Orchestrator + Executor + `/swarm`:** mix BYOM with native models freely; a bounded server-side `ReplayCache` replaces Gemini's `thoughtSignature`, avoiding cross-model `INVALID_THOUGHT_SIGNATURE` 400 errors.
- **Opt-in subagent routing & extended thinking efforts:** route 9 recognized subagent modes (`Research`, `Browser`, `Self`, `Swarm`, `Image generator`, `Run workflow`, `Teamwork`, `Boost`, `Find skills`) to tailored models/efforts with `BySubagent` stats in Studio, use `max`/`ultra` thinking efforts with provider-aware clamping, and list up to 979 catalog placeholder slots.
- **5-tab BYOM Studio** (`Models`, `Usage`, `Connect`, `More`, `Advanced`) styled from Antigravity's own theme tokens with a bilingual `EN` / `VI` language switcher in the header (English default, persisted in `localStorage`) — instant model toggles, per-provider stats, also in a browser at `/studio`.
- **Local LLMs + read-only MCP + verified self-updater:** auto-detect Ollama / LM Studio / vLLM / llama.cpp, real tool-call tests (`Test tools`), strictly read-only MCP telemetry and paginated model discovery (`byom_status`, `byom_stats`, `byom_routes`, `byom_models`; no inference delegation), and SHA-256 verified updates via CLI (`agy-byom update`) or Studio's **Version & updates** card.
- **Model context, compaction & costs:** configure per-model `systemPrompt`, `compactionEffort`, and per-million-token pricing (`inputPerM`, `outputPerM`, `cacheReadPerM`, `cacheCreatePerM`). Compaction stays on your selected primary model with `SkipCache: true` and model/routing effort overrides (preserving `"none"` on official OpenAI Responses, clamping `"none"` → `"low"` on Codex, and disabling thinking on Anthropic/Chat Completions). Context trimming is opt-in (`antigravity.enableContextTrim`, off by default) with automatic fallback to larger models on budget overflow. **Configured Estimated Cost** and **Reference API Equivalent** are separate telemetry estimates, not invoices.
- **Redacted config transfer & unified presets:** export JSON or base64, then import with `merge` or `replace` across unified presets (`agy-byom presets --json`, including Workers AI non-mutating `{accountId}` templates). Credentials, URL query parameters, and local access-control flags are cleared in exports; existing secrets stay bound only to matching providers at the same origin.

## Screenshots

### Per-provider usage and live ChatGPT account quotas (`Usage` tab)

Click any provider to inspect requests, cache hit rate, latency, tokens, and live per-account ChatGPT quotas with reset countdowns.

<p align="center">
  <img src="docs/images/byom-studio-usage-gpt.png" alt="BYOM Studio Usage tab expanded on ChatGPT Subscription showing two connected ChatGPT accounts with 100% and 42% remaining quota bars and reset timers" width="560" />
</p>

### BYOM Studio (`Models` tab)

Native Antigravity theme, instant on/off switches, search, quick probe, and provider grouping.

<p align="center">
  <img src="docs/images/byom-studio-models.png" alt="BYOM Studio Models tab showing Minimax, Qwen, and ChatGPT Subscription models with instant switches, Test, and Configure buttons" width="680" />
</p>

### Custom models in both Orchestrator and Executor settings

Pick any BYOM model (with thinking effort levels) for either slot, right alongside native Gemini and Claude.

<p align="center">
  <img src="docs/images/orchestrator-executor.png" alt="Antigravity Orchestrator Settings with GPT-6-Luna High as Orchestrator and Qwen 4 Max High selected in Executor with thinking effort options" width="760" />
</p>

### Running custom models inside Antigravity Swarm

Use BYOM models such as `byom/gpt-6-luna` inside `/swarm` alongside native Orchestrator workers.

<p align="center">
  <img src="docs/images/swarm-byom.png" alt="Antigravity Swarm panel showing byom/gpt-6-luna coordinator running with gemini-pro-orchestrator-neon workers" width="720" />
</p>

## Install & update

**Linux / macOS:**

```bash
curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | bash
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.ps1 | iex
```

The installer downloads the latest [release binary](https://github.com/minhdevtry/agy-byom/releases/latest), verifies its SHA-256 checksum against `SHA256SUMS.txt` (aborts on mismatch unless `AGY_BYOM_SKIP_CHECKSUM=1`), registers the background user service (`systemd --user` on Linux, `LaunchAgent` on macOS, Startup on Windows), installs the BYOM Studio plugin, and syncs Antigravity App 2.0, IDE, and CLI — without patching `Antigravity.app`, `app.asar`, or `language_server`, so it updates cleanly as an external gateway + plugin without rebuilding the app. On Windows, `get.ps1` stops running `agy-byom` processes and stages locked binaries to `agy-byom.exe.old` before swapping so in-place upgrades succeed cleanly.

> **macOS:** add `~/.local/bin` to `PATH` once: `echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc`. Service, shell hook, or local TLS issues: [docs/TROUBLESHOOTING_MACOS.md](docs/TROUBLESHOOTING_MACOS.md).

**Safe verified self-updater (CLI & Studio):**

- **CLI:** run `agy-byom update` (or `agy-byom update --yes --json` non-interactively) to download the latest release, verify its SHA-256 checksum against `SHA256SUMS.txt`, swap the binary safely (using a `.old` lock-safe swap on Windows), refresh the Studio plugin (`install-plugin`), re-sync Antigravity if active, and restart the background user service automatically.
  - `--check`: check the latest release without installing (equivalent to `agy-byom check-update`)
  - `--yes` (`-y`): skip the interactive confirmation prompt (required with `--json` when applying)
  - `--force`: reinstall even if already on the latest version
  - `--repo owner/repo`: override the GitHub repository (defaults to official `minhdevtry/agy-byom`; prints a security warning because third-party binaries are not signed by the official project)
  - `--json`: emit machine-readable JSON output
- **BYOM Studio (`Advanced` → `Version & updates`):** click **Check now** or **Update now** (with an in-app confirmation dialog, plus optional **Force reinstall (`--force`)** under *Advanced & build info*). Over HTTP/Studio, updates always use the compile-time official repository (`minhdevtry/agy-byom` by default, or `UPDATE_REPO` at build time) and reject repository overrides.
- **Settings & automatic plugin refresh:** configure `update.mode` (`notify` default, or `off`) and `update.checkIntervalHours` (default `6`, range `1–168`) in Studio or `config.json`, or set `AGY_BYOM_NO_UPDATE_CHECK=1` to disable checks globally. Release builds also automatically refresh an already-installed BYOM Studio plugin on `agy-byom serve` startup when versions differ, and `byom_status` carries the cached `update` object (`currentVersion`, `latestVersion`, `updateAvailable`, `releaseUrl`) without blocking startup. You can also re-run the `get.sh` / `get.ps1` one-liner at any time to upgrade.

## Connect a provider

### Using BYOM Studio

1. Open **BYOM Studio** → **Connect** and pick a source:
   - **Add API provider:** choose a preset (`agy-byom presets --json` lists them), enter Base URL + API key, then **Fetch models** and **Test** / **Test tools**. Workers AI also needs its account ID; presets without a default model require one to be added.
   - **Kiro subscription:** click **+ Sign in to Kiro** (Google, GitHub, AWS Builder ID, or IAM Identity Center), reuse an existing `kiro-cli` / Kiro IDE sign-in, or paste a `ksk_…` API key, then **Fetch models**. The card shows the account's plan and live credit use (`163.47 / 1,000 credits · 16.3% used`) with the next reset and **Refresh credits**; the same quota appears in `Usage`.
   - **Detect local:** scan localhost for running Ollama, LM Studio, vLLM, or llama.cpp servers.
   - **ChatGPT Sign-in:** **+ Add account** (or **Import `~/.codex`**) → **Fetch & add models**; add multiple accounts for automatic rotation.
2. **Save & Apply** — restart Antigravity only when the panel says on-disk settings changed. Use **Models** for daily toggles and **Usage** for stats and live quotas.

Prefer a browser tab? The same page is served at `http://127.0.0.1:24180/studio` (loopback only).

### Using the CLI (non-interactive, `--json`)

```bash
agy-byom presets --json                               # current provider preset keys
agy-byom detect-local --add --sync --json            # find & add local runtimes
agy-byom add-provider --preset openrouter --api-key-env OPENROUTER_API_KEY \
  --model anthropic/claude-sonnet-4.5 --sync --json  # secrets via env, not shell history
agy-byom test-tools --provider openrouter --model anthropic/claude-sonnet-4.5 --json
agy-byom chatgpt login && agy-byom chatgpt models --add --sync
agy-byom doctor --json                               # health, sync state, live probes
agy-byom update --check --json                       # check GitHub Releases without installing
agy-byom update --yes --json                         # SHA-256 verified self-update + plugin refresh + restart
agy-byom export-config --format json --out config-export.json
agy-byom import-config --file config-export.json --mode merge --sync
```

Run `agy-byom presets --json` for the full list. It includes Anthropic, OpenAI, OpenRouter, AI/ML API, DeepSeek, Groq, Together, Fireworks, Gemini, Qwen/DashScope, Z.ai, Kimi, Kiro, Ollama, LM Studio, vLLM, llama.cpp, ChatGPT, NVIDIA, Mistral/Codestral, Cerebras, SambaNova, SiliconFlow, Novita, Hugging Face, xAI, MiniMax, OpenCode and Workers AI. Supply `--model` when a preset has no default, and `--account-id` for Workers AI.

## Optional outbound proxy

Set **BYOM Studio → Advanced → Outbound proxy**, or add `proxyUrl` under `server` in `config.json` (for example, `"proxyUrl": "http://proxy.example.net:8080"`). Supported schemes are `http://`, `https://`, `socks5://`, and `socks5h://`. Go treats both SOCKS schemes the same: the proxy resolves the destination hostname.

The setting covers the gateway's shared upstream client and `agy-byom chatgpt` commands. It does not configure separate clients such as the updater, or Antigravity's own network settings. A configured URL takes precedence over `HTTP_PROXY` and `HTTPS_PROXY`; leaving it blank falls back to Go's proxy environment settings. Loopback destinations always connect directly, and `NO_PROXY` can exclude additional destinations (including host-and-port rules and IP ranges).

**Save & Apply** updates the proxy without restarting. After a manual config edit, reload the gateway config or restart it. Proxy passwords are masked in Studio and the config API, but are stored in the local config when supplied. Redacted exports omit the entire proxy setting, and imports preserve the current local value.

## CLI commands

All commands take the `agy-byom` prefix:

| Command | Purpose |
|---|---|
| `serve` | Run the loopback gateway (`127.0.0.1:24180`) |
| `presets [--json]` | List available provider preset keys |
| `settings [--proxy-url url\|--clear-proxy] [--fallback-on-statuses list] [--hide\|--unhide provider/model] [--sync] [--json]` | Show or change the outbound proxy, extra fallback statuses and hidden models (`add-provider --hidden` hides new models) |
| `add-provider` / `detect-local [--add] [--sync]` | Add providers / scan local runtimes non-interactively (`--account-id` for Workers AI; `--reasoning on --efforts low,medium,high --default-effort high` for reasoning models without a preset) |
| `export-config` / `import-config` | Export redacted JSON/base64; import with merge or replace |
| `test-tools --provider <id>` | Verify function calling against Antigravity's tool format |
| `chatgpt <login\|status\|models\|use\|logout>` | Manage ChatGPT OAuth accounts, pool rotation, and models |
| `agy [--model ...]` | Isolated `agy` CLI session routed through the gateway |
| `sync-antigravity [--remove] [--unlock-orchestrator]` | Apply or remove integration across App 2.0, IDE, and CLI |
| `status` / `doctor [--json]` / `check-update` | Live status, upstream probes, and update check |
| `update [--check] [--yes] [--force] [--repo owner/repo] [--json]` | SHA-256 verified self-update, plugin refresh, and service restart |
| `install` / `uninstall [--purge]` / `install-plugin` | Manage the service, integrations, and Studio plugin |
| `mcp` | Strictly read-only stdio MCP server (`byom_status`, `byom_stats`, `byom_routes`, `byom_models`) |

## Optional BYOM Orchestrator support

Some Antigravity account tiers lack a native Orchestrator model entry. This **off-by-default** setting adds a BYOM-backed `gemini-pro-orchestrator` entry so Orchestrator and `/swarm` workflows can run on your configured models. Enable it (pick one):

- **BYOM Studio** → *Advanced* → **Unlock Orchestrator mode (free tiers)** → *Save & Apply*, then restart Antigravity.
- **CLI:** `agy-byom sync-antigravity --unlock-orchestrator` (`=false` disables; also on `agy-byom install`).
- **Config:** `antigravity.unlockOrchestrator: true` in the config vault (`~/.config/agy-byom/config.json` on Linux, `~/Library/Application Support/agy-byom/config.json` on macOS).

When enabled, BYOM models lead the Orchestrator/Executor role lists — both slots default to your models with no manual pinning — and the **Orchestrator** row and *Orchestrator Settings* appear; native models stay selectable. Inference routes to your configured provider: no Google OAuth tokens are read, and no Google model quota is consumed.

## Architecture

```mermaid
flowchart LR
    A["Antigravity App 2.0 / IDE / CLI"] -->|"Gemini wire"| B["agy-byom (127.0.0.1:24180)"]
    A -->|"CloudCode / AICode"| C["Catalog + Orchestrator & Executor Roles"]
    B --> D["Guardrails + Smart Router"]
    D --> E["Protocol Translator + ReplayCache\n(Anthropic / OpenAI Chat / Responses)"]
    E -->|"HTTPS + SSRF guard"| F["Your API Keys / Local LLMs / ChatGPT Pool"]
    C -.->|"Direct OAuth passthrough"| G["Native Google / Claude / GPT"]
    B --> H["BYOM Studio (Models · Usage · Connect · More · Advanced) + MCP"]
```

Technical details, security controls, and protocol invariants: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md).

## Build from source & contributing

Requires Go 1.26+.

```bash
git clone https://github.com/minhdevtry/agy-byom.git && cd agy-byom

make sync-plugin        # compile Studio src/ -> ui.html and mirror plugin/ into internal/plugin/dist/ (excludes src/)
make check              # gofmt, Studio i18n check, plugin diff, go vet, JS + shell syntax
make install-local      # build and install to ~/.local/bin/agy-byom (override UPDATE_REPO=owner/repo if needed)
agy-byom install-plugin --source ./plugin   # install the BYOM Studio plugin for your local build
make cross              # cross-compile release binaries + SHA256SUMS.txt into dist/
```

`make install-local` and `make cross` run `make sync-plugin` for you. After upgrading the binary, re-run `agy-byom install` (or `agy-byom sync-antigravity`) to regenerate the shell hook from the new code.

**Pull requests are welcome** — provider presets, protocol fixes, diagnostics, and UI improvements:

1. Fork the repository and branch from `main`.
2. Run `make sync-plugin && make check && go test -race -count=1 ./...` before opening the pull request.
3. Keep pull requests focused and include tests for protocol, auth, or sync changes.

For bug reports (GitHub, email, or via your AI agent), see [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md) and [LLM_GUIDE.md](LLM_GUIDE.md).

## Contributors

Thanks to everyone who contributed code, diagnostics, and bug reports:

- [MinhBienK2](https://github.com/MinhBienK2) — opt-in Orchestrator/Executor support ([PR #1](https://github.com/minhdevtry/agy-byom/pull/1))
- [Talya1412](https://github.com/Talya1412) — `antigravity.extraOrchestrators` ([PR #3](https://github.com/minhdevtry/agy-byom/pull/3)), extended `max`/`ultra` thinking efforts & 979-slot catalog support ([PR #13](https://github.com/minhdevtry/agy-byom/pull/13)), opt-in per-subagent mode routing & Studio controls ([PR #14](https://github.com/minhdevtry/agy-byom/pull/14)), expanded presets, paginated discovery, redacted transfer, pricing/context controls, `byom_models`, & Windows hardening ([PR #18](https://github.com/minhdevtry/agy-byom/pull/18)), verified self-updater, plugin rollback/priority, `Store.Reload`, partial pricing, & bilingual EN/VI Studio ([PR #27](https://github.com/minhdevtry/agy-byom/pull/27)), in-app confirm dialogs for BYOM Studio ([PR #28](https://github.com/minhdevtry/agy-byom/pull/28)), and OpenCode Go session headers & cross-OS CI fixes ([PR #32](https://github.com/minhdevtry/agy-byom/pull/32))
- [lorianlee98-spec](https://github.com/lorianlee98-spec) — cacheable GPT-6.2 Codex `developer` system-prompt prefix ([PR #17](https://github.com/minhdevtry/agy-byom/pull/17)) and real per-model BYOM context windows in Antigravity ([PR #40](https://github.com/minhdevtry/agy-byom/pull/40))
- [monkira99](https://github.com/monkira99) — Kiro subscription provider, sign-in, credits, and browser `/studio` ([PR #6](https://github.com/minhdevtry/agy-byom/pull/6))
- [HuyVibeCode](https://github.com/HuyVibeCode) — CloudCode upstream catalog pinning diagnosis ([Issue #4](https://github.com/minhdevtry/agy-byom/issues/4))
- [DoNguyenHoangNhan](https://github.com/DoNguyenHoangNhan) — native Gemini routing, Google AI Studio preset, and picker diagnostics ([Issue #5](https://github.com/minhdevtry/agy-byom/issues/5))
- [Svarkovsky](https://github.com/Svarkovsky) — `voice-rap` gRPC TLS diagnostics and test matrix ([Issue #7](https://github.com/minhdevtry/agy-byom/issues/7))
- [dangtai111325](https://github.com/dangtai111325) — DeepSeek Executor Anthropic Messages HTTP 400 diagnosis ([Issue #15](https://github.com/minhdevtry/agy-byom/issues/15))
- [alcantaraw](https://github.com/alcantaraw) — opt-in OpenAI-compatible `reasoning_content` Preserve Thinking proposal ([Issue #16](https://github.com/minhdevtry/agy-byom/issues/16)), and hidden models, configurable fallback statuses & fallback-storm guards ([PR #37](https://github.com/minhdevtry/agy-byom/pull/37))
- [Bascter-Main](https://github.com/Bascter-Main) — configurable outbound proxy `server.proxyUrl` ([PR #30](https://github.com/minhdevtry/agy-byom/pull/30))
- [Dev-priyaa](https://github.com/Dev-priyaa) — Windows PowerShell 5.1 `get.ps1` and CRLF launcher fixes ([PR #35](https://github.com/minhdevtry/agy-byom/pull/35))
- [Lookoff-AIMLAPI](https://github.com/Lookoff-AIMLAPI) — AI/ML API provider preset ([PR #33](https://github.com/minhdevtry/agy-byom/pull/33))
- [ThucVan](https://github.com/ThucVan) — CloudCode `429` fallback to the secondary host ([PR #39](https://github.com/minhdevtry/agy-byom/pull/39))
- [GoodlPlus](https://github.com/GoodlPlus) — Gemini tool-call signatures over Chat Completions ([PR #41](https://github.com/minhdevtry/agy-byom/pull/41))
- [G0-0000](https://github.com/G0-0000) — `add-provider` reasoning/effort flags ([PR #43](https://github.com/minhdevtry/agy-byom/pull/43))
- [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN) — `HTTP_PROXY` upstream transport proposal and regression test ([PR #38](https://github.com/minhdevtry/agy-byom/pull/38))
- [khoalx18](https://github.com/khoalx18) — OpenCode Go `MissingSessionID` diagnosis ([Issue #31](https://github.com/minhdevtry/agy-byom/issues/31))
- [NVUAcademy](https://github.com/NVUAcademy) — Windows PowerShell 5.1 installer diagnosis ([Issue #34](https://github.com/minhdevtry/agy-byom/issues/34))

## Author, contact & license

- **Author & maintainer:** [minhdevtry](https://github.com/minhdevtry) (`https://github.com/minhdevtry`) · Facebook: [facebook.com/minhdevtry](https://facebook.com/minhdevtry)
- **Bug reports without GitHub:** email `minhdevtry+bug@gmail.com` — see [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md)
- **Distribution:** prebuilt Linux, macOS, and Windows binaries on [GitHub Releases](https://github.com/minhdevtry/agy-byom/releases) with `SHA256SUMS.txt`; free to use, modify, package, and redistribute under the MIT License (retain the original copyright notice and license file).
- **License:** [MIT](LICENSE)