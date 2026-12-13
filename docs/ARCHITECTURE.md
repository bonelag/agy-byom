# Architecture & Security Design

## 1. Request Pipeline

### A. Gemini Wire Proxy (`/v1beta/*`, `/v1/*`, `/models/*`)

1. **Ingress (`internal/server/proxy.go`)**: reads bounded request bodies (up to 32 MB for multimodal payloads). `:countTokens` is estimated locally without hitting upstream providers.
2. **Guardrails (`internal/router/breaker.go`)**:
   - Enforces a sliding 60-second rate limit (`MaxRequestsPerMinute`) and concurrency cap (`MaxConcurrent`).
3. **Smart Router (`internal/router/router.go`)**:
   - **Background Guard**: detects non-interactive utility requests (no tools/media, ≤4000 approx input tokens, e.g., title generation or `flash_lite`) and routes them to `BackgroundModel` at `minimal` effort with `SkipCache: true`. **Compaction** requests are decoupled from Background Guard: they stay on the user's selected primary model with `SkipCache: true` and resolve `model.CompactionEffort` / `routing.CompactionEffort` / `BackgroundEffort` / `minimal`.
   - **Subagent Mode**: when `subagentRoutingEnabled` is active and a subagent mode is detected (e.g., `research`, `browser`, `self`, `swarm`, `run-workflow`, `find-skills`, `image-generator`, `boost`, `teamwork`), applies any configured per-mode model override (taking precedence over the parent model) and/or effort override.
   - **Direct Lookup**: resolves `provider/model`, `alias`, or `id` (including optional `@effort` suffix).
   - **Tier Routing**: maps explicit tier aliases (`flash`, `flash_lite`, `pro`, `byom-fast`, `byom-pro`) and `gemini-*` prefixes.
   - **Multimodal Reroute**: automatically upgrades text-only targets to `MultimodalModel` when images or video parts are present.
   - **Fallback & Half-Open Breaker**: orders fallback targets preferring closed breakers or a single half-open probe slot.
   - **Opt-In Context Trimming & Pricing**: when `antigravity.enableContextTrim` is enabled (off by default), `TrimGeminiContext` (`trim.go`) trims oldest non-opening turns with a lazy shallow copy before translation and falls through to larger fallback targets on `ErrContextBudgetExceeded`. Configured Estimated Cost (`inputPerM`, `outputPerM`, `cacheReadPerM`, `cacheCreatePerM`) is tracked separately from **Reference API Equivalent** in telemetry (`internal/telemetry/store.go`).
4. **Protocol Translation (`internal/protocol/`)**:
   - **Anthropic Messages** (`translate_req.go`, `translate_resp.go`, `sanitize.go`):
     - Normalizes JSON Schema from either `parameters` or `parametersJsonSchema` (including Gemini string-encoded integer keywords such as `minItems`/`maxLength`), strips `$schema`, and enforces top-level `type: "object"`.
     - Merges adjacent same-role turns, routes `FunctionResponse` to `role: "user"`, orders `thinking` blocks before `tool_use`, clamps `temperature` to `[0, 1]`, and ensures `budget_tokens < max_tokens`.
     - Enforces the **Official Anthropic vs. Non-Claude Thinking Boundary** (`OfficialAnthropic` + `docs/adr/0002-anthropic-unsigned-thinking-boundary.md`): compatible non-Claude Anthropic Messages backends keep unsigned `thinking` blocks, whereas official `api.anthropic.com` / Claude omits unsigned blocks and backfills synthetic/adaptive blocks before trailing `tool_use`.
     - Runs `sanitizeToolPairs` and `neutralizeDegradedToolCalls` to strip/repair orphaned tool history caused by context compaction.
     - Places sliding `ephemeral` cache breakpoints within Anthropic's 4-breakpoint limit.
   - **OpenAI Chat Completions** (`openai.go`):
     - Translates unary and streaming `/v1/chat/completions`, `reasoning_effort`, enforces tool-call/result pairing (`sanitizeOpenAIMessages`), preserves explicit notices for non-image media/files, reads both `prompt_tokens_details.cached_tokens` and DeepSeek `prompt_cache_hit_tokens`, replays `reasoning_content` (and `ReplayCache` fallback) for assistant tool-call and plain assistant turns only when opt-in `preserveReasoning` is enabled, and emits streamed tool calls sorted by index.
   - **OpenAI Responses API & ChatGPT Subscription OAuth** (`responses.go`, `replay_cache.go`, `internal/auth/siwc.go`):
     - Translates unary and streaming `/v1/responses` with `instructions`, `input` items, `reasoning.effort` (preserving explicit `"none"` on official OpenAI Responses while clamping `"none"` to `"low"` on Codex), `prompt_cache_key`, and encrypted reasoning replay stored server-side in `ReplayCache` (emitting only `PlaceholderThoughtSignature` on the Gemini wire — see Section 4 below).
     - For `chatgpt-oauth` (`auth.openai.com` PKCE + OIDC/JWKS verification), routes system prompts into a leading `developer` message on `gpt-6.2-astra` / `gpt-6.2-sol` (or `instructions` otherwise), omits unsupported `max_output_tokens`, and refreshes tokens automatically with `0600` persistence.

### B. CloudCode & AICode Interception (`internal/server/cloudcode.go`)

- Only three metadata endpoints are augmented so Antigravity displays BYOM models alongside native models without binary patching:
  - `POST /v1internal:fetchAvailableModels` → `InjectBYOMModelsIntoCatalog` (sets `recommended: true`, pads catalog `maxTokens` with Antigravity's 40K host output reserve, and injects per-model `modelExperiments.experiments["CASCADE_USE_EXPERIMENT_CHECKPOINTER"]` aligned to each model's `contextWindow`)
  - `POST /v1internal:listExperiments` → `InjectOrchestratorRolesIntoExperiments` (injects BYOM models into both `orchestrators` and `executors`, respecting per-model `roles` filters)
  - `GET /v1alpha:fetchConfig` (AICode Mendel) → `InjectOrchestratorRolesIntoAICodeConfig`
- All other CloudCode/AICode traffic—including every prompt sent to native Google/Claude/GPT models—is forwarded via `handleUpstreamPassthrough` with the session's own OAuth headers. On `POST` `:generateContent`, `:streamGenerateContent`, and `:countTokens`, `sanitizeCloudCodeRequestBody` strips only legacy BYOM-synthetic `thoughtSignature` markers (fail-open; genuine native Google signatures and untouched bodies pass through byte-for-byte).

### B2. Three Integration Surfaces (`internal/antigravity/`)

Antigravity ships as three separate products; `ApplySync` enables all detected ones, and `RemoveSync` reverses only what agy-byom owns:

| Surface | Mechanism | Files touched |
|---|---|---|
| **Desktop App 2.0 / IDE env resolution** | Fail-safe shell env hook injects `CLOUD_CODE_URL` / `GOOGLE_GEMINI_BASE_URL` / `AICODE_ENDPOINT_URL` only when `ANTIGRAVITY_RESOLVING_ENVIRONMENT=1`, or `VSCODE_RESOLVING_ENVIRONMENT=1` with an Antigravity IDE code-cache/NLS path (IDE 2.9+; other VS Code forks stay untouched), and `/healthz` responds; scrubs them in child shells that source the hooked RC files — non-login non-interactive children (`zsh -c`) are not covered (see `docs/TROUBLESHOOTING_MACOS.md`) | `env.sh` + login/interactive RC marker block (`envhook.go`) |
| **CLI (`agy`)** | `customModelsConfig.customModels` entries with `gemini-api://http://127.0.0.1:<port>/models/<id>` names | `~/.gemini/antigravity-cli/settings.json` (`settings.go`) |
| **Antigravity IDE** (VS Code-based editor) | Two documented user settings merged into the IDE `settings.json`: `jetski.cloudCodeUrl` → gateway (catalog + executor roles flow through the same CloudCode injection as App 2.0), and `codeiumDev.languageServerEnv` → `GEMINI_API_KEY=agy-byom-local` + `GOOGLE_GEMINI_BASE_URL` so the IDE language server's `gemini-api://` client reaches the gateway | `~/.config/Antigravity IDE/User/settings.json` (Linux), `%APPDATA%\Antigravity IDE\User\settings.json` (Windows), `~/Library/Application Support/Antigravity IDE/User/settings.json` (macOS) (`idesettings.go`) |

IDE sync safety rules: every unrelated settings key is preserved (JSONC comments/trailing commas are parsed, values round-tripped); a one-time `0600` `.agy-byom.bak` backup is kept; a real user-provided `GEMINI_API_KEY` or non-loopback `GOOGLE_GEMINI_BASE_URL` is never overwritten or removed; an unparseable file is left byte-identical and reported. OAuth tokens live in the IDE's state database and are never read or written. Restart the IDE once after applying so the language server picks up the new endpoint and env.

Shell-hook scope: the env hook is delivered through login/interactive RC files only (`$ZDOTDIR/.zlogin` + `.zshrc` for zsh). Non-login non-interactive children (`zsh -c`, task runners) never source those files and therefore never run the scrub; they inherit whatever env their parent had. The injected `JETSKI_MCP_ENV_RESTORE_PREFIX`/`JETSKI_MCP_ENV_RESTORE_VARS` pair lets the Antigravity MCP launcher restore originals for the processes it spawns. Hook files are regenerated on every `ApplySync` (install / sync-antigravity / config change), so a binary upgrade takes effect on the next sync — a long-running gateway from before the upgrade keeps the old generated `env.sh` until then.

### C. Prompt Cache Behavior (what is and is not touched)

There are three distinct "cache" concepts; agy-byom only manages the third:

1. **Native model prompt cache (Google/Claude/GPT via OAuth):** never touched. Native requests bypass the translator entirely (`handleUpstreamPassthrough`), so Google's server-side implicit caching and any client cache hints pass through byte-for-byte. agy-byom writes no cache-disabling flags into `settings.json` or the desktop env hook.
2. **HTTP `Cache-Control: no-cache` on SSE responses:** this is an HTTP transport header on streaming responses (`text/event-stream`) so intermediaries never buffer or replay a live stream. It has no effect on LLM prompt caching.
3. **BYOM upstream prompt cache (`cache_control: ephemeral`):** for Anthropic Messages providers, the translator injects up to 4 sliding breakpoints (system, last tool, last two user turns) so multi-turn agent loops get prefix cache hits. Controlled by `routing.promptCacheControl` (default **on**). On the ChatGPT Codex route for `gpt-6.2-astra` and `gpt-6.2-sol`, cache-enabled requests put AGY's system instructions in the first `developer` message. Codex still receives its required non-empty top-level `instructions`. On these models [OpenAI places top-level instructions outside the cacheable prefix](https://developers.openai.com/api/docs/guides/prompt-caching#how-prefix-matching-works). Other OpenAI-compatible providers use server-side automatic prefix caching.

**Background guard, compaction, and cache:** when a request is classified as a background utility call (title generation or `flash_lite` helper), it is routed to `BackgroundModel` at `minimal` effort with `SkipCache: true`. Compaction requests keep the user's selected primary model, apply `compactionEffort`, and also set `SkipCache: true` so one-shot summary turns never waste ephemeral cache-write premiums or displace main conversation breakpoints. The main conversation's cache breakpoints remain unaffected.

---

## 2. Antigravity Plugin & BYOM Studio (`plugin/`)

The bundled Antigravity plugin gives you an all-in-one **BYOM Studio** control plane directly inside Antigravity IDE alongside agent observability tools:
- **BYOM Studio Sidecar (`plugin/sidecars/byom_studio/`)**: host-themed 5-tab UI tailored for the Antigravity side pane (`Models`, `Usage`, `Connect`, `More`, `Advanced`; `More` → `Activity` / `Routing` / `Integration`) with a bilingual `EN` | `VI` header switcher (English `en` default, stored in `localStorage`) — configure any custom provider and API dialect (`anthropic-messages`, `openai-compatible`, `openai-responses`, or ChatGPT OAuth), toggle models with immediate sync, manage custom headers & thinking parameters behind progressive disclosure, tune guardrails, sync `settings.json`, manage verified updates in **Version & updates** (using an in-app confirmation modal), and monitor live telemetry without opening an external browser.
  - **Studio i18n source pipeline**: `plugin/sidecars/byom_studio/src/{en.json,vi.json,ui.tmpl.html}` are compiled by `scripts/build_studio.mjs` (zero-dependency Node.js ESM) into `plugin/sidecars/byom_studio/ui.html` during `make sync-plugin`. `make sync-plugin` mirrors `plugin/` into `internal/plugin/dist/` while excluding `sidecars/byom_studio/src` so source templates/locales never embed into the Go binary. `make check` runs `node scripts/build_studio.mjs --check` (verifying `ui.html` matches compiled `src/`, 1-to-1 key and `{var}` placeholder parity between `en.json` and `vi.json`, and zero hash/dead/undefined keys) plus `diff -ru --exclude=src plugin internal/plugin/dist`.
- **MCP Server (`plugin/mcp_config.json`)**: exposes strictly read-only tools `byom_status`, `byom_stats`, `byom_routes`, and `byom_models` for agents (`docs/adr/0001-mcp-strictly-read-only.md`). Also supports non-mutating redacted config transfer (`export-config` / `import-config`) and unified provider presets (`internal/config/presets.go`, non-mutating `{accountId}` URL templates).
- **Release startup plugin auto-refresh & no lifecycle hooks**: plugin versions ≤ 1.0.0 shipped a `SessionStart` status-banner hook, but the Antigravity IDE language server (2.5.x) panics (`type mismatch: cannot convert string to message` in its proto scrubber) when a hook returns an `injectSteps` payload — killing the chat session ("Failed to fetch"). The plugin no longer registers any hooks; `install-plugin` removes stale `hooks.json` from older installs, and `agy-byom hook session-start` is a `{}` no-op for backward compatibility. On `agy-byom serve` startup, release builds (`BuildOrigin == "release"`) run `syncInstalledPluginOnStartup()` (`cmd/agy-byom/main.go`) to refresh an already-installed BYOM Studio plugin automatically when its installed version differs from `version.Version` (never failing startup). Status lives in the Studio UI and MCP tools.

### Update notifications & Safe Verified Self-Updater

`internal/version/update.go` holds a lightweight GitHub Releases checker targeting `DefaultUpdateRepo` (`"minhdevtry/agy-byom"`, overridable at link time via `make build UPDATE_REPO=owner/repo` / `-X agy-byom/internal/version.DefaultUpdateRepo=...`). It uses a bounded body, a short timeout, and a `User-Agent` of `agy-byom/<version>`; every network, rate-limit, or parse failure **fails open** as "no update available" rather than surfacing an error. Results are cached behind a mutex (`update.mode: notify | off`, `update.checkIntervalHours` default `6`, range `1–168`), and the check runs in the background so `serve` startup and `GET /api/v1/overview` never block on GitHub. `AGY_BYOM_NO_UPDATE_CHECK=1` disables checks entirely.

- **Status & check endpoints:** `GET /api/v1/overview` and MCP `byom_status` carry the cached `update` object (`currentVersion`, `latestVersion`, `updateAvailable`, `releaseUrl`); `GET /api/v1/update/status` returns cached status, build metadata, `config` (`update`), `officialRepo`, `inProgress`, and last apply state without network I/O; `POST /api/v1/update/check` triggers an on-demand refresh (proxied by Studio as `/api/update/{status,check}`).
- **Verified staging (`internal/version/selfupdate.go`):** `StageRelease` fetches the latest non-draft, non-prerelease GitHub release, enforces HTTPS with a hardened redirect policy (local HTTP is permitted only when tests pass an explicit `APIBaseURL`), verifies the target asset's SHA-256 digest against `SHA256SUMS.txt` in a single streaming pass, extracts `.tar.gz`/`.zip`, and writes a staged executable.
- **Cross-platform swap & process helpers (`internal/version/swap_*.go`, `proc_*.go`):** `SwapBinary` performs atomic `rename` with cross-device copy+chmod+rename fallback on Unix (`swap_other.go`), and bounded-retry rename or `.old` staging with rollback on Windows when a running `.exe` is locked (`swap_windows.go`). `StartDetached` and `WaitForPIDExit` (`proc_other.go`, `proc_windows.go`) spawn a detached session/console helper and wait for parent PID exit (`kill(pid, 0)` on Unix; `OpenProcess` + `WaitForSingleObject` on Windows).
- **Apply & detached finalizer (`internal/server/api.go`, `cmd/agy-byom/update_cmd.go`):**
  - `POST /api/v1/update/apply` (Studio `/api/update/apply`) accepts only `{"force": bool}` — rejecting unknown fields and any `repo`/`repository` override over HTTP so Studio updates always use the compiled `DefaultUpdateRepo`. It stages the release, spawns detached `_finish-update` (on Windows, running from the staged binary and triggering graceful shutdown so the target `.exe` unlocks), and returns `restartScheduled: true`.
  - `agy-byom update [--check] [--yes|-y] [--force] [--repo owner/repo] [--json] [--config path]` provides the CLI flow (`--repo` prints a security warning when overriding `DefaultUpdateRepo`).
  - `_finish-update --staged <path> --target <exe> [--pid <pid>] [--sync] [--restart]` waits for `--pid` exit when needed, swaps the binary (copying to a sibling temp file first when running from `--staged` on Windows), runs `install-plugin` (and `sync-antigravity` when `--sync`), and calls `antigravity.RestartService()` (`internal/antigravity/service.go`: `systemctl --user restart`, `launchctl kickstart -k`, or Windows Startup relaunch).

### Local loopback TLS & the macOS trust-store split

`internal/server/tls.go` multiplexes plain HTTP and TLS (ALPN `h2` + `http/1.1`, min TLS 1.2) on the single loopback port by peeking the first byte (`0x16` ⇒ TLS). `internal/antigravity/localcerts.go` generates an ECDSA P-256 local CA (10y, `pathlen:0`) and a server leaf (825d, SANs `127.0.0.1`, `::1`, `localhost`), then builds `ca-bundle.pem` = system PEM bundle + local CA; the desktop hook exports it as `SSL_CERT_FILE` so Antigravity's gRPC clients trust local TLS without disabling system CAs.

On macOS the system bundle is `/etc/ssl/cert.pem` — a static PEM snapshot, **not** the Keychain. Security.framework clients (Safari, Chromium) trust the Keychain and ignore `SSL_CERT_FILE` entirely, so the two trust stores diverge: Keychain-only CAs (corporate/MDM-added, and some Apple-managed roots) are untrusted by bundle consumers, and the local CA is untrusted by Keychain consumers (by design — it is never installed into the Keychain). `doctor` surfaces the gap read-only (`InspectTrustStoreGap`, `security find-certificate -a -p`); see `docs/CROSS_PLATFORM.md` for the operator workaround.

---

## 3. Security Model

| Layer | Control | Implementation |
|---|---|---|
| Network Bind | Loopback-only (`127.0.0.1`, `localhost`, `::1`); `0.0.0.0` rejected on both `Save()` and `Load()` | `internal/config/validate.go`, `store.go` |
| Admin API (`/api/v1/*`) | Loopback `Host` validation (DNS rebinding defense), `Sec-Fetch-Site: cross-site` block, `Origin` allowlist, JSON `Content-Type` check on mutations, `POST` required on state-changing routes | `internal/server/api.go`, `server.go` |
| Outbound SSRF | Remote URLs require `https://`; cloud metadata / link-local hosts blocked; `CheckRedirect` re-validates every hop, blocks pivots to loopback/private IPs, and strips credentials cross-host | `internal/config/validate.go`, `server.go` |
| Secret Hygiene | `SecretString` masks API keys; `ProviderConfig.MarshalJSON` masks all `CustomHeaders`; `0600` vault in `0700` dir with atomic writes and symlink rejection | `internal/config/secret.go`, `types.go`, `store.go` |
| Telemetry Privacy | Prompts are never persisted; `sanitizeTelemetryError` redacts/strips upstream HTTP 4xx/5xx body echoes before saving `metrics.json` | `internal/server/proxy.go`, `internal/telemetry/store.go` |
| Self-Updater | HTTPS + single-pass SHA-256 verification against `SHA256SUMS.txt`; `/api/v1/update/apply` enforces compiled `DefaultUpdateRepo` and rejects HTTP repo overrides (`CLI --repo` warns on stderr/JSON) | `internal/version/selfupdate.go`, `internal/server/api.go`, `cmd/agy-byom/update_cmd.go` |

---

## 4. Lessons Learned & Protocol Invariants

Hard-won invariants from production debugging in Antigravity Orchestrator/Executor and mixed native + BYOM sessions. Do not regress these when touching `internal/protocol/` or `internal/server/`:

### 1. Never emit BYOM-synthetic `thoughtSignature` blobs on the Gemini wire
- **Incident:** Embedding provider replay data (`agy-openai-reasoning-v1:`, `agy-anthropic-sig-v1:`, `agy-raw-sig-v1:`) inside Gemini `Part.thoughtSignature` worked while staying on the same BYOM model, but poisoned the conversation transcript as soon as Antigravity switched back to a native Gemini model (e.g., Plan → Execution → Plan review in **Orchestrator (Neon) + GPT-6-Luna Executor** mode, or manual model switch). Google (`generativelanguage.googleapis.com` / Cloud Code) rejects any foreign opaque signature with `HTTP 400 INVALID_THOUGHT_SIGNATURE ("Corrupted thought signature.")`.
- **Invariant:**
  - Every `thoughtSignature` emitted on the Gemini wire MUST be valid standard base64 (Antigravity's Go protobuf client unmarshals `Part.thoughtSignature` into `[]byte` and fails with `illegal base64 data` on raw strings like `"skip_thought_signature_validator"`). Use `protocol.PlaceholderThoughtSignature` (`"c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="`).
  - Never smuggle provider-specific replay blobs through `Part.thoughtSignature` on outgoing Gemini responses. Store replay data server-side in the bounded, TTL-expiring, thread-safe in-memory `ReplayCache` (`internal/protocol/replay_cache.go`; zero disk persistence).
  - For OpenAI Responses (`internal/protocol/responses.go`), cache replay prefixes only for official OpenAI endpoints when the prefix is non-empty and every `reasoning` item carries non-empty `encrypted_content` (`canReplayResponsesPrefix`).
  - Keep `sanitizeCloudCodeRequestBody` (`internal/server/cloudcode.go`) as defense-in-depth for legacy transcripts that still carry old BYOM-synthetic markers: match ONLY `protocol.IsBYOMSyntheticThoughtSignature(sig)` (replace with `PlaceholderThoughtSignature` on `functionCall`/`function_call`, delete on thinking/other parts), fail open on parse/gzip errors, and never mutate genuine native Google signatures. Note that this passthrough sanitizer only sees native Gemini traffic when the Desktop Hook (`CLOUD_CODE_URL`) or IDE `jetski.cloudCodeUrl` routes native requests through `agy-byom`, so keeping emitted wire signatures clean at the source is the primary guarantee.

### 2. Avoid identical consecutive tool-call polling loops against strict upstreams
- **Incident:** Anthropic-compatible upstreams such as Qwen reject repeated consecutive rounds containing the exact same tool call name and arguments with `HTTP 400: Repetitive tool calls detected in the conversation history`.
- **Invariant:** When building agent workflows or diagnostics on top of `agy-byom`, avoid polling with identical commands in tight loops; consolidate checks or wait reactively for completion notifications.

### 3. Report real sync disk changes (`settingsChanged`) instead of guessing restart requirements
- **Lesson:** Telling users to restart Antigravity on every config save or showing a permanent green "Ready" banner creates friction and fatigue. `ApplySync` (`internal/antigravity/settings.go`) compares bytes before writing CLI/IDE settings and desktop hook files so `SyncStatus.SettingsChanged` is `true` only when on-disk integration files actually changed — letting BYOM Studio show a quiet header when healthy and surface a dismissible restart hint only when needed.
