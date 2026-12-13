# Changelog

All notable changes to **agy-byom** are documented here. Format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[SemVer](https://semver.org/).

## [Unreleased]

## [1.5.3] - 2026-12-12

### Added
- **Real context windows for BYOM models in Antigravity** ([PR #40](https://github.com/minhdevtry/agy-byom/pull/40) by [lorianlee98-spec](https://github.com/lorianlee98-spec)): each BYOM catalog entry now carries a `CASCADE_USE_EXPERIMENT_CHECKPOINTER` experiment whose `max_token_limit` matches the model's `contextWindow`, cloned from the live native template when one exists. Antigravity no longer caps BYOM conversations at its 256K default; verified live with a 1M-context model past 370K prompt tokens.
- **Configurable outbound proxy** ([PR #30](https://github.com/minhdevtry/agy-byom/pull/30) by [Bascter-Main](https://github.com/Bascter-Main)): `server.proxyUrl` (`http`, `https`, `socks5`, `socks5h`) for upstream requests, with loopback bypass, `NO_PROXY`, `HTTP_PROXY`/`HTTPS_PROXY` fallback when unset, masked credentials, hot reload and a Studio field. Regression test for the environment fallback co-authored with [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN) ([PR #38](https://github.com/minhdevtry/agy-byom/pull/38)).
- **Hidden models and configurable fallback statuses** ([PR #37](https://github.com/minhdevtry/agy-byom/pull/37) by [alcantaraw](https://github.com/alcantaraw), [#36](https://github.com/minhdevtry/agy-byom/issues/36)): `ModelConfig.hidden` keeps a model routable (fallback order, tier map, subagent routes) while omitting it from the Antigravity catalog; `routing.fallbackOnStatuses` extends the default `408`/`429` fallback triggers with `4xx`/`5xx`/exact codes/`any`. BYOM Studio shows a `Hidden` badge and toggle.
- **AI/ML API provider preset** ([PR #33](https://github.com/minhdevtry/agy-byom/pull/33) by [Lookoff-AIMLAPI](https://github.com/Lookoff-AIMLAPI)): `aimlapi` (`https://api.aimlapi.com/v1`) in the CLI, Studio and docs. OpenAI stays the first option in Studio.
- **Reasoning flags for `add-provider`** ([PR #43](https://github.com/minhdevtry/agy-byom/pull/43) by [G0-0000](https://github.com/G0-0000)): `--reasoning auto|on|off`, `--efforts`, `--default-effort` and `--thinking-mode` for reasoning models on custom endpoints, with validation that keeps the default effort on the effort ladder.
- **`agy-byom settings`**: CLI parity for the Studio-only settings: `--proxy-url`/`--clear-proxy`, `--fallback-on-statuses`/`--clear-fallback-on-statuses`, repeatable `--hide`/`--unhide provider/model`, plus `add-provider --hidden`.
- **Project logo** in the README, the BYOM Studio header and Antigravity's Customizations → Plugins list (`plugin.json` `logo`).

### Fixed
- **OpenCode Go session headers** ([PR #32](https://github.com/minhdevtry/agy-byom/pull/32) by [Talya1412](https://github.com/Talya1412), [#31](https://github.com/minhdevtry/agy-byom/issues/31)): send separate OpenCode Go session IDs for conversations and Studio probes, keep them stable across chat retries, and do not forward them outside OpenCode Go. The same PR fixed the CI plugin-sync comparison and made updater tests portable across macOS and Windows.
- **Windows PowerShell 5.1 installer** ([PR #35](https://github.com/minhdevtry/agy-byom/pull/35) by [Dev-priyaa](https://github.com/Dev-priyaa), [#34](https://github.com/minhdevtry/agy-byom/issues/34)): `get.ps1` decodes `SHA256SUMS.txt` returned as `byte[]`, strips a UTF-8 BOM and splits on `\r?\n`; `launch-antigravity.cmd` is written as pure ASCII with CRLF line endings.
- **CloudCode 429 fallback** ([PR #39](https://github.com/minhdevtry/agy-byom/pull/39) by [ThucVan](https://github.com/ThucVan)): a `429` from the daily CloudCode host now falls back to the production host, like auth, not-found and `5xx` responses.
- **Gemini tool-call signatures over Chat Completions** ([PR #41](https://github.com/minhdevtry/agy-byom/pull/41) by [GoodlPlus](https://github.com/GoodlPlus)): Gemini behind any OpenAI-compatible gateway gets its own `extra_content.google.thought_signature` back on the next turn (recognized by model name or learned per endpoint), Google's own endpoint keeps the skip-validation sentinel for unsigned calls, and an unknown `extra_content` shape no longer breaks tool-call decoding.
- **Fallback storms and error hygiene** ([PR #37](https://github.com/minhdevtry/agy-byom/pull/37) by [alcantaraw](https://github.com/alcantaraw) + follow-up hardening): canceled clients and payload-level rejections no longer walk the whole fallback chain; upstream errors are classified and stored as normalized labels in `metrics.json`/`errors.jsonl` instead of raw upstream text; client cancellation consistently reports `499` on OpenAI, Responses, Kiro and pre-canceled requests; `import-config --mode merge` keeps `fallbackOnStatuses`; telemetry recording is nil-safe.
- **Kiro honors `server.proxyUrl`**: Kiro sign-in, token refresh and usage calls now use the gateway's outbound transport instead of a private client that only saw `HTTP_PROXY`.
- **Protocol sibling parity**: Anthropic and Responses translators synthesize deterministic IDs for empty upstream tool-call IDs and demote duplicate tool results the same way the OpenAI translator does.

### Contributors
Thanks to [Bascter-Main](https://github.com/Bascter-Main), [Talya1412](https://github.com/Talya1412), [Dev-priyaa](https://github.com/Dev-priyaa), [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN), [Lookoff-AIMLAPI](https://github.com/Lookoff-AIMLAPI), [alcantaraw](https://github.com/alcantaraw), [ThucVan](https://github.com/ThucVan), [lorianlee98-spec](https://github.com/lorianlee98-spec), [GoodlPlus](https://github.com/GoodlPlus) and [G0-0000](https://github.com/G0-0000).

## [1.5.2] - 2026-12-09

### Added
- **In-app confirm modal for BYOM Studio** ([PR #28](https://github.com/minhdevtry/agy-byom/pull/28) by [Talya1412](https://github.com/Talya1412) + follow-up hardening): Replaced webview-blocked `window.confirm` across model/provider/account deletes, redacted config import, and update apply with accessible `#confirm-backdrop` (`confirmAction`), `isConfirmOpen()` poll guards, target ID re-lookup after confirmation, `inert`/focus-trap accessibility, and `pointerdown` backdrop drag protection.
- **Safe verified self-updater & release plugin auto-sync** (contributed via [PR #27](https://github.com/minhdevtry/agy-byom/pull/27) by [Talya1412](https://github.com/Talya1412), hardened for Mức 1 security & Windows):
  - Added `agy-byom update` (`--check`, `--yes`/`-y`, `--force`, `--repo owner/repo` with custom-repo security warning, `--json`), compile-time official repo default (`minhdevtry/agy-byom` via `UPDATE_REPO`), fail-closed `SHA256SUMS.txt` single-pass streaming verification, detached `_finish-update` helper (`install-plugin --if-installed`, `sync-antigravity` with `--config` forwarding, and `antigravity.RestartService()`), and release startup plugin auto-sync (`syncInstalledPluginOnStartup`).
  - Added loopback admin endpoints `GET /api/v1/update/status` and `POST /api/v1/update/apply` (rejecting HTTP `repository`/`repo` overrides with 400 and concurrent applies with 409; flushing 200 OK before Unix restart and reporting accurate `restartScheduled`), `update.mode: notify | off` + `checkIntervalHours`, and the compact `Version & updates` card in BYOM Studio.
- **Modular bilingual BYOM Studio (EN/VI, English default)** (contributed via [PR #27](https://github.com/minhdevtry/agy-byom/pull/27) by [Talya1412](https://github.com/Talya1412), refactored into semantic source files):
  - Extracted `plugin/sidecars/byom_studio/src/{en.json,vi.json,ui.tmpl.html}` compiled via zero-dependency `scripts/build_studio.mjs` (`616` verified semantic keys, excluding `src/` from `internal/plugin/dist/` and installed plugins), header `EN | VI` switcher, natural Vietnamese aligned with `README.vi.md`, and offline/online re-rendering while preserving `(Codex OAuth works on Free plans)`.

### Fixed
- **PR #27 salvaged fixes & Windows upgrade hardening** ([PR #27](https://github.com/minhdevtry/agy-byom/pull/27)):
  - Prioritized embedded plugin assets on `release` builds (`cliBuildOrigin != "release"`), rolled back partial `syncPluginFiles` failures cleanly, skipped `sidecars/byom_studio/src` on source installs, serialized `Store.Reload()` under `writeMu` notifying `OnChange` listeners, rejected empty comma-only `--model ","`, and added partial pricing tests plus Studio `parseModelPricing` validation blocking saves to the `Connect` tab.
  - Handled locked running `.exe` and consecutive `.old.<timestamp>` backups in `swap_windows.go` and `get.ps1`, added `CleanupStaleUpdateFiles` and symlink target resolution, and explicitly documented that `agy-byom` never patches Antigravity app files (`Antigravity.app`, `app.asar`, `language_server`).

## [1.5.1] - 2026-12-08

### Added
- **GPT-6.2 Codex cacheable system-prompt prefix** (PR #17 + `#20`): Placed Antigravity system instructions in the leading cacheable `developer` message for `gpt-6.2-astra` and `gpt-6.2-sol`, composed with per-model `systemPrompt`, while retaining the required top-level `instructions`.
- **Expanded provider onboarding, redacted transfer, pricing & read-only MCP models** (PR #18 + `#24`, `#25`):
  - Unified provider presets (`agy-byom presets --json` / `/api/v1/presets`, including Cloudflare Workers AI with non-mutating `{accountId}` URL templates), bounded same-origin paginated model discovery with restored Google AI Studio Gemini defaults and OpenRouter pricing extraction, and lock-safe Windows plugin/settings refresh (`readFileRetry` + symlink-safe `installPluginFrom`).
  - Added redacted configuration export/import (`export-config` / `import-config` and BYOM Studio Transfer card) with Same-Origin Credential Binding, per-model `pricing` (`inputPerM`, `outputPerM`, `cacheReadPerM`, `cacheCreatePerM`) for Configured Estimated Cost, and the strictly read-only paginated MCP tool `byom_models`.
- **Opt-in OpenAI-compatible `preserveReasoning`** (Issue #16 / `#22`): Added per-model `preserveReasoning` (default `false`; Studio `.m-preserve-reasoning` toggle) to forward multi-turn `reasoning_content` (with `ReplayCache` fallback) on both plain assistant and tool-call turns without breaking strict OpenAI/Azure endpoints.
- **Opt-in context trimming & compaction effort control** (`#23`): Added `antigravity.enableContextTrim` (default `false`) with lazy shallow-copy trimming, automatic fallback to larger-context models on `ErrContextBudgetExceeded`, and `compactionEffort` overrides (preserving `"none"` on official OpenAI Responses and clamping `"none"` → `"low"` on Codex).

### Fixed
- **Non-Claude Anthropic Messages unsigned thinking boundary** (Issue #15 / `#21`, ADR `0002`): Added `OfficialAnthropic` protocol separation so compatible non-Claude backends (such as DeepSeek) retain unsigned thinking blocks and backfill missing thinking blocks before `tool_use` after `applyThinkingConfig`, fixing HTTP 400 errors; fixed streaming `content_block_start` signature accumulation and `content_block_stop` cleanup.
- **Selective PR #18 hardening & safety exclusions** (`#23`–`#26`):
  - Decoupled `/compact` requests from Background Utility Guard so compaction stays on the user's primary model with `SkipCache: true`; aligned media degradation/placeholder parity across all four translators; clamped telemetry cost `+Inf` overflow instead of resetting totals to zero; hardened CLI `--out` symlink/OS-case checks and `add-provider --json` error parity; and restored BYOM Studio quick-add `reasoning: true` for Anthropic Messages and OpenAI Responses.
  - Intentionally excluded from PR #18 per ADRs `0001`/`0002`: active `byom_delegate` MCP tool (MCP stays strictly read-only), unverified `NativeCheckpointer` / `CASCADE_USE_EXPERIMENT_CHECKPOINTER` / `compactionThresholdPercent`, text `<DSML|invoke>` parser, and `GeminiContent.UnmarshalJSON` double-unmarshal.

## [1.5.0] - 2026-12-07

### Added
- **Opt-in per-subagent mode routing & BYOM Studio controls** (PR #14 + follow-up hardening):
  - Added `routing.subagentRoutingEnabled` and `routing.subagentRoutes` for 9 recognized subagent modes (`research`, `browser`, `self`, `swarm`, `image-generator`, `run-workflow`, `teamwork`, `boost`, `find-skills`), leaving native Google OAuth / CloudCode passthrough untouched.
  - Added the **Subagent modes** card in BYOM Studio (`More → Routing`) with draft-safe editing, **Auto-assign suggestions**, **Reset overrides**, capability warnings, and live `BySubagent` stats + `Mode:` badges in Activity and MCP (`byom_routes`, `byom_stats`).
  - Added `ui.html` mtime hot-reloading in the Studio sidecar bridge (`main.mjs`).
- **Extended `max` / `ultra` thinking efforts & 979-slot catalog support** (PR #13 + follow-up hardening):
  - Added `"max"` and `"ultra"` thinking effort levels across protocol translators and subagent routing (`config.IsSubagentEffortSupported` and Studio dropdown), with provider-aware clamping for ChatGPT Codex (`codexSupportedEfforts`), official OpenAI Responses (`officialOpenAIResponsesEfforts`), Anthropic adaptive, and Kiro context-headroom protection.
  - Expanded ordinary BYOM catalog capacity from 32 to 979 placeholder slots (`MODEL_PLACEHOLDER_M334..M399` and `MODEL_PLACEHOLDER_M738..M1650`, filling `M334..M365` first) with shared catalog/role key planning, duplicate-ID disambiguation, and `router.ModelIndex` reuse across request handling.

### Fixed
- **Unified `UnlockOrchestrator` catalog pipeline:** Merged the legacy `UnlockOrchestrator` branch into the main catalog pipeline so unlocked tiers also receive expanded slots, `max`/`ultra` efforts, and collision-safe key planning while keeping `gemini-pro-orchestrator` injection and BYOM-first role ordering.
- **Protocol & Kiro sibling parity:** Restored official `api.openai.com` Responses clamping on direct requests, clamped `"ultra"` safely on `anthropic-adaptive` with empty `Efforts`, aligned `"off"` handling across all four dialects, unified Kiro `"minimal"`/`"low"`/`Model.Reasoning: false` behavior through `GeminiToAnthropic` with a 1,024-token output headroom reserve and single-translation 403 retries, and prevented flat reasoning models with unrecognized `DefaultLevel` from disappearing from the picker.
- **Subagent signal, cache & telemetry hardening:** Tightened `detectSubagentMode` against turn-1 user-text hijacking, main `"you are antigravity"` prompts, and generic `send_message` MCP tools; removed duplicate `ExtractRequestSignals` execution on ordinary OpenAI Responses requests; prevented parent `@effort` from leaking onto model-only subagent overrides; gated `:subagent:<mode>` prompt cache key partitioning on `SubagentRoutingActive()`; excluded `background-guard` hits from `BySubagent` aggregates; and unified 4-dialect wire-effort telemetry.

## [1.4.4] - 2026-12-07

### Fixed
- **Outgoing tool-call normalization across all dialects.** Anthropic
  Messages, OpenAI Chat Completions, OpenAI Responses (before replay-cache
  storage), and Kiro responses now pass through a shared normalization step:
  - Misplaced `ArtifactMetadata` on non-artifact workspace file writes/edits
    (`write_file`, `edit_file`, and related file tools) is stripped so the
    native client does not misclassify ordinary workspace writes as artifact
    writes; genuine artifact writes keep their metadata untouched, and
    ambiguous cases fail closed.
  - JSON-stringified object tool arguments are auto-parsed via schema-aware
    coercion (object-typed parameters, including unions, plus the untyped
    `call_mcp_tool.Arguments` bridge). Explicit string parameters, arrays,
    primitives, and malformed JSON are never touched.
- **Shared `maxOutputTokens` clamping.** A single resolver now caps the
  outgoing output limit at the target model's `MaxTokens` and the remaining
  `ContextWindow` headroom across Anthropic, OpenAI Chat, and OpenAI
  Responses. Oversized parent-requested output limits no longer overflow
  smaller custom subagent/executor models, and Anthropic thinking budgets
  stay valid against the clamped limit.

### Changed
- **Streamlined documentation.** `README.md` and `README.vi.md` gained a
  scannable "Why agy-byom?" architecture/safety highlight table; bug-report
  guidance moved into a dedicated `docs/BUG_REPORTING.md`, and a
  privacy-first `LLM_GUIDE.md` was added for AI assistants.

## [1.4.3] - 2026-12-07

### Added
- **Self-reported build origin metadata.** `agy-byom doctor` and
  `doctor --json` now include a `build` block with `origin` (`release` vs
  `source`), `os`, `arch`, `vcsRevision`, and `vcsModified`. GitHub Release
  binaries are stamped with `BUILD_ORIGIN=release` at build time; locally
  built binaries report `source` with the VCS revision and dirty-tree state,
  so bug reports can distinguish published releases from self-built copies.

### Changed
- **Upgraded agent bug-reporting playbook** (`plugin/skills/agy-byom/SKILL.md`),
  the GitHub bug report template, and the READMEs. The playbook now filters
  out non-plugin issues (API quota/billing, bad API keys, upstream outages,
  offline network), investigates release vs self-built install origin plus
  redacted `git diff` reason analysis for local modifications, asks the user
  for details and explicit approval before sending anything, files issues via
  `gh issue create` when available, and otherwise packages a structured email
  to `minhdevtry+bug@gmail.com` (naming the repo `agy-byom`) so non-developer
  and no-git users can still report bugs.

## [1.4.2] - 2026-12-07

### Added
- **macOS `get.sh` checksum fallback.** `sha256sum` is not present on stock
  macOS, so the installer now falls back to `shasum -a 256`. Covered by
  `tests/get_checksum_test.sh`, which runs on both the Ubuntu and macOS CI
  runners (stock-macOS tools, GNU Linux, tampered payload, and "no hasher at
  all" fail-closed cases).
- **Verified macOS LaunchAgent uninstall.** `launchctl unload`/`bootout` is
  only treated as "the agent is gone" for exit code `113` or the
  "Could not find service" wording; a domain, permission, or SSH-session
  error keeps the plist in place and returns an actionable message instead
  of silently deleting a still-loaded agent.
- **Atomic plist writes.** The LaunchAgent plist and the shell env-hook
  files are written to a temp file and renamed into place, so a crash
  mid-write can never leave a truncated plist behind.
- **Read-only macOS diagnostics.** `doctor` now reports LaunchAgent state
  (including "job is loaded but its plist file is missing") and the
  Keychain trust-store gap without writing anything or prompting for
  credentials.
- **Fail-open GitHub release update notifications.** The gateway checks the
  latest GitHub release in the background and surfaces it in the Studio
  banner, the MCP `byom_status` payload, `agy-byom status`, and the new
  standalone `agy-byom check-update` command. Every check is fail-open: a
  network, rate-limit, or parse error never blocks or delays the gateway.
  Set `AGY_BYOM_NO_UPDATE_CHECK=1` to disable it entirely.
- **macOS troubleshooting guide** (`docs/TROUBLESHOOTING_MACOS.md`) and a
  refreshed cross-platform guide.
- **GitHub bug report template** and agent guidance for filing issues.

### Changed
- **`ReadTimeout` is now `0` on the gateway HTTP server.** A whole-request
  deadline would cut off large proxied uploads; only the header read is
  still bounded.
- **Local guardrail `429` responses are now unambiguous.** The error message
  is prefixed with `[agy-byom local guardrail]` and carries a `Retry-After`
  header, so a locally throttled request is easy to tell apart from an
  upstream Google/quota `429`.
- **Streamlined READMEs** (English and Vietnamese) and refreshed
  architecture docs.

### Fixed
- **CI now passes on Windows.** The repository had no `.gitattributes`, and
  Git for Windows checks out with `core.autocrlf=true`, which turned the
  stored LF line endings into CRLF and made `gofmt -l .` report every Go
  file as unformatted. Adding `* text=auto eol=lf` normalizes the working
  tree on all platforms (binary assets are auto-detected and left untouched).
  The CI test matrix also no longer cancels the remaining operating systems
  when one fails.

## [1.4.1] - 2026-12-07

### Added
- **Antigravity IDE 2.9+ hub routed through the gateway** (PR #9). The new
  unified hub settings are synced to the gateway and reported by
  `sync-antigravity`.
- **`POST /api/v1/reload`** lets the CLI tell a running daemon to reload its
  config; `add-provider`, `detect-local --add` and `chatgpt models --add`
  notify the gateway automatically (offline is a no-op).
- **`make check` gate** (format, plugin-dist sync, vet, node/bash syntax)
  enforced locally and in CI.

### Changed
- **Leaner MCP tools.** `byom_status`/`byom_stats`/`byom_routes` payloads
  trimmed to what the model needs.
- **BYOM Studio polish**: request timeouts, Kiro model-ID handling, and
  model selections preserved across provider test/discovery refreshes.

### Security
- **Browser request guard on every credential-spending route.** The
  wire-proxy routes (`/v1beta/`, `/v1/`, `/models`) and the CloudCode /
  AICode / gRPC passthrough had no browser checks, so any website could make
  the gateway spend the user's stored provider keys or Google quota with a
  CORS-simple `POST`. Requests that carry `Origin` or `Sec-Fetch-Site` must
  now target a loopback `Host` and be same-origin (or come from a
  `vscode-file` / `vscode-webview` origin); everything else gets `403`.
  Non-browser clients (IDE, CLI, plugin sidecar) send neither header and are
  unaffected.
- **Admin API no longer trusts other localhost origins.** `protectAdminAPI`
  accepted and echoed any `http://localhost:<port>` origin, allowed
  `Sec-Fetch-Site: same-site`, and skipped the JSON check when
  `Content-Type` was missing, so a page from another local dev server could
  call `/api/v1/providers/test` and exfiltrate a saved key. CORS is now
  echoed only for the gateway's own origin, and bodied
  `POST`/`PUT`/`PATCH`/`DELETE` requests must send `application/json`.
- DNS-rebinding pages (attacker hostname resolving to 127.0.0.1) are
  rejected on all guarded routes.

### Fixed
- **Forced token refresh after an upstream 401 was skipped** while the
  provider's `earliest_refresh_at` was in the future, so the gateway retried
  with the rejected token and benched a healthy ChatGPT account. A forced
  refresh now ignores that gate; scheduled refreshes keep honouring it.
- **A token refresh no longer reverts account edits.** Disabling or
  reordering a ChatGPT account in BYOM Studio while its token was refreshing
  was silently undone. The refresh now writes back only the fields it owns.
- **CLI and gateway no longer lose ChatGPT account updates.** Both processes
  rewrote `chatgpt-accounts.json` with only an in-process mutex, which could
  drop a newly added account or a rotated refresh token and force a re-login.
  Every read-modify-write now holds a cross-process file lock (moved to the
  shared `internal/filelock` package), and each account's refresh-token
  exchange holds a per-account lock, so a refresh token is spent once and one
  slow account never blocks the others.
- **Kiro token save failures are reported.** `saveKiro` dropped write errors,
  so a refreshed Kiro token could go unsaved and the next start reused a
  rotated refresh token. The token is still served, and the failure is now
  logged and shown with the Kiro sign-in state.
- **Open circuit breakers now apply to fallbacks.** A provider whose breaker
  had tripped still received every fallback attempt, so a failing upstream
  kept getting hammered. Fallback targets with an open breaker are now
  skipped (the primary is still always tried), and the skip is noted in the
  request's route reason.
- **An empty or garbage OpenAI-Responses stream is an error, not a success.**
  An empty body, keepalive-only, `[DONE]`-only or unparseable stream used to
  finish as a clean `STOP` with no content, so the gateway recorded success,
  the breaker never tripped and no fallback ran. It now fails like the
  OpenAI-compatible path, and because the stream response is only committed
  once the first chunk arrives, the request falls back to the next provider.
- **Empty Anthropic SSE streams fail the same way.** A stream with zero
  valid events is an error instead of a fake `STOP`, matching the
  OpenAI-compatible paths.
- **Anthropic `video/*` inline data no longer breaks Gemini upstreams.**
  Video parts sent through the Anthropic-to-Gemini translation degrade to a
  text note instead of an unsupported part.
- **Model IDs containing a literal `@` are matched before effort parsing**,
  an explicit effort suffix survives fallback to another provider, and
  ChatGPT OAuth pool-cooldown `429`s no longer trip the account's circuit
  breaker.
- **Duplicate BYOM catalog IDs are disambiguated** as `provider/id` (with a
  warning), provider/model refs win over bare-ID collisions, and exhausting
  the 32-slot placeholder cap warns once instead of silently dropping models.
- **CLI UX**: `status --json`, `test-tools --json` (JSON error object and
  exit 1 on failure/offline), `chatgpt --help` and flags after positional
  args, `agy --help` without a running gateway, `doctor` reports plugin
  version and dangling routing refs and exits non-zero on failure, and
  `serve` waits for the telemetry flush on shutdown. `install` refreshes an
  already-installed plugin.
- **Headless ChatGPT sign-in works** when no browser can be opened (the URL
  is surfaced and sign-in continues), and Kiro sign-in gained usage support
  for kiro-cli/IDE credentials plus callback hardening (loopback-only,
  `ReadHeaderTimeout`, no-store, race-free cancel/expire).
- **IPv6 loopback listen (`::1`) works** via `net.JoinHostPort`, and the
  Fish shell env hook is fixed.

## [1.4.0] - 2026-12-04

### Added
- **Kiro subscription provider** (`api: "kiro"`): ported from magpie's
  CodeWhisperer integration. Reuses the sign-in already held by `kiro-cli`
  (SQLite `auth_kv`, read/written through the system `sqlite3`) or the Kiro
  IDE (`~/.aws/sso/cache/kiro-auth-token.json`), with social, IAM Identity
  Center and external-IdP refresh, Builder ID profiles, or a `ksk_…` API key.
  Models are fetched from Kiro's `List-Available-Models`, requests are sent
  to `generateAssistantResponse`, and the AWS event stream (text, thinking,
  tool calls, usage) is translated back to Gemini. Available as the **Kiro**
  preset in BYOM Studio and `add-provider --preset kiro`.
- **Browser-served BYOM Studio**: `http://127.0.0.1:24180/studio` serves the
  same UI outside Antigravity, with `/api/*` mapped onto the gateway's
  `/api/v1/*` so every panel (providers, Kiro sign-in, usage, routing) works
  in an ordinary browser. The Antigravity sidecar panel is unchanged.
- **Kiro browser sign-in** (**Connect → Kiro Sign-in**): Google, GitHub, AWS
  Builder ID, and IAM Identity Center through Kiro's own sign-in page, with a
  loopback callback, PKCE, and an AWS client registered per sign-in. The
  account is stored under the gateway's data directory and used ahead of
  `kiro-cli`/IDE credentials; Sign out removes it.
- **Kiro account credits**: once signed in, the **Kiro Sign-in** card shows the
  account's email, plan, sign-in method (IAM Identity Center, AWS Builder ID,
  Google, GitHub…), live credit use with a progress bar, and the next reset,
  with a **Refresh credits** button. The same quota appears in the **Usage**
  tab under the Kiro provider (and as a summary pill), backed by
  `GET/POST /api/v1/kiro/usage` (`Get-Usage-Limits`, cached for a minute).
- **`antigravity.extraOrchestrators` config option** ([PR #3](https://github.com/minhdevtry/agy-byom/pull/3)):
  opt-in list to append native model IDs into Antigravity's
  `orchestrator-model-roles` orchestrators allowlist.

### Fixed
- **Kiro cache is shown as unknown, not 0%**: Kiro caches repeated prompts but
  sends no token counts; Usage now shows `n/a` for Kiro instead of a misleading
  `0%`.
- **CloudCode daily upstream pinning** ([Issue #4](https://github.com/minhdevtry/agy-byom/issues/4)):
  keep `daily-cloudcode-pa.googleapis.com` primary across requests so a single
  fallback to `cloudcode-pa.googleapis.com` never pins the model catalog to
  legacy models.
- **Sync cleanup, Google AI Studio presets, and picker default effort** ([Issue #5](https://github.com/minhdevtry/agy-byom/issues/5)):
  clean up Gemini proxy env overrides when all BYOM models are disabled, match
  `models/`-prefixed catalog IDs, pass through real Google credentials on
  `/v1beta/models/`, update the `gemini` preset (`gemini-3.8-flash`, reasoning
  and 1M/65K defaults), increase probe timeouts to 45s with `low` reasoning
  effort, and honor `thinking.defaultLevel` in Antigravity's model picker.
- **Voice gRPC routing** ([Issue #7](https://github.com/minhdevtry/agy-byom/issues/7)):
  route `google.gca.aicode.*` bidi RPCs to AICode over TLS/HTTP2, preserving
  Cloud Code routing for its own services.
- **Native Gemini misrouting guard** ([Issue #5](https://github.com/minhdevtry/agy-byom/issues/5)):
  reject unmapped `gemini-*` requests carrying the local placeholder instead
  of silently sending native model IDs to the BYOM default provider; explicit
  Google credentials still pass through.
- **Settings sync under concurrent edits**: report bounded retry exhaustion as
  a retryable conflict, and test that sync converges after the competing writer
  stops.

## [1.3.0] - 2026-12-02

### Added
- **Usage tab with per-provider breakdown and live ChatGPT account quotas**:
  expandable provider cards (requests, errors, cache hit rate, latency/TTFT,
  token totals, per-model breakdown), persistent per-account telemetry
  (`byAccount` with automatic backfill from recent history), and
  `GET`/`POST /api/v1/chatgpt/usage` querying ChatGPT's
  `/backend-api/wham/usage` endpoint with 60s caching, 401 refresh retry, and
  dynamic window labels (5h, 7d, 30d) plus reset countdowns.
- **ChatGPT multi-account pool & Codex OAuth**: Free/Plus/Pro support via
  Codex OAuth and `~/.codex/auth.json` import, Fill-First and Round-Robin
  (sticky window) rotation, automatic cooldowns on HTTP 429, and account
  reordering/enable controls.
- **Server-side `ReplayCache`**: bounded, TTL-expiring, thread-safe in-memory
  cache for Anthropic thinking signatures and official OpenAI Responses
  encrypted reasoning prefixes (zero disk persistence).
- **Accurate `settingsChanged` sync status**: `ApplySync` and `RemoveSync`
  compare on-disk bytes before writing CLI, IDE, and desktop hook files so
  BYOM Studio only suggests restarting Antigravity when settings actually
  changed.
- **Bilingual documentation**: refreshed `README.md` and new Vietnamese
  `README.vi.md` with updated screenshots (Usage, Models, Orchestrator &
  Executor, Swarm) and Antigravity Additional Terms Section 6 clarity.

### Changed
- **BYOM Studio UX overhaul**: host-native Antigravity theme tokens via
  `/preload.js` (automatic light/dark sync), 4-tab layout
  (`Models`, `Usage`, `Connect`, `More`), quiet live status header (removed
  permanent green Ready banner), immediate auto-apply on model toggles,
  offline recovery guidance, and progressive `<details>` disclosure in
  `Connect`.
- **Removed OMP dependency**: removed `sync-omp`, `/api/v1/import/omp`, and
  OMP UI references; existing configs are migrated automatically from
  `source: "omp"` to `"manual"` without losing providers, models, or keys.

### Fixed
- **Cross-model `HTTP 400 INVALID_THOUGHT_SIGNATURE`**: stopped emitting
  BYOM-synthetic signatures on the Gemini wire (always emitting
  `PlaceholderThoughtSignature` and keeping replay state server-side), gated
  Responses prefix caching to official endpoints with non-empty
  `encrypted_content`, and added a fail-open Cloud Code / AICode passthrough
  sanitizer for legacy transcripts.
- **Service installer diagnostics**: `systemctl --user` and `launchctl`
  failures during `install` now surface actionable errors instead of being
  silently ignored.

## [1.2.0] — 2026-12-01

### Added
- **ChatGPT Subscription (OAuth)** — use your ChatGPT Plus/Pro plan in
  Antigravity with no separate API billing: `agy-byom chatgpt
  login/status/models/use/logout` or "Sign in with ChatGPT" in BYOM Studio.
  PKCE S256 + OIDC with strict ID-token verification (iss/aud/azp/nonce/exp,
  JWKS host pinning, RSA ≥ 2048), multi-account `0600` vault, automatic
  token refresh, best-effort revocation on logout.
- **OpenAI Responses API** — third native dialect (`/v1/responses`) with
  streaming, tool calling, reasoning summaries and encrypted reasoning
  replay across turns (`--preset openai-responses`).
- **Agent-friendly CLI** — `add-provider`, `detect-local`, `test-tools`,
  `doctor` all support non-interactive `--json`; `agy-byom agy` launches an
  isolated CLI session routed through the gateway.
- **Test Tools probe** — verify function-calling compatibility before
  relying on a model for agent loops (CLI, dashboard, sidecar).
- **Detect Local** — 1-click discovery of Ollama / LM Studio / vLLM /
  llama.cpp runtimes.
- **Executor + Orchestrator slots** — BYOM models are injected into both
  `orchestrators` and `executors` with per-model `roles` filters.
- BYOM Studio: ChatGPT account panel, live sign-in progress, Responses API
  and OAuth options; dashboard parity.

### Fixed
- **Circuit breaker**: half-open probes are released on every terminal
  outcome (non-retryable 4xx, client cancellation) plus a 10-minute probe
  timeout — providers can no longer get stuck out of failover rotation.
- **OpenAI-compatible streaming**: mid-stream `{"error":…}` events and
  error bodies on HTTP 200 now surface as errors instead of a silent
  truncated STOP; streams with zero valid chunks fail loudly.
- **Settings sync**: cross-process file lock + mutex around App 2.0 / IDE /
  CLI sync prevents lost updates; a failed backup aborts the write.
- **ChatGPT OAuth hardening**: non-blocking sign-in with status polling
  (fixes IDE proxy timeout), refresh-and-retry once on upstream 401 with
  concurrent-refresh dedupe, `earliest_refresh_at` respected, fsync before
  token-file rename, CSPRNG failures abort the flow.
- DeepSeek `prompt_cache_hit_tokens` counted as cache reads.
- Gemini action-path parsing for model IDs containing `models/`
  (e.g. Fireworks `accounts/.../models/...`).
- Provider base URLs with `/v2`…`/v4`, `/v1beta`, `/openai` suffixes build
  correct endpoint URLs.

### Security
- **Installers fail closed**: SHA-256 verification aborts on missing or
  mismatched checksums; explicit opt-out via `AGY_BYOM_SKIP_CHECKSUM=1`
  with loud warnings. Pinned versions build from the pinned tag; exact
  checksum filename matching on Windows.

## [1.0.1] — 2026-11-30

- Baseline public release: Anthropic Messages + OpenAI Chat Completions
  translation, BYOM Studio sidecar, MCP telemetry, CloudCode catalog
  injection, loopback-only security model.

[1.4.0]: https://github.com/minhdevtry/agy-byom/compare/v1.3.0...v1.4.0
[1.3.0]: https://github.com/minhdevtry/agy-byom/compare/v1.2.0...v1.3.0
[1.2.0]: https://github.com/minhdevtry/agy-byom/compare/v1.0.1...v1.2.0
[1.0.1]: https://github.com/minhdevtry/agy-byom/releases/tag/v1.0.1
