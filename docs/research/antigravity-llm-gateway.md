# Antigravity "Enterprise LLM Gateway" mode: can agy-byom use it?

Researched 2026-12-17 against `agy` CLI 1.5.32 (`~/.local/bin/agy-real`, Linux x64) and the
Antigravity IDE 2.9 `agy` extension. The IDE starts `agy --hub`, so on Windows it runs this same CLI.
Live runs pointed at the local agy-byom gateway (`127.0.0.1:24180`) through a logging proxy, each with
a throwaway `HOME` and `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`. An OpenAI-shaped stub stood in for the
`openai` wire protocol.

Tags: **Observed** means seen in a run or read from the binary's type data. **Inferred** means
reasoned from strings or code paths but not run.

## TL;DR

- Yes, the gateway can come from a file: a `gateway` block in `~/.gemini/config/config.json`, with no
  env vars and no Google login (Observed). On Windows that file should be
  `%USERPROFILE%\.gemini\config\config.json` (Inferred).
- But gateway mode replaces Google auth completely. The model catalog becomes whatever the gateway
  lists, and every request, Gemini or not, goes to the gateway. Native Antigravity models (the user's
  Google subscription and quota) are gone while the mode is on (Observed).
- If the gateway is stopped, the CLI still runs in gateway mode. It shows the built-in Gemini catalog
  but sends every request to the dead URL. It does **not** fall back to Google sign-in (Observed).
- So it fails the owner's requirement ("a stopped gateway must not break native models") even harder
  than the env vars do. **Recommendation: avoid it as the default. Adopt it only as an explicit opt-in
  "BYOM-only" mode.** See the end of this doc.

## 1. File-based configuration

### Schema (Observed, recovered from Go struct type metadata)

`admincontrols.AdminSettings` (top level of `admin_settings.json`; the same `gateway` key is read from
the user's `config.json`):

| key | type |
|---|---|
| `caCertPath` | string |
| `proxy` | `{ "address", "certFile", "username", "password" }` |
| `gateway` | `admincontrols.GatewayConfig`, below |
| `models` | `{ "list": [...], "listSource": string, "defaultModelId": string, "tiers": {...} }` |
| `agentControls`, `browserControls`, `mcpControls`, `featureControls`, `pluginControls`, `authControls` | policy blocks |

`gateway` (`admincontrols.GatewayConfig`):

```jsonc
{
  "gateway": {
    "enabled": true,                // *bool; setting "url" implies enabled (admincontrols.enableGatewayWhenURLSet)
    "url": "http://127.0.0.1:24180",// https required unless localhost / 127.0.0.0/8 / ::1 (changelog); trailing /v1beta ignored
    "wireProtocol": "genai",        // "genai" | "openai"; empty = genai
    "apiKey": "…",                  // sent as  Authorization: Bearer <apiKey>
    "customHeaders": { "X-Foo": "bar" },
    "routeWebFetch": false,         // *bool; true disables URL reading unless proxy.address is set
    "clientCertPath": "…", "clientKeyPath": "…"   // mTLS
  }
}
```

`models.tiers` is `{ "flashLite": [string], "flash": [string], "pro": [string] }`. A `models.list[]`
entry has `modelId`, `displayName`, `provider`, `maxTokens`, `maxOutputTokens`, `supportsThinking`,
`thinkingBudget`, `supportsThoughtCirculation`, `supportedMimeTypes`, `supportsImages`,
`supportsVideo` and `supportsPdf`.

Every env var maps onto these fields: `AGY_LLM_GATEWAY_URL`, `_API_KEY`, `_HEADERS`,
`_WIRE_PROTOCOL`, `_CA_CERT`, `_CLIENT_CERT`, `_CLIENT_KEY`, `_PROXY_URL`, `_MODELS`,
`_EXTRA_MODELS`, `_TIER_PRO`, `_TIER_FLASH` and `_TIER_FLASH_LITE`. Env values are validated as admin
settings: a bad `AGY_LLM_GATEWAY_WIRE_PROTOCOL` logs `Ignoring admin settings: invalid admin
settings: gateway wireProtocol "bogus" is unsupported; must be "genai" or "openai"` (Observed).

### Where it is read from

| source | path | evidence |
|---|---|---|
| user config | `~/.gemini/config/config.json` → Windows `%USERPROFILE%\.gemini\config\config.json` | **Observed** on Linux: `{"gateway":{"url":…}}` there, no env, gives `ChainedAuth: authenticated via gateway` and a reply. Windows path **Inferred**: Go home dir, and the IDE resolves `~/.gemini/bin/agy.exe` the same way. |
| admin file | Linux `/etc/antigravity/admin_settings.json`, macOS `/Library/Application Support/Antigravity/admin_settings.json`, Windows `…\Antigravity\admin_settings.json` (probably `%ProgramData%`) | strings only. Windows root **Inferred** from `PROGRAMDATA` / `C:\ProgramData` strings next to the `Antigravity\admin_settings.json` suffix. Needs admin rights to write. |
| env | `AGY_LLM_GATEWAY_*` | Observed |

Files that do **not** enable it (Observed: no gateway auth when they hold the same block):
`~/.gemini/antigravity-cli/settings.json`, `~/.gemini/settings.json` and
`~/.gemini/antigravity/settings.json` (the hub's settings file).

Precedence: **env beats the user file** (Observed: env URL `:24190` won over a file URL `:24191`).
Admin `gateway.enabled: false` blocks gateway auth (string: `Gateway authentication is disabled by
enterprise policy (gateway.enabled is false in admin_settings.json)`). User-level
`"enabled": false` also turns it off: the CLI goes back to keyring OAuth and the native Gemini 4
catalog (Observed).

`config.json` is shared with the plugin enablement map (`plugins.{name}.enabled`, install
provenance). A writer must merge into it, never replace it.

### Does the IDE hub read it?

The IDE extension (`extensions/agy/vscode/extension.js`, `spawnAndWaitForPort`) launches
`<home>/.gemini/bin/agy[.exe] --hub --hub-port=<n> --app_data_dir=antigravity [--csrf_token=…]`
(Observed in source). A run with `--app_data_dir=antigravity` and only the `config.json` block
authenticated via the gateway and sent its turn there (Observed). The config dir
(`~/.gemini/config`) does not depend on `--app_data_dir`. I did not drive a chat turn through
`--hub` itself; it is the same binary and auth chain (Inferred).

## 2. Wire protocols and requests (Observed via logging proxy / stub)

Headers in both modes: `Authorization: Bearer <apiKey>` (omitted when no key; no
`x-goog-api-key`), every `customHeaders` entry, and
`User-Agent: antigravity/cli/1.5.32 (aidev_client; os_type=linux; arch=amd64; …; auth_method=gateway)`.

**`genai`** (default):

| purpose | request |
|---|---|
| discovery | `GET {url}/v1beta/models?pageSize=1000` (repeated per session) |
| agent turn | `POST {url}/v1beta/models/{id}:streamGenerateContent?alt=sse`, body `contents, generationConfig, labels, systemInstruction, tools`; `generationConfig.maxOutputTokens` = the model's `outputTokenLimit` from discovery |
| aux (e.g. web search) | `POST {url}/v1beta/models/{tierModel}:generateContent` (non-streaming), `generationConfig: {candidateCount: 1}` |

**`openai`**:

| purpose | request |
|---|---|
| discovery | `GET {url}/v1/models` (expects `{"data":[{"id":…}]}`) |
| agent turn | `POST {url}/v1/chat/completions`, `stream: true`, `stream_options: {include_usage: true}`, `max_completion_tokens: 65535`, `messages` (system + user…), `tools` in OpenAI function format (15 tools seen) |

agy-byom already serves the `genai` shape: discovery, streaming and non-streaming all returned 200
through the proxy. It does not serve `/v1/chat/completions` (`/v1/models` → 405). Use `genai`.

Gateway errors surface as `request failed (code 404): <gateway message>` (Observed with the stub).

## 3. Native Google models and sign-in

- With a gateway configured, auth is `ChainedAuth: authenticated via gateway (effective:
  gateway)`, `authMethod=gateway`, `email=`. That holds **even when a Google OAuth token is in the
  keyring** (Observed: the same run without the block authenticated as the keyring user).
- Catalog: `agy models` lists exactly the gateway's `/v1beta/models`, plus any tier and
  `_EXTRA_MODELS` names. No Gemini models unless the gateway lists them (Observed).
- `logout` is refused: `cannot log out while using Enterprise LLM Gateway …; remove the gateway
  entry from %s …` (string). The startup message is `Using Enterprise LLM Gateway (%s); Google OAuth
  login is not needed.`
- Requests carry only the gateway key, so agy-byom never sees the user's Google token. It cannot
  forward native models to Cloud Code under the user's subscription (Inferred from the captured
  headers).
- **Gateway down** (URL pointing at a closed port, keyring login present): still
  `authenticated via gateway`. Discovery fails, `Falling back to Tier 4 (Built-in default catalog
  fallback)` shows Gemini 3.x names, and the turn is sent to
  `http://127.0.0.1:24199/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent` and hangs
  until timeout. **No OAuth fallback** (Observed).
- Changelog side effects: web fetch goes direct from the machine instead of through Google's
  fetch service, and plugin marketplace issues were fixed for gateway users.

## 4. Tier models

"Tier 1–4" in `[ModelConfig]` logs is the catalog source (inline `models.list` → remote
`listSource` → gateway discovery → built-in). That is separate from the model **tiers**
`pro` / `flash` / `flashLite` (`MODEL_TIER_*`), which pick the model for background calls.

- `FLASH_LITE` is used for the `search_web` summarizer. With
  `AGY_LLM_GATEWAY_TIER_FLASH_LITE=tierlite-x` the CLI sent
  `POST /v1beta/models/tierlite-x:generateContent` with a "You are a search engine bot" prompt
  (Observed).
- **Tiers unset → the first model in the gateway catalog**, not the selected one. With
  `--model qwen4-max` the search call went to `minimax-m3.1-flash` (catalog[0]). With minimax
  filtered out of discovery and `--model gpt-6.2-sol`, it went to `qwen4-max`, the new catalog[0]
  (Observed).
- Tier names are added to the catalog. Unknown families get a 4096 output-token cap warning
  (`"tierflash-x" is not a recognized model family, so its output is capped at 4096 tokens`,
  Observed).
- Context summarization (`pre-invocation hook: context summarization`, `creating serializer for
  context summary model`) is also a background call and presumably uses a tier the same way
  (Inferred). I could not trigger it: `AGY_CLI_AUTO_COMPACT_OVERRIDE` only truncates serialization
  (`no messages fit within the context token budget` at 20K, `maxMessageTokens must be positive` at
  ≤12K), and no summarizer request appeared.

## 5. The intermittent `genai.APIError 404` (empty message) in context summarization

Probably **not** from gateway mode (Inferred, good confidence):

- Gateway-mode failures are formatted `request failed (code N): <msg>` by the CLI's own gateway HTTP
  client (`generation.go` "Making Gateway request"). `genai.APIError` (`Error %d, Message: %s,
  Status: %s, Details: %v`) comes from the `google.golang.org/genai` SDK path. That path is the one
  agy-byom's current `GEMINI_API_KEY` + `GOOGLE_GEMINI_BASE_URL` routing uses.
- The owner does not run gateway mode today. If they did, agy-byom would not 404 an unknown tier
  name. Non-`gemini-*` unknown names fall through to default routing (a POST to `nope-model` returned
  200 from MiniMax). Unknown `gemini-*` names only get agy-byom's 404 with the `agy-byom-local` key,
  and that 404 has a JSON message ("unmapped Gemini model …").
- An **empty** message means a 404 body the SDK cannot parse as a Google error. In agy-byom that is
  the mux catch-all `http.NotFound` ("404 page not found", text/plain) in
  `internal/server/server.go`, reached by paths outside `/v1beta/`, `/v1/`, `/models`, Cloud Code and
  AICode. Or the 404 comes from an upstream passthrough. Next step for that bug: log the path and
  model of 404s in the summarization call on the env route. That is out of scope here.

## Recommendation: **adopt as opt-in, avoid as the default**

The idea was that a file-based config would fix Windows Start-menu launches without env vars and
keep native models. The file part works (`%USERPROFILE%\.gemini\config\config.json`, read by the
hub). The native-models part does not:

- While it is on, native Antigravity models and the Google subscription are unreachable. Everything
  goes through agy-byom with no Google token.
- When agy-byom is stopped, nothing works. That is worse than a stale user env var, which at least
  only breaks the routes it overrides. Turning it off means editing the file (`"enabled": false` or
  removing the block).

Where it does fit: an explicit **BYOM-only mode** (`agy-byom` setting, off by default) for users with
no Google account or who only want custom models. If built:

- merge `{"gateway":{"url":"http://127.0.0.1:<port>","wireProtocol":"genai"}}` into
  `~/.gemini/config/config.json`, keeping `plugins` intact, with a `.agy-byom.bak` like the other sync
  targets;
- set `models.tiers` (or put the intended background model first in `/v1beta/models`), because
  catalog[0] gets all tier traffic;
- remove the block on `uninstall` / mode off, and warn in `doctor` when the block is present but the
  gateway is down.

For the original Windows problem (native and custom models together, launched from the Start menu),
keep looking at the existing routes. Gateway mode cannot provide both.
