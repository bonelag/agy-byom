package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestStudioBuildScriptAndLocaleContracts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to run Studio build checks")
	}

	cmd := exec.Command(node, "../../scripts/build_studio.mjs", "--check")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build_studio.mjs --check failed: %v\n%s", err, out)
	}

	// Verify src/ is excluded from embedded internal/plugin/dist.
	if _, err := os.Stat(filepath.FromSlash("../../internal/plugin/dist/sidecars/byom_studio/src")); !os.IsNotExist(err) {
		t.Fatalf("internal/plugin/dist/sidecars/byom_studio/src must not exist in embedded assets (err=%v)", err)
	}

	uiBytes, err := os.ReadFile(filepath.FromSlash("../../plugin/sidecars/byom_studio/ui.html"))
	if err != nil {
		t.Fatalf("read ui.html: %v", err)
	}
	uiStr := string(uiBytes)
	const wantHeader = "<!-- Generated from plugin/sidecars/byom_studio/src/ by scripts/build_studio.mjs — edit src/ and run make sync-plugin -->"
	if !strings.HasPrefix(uiStr, "<!DOCTYPE html>\n"+wantHeader+"\n") {
		t.Fatalf("ui.html missing expected generated header comment")
	}

	// Verify Vietnamese natural terminology and zero hash keys in locale files.
	viRaw, err := os.ReadFile(filepath.FromSlash("../../plugin/sidecars/byom_studio/src/vi.json"))
	if err != nil {
		t.Fatalf("read vi.json: %v", err)
	}
	var viMap map[string]string
	if err := json.Unmarshal(viRaw, &viMap); err != nil {
		t.Fatalf("parse vi.json: %v", err)
	}
	forbiddenVI := regexp.MustCompile(`(?i)mô hình|tác tử phụ|tín dụng|khỏe mạnh`)
	hashKeyRe := regexp.MustCompile(`^(static|dynamic)\.[0-9a-f]{8,}$`)
	for k, v := range viMap {
		if hashKeyRe.MatchString(k) {
			t.Errorf("hash key found in vi.json: %s", k)
		}
		if forbiddenVI.MatchString(v) {
			t.Errorf("forbidden literal translation in vi.json key %q: %q", k, v)
		}
	}
}

func TestStudioI18nDefaultSwitchingAndRendering(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio i18n script")
	}

	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');

// Ensure window.confirm appears only once (inside confirmAction fallback).
assert.strictEqual((source.match(/\bwindow\.confirm\s*\(/g) || []).length, 1);

const makeClassList = (initial = []) => {
  const set = new Set(initial);
  return {
    add(...xs) { for (const x of xs) set.add(x); },
    remove(...xs) { for (const x of xs) set.delete(x); },
    toggle(c, force) {
      if (force === undefined) { if (set.has(c)) set.delete(c); else set.add(c); }
      else if (force) set.add(c);
      else set.delete(c);
    },
    contains(c) { return set.has(c); },
  };
};

const makeEl = (id = '', extra = {}) => ({
  id,
  tagName: extra.tagName || 'DIV',
  type: extra.type || 'text',
  value: extra.value || '',
  checked: !!extra.checked,
  disabled: false,
  hidden: !!extra.hidden,
  inert: false,
  href: '',
  textContent: extra.textContent || '',
  innerHTML: '',
  dataset: extra.dataset || {},
  attrs: extra.attrs || {},
  style: {},
  listeners: {},
  classList: makeClassList(extra.classes || []),
  className: (extra.classes || []).join(' '),
  setAttribute(k, v) { this.attrs[k] = String(v); },
  getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
  removeAttribute(k) { delete this.attrs[k]; },
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); },
  removeEventListener(k, fn) { this.listeners[k] = (this.listeners[k] || []).filter((f) => f !== fn); },
  dispatch(k, ev = {}) { for (const fn of [...(this.listeners[k] || [])]) fn(ev); },
  querySelector() { return null; },
  querySelectorAll() { return []; },
  closest() { return null; },
  contains() { return false; },
  focus() {},
});

// Parse all static data-i18n* attributes from ui.html markup before <script>.
const htmlPart = html.slice(0, html.indexOf('<script>'));
const staticNodes = [];
for (const m of htmlPart.matchAll(/<([a-z0-9-]+)\b([^>]*\bdata-i18n[^>]*)>/gi)) {
  const attrs = {};
  for (const a of m[2].matchAll(/\b(id|data-i18n|data-i18n-placeholder|data-i18n-title|data-i18n-aria-label)\s*=\s*"([^"]*)"/g)) {
    attrs[a[1]] = a[2];
  }
  staticNodes.push(makeEl(attrs.id || '', { attrs }));
}

const byId = {};
for (const n of staticNodes) if (n.id) byId[n.id] = n;

const ensure = (id, extra = {}) => (byId[id] ||= makeEl(id, extra));
for (const id of [
  'status-pill', 'status-label', 'btn-save', 'btn-theme', 'alerts', 'alert-offline', 'alert-offline-msg',
  'alert-welcome', 'alert-pending', 'alert-pending-title', 'alert-pending-text', 'btn-pending-apply',
  'alert-restart', 'alert-restart-text', 'update-banner', 'update-banner-title', 'update-banner-text',
  'update-banner-cmd', 'btn-update-release', 'update-version-badge', 'update-status-line',
  'update-card-release', 'update-apply-status', 'btn-apply-update', 'update-build-meta', 'update-mode',
  'update-interval-hours', 'update-force', 'kiro-signin-badge', 'kiro-status', 'btn-kiro-signout',
  'chatgpt-accounts', 'chatgpt-pool-ready', 'chatgpt-pool-strategy', 'chatgpt-pool-sticky',
  'chatgpt-sticky-wrap', 'btn-chatgpt-reset-cooldowns', 'models-catalog', 'catalog-count',
  'providers-list', 'usage-providers', 'usage-prov-summary', 'btn-refresh-quota',
  'k-req', 'k-err', 'k-cache', 'k-ctok', 'k-lat', 'k-ttft', 'k-save', 'k-csave', 'k-est-cost',
  'ctx-mod', 'ctx-txt', 'ctx-bar', 'chart-wrap', 'feed-list', 'sync-status-box', 'agy-snippet',
  'rt-default', 'rt-flash', 'rt-flash-lite', 'rt-pro', 'rt-bg-model', 'rt-mm-model',
  'rt-bg-guard', 'rt-bg-effort', 'rt-compaction-effort', 'rt-mm-route', 'rt-fallback-enabled',
  'rt-fallback-order', 'rt-prompt-cache', 'rt-subagent-enabled', 'rt-subagent-count', 'rt-subagent-grid',
  'rt-subagent-auto', 'rt-subagent-reset', 'gd-rpm', 'gd-concurrent', 'gd-breaker-limit',
  'gd-breaker-cooldown', 'gd-retries', 'srv-port', 'srv-allow-lan', 'agy-settings-path', 'agy-prefix',
  'agy-ide-settings-path', 'agy-unlock-orch', 'agy-enable-trim',
  'confirm-backdrop', 'confirm-title', 'confirm-msg', 'confirm-ok', 'confirm-cancel',
]) ensure(id, { hidden: id === 'confirm-backdrop' || id === 'update-banner' });

const studioShell = makeEl('studio');
const langEnBtn = makeEl('', { dataset: { lang: 'en' } });
const langViBtn = makeEl('', { dataset: { lang: 'vi' } });
const langZhBtn = makeEl('', { dataset: { lang: 'zh' } });
const langToggle = ensure('lang-toggle');
langToggle.querySelectorAll = () => [langEnBtn, langViBtn, langZhBtn];

const subGrid = byId['rt-subagent-grid'];
subGrid.querySelectorAll = () => [];
const subRouting = ensure('sub-routing');
const subIntegration = ensure('sub-integration');
const panelAdvanced = ensure('panel-advanced');
subRouting.querySelectorAll = () => [byId['rt-compaction-effort']];
subIntegration.querySelectorAll = () => [];
panelAdvanced.querySelectorAll = () => [byId['agy-enable-trim']];

const store = {};
const localStorage = {
  getItem(k) { return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; },
  setItem(k, v) { store[k] = String(v); },
  removeItem(k) { delete store[k]; },
};

const docListeners = {};
const doc = {
  documentElement: { lang: 'en', dataset: {}, style: {} },
  activeElement: null,
  contains: () => true,
  getElementById: (id) => byId[id] || null,
  querySelector: (s) => {
    if (s === '.studio') return studioShell;
    if (s.startsWith('#')) return ensure(s.slice(1));
    return null;
  },
  querySelectorAll: (s) => {
    if (s === '[data-i18n]') return staticNodes.filter((n) => n.attrs['data-i18n']);
    if (s === '[data-i18n-placeholder]') return staticNodes.filter((n) => n.attrs['data-i18n-placeholder']);
    if (s === '[data-i18n-title]') return staticNodes.filter((n) => n.attrs['data-i18n-title']);
    if (s === '[data-i18n-aria-label]') return staticNodes.filter((n) => n.attrs['data-i18n-aria-label']);
    if (s === '#lang-toggle .seg-btn') return [langEnBtn, langViBtn];
    return [];
  },
  addEventListener(k, fn) { (docListeners[k] ||= []).push(fn); },
  removeEventListener(k, fn) { docListeners[k] = (docListeners[k] || []).filter((f) => f !== fn); },
};

const ctx = {
  console,
  setInterval: () => {},
  setTimeout: () => {},
  localStorage,
  document: doc,
  window: { navigator: { language: 'vi-VN' } },
  navigator: { language: 'vi-VN' },
};

vm.runInNewContext(source + '\nglobalThis.test = { I18N, state, t, applyI18n, setLang, confirmAction, renderHeaderAndAlerts, renderUsage, renderProviders, renderRoutingForm, renderIntegration, renderChatGPTAccounts, renderKiroAccount };', ctx);

const { I18N, state, t, applyI18n, setLang, confirmAction, renderHeaderAndAlerts, renderUsage, renderProviders, renderRoutingForm, renderIntegration, renderChatGPTAccounts, renderKiroAccount } = ctx.test;

// 1. Default must be 'en' even when navigator.language is 'vi-VN' and localStorage is empty.
assert.strictEqual(state.lang, 'en');
assert.strictEqual(localStorage.getItem('byom_studio_lang'), null);

// 2. Offline mode (state.overview = null): switching EN -> VI -> EN updates all surfaces without throwing.
state.overview = null;
state.offline = true;
state.offlineError = 'connection refused';
state.updateStatus = { ok: true, currentVersion: '1.5.2', officialRepo: 'minhdevtry/agy-byom', build: { origin: 'release', vcsRevision: '1234567' } };

setLang('vi');
assert.strictEqual(state.lang, 'vi');
assert.strictEqual(doc.documentElement.lang, 'vi');
assert.strictEqual(localStorage.getItem('byom_studio_lang'), 'vi');
assert.strictEqual(byId['status-label'].textContent, 'Ngoại tuyến');
assert.ok(byId['update-status-line'].textContent.startsWith('Phiên bản đã cài: v1.5.2'));
assert.strictEqual(byId['btn-apply-update'].textContent, 'Cập nhật ngay');
assert.strictEqual(byId['kiro-status'].textContent, 'Gateway ngoại tuyến');
assert.ok(byId['chatgpt-accounts'].textContent.includes('Gateway ngoại tuyến'));
assert.ok(byId['providers-list'].innerHTML.includes('Chưa có provider nào'));
assert.ok(byId['k-est-cost'].textContent.includes('Chi phí ước tính'));
assert.strictEqual(byId['ctx-mod'].textContent, 'Chờ');
assert.ok(byId['chart-wrap'].innerHTML.includes('Chưa ghi nhận lưu lượng'));
assert.strictEqual(byId['sync-status-box'].textContent, 'Gateway ngoại tuyến');
assert.strictEqual(byId['tabbtn-usage'].textContent, 'Thống kê');

setLang('en');
assert.strictEqual(state.lang, 'en');
assert.strictEqual(doc.documentElement.lang, 'en');
assert.strictEqual(localStorage.getItem('byom_studio_lang'), 'en');
assert.strictEqual(byId['status-label'].textContent, 'Offline');
assert.ok(byId['update-status-line'].textContent.startsWith('Installed version: v1.5.2'));
assert.strictEqual(byId['btn-apply-update'].textContent, 'Update now');
assert.strictEqual(byId['ctx-mod'].textContent, 'Idle');
assert.strictEqual(byId['tabbtn-usage'].textContent, 'Usage');

// 3. Online mode: switching EN -> VI -> EN updates catalog, accounts, Kiro, usage, routing, update banner/card, and confirmAction.
state.offline = false;
state.offlineError = '';
state.config = {
  providers: [{ id: 'p1', name: 'OpenRouter', enabled: true, api: 'openai-compatible', auth: 'bearer', baseUrl: 'https://openrouter.ai/api/v1', models: [{ id: 'm1', name: 'Model One', enabled: true, contextWindow: 128000 }] }],
  routing: { compactionEffort: 'low' },
  guardrails: {},
  server: {},
  antigravity: { enableContextTrim: true },
  update: { mode: 'notify', checkIntervalHours: 6 },
};
state.overview = {
  endpoint: 'http://127.0.0.1:24180',
  inFlight: 1,
  uptimeSec: 125,
  version: '1.5.2',
  update: { currentVersion: '1.5.2', latestVersion: '9.9.9', updateAvailable: true, releaseUrl: 'https://example.test/v9.9.9' },
  chatgptAccounts: [],
  antigravity: { desktopHook: { installed: true }, syncedKeys: ['Model One'], pendingKeys: [] },
  summary: {
    totalRequests: 2, totalErrors: 0, overallCacheHitPct: 50, totalCacheReadTokens: 100, avgLatencyMs: 250,
    estimatedCostUsd: 0.0056, savings: { totalEquivUsd: 2.3, cacheSavedUsd: 0.45 },
    byProvider: [{ providerId: 'p1', requests: 2, errors: 0, inputTokens: 100, outputTokens: 50, cacheReadTokens: 100, cacheHitRatePct: 50, avgLatencyMs: 250, equivUsd: 2.3, estimatedCostUsd: 0.0056 }],
    byModel: [], hourly: [], daily: [], recentRequests: [],
  },
};
state.kiroStatus = { signedIn: true, user: 'dev@example.com', plan: 'Pro' };
state.kiroUsage = { email: 'dev@example.com', plan: 'Pro', creditsUsed: 10, creditsLimit: 100, unit: 'credits' };

renderRoutingForm();
byId['rt-compaction-effort'].value = 'medium'; // simulate unsaved draft edit

setLang('en');
assert.strictEqual(byId['k-est-cost'].textContent, 'Est. cost $0.0056 (configured pricing)');
assert.ok(byId['chatgpt-accounts'].innerHTML.includes('(Codex OAuth works on Free plans)'));
assert.ok(byId['update-banner-title'].textContent.includes('Update available: v1.5.2 → v9.9.9'));
assert.strictEqual(byId['update-banner'].hidden, false);
assert.ok(byId['update-status-line'].textContent.includes('v9.9.9 available'));
assert.ok(byId['kiro-status'].innerHTML.includes('Refresh credits'));

state.config.update.mode = 'off';
renderHeaderAndAlerts();
assert.strictEqual(byId['update-banner'].hidden, true, 'update-banner must stay hidden when mode is off');
state.config.update.mode = 'notify';
renderHeaderAndAlerts();
assert.strictEqual(byId['update-banner'].hidden, false);

setLang('vi');
assert.ok(byId['k-est-cost'].textContent.includes('Chi phí ước tính $0.0056'));
assert.ok(byId['chatgpt-accounts'].innerHTML.includes('Codex OAuth chạy được trên gói Free'));
assert.ok(byId['update-banner-title'].textContent.includes('Có bản cập nhật mới: v1.5.2 → v9.9.9'));
assert.ok(byId['update-status-line'].textContent.includes('có bản v9.9.9'));
assert.ok(byId['kiro-status'].innerHTML.includes('Làm mới credit'));
assert.ok(byId['providers-list'].innerHTML.includes('Tham số model'));
assert.strictEqual(byId['rt-compaction-effort'].value, 'medium', 'unsaved routing draft must survive setLang');

// 4. Verify localized confirmAction defaults in VI and EN.
async function runAsyncChecks() {
  const pVi = confirmAction('Xác nhận thao tác này?');
  assert.strictEqual(byId['confirm-title'].textContent, 'Xác nhận thao tác');
  assert.strictEqual(byId['confirm-ok'].textContent, 'Xóa');
  byId['confirm-ok'].dispatch('click');
  assert.strictEqual(await pVi, true);

  setLang('en');
  assert.strictEqual(byId['rt-compaction-effort'].value, 'medium', 'unsaved routing draft must survive switching back to EN');
  const pEn = confirmAction('Confirm this action?');
  assert.strictEqual(byId['confirm-title'].textContent, 'Confirm action');
  assert.strictEqual(byId['confirm-ok'].textContent, 'Delete');
  byId['confirm-cancel'].dispatch('click');
  assert.strictEqual(await pEn, false);

  // 5. Ensure no untranslated {var} placeholders or raw key strings leak into rendered output.
  const allRendered = [
    ...Object.values(byId).map((el) => el.textContent + '\n' + el.innerHTML + '\n' + (el.attrs.title || '') + '\n' + (el.attrs.placeholder || '') + '\n' + (el.attrs['aria-label'] || '')),
    ...staticNodes.map((el) => el.textContent + '\n' + (el.attrs.title || '') + '\n' + (el.attrs.placeholder || '') + '\n' + (el.attrs['aria-label'] || '')),
  ].join('\n');
  assert.ok(!/\{[a-zA-Z0-9_]+\}/.test(allRendered.replace(/\{accountId\}/g, '')), 'found uninterpolated {var} placeholder in rendered DOM');
  assert.ok(!/\b(?:nav|status|catalog|usage|provider|model|routing|update|confirm|account|transfer|common)\.[a-z0-9_]+\b/.test(allRendered), 'found raw i18n key string in rendered DOM');

  // 6. Verify every key in I18N.en, I18N.vi and I18N.zh interpolates cleanly with no leftover {var}.
  const sampleVars = {
    account: 'a', addBtn: 'b', amount: '1.00', avg: '10', cache: '5', cmdInstall: 'c', cmdServe: 'd',
    connect: 'e', count: '2', current: '1.0.0', d: '1', days: '7', detail: 'f', effort: 'high',
    ep: '127.0.0.1:24180', error: 'err', errs: '0', extra: '', h: '2', host: 'localhost',
    hours: '5', id: 'm1', importBtn: 'g', in: '10', key: 'k', latest: '2.0.0', limit: '100',
    m: '3', mode: 'Research', model: 'm1', ms: '12', n: '4', name: 'Name', origin: 'release',
    out: '20', parts: 'p', pct: '50', plan: 'Pro', provider: 'p1', ready: '1', reqs: '5',
    rev: 'abc', s: '1', source: 'repo', status: 'error', strategy: 'fill-first', tail: '',
    target: 'repo', time: '1m ago', token: 'id', total: '2', unit: 'credits', uptime: '10s',
    used: '10', user: 'u', val: '10ms', version: '1.0.0', win: '5h',
  };
  for (const lang of ['en', 'vi', 'zh']) {
    state.lang = lang;
    for (const key of Object.keys(I18N[lang])) {
      const rendered = t(key, sampleVars);
      assert.ok(!/\{[a-zA-Z0-9_]+\}/.test(rendered), 'leftover placeholder in ' + lang + ':' + key + ' -> ' + rendered);
    }
  }
}

runAsyncChecks().catch((e) => { console.error(e); process.exitCode = 1; });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio i18n VM test failed: %v\n%s", err, out)
	}
}
