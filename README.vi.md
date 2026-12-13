<p align="right">
  <a href="README.md">English</a> · <strong>Tiếng Việt</strong> · <a href="LLM_GUIDE.md">Dành cho LLM / AI Agent</a>
</p>

<p align="center">
  <img src="docs/images/logo.png" alt="Logo agy-byom" width="128" height="128" />
</p>

# agy-byom

[![CI](https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml/badge.svg)](https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/minhdevtry/agy-byom?sort=semver)](https://github.com/minhdevtry/agy-byom/releases/latest)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Stars](https://img.shields.io/github/stars/minhdevtry/agy-byom?style=social)](https://github.com/minhdevtry/agy-byom/stargazers)

Gateway cục bộ và sidecar plugin Antigravity của [minhdevtry](https://github.com/minhdevtry), chạy API key riêng, LLM cục bộ (Ollama, LM Studio, vLLM, llama.cpp) và tài khoản ChatGPT Subscription (Free, Plus, Pro) ngay trong Google Antigravity App 2.0, IDE và CLI chính thức. Model của bạn xuất hiện cạnh Gemini và Claude gốc trong danh sách chọn model, trong cả cài đặt Orchestrator lẫn Executor, và bên trong `/swarm` — **`agy-byom` không bao giờ patch các file của ứng dụng Antigravity (`Antigravity.app`, `app.asar`, `language_server`)**, mọi thứ vẫn nằm trên `127.0.0.1:24180`, và việc cập nhật diễn ra sạch sẽ như một gateway + plugin bên ngoài mà không cần build lại ứng dụng.

<p align="center">
  <img src="docs/images/byom-studio-usage.jpg" alt="Danh sách model Antigravity với các mức thinking của GPT-6-Luna ở bên trái; tab Usage của BYOM Studio hiển thị Minimax, Qwen và 2 tài khoản ChatGPT OAuth kèm thanh quota trực tiếp ở bên phải" width="840" />
  <br />
  <em>Danh sách model với các mức thinking của BYOM (trái) và tab Usage của BYOM Studio kèm quota trực tiếp từng tài khoản ChatGPT (phải).</em>
</p>

> [!TIP]
> **Gặp lỗi?** Xem [hướng dẫn báo lỗi](docs/BUG_REPORTING.md) — GitHub issue, email (không cần tài khoản GitHub), hoặc nhờ thẳng AI agent của bạn. Dành cho AI agent: làm theo [LLM_GUIDE.md](LLM_GUIDE.md) — ưu tiên quyền riêng tư, hoàn toàn tự nguyện, bạn duyệt toàn bộ bản nháp trước khi gửi bất cứ thứ gì.

## Vì sao chọn agy-byom?

| Điểm mạnh | Ý nghĩa với bạn |
|---|---|
| **Bền vững qua cập nhật** | Không patch binary hay `app.asar` — shell env hook sạch cùng sidecar plugin chính thức sống sót qua các bản cập nhật Antigravity mà không phá chữ ký số hay trình tự động cập nhật. |
| **Rủi ro ToS Google thấp** | OAuth token Google không bao giờ bị đọc, lưu hay trích xuất — chỉ đưa model ngoài của chính bạn *vào* client chính thức. |
| **Giao thức & xác thực rộng** | Anthropic Messages (điểm ngắt prompt cache trượt), OpenAI Chat Completions, OpenAI Responses API, pool ChatGPT OAuth nhiều tài khoản và Kiro subscription. |
| **Đầy đủ Orchestrator / Executor + `/swarm`** | Chạy trên cả CloudCode lẫn AICode, với hardening tool-argument và output-limit ở tầng giao thức giúp model nhỏ, mã nguồn mở và subagent tùy chỉnh chạy mượt. |
| **Nhẹ & thống nhất** | Một binary native duy nhất phủ nhất quán Antigravity App 2.0, IDE và CLI `agy`. |

## An toàn tài khoản và Điều khoản Antigravity

Mục 6 trong [Điều khoản bổ sung của Antigravity](https://antigravity.google/terms/) cấm các wrapper trích xuất OAuth token Google hoặc mượn quota Antigravity từ bên ngoài client chính thức; việc xử lý vi phạm chỉ giới hạn ở Antigravity / Gemini CLI / Code Assist, không đụng tới tài khoản Google rộng hơn của bạn. `agy-byom` hoạt động theo chiều ngược lại:

- Bạn vẫn làm việc trong App 2.0 / IDE / CLI chính thức. `Antigravity.app`, `app.asar` và `language_server` không bao giờ bị sửa, nên các bản cập nhật chính thức vẫn hoạt động bình thường.
- OAuth token Google không bao giờ bị đọc, lưu hay xuất ra; request Gemini và Claude gốc đi thẳng qua với phiên Antigravity thông thường của bạn.
- Nó đưa model của chính bạn *vào* (API key riêng, GPU cục bộ, tài khoản ChatGPT), giảm tải cho quota Google thay vì lấy quota ra ngoài.
- Toàn bộ lưu lượng nằm trên loopback (`127.0.0.1:24180`); credential nằm trong file cục bộ quyền `0600`, prompt không bao giờ được ghi log ra đĩa, và `agy-byom uninstall` gỡ mọi thiết lập đã thêm (bản sao lưu `.agy-byom.bak` một lần được giữ lại).

## Điểm nổi bật

- **Mọi giao thức provider:** Anthropic Messages (`/v1/messages`, điểm ngắt prompt cache trượt, adaptive thinking và ranh giới thinking chưa ký tách biệt `api.anthropic.com` / Claude với các backend không phải Claude), OpenAI Chat Completions (kèm tùy chọn `preserveReasoning` tắt mặc định), OpenAI Responses API, và prefix `developer` cache được cho GPT-6.2 Codex (`gpt-6.2-astra` / `gpt-6.2-sol`).
- **Pool nhiều tài khoản ChatGPT Subscription** (Free/Plus/Pro qua Codex OAuth hoặc nhập `~/.codex/auth.json`): xoay vòng Fill-First / Round-Robin với sticky window giữ cache nóng, tự động cooldown khi gặp 429, và thanh quota trực tiếp từng tài khoản kèm đếm ngược reset.
- **Kiro subscription:** đăng nhập qua trình duyệt hoặc dùng lại phiên `kiro-cli` / Kiro IDE, kèm mức dùng credit trực tiếp và thời điểm reset trong Studio.
- **Orchestrator + Executor + `/swarm`:** pha trộn tự do BYOM với model gốc; `ReplayCache` phía server có giới hạn thay cho `thoughtSignature` của Gemini, tránh lỗi HTTP 400 `INVALID_THOUGHT_SIGNATURE` khi đổi model.
- **Định tuyến subagent tùy chọn & mức thinking mở rộng:** gán model/effort riêng cho 9 chế độ subagent (`Research`, `Browser`, `Self`, `Swarm`, `Image generator`, `Run workflow`, `Teamwork`, `Boost`, `Find skills`) kèm thống kê `BySubagent` trong Studio, hỗ trợ effort `max`/`ultra` có tự clamp theo từng provider, và mở rộng lên 979 slot placeholder trong catalog.
- **BYOM Studio 5 tab** (`Models`, `Usage`, `Connect`, `More`, `Advanced`) lấy style từ chính theme token của Antigravity với nút chuyển ngôn ngữ song ngữ `EN` / `VI` ở header (mặc định tiếng Anh, lưu trong `localStorage`) — bật/tắt model tức thì, số liệu theo provider, và cả trên trình duyệt tại `/studio`.
- **LLM cục bộ + MCP chỉ đọc + tự cập nhật có xác minh:** tự phát hiện Ollama / LM Studio / vLLM / llama.cpp, kiểm tra gọi tool thật (`Test tools`), telemetry & liệt kê model MCP hoàn toàn chỉ đọc (`byom_status`, `byom_stats`, `byom_routes`, `byom_models`), và tự cập nhật kiểm tra SHA-256 qua CLI (`agy-byom update`) hoặc thẻ **Version & updates** trong Studio.
- **Ngữ cảnh, compaction & chi phí model:** cấu hình `systemPrompt`, `compactionEffort` và bảng giá theo triệu token (`inputPerM`, `outputPerM`, `cacheReadPerM`, `cacheCreatePerM`). Request compaction giữ nguyên model chính đang chọn với `SkipCache: true` và áp dụng effort riêng (giữ `"none"` trên OpenAI Responses chính thức, clamp `"none"` → `"low"` trên Codex, tắt trên Anthropic/Chat Completions). Cắt ngữ cảnh (`antigravity.enableContextTrim`) mặc định tắt (opt-in) và tự fallback sang model lớn hơn khi vượt ngân sách. **Configured Estimated Cost** và **Reference API Equivalent** là hai ước tính độc lập, không phải hóa đơn.
- **Chuyển cấu hình đã ẩn bí mật & preset thống nhất:** xuất JSON hoặc base64 rồi nhập lại theo chế độ `merge` hoặc `replace` cùng bộ preset thống nhất (`agy-byom presets --json`, bao gồm Workers AI với mẫu `{accountId}` không ghi đè URL gốc). File xuất xóa sạch bí mật, query URL và cờ bảo mật cục bộ; bí mật cũ chỉ được giữ cho provider khớp cùng origin.

## Hình ảnh thực tế

### Usage theo provider và quota trực tiếp của từng tài khoản ChatGPT (tab `Usage`)

Bấm vào bất kỳ provider nào để xem số request, tỉ lệ trúng cache, độ trễ, token và quota trực tiếp từng tài khoản ChatGPT kèm đếm ngược reset.

<p align="center">
  <img src="docs/images/byom-studio-usage-gpt.png" alt="Tab Usage của BYOM Studio mở rộng mục ChatGPT Subscription hiển thị 2 tài khoản ChatGPT đã kết nối với thanh quota còn lại 100% và 42% cùng bộ đếm thời gian reset" width="560" />
</p>

### BYOM Studio (tab `Models`)

Theme gốc của Antigravity, công tắc bật/tắt tức thì, ô tìm kiếm, probe nhanh và gom nhóm theo provider.

<p align="center">
  <img src="docs/images/byom-studio-models.png" alt="Tab Models của BYOM Studio hiển thị các model Minimax, Qwen và ChatGPT Subscription kèm công tắc bật/tắt tức thì, nút Test và Configure" width="680" />
</p>

### Model tùy chỉnh trong cả cài đặt Orchestrator và Executor

Chọn bất kỳ model BYOM nào (kèm các mức thinking effort) cho một trong hai slot, ngay cạnh Gemini và Claude gốc.

<p align="center">
  <img src="docs/images/orchestrator-executor.png" alt="Cài đặt Orchestrator của Antigravity chọn GPT-6-Luna High làm Orchestrator và Qwen 4 Max High làm Executor kèm các lựa chọn mức thinking effort" width="760" />
</p>

### Chạy model tùy chỉnh trong Antigravity Swarm

Dùng model BYOM như `byom/gpt-6-luna` bên trong `/swarm` song song với các worker Orchestrator gốc.

<p align="center">
  <img src="docs/images/swarm-byom.png" alt="Panel Swarm của Antigravity hiển thị coordinator byom/gpt-6-luna đang chạy cùng các worker gemini-pro-orchestrator-neon" width="720" />
</p>

## Cài đặt & cập nhật

**Linux / macOS:**

```bash
curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | bash
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.ps1 | iex
```

Trình cài đặt tải [binary release mới nhất](https://github.com/minhdevtry/agy-byom/releases/latest), đối chiếu mã băm SHA-256 với `SHA256SUMS.txt` (dừng lại khi lệch trừ khi đặt `AGY_BYOM_SKIP_CHECKSUM=1`), đăng ký dịch vụ nền chạy thuộc user (`systemd --user` trên Linux, `LaunchAgent` trên macOS, Startup trên Windows), cài plugin BYOM Studio và đồng bộ Antigravity App 2.0, IDE cùng CLI — không patch `Antigravity.app`, `app.asar` hay `language_server`, nên cập nhật gọn gàng như một gateway + plugin bên ngoài mà không cần build lại ứng dụng. Trên Windows, `get.ps1` dừng các tiến trình `agy-byom` đang chạy và dời binary bị khóa sang `agy-byom.exe.old` trước khi thay thế để nâng cấp trực tiếp thành công.

> **macOS:** thêm `~/.local/bin` vào `PATH` một lần: `echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc`. Lỗi dịch vụ, shell hook hoặc TLS cục bộ: [docs/TROUBLESHOOTING_MACOS.md](docs/TROUBLESHOOTING_MACOS.md).

**Tự cập nhật an toàn có xác minh (CLI & Studio):**

- **CLI:** chạy `agy-byom update` (hoặc `agy-byom update --yes --json` không tương tác) để tải bản release mới nhất, xác minh mã băm SHA-256 với `SHA256SUMS.txt`, hoán đổi binary an toàn (dùng cơ chế dời file `.old` tránh khóa file trên Windows), làm mới plugin Studio (`install-plugin`), đồng bộ lại Antigravity nếu đang bật, và tự động khởi động lại dịch vụ nền của user.
  - `--check`: kiểm tra bản release mới nhất mà không cài đặt (tương đương `agy-byom check-update`)
  - `--yes` (`-y`): bỏ qua bước hỏi xác nhận tương tác (bắt buộc khi chạy với `--json` để áp dụng cập nhật)
  - `--force`: cài lại ngay cả khi đang ở phiên bản mới nhất
  - `--repo owner/repo`: ghi đè GitHub repository (mặc định là repo chính thức `minhdevtry/agy-byom`; in cảnh báo bảo mật vì binary từ repo bên thứ ba không được dự án chính thức ký/phát hành)
  - `--json`: xuất kết quả JSON cho tự động hóa
- **BYOM Studio (`Advanced` → `Version & updates`):** bấm **Check now** hoặc **Update now** (dùng hộp thoại xác nhận ngay trong app, kèm tùy chọn **Force reinstall (`--force`)** trong *Advanced & build info*). Qua HTTP/Studio, cập nhật luôn dùng repo chính thức được biên dịch sẵn (mặc định `minhdevtry/agy-byom`, hoặc cờ build `UPDATE_REPO`) và từ chối mọi yêu cầu ghi đè repo.
- **Cài đặt & tự làm mới plugin:** cấu hình `update.mode` (`notify` mặc định, hoặc `off`) và `update.checkIntervalHours` (mặc định `6`, phạm vi `1–168` giờ) trong Studio hoặc `config.json`, hoặc đặt `AGY_BYOM_NO_UPDATE_CHECK=1` để tắt hẳn kiểm tra. Các bản release cũng tự động làm mới plugin BYOM Studio đã cài khi `agy-byom serve` khởi động nếu lệch phiên bản, và `byom_status` mang theo object `update` đã cache (`currentVersion`, `latestVersion`, `updateAvailable`, `releaseUrl`) mà không bao giờ chặn khởi động. Bạn vẫn có thể chạy lại câu lệnh `get.sh` / `get.ps1` bất cứ lúc nào để nâng cấp.

## Kết nối provider

### Dùng BYOM Studio

1. Mở **BYOM Studio** → **Connect** và chọn một nguồn:
   - **Add API provider:** chọn preset (OpenAI, OpenAI Responses, Anthropic, OpenRouter, AI/ML API, DeepSeek, Groq, Together, Fireworks, Google AI Studio, Qwen, Z.ai/GLM, Kimi, Kiro, Ollama, LM Studio), nhập Base URL + API key, rồi bấm **Fetch models** và **Test** / **Test tools**.
   - **Kiro subscription:** bấm **+ Sign in to Kiro** (Google, GitHub, AWS Builder ID hoặc IAM Identity Center), dùng lại phiên đăng nhập `kiro-cli` / Kiro IDE sẵn có, hoặc dán API key `ksk_…`, rồi bấm **Fetch models**. Thẻ hiển thị gói của tài khoản và mức dùng credit trực tiếp (`163.47 / 1,000 credits · 16.3% used`) cùng thời điểm reset tiếp theo và nút **Refresh credits**; quota này cũng hiện trong `Usage`.
   - **Detect local:** quét localhost tìm các server Ollama, LM Studio, vLLM hoặc llama.cpp đang chạy.
   - **ChatGPT Sign-in:** **+ Add account** (hoặc **Import `~/.codex`**) → **Fetch & add models**; thêm nhiều tài khoản để xoay vòng tự động.
2. **Save & Apply** — chỉ khởi động lại Antigravity khi panel báo thiết lập trên đĩa đã thay đổi. Dùng **Models** để bật/tắt hằng ngày và **Usage** để xem số liệu cùng quota trực tiếp.

Thích dùng tab trình duyệt? Cùng trang đó được phục vụ tại `http://127.0.0.1:24180/studio` (chỉ loopback).

### Dùng CLI (không tương tác, `--json`)

```bash
agy-byom presets --json                               # danh sách preset provider
agy-byom detect-local --add --sync --json            # tìm & thêm runtime cục bộ
agy-byom add-provider --preset openrouter --api-key-env OPENROUTER_API_KEY \
  --model anthropic/claude-sonnet-4.5 --sync --json  # bí mật qua env, không lưu lịch sử shell
agy-byom test-tools --provider openrouter --model anthropic/claude-sonnet-4.5 --json
agy-byom chatgpt login && agy-byom chatgpt models --add --sync
agy-byom doctor --json                               # sức khỏe, trạng thái sync, probe trực tiếp
agy-byom update --check --json                       # kiểm tra GitHub Releases không cần cài
agy-byom update --yes --json                         # tự cập nhật có xác minh SHA-256 + làm mới plugin + khởi động lại
agy-byom export-config --format json --out config-export.json
agy-byom import-config --file config-export.json --mode merge --sync
```

Chạy `agy-byom presets --json` để xem đầy đủ các preset được hỗ trợ: Anthropic, OpenAI, OpenRouter, AI/ML API, DeepSeek, Groq, Together, Fireworks, Gemini, Qwen/DashScope, Z.ai, Kimi, Kiro, Ollama, LM Studio, vLLM, llama.cpp, ChatGPT, NVIDIA, Mistral/Codestral, Cerebras, SambaNova, SiliconFlow, Novita, Hugging Face, xAI, MiniMax, OpenCode và Workers AI (dùng `--model` nếu preset chưa có model mặc định, và `--account-id` cho Workers AI).

## Proxy cho kết nối ra ngoài (tùy chọn)

Thiết lập tại **BYOM Studio → Advanced → Outbound proxy**, hoặc thêm `proxyUrl` vào mục `server` trong `config.json` (ví dụ: `"proxyUrl": "http://proxy.example.net:8080"`). Hỗ trợ `http://`, `https://`, `socks5://` và `socks5h://`. Go xử lý hai dạng SOCKS giống nhau: proxy phân giải tên máy chủ đích.

Thiết lập này áp dụng cho HTTP client dùng chung của gateway và các lệnh `agy-byom chatgpt`, không áp dụng cho client riêng như trình cập nhật hoặc cấu hình mạng của Antigravity. URL đã đặt được ưu tiên hơn `HTTP_PROXY` và `HTTPS_PROXY`; để trống để dùng thiết lập proxy môi trường của Go. Địa chỉ loopback luôn kết nối trực tiếp; dùng `NO_PROXY` để loại trừ các đích khác, kể cả tên máy chủ kèm cổng và dải IP.

**Save & Apply** cập nhật proxy mà không cần khởi động lại. Nếu sửa tệp cấu hình thủ công, hãy tải lại cấu hình hoặc khởi động lại gateway. Mật khẩu proxy được che trong Studio và API cấu hình, nhưng vẫn lưu trong tệp cấu hình cục bộ nếu được cung cấp. Bản xuất đã ẩn thông tin nhạy cảm không chứa thiết lập proxy; thao tác nhập giữ nguyên giá trị cục bộ hiện tại.

## Các lệnh CLI

Mọi lệnh đều có tiền tố `agy-byom`:

| Lệnh | Chức năng |
|---|---|
| `serve` | Chạy gateway loopback (`127.0.0.1:24180`) |
| `presets [--json]` | Liệt kê các preset provider khả dụng |
| `settings [--proxy-url url\|--clear-proxy] [--fallback-on-statuses list] [--hide\|--unhide provider/model] [--sync] [--json]` | Xem hoặc đổi proxy đi ra, mã lỗi fallback bổ sung và model ẩn (`add-provider --hidden` ẩn model mới thêm) |
| `add-provider` / `detect-local [--add] [--sync]` | Thêm provider / quét runtime cục bộ không cần tương tác (`--account-id` cho Workers AI; `--reasoning on --efforts low,medium,high --default-effort high` cho model có reasoning mà không có preset) |
| `export-config` / `import-config` | Xuất cấu hình đã ẩn bí mật (JSON/base64); nhập theo chế độ merge hoặc replace |
| `test-tools --provider <id>` | Kiểm tra function calling theo đúng định dạng tool của Antigravity |
| `chatgpt <login\|status\|models\|use\|logout>` | Quản lý tài khoản ChatGPT OAuth, xoay vòng pool và model |
| `agy [--model ...]` | Phiên `agy` CLI tách biệt, định tuyến qua gateway |
| `sync-antigravity [--remove] [--unlock-orchestrator]` | Áp dụng hoặc gỡ tích hợp trên App 2.0, IDE và CLI |
| `status` / `doctor [--json]` / `check-update` | Trạng thái chạy, probe upstream và kiểm tra cập nhật |
| `update [--check] [--yes] [--force] [--repo owner/repo] [--json]` | Tự cập nhật có xác minh SHA-256, làm mới plugin và khởi động lại dịch vụ |
| `install` / `uninstall [--purge]` / `install-plugin` | Quản lý dịch vụ, tích hợp và plugin Studio |
| `mcp` | MCP server stdio hoàn toàn chỉ đọc (`byom_status`, `byom_stats`, `byom_routes`, `byom_models`) |

## Tùy chọn dùng BYOM làm Orchestrator

Một số tier tài khoản Antigravity không có entry model Orchestrator gốc. Tùy chọn **mặc định tắt** này thêm một entry `gemini-pro-orchestrator` chạy bằng BYOM để workflow Orchestrator và `/swarm` chạy trên các model bạn đã cấu hình. Bật bằng một trong các cách:

- **BYOM Studio** → *Advanced* → **Unlock Orchestrator mode (free tiers)** → *Save & Apply*, rồi khởi động lại Antigravity.
- **CLI:** `agy-byom sync-antigravity --unlock-orchestrator` (`=false` để tắt; cũng có trên `agy-byom install`).
- **Config:** `antigravity.unlockOrchestrator: true` trong config vault (`~/.config/agy-byom/config.json` trên Linux, `~/Library/Application Support/agy-byom/config.json` trên macOS).

Khi bật, model BYOM đứng đầu danh sách vai trò Orchestrator/Executor — cả hai slot tự mặc định về model của bạn, không cần chỉnh tay — và row **Orchestrator** cùng *Orchestrator Settings* hiện ra; model gốc vẫn chọn được. Inference được route tới provider bạn cấu hình: không OAuth token Google nào bị đọc, và không quota model Google nào bị tiêu thụ.

## Kiến trúc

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

Chi tiết kỹ thuật, cơ chế bảo mật và các bất biến giao thức: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) và [docs/CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md).

## Tự build từ mã nguồn & đóng góp

Cần Go 1.26+.

```bash
git clone https://github.com/minhdevtry/agy-byom.git && cd agy-byom

make sync-plugin        # biên dịch Studio src/ -> ui.html và đồng bộ plugin/ vào internal/plugin/dist/ (loại trừ src/)
make check              # gofmt, kiểm tra i18n Studio, diff plugin, go vet, cú pháp JS + shell
make install-local      # build và cài vào ~/.local/bin/agy-byom (có thể đặt UPDATE_REPO=owner/repo lúc build)
agy-byom install-plugin --source ./plugin   # cài plugin BYOM Studio cho bản build cục bộ
make cross              # cross-compile các binary release + SHA256SUMS.txt vào dist/
```

`make install-local` và `make cross` tự chạy `make sync-plugin` giúp bạn. Sau khi nâng cấp binary, chạy lại `agy-byom install` (hoặc `agy-byom sync-antigravity`) để shell hook được sinh lại từ code mới.

**Rất hoan nghênh pull request** — preset provider, sửa lỗi giao thức, công cụ chẩn đoán và cải thiện giao diện:

1. Fork repo và tạo nhánh mới từ `main`.
2. Chạy `make sync-plugin && make check && go test -race -count=1 ./...` trước khi mở pull request.
3. Giữ mỗi pull request gọn gàng và kèm test cho các thay đổi về giao thức, xác thực hoặc đồng bộ.

Về báo lỗi (GitHub, email, hoặc qua AI agent của bạn), xem [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md) và [LLM_GUIDE.md](LLM_GUIDE.md).

## Người đóng góp

Cảm ơn tất cả những người đã đóng góp code, chẩn đoán kỹ thuật và báo lỗi:

- [MinhBienK2](https://github.com/MinhBienK2) — hỗ trợ Orchestrator/Executor tùy chọn ([PR #1](https://github.com/minhdevtry/agy-byom/pull/1))
- [Talya1412](https://github.com/Talya1412) — tùy chọn cấu hình `antigravity.extraOrchestrators` ([PR #3](https://github.com/minhdevtry/agy-byom/pull/3)), mở rộng effort `max`/`ultra` & 979 slot catalog ([PR #13](https://github.com/minhdevtry/agy-byom/pull/13)), định tuyến riêng theo từng chế độ subagent kèm giao diện Studio ([PR #14](https://github.com/minhdevtry/agy-byom/pull/14)), bộ preset mở rộng, discovery phân trang, chuyển cấu hình ẩn bí mật, bảng giá/cắt ngữ cảnh, `byom_models` & gia cố Windows ([PR #18](https://github.com/minhdevtry/agy-byom/pull/18)), self-updater có xác thực SHA-256, rollback cài plugin, `Store.Reload`, bảng giá một phần & Studio song ngữ EN/VI ([PR #27](https://github.com/minhdevtry/agy-byom/pull/27)), hộp thoại xác nhận trong app cho BYOM Studio ([PR #28](https://github.com/minhdevtry/agy-byom/pull/28)), và header session OpenCode Go cùng sửa CI đa hệ điều hành ([PR #32](https://github.com/minhdevtry/agy-byom/pull/32))
- [lorianlee98-spec](https://github.com/lorianlee98-spec) — prefix `developer` cache được cho GPT-6.2 Codex ([PR #17](https://github.com/minhdevtry/agy-byom/pull/17)) và context window đúng theo từng model BYOM trong Antigravity ([PR #40](https://github.com/minhdevtry/agy-byom/pull/40))
- [monkira99](https://github.com/monkira99) — provider Kiro subscription, đăng nhập, credit và `/studio` trên trình duyệt ([PR #6](https://github.com/minhdevtry/agy-byom/pull/6))
- [HuyVibeCode](https://github.com/HuyVibeCode) — chẩn đoán lỗi kẹt catalog upstream trên CloudCode ([Issue #4](https://github.com/minhdevtry/agy-byom/issues/4))
- [DoNguyenHoangNhan](https://github.com/DoNguyenHoangNhan) — định tuyến model Gemini gốc, preset Google AI Studio và chẩn đoán model picker ([Issue #5](https://github.com/minhdevtry/agy-byom/issues/5))
- [Svarkovsky](https://github.com/Svarkovsky) — chẩn đoán TLS gRPC `voice-rap` và ma trận kiểm thử ([Issue #7](https://github.com/minhdevtry/agy-byom/issues/7))
- [dangtai111325](https://github.com/dangtai111325) — chẩn đoán lỗi HTTP 400 trên Anthropic Messages khi dùng DeepSeek Executor ([Issue #15](https://github.com/minhdevtry/agy-byom/issues/15))
- [alcantaraw](https://github.com/alcantaraw) — đề xuất tùy chọn giữ `reasoning_content` (Preserve Thinking) cho OpenAI-compatible ([Issue #16](https://github.com/minhdevtry/agy-byom/issues/16)), và model ẩn, mã lỗi fallback tùy chỉnh cùng chặn fallback dây chuyền ([PR #37](https://github.com/minhdevtry/agy-byom/pull/37))
- [Bascter-Main](https://github.com/Bascter-Main) — proxy đi ra tùy chỉnh `server.proxyUrl` ([PR #30](https://github.com/minhdevtry/agy-byom/pull/30))
- [Dev-priyaa](https://github.com/Dev-priyaa) — sửa `get.ps1` cho Windows PowerShell 5.1 và file chạy CRLF ([PR #35](https://github.com/minhdevtry/agy-byom/pull/35))
- [Lookoff-AIMLAPI](https://github.com/Lookoff-AIMLAPI) — preset provider AI/ML API ([PR #33](https://github.com/minhdevtry/agy-byom/pull/33))
- [ThucVan](https://github.com/ThucVan) — fallback CloudCode sang host phụ khi gặp `429` ([PR #39](https://github.com/minhdevtry/agy-byom/pull/39))
- [GoodlPlus](https://github.com/GoodlPlus) — giữ chữ ký tool call của Gemini qua Chat Completions ([PR #41](https://github.com/minhdevtry/agy-byom/pull/41))
- [G0-0000](https://github.com/G0-0000) — cờ reasoning/effort cho `add-provider` ([PR #43](https://github.com/minhdevtry/agy-byom/pull/43))
- [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN) — đề xuất cho transport upstream theo `HTTP_PROXY` và test hồi quy ([PR #38](https://github.com/minhdevtry/agy-byom/pull/38))
- [khoalx18](https://github.com/khoalx18) — chẩn đoán lỗi `MissingSessionID` của OpenCode Go ([Issue #31](https://github.com/minhdevtry/agy-byom/issues/31))
- [NVUAcademy](https://github.com/NVUAcademy) — chẩn đoán lỗi trình cài trên Windows PowerShell 5.1 ([Issue #34](https://github.com/minhdevtry/agy-byom/issues/34))

## Tác giả, liên hệ & giấy phép

- **Tác giả & duy trì:** [minhdevtry](https://github.com/minhdevtry) (`https://github.com/minhdevtry`) · Facebook: [facebook.com/minhdevtry](https://facebook.com/minhdevtry)
- **Báo lỗi không cần GitHub:** gửi email tới `minhdevtry+bug@gmail.com` — xem [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md)
- **Phân phối:** binary build sẵn cho Linux, macOS và Windows trên [GitHub Releases](https://github.com/minhdevtry/agy-byom/releases) kèm `SHA256SUMS.txt`; tự do sử dụng, chỉnh sửa, đóng gói và phân phối lại theo giấy phép MIT (giữ lại thông báo bản quyền gốc và file giấy phép).
- **Giấy phép:** [MIT](LICENSE)