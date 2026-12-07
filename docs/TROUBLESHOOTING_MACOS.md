# macOS Troubleshooting

Known macOS failure modes for `agy-byom`, with symptoms, causes, diagnostics, and workarounds. The symptoms and read-only diagnostics were reproduced and verified on a real Mac (macOS 14.7, Intel, stock toolchain: bash 3.2, zsh 5.9, LibreSSL 3.3.6); the `doctor` and `uninstall` behaviour described here is the current implementation. If a fix for your version has already shipped, the symptom simply will not occur — the diagnostics below are still useful.

> All diagnostic commands here are **read-only**. Commands that change state are marked as workarounds.

## 1. The install one-liner stops silently on a stock Mac (releases ≤ v1.4.0 only)

**Symptom.** On releases up to v1.4.0, `curl -fsSL …/get.sh | bash` printed only:

```
==> Installing agy-byom (latest, darwin/amd64)...
```

and exited (code 127). No error message, no `✓ Checksum verified`, nothing installed in `~/.local/bin`.

**Cause.** Stock macOS has no `sha256sum` (it ships `/usr/bin/shasum` instead). In the old `get.sh`, `set -euo pipefail` turned the missing-command exit 127 of the checksum pipeline into a fatal error *before* the intended `shasum` fallback could run, and the "command not found" message was swallowed by `2>/dev/null`, so the death was silent. Machines with Homebrew `coreutils` on `PATH` were not affected — which is also why GitHub's macOS CI runners never caught it.

**Status.** This is fixed. Current releases fall back to `shasum -a 256` when `sha256sum` is missing, and if *no* SHA-256 tool exists at all they fail closed with a clear message instead of installing an unverified binary:

```
No SHA-256 tool found (need sha256sum or shasum) — refusing to install an unverified binary.
```

**Diagnostics (read-only).**

```bash
agy-byom --version
# Confirm the installer has a usable hasher:
command -v sha256sum || command -v shasum
```

**Workarounds (only if you are still on ≤ v1.4.0).**

1. **Build from source** (needs Go 1.26+):
   ```bash
   git clone https://github.com/minhdevtry/agy-byom.git && cd agy-byom
   ./install.sh
   ```
2. Install GNU coreutils (`brew install coreutils`) so `sha256sum` exists, then re-run the one-liner.
3. Skip the checksum step (installs **without integrity verification** — not recommended):
   ```bash
   curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | AGY_BYOM_SKIP_CHECKSUM=1 bash
   ```

## 2. `agy-byom: command not found` after installing

**Symptom.** The install succeeded, but a new terminal cannot find `agy-byom`.

**Cause.** The binary installs to `~/.local/bin`, which is **not** in the default macOS `PATH` (`/usr/bin:/bin:/usr/sbin:/sbin` plus `path_helper` entries). The installer prints an `export PATH=…` hint, but that only affects the current shell. (The Windows installer adds its bin dir to the user PATH permanently; the macOS and Linux scripts do not.)

**Diagnostics (read-only).**

```bash
echo "$PATH"
ls -l ~/.local/bin/agy-byom
```

**Workaround.** Persist it in your shell RC (zsh is the macOS default):

```bash
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc
```

If you use a custom `$ZDOTDIR`, put the line in `$ZDOTDIR/.zshrc` instead:

```bash
echo 'export PATH="$HOME/.local/bin:$PATH"' >> "${ZDOTDIR:-$HOME}/.zshrc" && source "${ZDOTDIR:-$HOME}/.zshrc"
```

## 3. Gateway does not survive reboot / LaunchAgent state

**Symptom.** `agy-byom doctor --json` reports `gatewayOnline: true`, yet after logout/reboot the gateway is gone — or a stale/misconfigured LaunchAgent goes unnoticed.

**Cause.** A gateway you started manually with `agy-byom serve` answers the same `/healthz` probe as a properly supervised LaunchAgent, so liveness alone cannot distinguish the two.

**Start here (read-only).** `agy-byom doctor --json` inspects the LaunchAgent on macOS and reports it in the `[LaunchAgent]` section (the `launchd` key in `--json`): whether the plist exists, whether it passes `plutil -lint`, whether the job is loaded, and the job's state, PID, last exit code, run count, and log size. The inspection is **read-only and informational**: it never changes the doctor's exit code, and it does not run on Linux or Windows.

```bash
agy-byom doctor --json | jq '.launchd'
agy-byom doctor            # human-readable [LaunchAgent] section
```

**Diagnostics (read-only, deeper drill-down).**

```bash
launchctl print gui/$(id -u)/io.agy.byom   # state, pid, last exit code, runs
launchctl list io.agy.byom                 # PID + LastExitStatus summary
plutil -lint ~/Library/LaunchAgents/io.agy.byom.plist
```

Healthy output shows `state = running`, `last exit code = 0`, and `properties = keepalive | runatload`. Notes:

- The agent lives in the **GUI (Aqua) session**: installing from a pure SSH session can fail `launchctl bootstrap` ("Domain does not support specified action" / "Could not find specified service"). Run `agy-byom install` from a Terminal inside a logged-in desktop session.
- launchd's default PATH for the agent is `/usr/bin:/bin:/usr/sbin:/sbin` — no `~/.local/bin`, no Homebrew. The plist uses an absolute binary path so the gateway itself is fine; tools it shells out to may see a different PATH than your terminal.
- `runs` climbing while `PID` flickers and `LastExitStatus` is nonzero means a crash-loop (see §5).

## 4. Antigravity IDE 2.9+ requests are not routed (stale shell hook)

**Symptom.** The Antigravity app works, but Antigravity IDE 2.9+ ignores BYOM routing; or the injected environment behaves differently than the current docs describe.

**Cause.** The generated hook `~/Library/Application Support/agy-byom/env.sh` is a snapshot from whenever sync last ran. Hooks generated by v1.4.0 lack the `VSCODE_RESOLVING_ENVIRONMENT` branch that routes Antigravity IDE 2.9+ launches (added after that release). A gateway process kept running across a binary upgrade also keeps serving the old hook until the next sync.

**Diagnostics (read-only).**

```bash
grep -c VSCODE "$HOME/Library/Application Support/agy-byom/env.sh"   # 0 = pre-IDE hook
agy-byom --version
```

**Workaround.** After upgrading the binary, re-run:

```bash
agy-byom install    # or: agy-byom sync-antigravity
```

Both regenerate `env.sh` from the current binary (when at least one BYOM model is enabled). A running gateway keeps serving the previous hook until then. Then restart Antigravity.

## 5. Crash-loop / gateway restarts repeatedly

**Symptom.** `~/Library/Logs/agy-byom.log` fills with repeating startup banners (`agy-byom vX.Y.Z listening on http://127.0.0.1:24180`) with nothing in between.

**Cause.** The LaunchAgent sets `KeepAlive=true` unconditionally: launchd respawns the binary even after a clean exit, throttled only by the 10 s minimum runtime. The log is **never rotated** (no newsyslog/logrotate config, no in-app rotation). A binary that exits immediately — e.g. because port 24180 is already taken by a manually started `agy-byom serve` — becomes a permanent respawn loop appending to the log.

**Diagnostics (read-only).**

```bash
ls -l ~/Library/Logs/agy-byom.log
tail -20 ~/Library/Logs/agy-byom.log
launchctl list io.agy.byom    # nonzero LastExitStatus between respawns = crash-loop
agy-byom doctor --json | jq '.launchd'   # runs / pid / lastExitCode / logSizeBytes
```

**Workaround.** Find and stop the competing process (often a manual `serve` in another terminal), or fix the underlying bind/config error, then let launchd respawn cleanly. Truncate the log if it grew large (`: > ~/Library/Logs/agy-byom.log` — this removes log history only).

## 6. TLS verification fails for some HTTPS sites only while the hook is active (Keychain vs PEM)

**Symptom.** Inside Antigravity-launched shells, a Go/Python/curl client rejects a certificate that Safari/Chrome on the same Mac accept — typically a corporate/MDM-installed CA, or a site chaining to a newer root (e.g. ISRG Root X2, newer Sectigo/GlobalSign roots).

**Cause.** macOS has **two independent trust stores**. The shell hook exports `SSL_CERT_FILE` pointing at `~/Library/Application Support/agy-byom/certs/ca-bundle.pem`, which is built from `/etc/ssl/cert.pem` (a static LibreSSL-shipped PEM snapshot) plus the local agy-byom CA. It does **not** include Keychain trust: on the surveyed machine 43 root subjects trusted by the Keychain were absent from the PEM bundle, and any corporate CA added to the Keychain suffers the same loss. Conversely, Security.framework clients (Safari, Chromium) ignore `SSL_CERT_FILE` entirely — they never trust the local CA (it is deliberately not installed into the Keychain) and are unaffected by the bundle.

**Diagnostics (read-only).**

```bash
# Does the bundle verify the failing chain?
openssl verify -CAfile "$HOME/Library/Application Support/agy-byom/certs/ca-bundle.pem" chain.pem
# Is the CA in the Keychain but not the bundle?
security find-certificate -a -c "CA name" -p /Library/Keychains/System.keychain
# Report the divergence (macOS only, read-only, informational)
agy-byom doctor --json | jq '.trustStore'
```

`doctor` reports this gap under the `[Trust Store]` section (`trustStore` key in `--json`): how many certificates the bundle holds, how many the Keychain holds, and how many Keychain-only CAs are missing from the bundle. It never affects the doctor exit code.

Note: stock macOS `openssl` is LibreSSL — some OpenSSL flags (`-verify_hostname`, `-verify_ip`) don't exist there.

**Workaround.** Append the missing CA (export it by name) to the bundle:

```bash
security find-certificate -a -p -c "Your Corporate Root CA" /Library/Keychains/System.keychain >> \
  "$HOME/Library/Application Support/agy-byom/certs/ca-bundle.pem"
```

Caveats: this trusts the CA for `SSL_CERT_FILE` consumers even if it is explicitly distrusted in Keychain Access — only append CAs you actually trust; and `agy-byom install` rebuilds the bundle, so re-append after reinstalling. Your original `SSL_CERT_FILE` (if any) is saved as `AGY_BYOM_ORIG_SSL_CERT_FILE` and restored in child terminals.

## 7. Scripts launched with `zsh -c` still point at the local proxy

**Symptom.** A tool/IDE/task runner executes `zsh -c '…'` and the script sees `CLOUD_CODE_URL=http://127.0.0.1:24180` (and friends), even though interactive terminals inside Antigravity are clean.

**Cause.** The scrub lives in the hook sourced from `.zlogin` (login shells) and `.zshrc` (interactive shells). A non-login, non-interactive `zsh -c` reads **neither** file, so inherited proxy variables survive unscrubbed. This is a documented design limitation, not a quoting bug; a `.zshenv` hook would cover every zsh but fires in all shells (including `scp`/`rsync` sessions), so it is deliberately not installed.

**Diagnostics (read-only).**

```bash
echo "${ZDOTDIR:-$HOME}"
grep -n "AGY_BYOM" "${ZDOTDIR:-$HOME}/.zlogin" "${ZDOTDIR:-$HOME}/.zshrc" 2>/dev/null
```

**Workaround.** In scripts that must not use the proxy, unset the variables explicitly:

```bash
unset CLOUD_CODE_URL GOOGLE_GEMINI_BASE_URL AICODE_ENDPOINT_URL GEMINI_API_KEY SSL_CERT_FILE
```

or honor the `JETSKI_MCP_ENV_RESTORE_PREFIX` / `JETSKI_MCP_ENV_RESTORE_VARS` hints (the Antigravity MCP launcher uses these to restore originals for processes it spawns).

## 8. `uninstall` reported removal but the gateway is still running

**Symptom.** After `agy-byom uninstall`, `launchctl list io.agy.byom` still shows the job, or the uninstall command failed with an error naming the plist path.

**Cause.** `agy-byom uninstall` (on macOS) runs `launchctl bootout` and `launchctl unload`, then **verifies** that the job is really gone with `launchctl print`. If the job is still loaded — or the launchd domain is unreachable (for example, no GUI session), so the state cannot be verified — the uninstall **keeps the plist**, returns an error that names the plist path and the manual `launchctl bootout gui/<uid>/io.agy.byom` command, and does not claim success. The plist is removed only after the unload is confirmed.

**Diagnostics (read-only).**

```bash
launchctl list io.agy.byom
launchctl print gui/$(id -u)/io.agy.byom
ls -l ~/Library/LaunchAgents/io.agy.byom.plist
```

**Workaround.** Boot the job out **by label** (works even when the plist is gone):

```bash
launchctl bootout gui/$(id -u)/io.agy.byom
```

Then re-check `launchctl list io.agy.byom` — "Could not find service" is the expected clean state. Settings/RC cleanup is separate: uninstall strips only the agy-byom marker blocks and owned JSON entries; the one-time `.agy-byom.bak` backups remain beside each modified file if you want to inspect the pre-install state.

## Update notifications

macOS uses the same `get.sh` update path as Linux — there is no separate macOS-specific update mechanism. Re-running the installer (or `agy-byom install`) is what refreshes the binary, the LaunchAgent, and the generated shell hook.

---

### Quick health check (all read-only)

```bash
agy-byom doctor --json                                  # gateway/sync/providers + launchd + trust store
agy-byom doctor                                         # same, human-readable [LaunchAgent] / [Trust Store]
launchctl print gui/$(id -u)/io.agy.byom | head -30       # service state
plutil -lint ~/Library/LaunchAgents/io.agy.byom.plist     # plist sanity
tail -5 ~/Library/Logs/agy-byom.log                       # recent gateway output
grep -c VSCODE "$HOME/Library/Application Support/agy-byom/env.sh"  # hook freshness
curl -fsS http://127.0.0.1:24180/healthz                  # liveness
```
