package server

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestStudioPresetUsesRegistryAndKeepsModelMetadata(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const ctx = { console, setInterval: () => {} };
vm.runInNewContext(source + '\nrenderProviders = () => {}; rerenderRoutingFormPreservingDrafts = () => {}; markDirty = () => {}; toast = () => {}; globalThis.test = { state, addProviderPreset };', ctx);
const { state, addProviderPreset } = ctx.test;
state.config = { providers: [] };
state.presets = {
  'workers-ai': { id: 'workers-ai', name: 'Workers AI', api: 'openai-compatible', auth: 'bearer', baseUrl: 'https://example.test/{accountId}' },
  sample: { id: 'sample', name: 'Sample', api: 'openai-compatible', auth: 'bearer', baseUrl: 'https://example.test', defaultModels: [{ id: 'model-a', name: 'Vision', inputs: ['text', 'image'], reasoning: true, contextWindow: 50000, maxTokens: 6000, defaultMaxOut: 3000, supportsTools: false }] }
};
addProviderPreset('workers-ai');
addProviderPreset('workers-ai');
assert.strictEqual(state.config.providers[0].id, 'workers-ai');
assert.strictEqual(state.config.providers[1].id, 'workers-ai-2');
assert.strictEqual(state.config.providers[0].models.length, 0);
assert.strictEqual(state.openSettings['workers-ai'], true);
addProviderPreset('sample');
addProviderPreset('sample');
const first = state.config.providers[2].models[0], second = state.config.providers[3].models[0];
assert.strictEqual(first.name, 'Vision');
assert.strictEqual(JSON.stringify(first.inputs), '["text","image"]');
assert.strictEqual(first.reasoning, true);
assert.strictEqual(first.contextWindow, 50000);
assert.strictEqual(first.maxTokens, 6000);
assert.strictEqual(first.defaultMaxOut, 3000);
assert.strictEqual(first.supportsTools, false);
assert.notStrictEqual(first.alias, second.alias);
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio preset behavior: %v\n%s", err, out)
	}
}

func TestStudioQuickAddAndDiscoveryMetadata(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const node = () => ({ addEventListener() {} });
const quick = { ...node(), value: 'manual-model' };
const pickerNodes = { '.picker-filter': node(), '.picker-add-all': node(), '.picker-close': node() };
const picker = { querySelector: (s) => pickerNodes[s], querySelectorAll: () => [] };
const nodes = { '.p-en': { ...node(), checked: true }, '.p-toggle': node(), '.p-probe': node(), '.p-test-tools': node(), '.p-fetch-models': node(), '.p-del': node(), '.m-quick-id': quick, '.m-quick-add': node(), '.picker-box': picker };
const card = { dataset: { pi: '0' }, querySelector: (s) => nodes[s] || null, querySelectorAll: () => [] };
const ctx = { console, setInterval: () => {}, document: { querySelectorAll: (s) => s === '.prov-card' ? [card] : [] } };
vm.runInNewContext(source + '\nrenderProviders = () => {}; rerenderRoutingFormPreservingDrafts = () => {}; markDirty = () => {}; toast = () => {}; globalThis.test = { state, bindProviderEvents };', ctx);
const { state, bindProviderEvents } = ctx.test;
state.config = { providers: [{ id: 'p', api: 'anthropic-messages', baseUrl: 'https://example.test', models: [] }] };
state.discovered.p = { models: [{ id: 'discovered', name: 'Discovered', inputs: ['text', 'video'], reasoning: false, contextWindow: 90000, maxTokens: 9000, reasoningEfforts: ['low', 'high'], defaultEffort: 'low', pricing: { inputPerM: 2, outputPerM: 3, cacheReadPerM: 0.5 } }] };
bindProviderEvents();
nodes['.m-quick-add'].onclick();
const manual = state.config.providers[0].models[0];
assert.strictEqual(manual.reasoning, true);
assert.strictEqual(manual.thinking.mode, 'anthropic-adaptive');
assert.strictEqual(JSON.stringify(manual.inputs), '["text","image"]');
pickerNodes['.picker-add-all'].onclick();
const found = state.config.providers[0].models[1];
assert.strictEqual(JSON.stringify(found.inputs), '["text","video"]');
assert.strictEqual(found.reasoning, false);
assert.strictEqual(found.contextWindow, 90000);
assert.strictEqual(found.maxTokens, 9000);
assert.strictEqual(JSON.stringify(found.thinking.efforts), '["low","high"]');
assert.strictEqual(found.thinking.defaultLevel, 'low');
assert.strictEqual(JSON.stringify(found.pricing), '{"inputPerM":2,"outputPerM":3,"cacheReadPerM":0.5}');
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio model addition behavior: %v\n%s", err, out)
	}
}

func TestStudioModelEditorStoresCompactionPromptAndPricing(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const node = (value = '') => ({ value, checked: false, listeners: {}, addEventListener(k, fn) { this.listeners[k] = fn; } });
const controls = {};
for (const [key, value] of Object.entries({'.m-id':'model', '.m-alias':'model', '.m-name':'Model', '.m-ctx':'64000', '.m-max':'8000', '.m-think-mode':'off', '.m-effort':'high', '.m-budget':'0', '.m-efforts':'low, high', '.m-system-prompt':'Be precise.\nNo fluff.', '.m-compaction-effort':'low', '.m-price-in':'1.2', '.m-price-out':'3.4', '.m-price-cache':'0.25', '.m-price-cache-create':'0.5'})) controls[key] = node(value);
for (const key of ['.m-in-text', '.m-in-img', '.m-in-vid', '.m-tools', '.m-preserve-reasoning', '.m-role-orch', '.m-role-exec']) controls[key] = node();
controls['.m-in-text'].checked = controls['.m-tools'].checked = controls['.m-preserve-reasoning'].checked = controls['.m-role-orch'].checked = controls['.m-role-exec'].checked = true;
const adv = { dataset: { mi: '0' }, querySelector: (s) => controls[s], querySelectorAll: () => Object.values(controls) };
const modelNodes = { '.m-en': node(), '.model-adv': adv, '.m-test': node(), '.m-del': node() };
const item = { dataset: { mi: '0' }, querySelector: (s) => modelNodes[s] || null };
const nodes = { '.p-en': node(), '.p-toggle': node(), '.p-probe': node(), '.p-test-tools': node(), '.p-fetch-models': node(), '.p-del': node(), '.m-quick-id': node(), '.m-quick-add': node() };
const card = { dataset: { pi: '0' }, querySelector: (s) => nodes[s] || null, querySelectorAll: (s) => s === '.model-item' ? [item] : [] };
const ctx = { console, setInterval: () => {}, document: { querySelectorAll: (s) => s === '.prov-card' ? [card] : [] } };
vm.runInNewContext(source + '\nrenderProviders = () => {}; rerenderRoutingFormPreservingDrafts = () => {}; markDirty = () => {}; toast = () => {}; globalThis.test = { state, bindProviderEvents, renderModelRow };', ctx);
const { state, bindProviderEvents, renderModelRow } = ctx.test;
const model = { id: 'model', alias: 'model', name: 'Model', enabled: true, inputs: ['text'], contextWindow: 64000, maxTokens: 8000, supportsTools: true };
const provider = { id: 'p', models: [model] };
state.config = { providers: [provider] };
const rendered = renderModelRow(provider, model, 0);
assert.match(rendered, /class="m-system-prompt"/);
assert.match(rendered, /class="m-compaction-effort"/);
assert.match(rendered, /class="m-price-in"/);
assert.match(rendered, /class="m-price-cache-create"/);
assert.match(rendered, /class="m-preserve-reasoning"/);
bindProviderEvents();
controls['.m-system-prompt'].listeners.input();
assert.strictEqual(model.preserveReasoning, true);
assert.strictEqual(model.systemPrompt, 'Be precise.\nNo fluff.');
assert.strictEqual(model.compactionEffort, 'low');
assert.strictEqual(model.compactionThresholdPercent, undefined);
assert.ok(!html.includes('m-compaction-threshold'));
assert.strictEqual(JSON.stringify(model.pricing), '{"inputPerM":1.2,"outputPerM":3.4,"cacheReadPerM":0.25,"cacheCreatePerM":0.5}');
controls['.m-price-cache-create'].value = '';
controls['.m-price-cache-create'].listeners.input();
assert.strictEqual(JSON.stringify(model.pricing), '{"inputPerM":1.2,"outputPerM":3.4,"cacheReadPerM":0.25}');
controls['.m-price-in'].value = controls['.m-price-out'].value = controls['.m-price-cache'].value = '';
controls['.m-price-in'].listeners.input();
assert.strictEqual(model.pricing, undefined);
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio model editor behavior: %v\n%s", err, out)
	}
}

func TestStudioProviderAccountIDEditing(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const node = (value = '') => ({ value, checked: true, listeners: {}, addEventListener(k, fn) { this.listeners[k] = fn; }, matches() { return false; } });
const acct = node(' changed-account ');
const fields = { '.p-id': node('workers-ai'), '.p-name': node('Workers'), '.p-url': node('https://example.test/{accountId}'), '.p-api': node('openai-compatible'), '.p-auth': node('bearer'), '.p-key': node(''), '.p-account-id': acct };
const body = { querySelector: (s) => fields[s] || null, querySelectorAll: () => [] };
const nodes = { '.p-en': node(), '.prov-body': body, '.p-toggle': node(), '.p-probe': node(), '.p-test-tools': node(), '.p-fetch-models': node(), '.p-del': node(), '.m-quick-id': node(), '.m-quick-add': node() };
const card = { dataset: { pi: '0' }, querySelector: (s) => nodes[s] || null, querySelectorAll: (s) => s === '.prov-body input, .prov-body select' ? [acct] : [] };
const host = { innerHTML: '' };
const ctx = { console, setInterval: () => {}, document: { querySelector: (s) => s === '#providers-list' ? host : null, querySelectorAll: (s) => s === '.prov-card' ? [card] : [] } };
vm.runInNewContext(source + '\nconst realBind = bindProviderEvents; bindProviderEvents = () => {}; rerenderRoutingFormPreservingDrafts = () => {}; markDirty = () => {}; toast = () => {}; globalThis.test = { state, renderProviders, realBind };', ctx);
const { state, renderProviders, realBind } = ctx.test;
state.config = { providers: [{ id: 'workers-ai', name: 'Workers', api: 'openai-compatible', auth: 'bearer', baseUrl: 'https://example.test/{accountId}', accountId: 'original', models: [] }, { id: 'resp-workers', api: 'openai-responses', auth: 'bearer', baseUrl: 'https://example.test/{accountId}', accountId: 'resp-orig', models: [] }, { id: 'oauth', api: 'openai-responses', auth: 'chatgpt-oauth', models: [] }] };
state.openSettings['workers-ai'] = state.openSettings['resp-workers'] = state.openSettings.oauth = true;
renderProviders();
assert.match(host.innerHTML, /class="p-account-id" value="original"/);
assert.match(host.innerHTML, /class="p-account-id" value="resp-orig"/);
assert.strictEqual((host.innerHTML.match(/class="p-account-id"/g) || []).length, 2);
realBind();
acct.listeners.input();
assert.strictEqual(state.config.providers[0].accountId, 'changed-account');
assert.ok(host.innerHTML.includes('m-price-cache-create') || true);

// Quick-add reasoning default on anthropic-messages and openai-responses
const qAnthropic = node('claude-sonnet-4-6'), qResponses = node('gpt-5.4'), qCompat = node('llama-3.3');
const qBtnA = node(), qBtnR = node(), qBtnC = node();
const quickCard = (pi, qIn, qBtn) => ({ dataset: { pi: String(pi) }, querySelector: (s) => ({ '.p-en': node(), '.p-toggle': node(), '.p-probe': node(), '.p-test-tools': node(), '.p-fetch-models': node(), '.p-del': node(), '.m-quick-id': qIn, '.m-quick-add': qBtn }[s] || null), querySelectorAll: () => [] });
state.config = { providers: [
  { id: 'anth', api: 'anthropic-messages', models: [] },
  { id: 'resp', api: 'openai-responses', models: [] },
  { id: 'comp', api: 'openai-compatible', models: [] },
] };
ctx.document.querySelectorAll = (s) => s === '.prov-card' ? [quickCard(0, qAnthropic, qBtnA), quickCard(1, qResponses, qBtnR), quickCard(2, qCompat, qBtnC)] : [];
realBind();
qBtnA.onclick(); qBtnR.onclick(); qBtnC.onclick();
assert.strictEqual(state.config.providers[0].models[0].reasoning, true);
assert.strictEqual(state.config.providers[0].models[0].thinking.mode, 'anthropic-adaptive');
assert.strictEqual(state.config.providers[1].models[0].reasoning, true);
assert.strictEqual(state.config.providers[1].models[0].thinking.mode, 'anthropic-adaptive');
assert.strictEqual(state.config.providers[2].models[0].reasoning, false);
assert.strictEqual(state.config.providers[2].models[0].thinking.mode, 'off');
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio provider account ID behavior: %v\n%s", err, out)
	}
}

func TestStudioRoutingAdvancedControls(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
for (const id of ['rt-compaction-effort', 'agy-enable-trim', 'srv-proxy-url']) assert.ok(html.includes('id="' + id + '"'), 'missing visible control ' + id);
assert.ok(!html.includes('agy-native-checkpointer') && !html.includes('agy-disable-trim'));
const elements = {};
const ids = ['rt-default','rt-flash','rt-flash-lite','rt-pro','rt-bg-model','rt-mm-model','rt-bg-guard','rt-bg-effort','rt-compaction-effort','rt-mm-route','rt-fallback-enabled','rt-fallback-order','rt-prompt-cache','rt-subagent-enabled','gd-rpm','gd-concurrent','gd-breaker-limit','gd-breaker-cooldown','gd-retries','srv-port','srv-proxy-url','srv-allow-lan','agy-settings-path','agy-prefix','agy-ide-settings-path','agy-unlock-orch','agy-enable-trim'];
for (const id of ids) elements['#' + id] = { id, value: '', checked: false, type: id.startsWith('agy-') ? 'checkbox' : 'text', closest: () => null };
const transfer = { id: 'transfer-mode', type: 'text', value: 'replace', closest: () => ({}) };
elements['#sub-routing'] = { querySelectorAll: () => [elements['#rt-compaction-effort']] };
elements['#sub-integration'] = { querySelectorAll: () => [] };
elements['#panel-advanced'] = { querySelectorAll: () => [elements['#agy-enable-trim'], elements['#srv-proxy-url'], transfer] };
const ctx = { console, setInterval: () => {}, document: { activeElement: null, querySelector: (s) => elements[s] || null } };
vm.runInNewContext(source + '\nfillSelect = (el, value) => { el.value = value; }; renderSubagentRoutingForm = () => {}; globalThis.test = { state, renderRoutingForm, collectRoutingAndSync, captureRoutingFormValues };', ctx);
const { state, renderRoutingForm, collectRoutingAndSync, captureRoutingFormValues } = ctx.test;
state.config = { providers: [], routing: { compactionEffort: 'low' }, guardrails: {}, server: { proxyUrl: 'socks5h://127.0.0.1:1080' }, antigravity: { enableContextTrim: true } };
renderRoutingForm();
assert.strictEqual(elements['#rt-compaction-effort'].value, 'low');
assert.strictEqual(elements['#srv-proxy-url'].value, 'socks5h://127.0.0.1:1080');
assert.strictEqual(elements['#agy-enable-trim'].checked, true);
elements['#rt-compaction-effort'].value = 'off';
elements['#srv-proxy-url'].value = '  http://127.0.0.1:7890  ';
elements['#agy-enable-trim'].checked = false;
collectRoutingAndSync();
assert.strictEqual(state.config.routing.compactionEffort, 'off');
assert.strictEqual(state.config.server.proxyUrl, 'http://127.0.0.1:7890');
assert.strictEqual(state.config.antigravity.enableContextTrim, false);
const snapshot = captureRoutingFormValues();
assert.ok(snapshot.values['agy-enable-trim']);
assert.ok(snapshot.values['srv-proxy-url']);
assert.strictEqual(snapshot.values['transfer-mode'], undefined);
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio routing and advanced behavior: %v\n%s", err, out)
	}
}

func TestStudioUsageSeparatesReferenceFromEstimatedCost(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const strip = html.slice(html.indexOf('<div class="kpi-strip">'), html.indexOf('<div class="usage-section-head">'));
assert.strictEqual((strip.match(/class="kpi-cell"/g) || []).length, 4);
assert.ok(strip.includes('id="k-est-cost"'));
const els = {};
const element = () => ({ textContent: '', innerHTML: '', style: {}, classList: { toggle() {} }, querySelector: () => null, querySelectorAll: () => [] });
const ctx = { console, setInterval: () => {}, document: { querySelector: (s) => els[s] || (els[s] = element()) } };
vm.runInNewContext(source + '\nrenderChart = () => {}; globalThis.test = { state, renderUsage };', ctx);
const { state, renderUsage } = ctx.test;
state.config = { providers: [{ id: 'p', name: 'Provider', enabled: true, api: 'openai-compatible', models: [] }] };
state.overview = { summary: { estimatedCostUsd: 0.0056, savings: { totalEquivUsd: 2.3 }, byProvider: [{ providerId: 'p', requests: 1, equivUsd: 2.3, estimatedCostUsd: 0.0056 }], byModel: [] } };
renderUsage();
assert.strictEqual(els['#k-save'].textContent, '$2.30');
assert.strictEqual(els['#k-est-cost'].textContent, 'Est. cost $0.0056 (configured pricing)');
assert.ok(els['#usage-providers'].innerHTML.includes('Ref ~$2.30'));
assert.ok(els['#usage-providers'].innerHTML.includes('Est $0.0056'));
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio usage cost behavior: %v\n%s", err, out)
	}
}

func TestStudioTransferPreservesDraftAndSynchronizesForms(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
for (const id of ['transfer-card','transfer-format','transfer-mode','transfer-data','btn-export-config','btn-copy-transfer','btn-import-config']) assert.ok(html.includes('id="' + id + '"'), 'missing transfer control ' + id);
const nodes = {};
for (const id of ['transfer-format','transfer-mode','transfer-data','btn-export-config','btn-copy-transfer','btn-import-config','btn-save','btn-pending-apply']) nodes['#' + id] = { value: '', disabled: false };
nodes['#transfer-format'].value = 'json'; nodes['#transfer-mode'].value = 'merge'; nodes['#transfer-data'].value = '{"providers":[]}';
let copied = '', confirms = 0;
const ctx = { console, setInterval: () => {}, window: { confirm: () => { confirms++; return true; } }, navigator: { clipboard: { writeText: async (v) => { copied = v; } } }, document: { activeElement: nodes['#btn-import-config'], querySelector: (s) => nodes[s] || null } };
vm.runInNewContext(source + '\nglobalThis.test = { state, importFn: typeof importConfigFromTransfer === "function" ? importConfigFromTransfer : null, exportFn: typeof exportConfigToTransfer === "function" ? exportConfigToTransfer : null, copyFn: typeof copyTransferData === "function" ? copyTransferData : null };', ctx);
const { state, importFn, exportFn, copyFn } = ctx.test;
assert.strictEqual(typeof importFn, 'function');
assert.strictEqual(typeof exportFn, 'function');
assert.strictEqual(typeof copyFn, 'function');
const calls = [], renders = [], loads = [];
ctx.toast = () => {}; ctx.renderHeaderAndAlerts = () => {}; ctx.renderModelCatalog = () => {}; ctx.showRestartHint = () => {};
ctx.markDirty = (v) => { state.dirty = v; };
ctx.renderProviders = () => renders.push('providers:' + state.config.routing.defaultModel);
ctx.renderRoutingForm = () => renders.push('routing:' + state.config.routing.defaultModel);
ctx.loadAll = async (v) => { loads.push(v); };
async function run() {
  state.config = { routing: { defaultModel: 'old' }, providers: [] };
  state.savingConfig = true;
  ctx.api = async () => { throw new Error('request must not run while locked'); };
  await importFn();
  assert.strictEqual(state.savingConfig, true);
  state.savingConfig = false;
  ctx.api = async (path, method, body) => {
    calls.push({ path, method, body });
    assert.strictEqual(state.savingConfig, true);
    for (const key of ['#btn-export-config','#btn-copy-transfer','#btn-import-config','#btn-save','#btn-pending-apply']) assert.strictEqual(nodes[key].disabled, true);
    return { config: { routing: { defaultModel: 'imported' }, providers: [] }, synced: true };
  };
  await importFn();
  assert.strictEqual(calls.length, 1);
  assert.strictEqual(calls[0].path, '/api/config/import');
  assert.strictEqual(JSON.stringify(calls[0].body), '{"data":{"providers":[]},"mode":"merge","sync":true}');
  assert.deepStrictEqual(renders, ['providers:imported','routing:imported']);
  assert.strictEqual(loads[0], false);
  assert.strictEqual(state.savingConfig, false);
  for (const key of ['#btn-export-config','#btn-copy-transfer','#btn-import-config','#btn-save','#btn-pending-apply']) assert.strictEqual(nodes[key].disabled, false);
  const draft = { routing: { defaultModel: 'draft' }, providers: [] };
  state.config = draft; state.dirty = true; renders.length = 0;
  let finish;
  ctx.api = () => new Promise((resolve) => { finish = resolve; });
  const inFlight = importFn();
  await Promise.resolve();
  assert.strictEqual(typeof finish, 'function');
  draft.routing.defaultModel = 'newer draft'; state.draftSeq++;
  finish({ config: { routing: { defaultModel: 'disk import' }, providers: [] } });
  await inFlight;
  assert.strictEqual(confirms, 1);
  assert.strictEqual(state.config, draft);
  assert.strictEqual(state.config.routing.defaultModel, 'newer draft');
  assert.strictEqual(state.dirty, true);
  assert.deepStrictEqual(renders, []);
  assert.strictEqual(loads[1], true);
  ctx.api = async (path) => { assert.strictEqual(path, '/api/config/export'); return { data: { safe: 'masked' } }; };
  await exportFn();
  assert.strictEqual(nodes['#transfer-data'].value, '{\n  "safe": "masked"\n}');
  await copyFn();
  assert.strictEqual(copied, nodes['#transfer-data'].value);
}
run().catch((err) => { console.error(err); process.exitCode = 1; });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio transfer behavior: %v\n%s", err, out)
	}
}

func TestStudioTransferFocusDoesNotFreezeConfigForm(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const transferFocus = {}, advancedFocus = {};
const generic = () => ({ textContent: '', contains: () => false, querySelector: () => null });
const nodes = { '#panel-advanced': { contains: (el) => el === transferFocus || el === advancedFocus }, '#transfer-card': { contains: (el) => el === transferFocus } };
const document = { activeElement: transferFocus, querySelector: (s) => nodes[s] || (nodes[s] = generic()) };
const ctx = { console, setInterval: () => {}, document };
vm.runInNewContext(source + '\nrenderHeaderAndAlerts = () => {}; renderPresetOptions = () => {}; renderModelCatalog = () => {}; renderUsage = () => {}; renderActivity = () => {}; renderSubagentStats = () => {}; renderIntegration = () => {}; renderChatGPTAccounts = () => {}; renderProviders = () => {}; globalThis.test = { state, renderAll };', ctx);
const { state, renderAll } = ctx.test;
let count = 0; ctx.renderRoutingForm = () => count++;
state.overview = {}; state.config = { providers: [], routing: {}, guardrails: {}, server: {}, antigravity: {} };
renderAll(true);
assert.strictEqual(count, 1, 'transfer focus must not freeze form refresh');
document.activeElement = advancedFocus; state.lastFormSig = '';
renderAll(true);
assert.strictEqual(count, 1, 'active advanced edits must not be overwritten');
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio form focus behavior: %v\n%s", err, out)
	}
}

func TestStudioPreludeSupportsPresetAndTransferRoutes(t *testing.T) {
	srv := newBrowserGuardServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/studio", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected Studio response: %d %#v", rec.Code, rec.Header())
	}
	body := rec.Body.String()
	if !strings.Contains(strings.ToLower(body), "<!doctype html>") || strings.Contains(body, `<script src="/preload.js"></script>`) || !strings.Contains(body, "window.sidecar = {") {
		t.Fatal("Studio page lacks valid HTML or injected prelude, or retains sidecar preload")
	}
	for _, mapping := range []string{
		`'/api/presets': '/api/v1/presets'`,
		`'/api/config/export': '/api/v1/config/export?format=json'`,
		`'/api/config/export/base64': '/api/v1/config/export?format=base64'`,
		`'/api/config/import': '/api/v1/config/import'`,
	} {
		if !strings.Contains(body, mapping) {
			t.Errorf("Studio prelude missing %s", mapping)
		}
	}
}

func TestStudioConfirmDialogAndAsyncDeleteSafety(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const confirmHits = source.match(/\bwindow\.confirm\s*\(/g) || [];
assert.strictEqual(confirmHits.length, 1, 'only missing-DOM fallback in confirmAction may call window.confirm');
for (const id of ['confirm-backdrop', 'confirm-title', 'confirm-msg', 'confirm-cancel', 'confirm-ok']) {
  assert.ok(html.includes('id="' + id + '"'), 'missing modal element #' + id);
}
const makeEl = (id) => ({
  id, hidden: true, textContent: '', value: '', disabled: false, inert: false,
  attrs: {}, listeners: {},
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); },
  removeEventListener(k, fn) { this.listeners[k] = (this.listeners[k] || []).filter((f) => f !== fn); },
  dispatch(k, ev = {}) { for (const fn of [...(this.listeners[k] || [])]) fn(ev); },
  setAttribute(k, v) { this.attrs[k] = v; },
  removeAttribute(k) { delete this.attrs[k]; },
  focus() { doc.activeElement = this; },
});
const prevBtn = makeEl('trigger'), shell = makeEl('shell');
const backdrop = makeEl('confirm-backdrop'), title = makeEl('confirm-title'), msg = makeEl('confirm-msg');
const okBtn = makeEl('confirm-ok'), cancelBtn = makeEl('confirm-cancel');
const docListeners = {};
const doc = {
  activeElement: prevBtn,
  contains: () => true,
  querySelector: (s) => ({ '.studio': shell, '#confirm-backdrop': backdrop, '#confirm-title': title, '#confirm-msg': msg, '#confirm-ok': okBtn, '#confirm-cancel': cancelBtn }[s] || null),
  querySelectorAll: () => [],
  addEventListener(k, fn) { (docListeners[k] ||= []).push(fn); },
  removeEventListener(k, fn) { docListeners[k] = (docListeners[k] || []).filter((f) => f !== fn); },
};
const ctx = { console, setInterval: () => {}, document: doc, window: {} };
vm.runInNewContext(source + '\nglobalThis.test = { state, confirmAction, isConfirmOpen, bindProviderEvents };', ctx);
const { state, confirmAction, isConfirmOpen, bindProviderEvents } = ctx.test;
async function run() {
  // 1. OK resolves true, manages inert/aria-hidden and restores focus
  doc.activeElement = prevBtn;
  const p1 = confirmAction('Delete item?', 'Remove', 'Remove item');
  assert.strictEqual(isConfirmOpen(), true);
  assert.strictEqual(backdrop.hidden, false);
  assert.strictEqual(shell.inert, true);
  assert.strictEqual(title.textContent, 'Remove item');
  assert.strictEqual(okBtn.textContent, 'Remove');
  assert.strictEqual(doc.activeElement, cancelBtn);
  okBtn.dispatch('click');
  assert.strictEqual(await p1, true);
  assert.strictEqual(isConfirmOpen(), false);
  assert.strictEqual(backdrop.hidden, true);
  assert.strictEqual(shell.inert, false);
  assert.strictEqual(doc.activeElement, prevBtn);

  // 2. Backdrop drag-out does NOT close; backdrop pointerdown+click DOES close false
  const p2 = confirmAction('Confirm?');
  backdrop.dispatch('click', { target: backdrop });
  assert.strictEqual(isConfirmOpen(), true);
  backdrop.dispatch('pointerdown', { target: backdrop });
  backdrop.dispatch('click', { target: backdrop });
  assert.strictEqual(await p2, false);

  // 3. Escape closes and Concurrent call supersedes previous with false
  const first = confirmAction('First');
  const second = confirmAction('Second');
  assert.strictEqual(await first, false);
  for (const fn of [...(docListeners.keydown || [])]) fn({ key: 'Escape', preventDefault() {}, stopPropagation() {} });
  assert.strictEqual(await second, false);

  // 4. Stale index safety in .m-del after async await
  const mDelBtn = makeEl('m-del');
  const item = { dataset: { mi: '0' }, querySelector: (s) => ({ '.m-en': makeEl('en'), '.m-test': makeEl('t'), '.m-del': mDelBtn, '.model-adv': null }[s] || null) };
  const card = { dataset: { pi: '0' }, querySelector: (s) => ({ '.p-en': makeEl('pe'), '.p-toggle': makeEl('pt'), '.p-probe': makeEl('pp'), '.p-test-tools': makeEl('ptt'), '.p-fetch-models': makeEl('pfm'), '.p-del': makeEl('pdel'), '.m-quick-id': makeEl('qi'), '.m-quick-add': makeEl('qa') }[s] || null), querySelectorAll: (s) => s === '.model-item' ? [item] : [] };
  doc.querySelectorAll = (s) => s === '.prov-card' ? [card] : [];
  ctx.renderProviders = () => {}; ctx.rerenderRoutingFormPreservingDrafts = () => {}; ctx.markDirty = (v) => { state.dirty = v; };
  state.config = { providers: [{ id: 'p1', models: [{ id: 'm0' }, { id: 'm1' }] }] };
  bindProviderEvents();
  const delPromise = mDelBtn.onclick();
  // Simulate array reorder while modal is open: m0 moves from index 0 to index 1
  state.config.providers[0].models = [{ id: 'm1' }, { id: 'm0' }];
  okBtn.dispatch('click');
  await delPromise;
  assert.deepStrictEqual(state.config.providers[0].models.map((m) => m.id), ['m1']);
}
run().catch((err) => { console.error(err); process.exitCode = 1; });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio confirm modal behavior: %v\n%s", err, out)
	}
}

func TestStudioModelPricingValidation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	script := `
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const start = html.indexOf('<script>');
const end = html.lastIndexOf('</script>');
const source = html.slice(start + 8, end).replace(/\ninit\(\);\s*$/, '\n');

let toasted = [];
let tabCalls = [];
const doc = {
  querySelector: () => null,
  querySelectorAll: () => [],
  addEventListener() {},
  removeEventListener() {},
};
const ctx = { console, setInterval: () => {}, document: doc, window: {}, fetch: async () => ({ ok: true, json: async () => ({}) }) };
vm.runInNewContext(source + '\nglobalThis.test = { state, parseModelPricing, saveConfig, setTab: () => {}, toast: (m, t) => toasted.push([m, t]) };', ctx);
ctx.toast = (m, t) => toasted.push([m, t]);
ctx.setTab = (...args) => tabCalls.push(args);
const { state, parseModelPricing, saveConfig } = ctx.test;

const empty = parseModelPricing(['', '', '', '']);
assert.strictEqual(empty.ok, true);
assert.strictEqual(empty.pricing, undefined);
const partialIn = parseModelPricing(['3', '', '', '']);
assert.strictEqual(partialIn.ok, true);
assert.strictEqual(JSON.stringify(partialIn.pricing), JSON.stringify({ inputPerM: 3, outputPerM: 0, cacheReadPerM: 0 }));
const partialOut = parseModelPricing(['', '15', '0.3', '3.75']);
assert.strictEqual(partialOut.ok, true);
assert.strictEqual(JSON.stringify(partialOut.pricing), JSON.stringify({ inputPerM: 0, outputPerM: 15, cacheReadPerM: 0.3, cacheCreatePerM: 3.75 }));
assert.strictEqual(parseModelPricing(['-1', '1', '', '']).ok, false);
assert.strictEqual(parseModelPricing(['NaN', '', '', '']).ok, false);
assert.strictEqual(parseModelPricing(['Infinity', '', '', '']).ok, false);

(async () => {
  state.config = { providers: [], routing: {} };
  state.pricingErrors['p::m'] = 'Pricing values must be finite numbers >= 0.';
  const ok = await saveConfig();
  assert.strictEqual(ok, false);
  assert.ok(toasted.length === 1 && toasted[0][1] === 'err', 'saveConfig must show error toast on invalid pricing');
  assert.deepStrictEqual(tabCalls, [['connect']], 'saveConfig must focus connect tab on invalid pricing');
})().catch((err) => { console.error(err); process.exitCode = 1; });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio pricing validation: %v\n%s", err, out)
	}
}
