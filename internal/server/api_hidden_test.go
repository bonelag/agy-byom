package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func TestHandleOverviewIncludesModelHidden(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:       "pool",
		Name:     "Pool",
		Enabled:  true,
		API:      "anthropic-messages",
		BaseURL:  "https://upstream.example.com",
		AuthType: "apiKey",
		APIKey:   config.NewSecret("sk-redacted"),
		Models: []config.ModelConfig{
			{ID: "visible-model", Alias: "visible-model", Name: "Visible Model", Enabled: true, Hidden: false},
			{ID: "hidden-model", Alias: "hidden-model", Name: "Hidden Model", Enabled: true, Hidden: true},
		},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req.Host = "127.0.0.1:24180"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	if len(payload.Models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(payload.Models))
	}

	byRef := make(map[string]map[string]any, len(payload.Models))
	for _, m := range payload.Models {
		ref, _ := m["ref"].(string)
		byRef[ref] = m
	}

	visible, ok := byRef["pool/visible-model"]
	if !ok {
		t.Fatalf("missing pool/visible-model in overview models: %+v", payload.Models)
	}
	if val, present := visible["hidden"]; present {
		t.Fatalf("expected visible model to omit \"hidden\", got %v", val)
	}

	hidden, ok := byRef["pool/hidden-model"]
	if !ok {
		t.Fatalf("missing pool/hidden-model in overview models: %+v", payload.Models)
	}
	if val, present := hidden["hidden"]; !present || val != true {
		t.Fatalf("expected hidden model to have hidden=true, got present=%v val=%v", present, val)
	}
}

func TestStudioHiddenModelCatalogAndEditor(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}

	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');

// Verify strict alphabetical key order on disk for en.json and vi.json.
for (const localePath of [process.argv[2], process.argv[3]]) {
  const keys = Object.keys(JSON.parse(fs.readFileSync(localePath, 'utf8')));
  const sorted = [...keys].sort();
  assert.deepStrictEqual(keys, sorted, 'locale keys not strictly alphabetical in ' + localePath);
}

const node = (value = '', checked = false) => ({
  value,
  checked,
  disabled: false,
  hidden: false,
  textContent: '',
  innerHTML: '',
  dataset: {},
  listeners: {},
  classList: { toggle() {}, add() {}, remove() {}, contains() { return false; } },
  setAttribute() {},
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); },
  querySelector() { return null; },
  querySelectorAll() { return []; },
  contains() { return false; },
  focus() {},
});

const catalogHost = node();
const catalogCount = node();
const elements = {
  '#models-catalog': catalogHost,
  '#catalog-count': catalogCount,
  '#meta-endpoint': node(),
  '#meta-inflight': node(),
  '#meta-uptime': node(),
  '#cnt-reqs': node(),
  '#cnt-prov': node(),
  '#cnt-models': node(),
  '#btn-save': node(),
  '#providers-list': node(),
};

const controls = {};
for (const [key, value] of Object.entries({
  '.m-id': 'hidden-target', '.m-alias': 'hidden-target', '.m-name': 'Hidden Target',
  '.m-ctx': '128000', '.m-max': '16000', '.m-think-mode': 'off', '.m-effort': 'high',
  '.m-budget': '0', '.m-efforts': '', '.m-system-prompt': '', '.m-compaction-effort': '',
  '.m-price-in': '', '.m-price-out': '', '.m-price-cache': '', '.m-price-cache-create': '',
})) controls[key] = node(value);
for (const key of ['.m-in-text', '.m-in-img', '.m-in-vid', '.m-tools', '.m-preserve-reasoning', '.m-hidden', '.m-role-orch', '.m-role-exec']) {
  controls[key] = node('', key === '.m-in-text' || key === '.m-tools' || key === '.m-role-orch' || key === '.m-role-exec');
}

const advBox = { dataset: { mi: '0' }, querySelector: (s) => controls[s] || null, querySelectorAll: () => Object.values(controls) };
const modelNodes = { '.m-en': node('', true), '.model-adv': advBox, '.m-test': node(), '.m-del': node() };
const item = { dataset: { mi: '0' }, querySelector: (s) => modelNodes[s] || null };
const provNodes = { '.p-en': node('', true), '.p-toggle': node(), '.p-probe': node(), '.p-test-tools': node(), '.p-fetch-models': node(), '.p-del': node(), '.m-quick-id': node(), '.m-quick-add': node() };
const card = { dataset: { pi: '0' }, querySelector: (s) => provNodes[s] || null, querySelectorAll: (s) => s === '.model-item' ? [item] : [] };

const ctx = {
  console,
  setInterval: () => {},
  document: {
    activeElement: null,
    querySelector: (s) => elements[s] || null,
    querySelectorAll: (s) => s === '.prov-card' ? [card] : [],
  },
};

vm.runInNewContext(source + '\n' +
  'globalThis.__routingRenders = 0;\n' +
  'renderHeaderAndAlerts = () => {}; renderPresetOptions = () => {}; renderUsage = () => {}; ' +
  'renderActivity = () => {}; renderSubagentStats = () => {}; renderIntegration = () => {}; ' +
  'renderChatGPTAccounts = () => {}; renderProviders = () => {}; ' +
  'renderRoutingForm = () => { globalThis.__routingRenders++; }; ' +
  'rerenderRoutingFormPreservingDrafts = () => {}; toast = () => {}; ' +
  'globalThis.test = { state, renderModelCatalog, renderModelRow, bindProviderEvents, renderAll, t };',
  ctx
);

const { state, renderModelCatalog, renderModelRow, bindProviderEvents, renderAll, t } = ctx.test;

// 1. Catalog badge: enabled + hidden model must show Hidden badge, NOT Pending.
state.dirty = false;
state.overview = { endpoint: 'http://127.0.0.1:24180', uptimeSec: 10, antigravity: { syncedKeys: ['Visible Model'] } };
state.config = {
  antigravity: { modelPrefix: '' },
  providers: [{
    id: 'pool',
    name: 'Pool',
    enabled: true,
    models: [
      { id: 'visible-id', name: 'Visible Model', enabled: true, hidden: false },
      { id: 'hidden-id', name: 'Hidden Model', enabled: true, hidden: true },
    ],
  }],
};
renderModelCatalog();
assert.ok(catalogHost.innerHTML.includes(t('catalog.hidden_badge')), 'expected hidden badge in catalog HTML');
assert.ok(!catalogHost.innerHTML.includes(t('catalog.pending')), 'hidden saved model must not falsely show Pending');

// 2. Catalog badge: hidden model still present in syncedKeys shows Hidden + Pending (removal pending).
state.overview.antigravity.syncedKeys = ['Visible Model', 'Hidden Model'];
renderModelCatalog();
assert.ok(catalogHost.innerHTML.includes(t('catalog.hidden_badge')), 'expected hidden badge');
assert.ok(catalogHost.innerHTML.includes(t('catalog.pending')), 'expected pending badge when still in syncedKeys');

// 3. Visible and hidden models sharing a display name must not trigger Duplicate name on the visible one.
state.overview.antigravity.syncedKeys = ['Shared Name'];
state.config.providers[0].models = [
  { id: 'vis', name: 'Shared Name', enabled: true, hidden: false },
  { id: 'hid', name: 'Shared Name', enabled: true, hidden: true },
];
renderModelCatalog();
assert.ok(!catalogHost.innerHTML.includes(t('catalog.duplicate_name')), 'hidden model must not trigger Duplicate name');

// 4. Model editor card renders .m-hidden pill checkbox and syncModelAdv updates m.hidden.
const targetModel = { id: 'hidden-target', alias: 'hidden-target', name: 'Hidden Target', enabled: true, hidden: false, inputs: ['text'], contextWindow: 128000, maxTokens: 16000, supportsTools: true };
state.config.providers = [{ id: 'pool', name: 'Pool', enabled: true, models: [targetModel] }];
const rowOff = renderModelRow(state.config.providers[0], targetModel, 0);
assert.match(rowOff, /class="m-hidden"/);
assert.ok(!/class="m-hidden"[^>]*checked/.test(rowOff), 'expected .m-hidden unchecked when m.hidden=false');
assert.ok(!rowOff.includes('>' + t('model.badge_hidden') + '<'), 'did not expect hidden pill badge when m.hidden=false');

targetModel.hidden = true;
const rowOn = renderModelRow(state.config.providers[0], targetModel, 0);
assert.ok(/class="m-hidden"[^>]*checked/.test(rowOn), 'expected .m-hidden checked when m.hidden=true');
assert.ok(rowOn.includes('>' + t('model.badge_hidden') + '<'), 'expected hidden pill badge when m.hidden=true');

targetModel.hidden = false;
bindProviderEvents();
controls['.m-hidden'].checked = true;
controls['.m-hidden'].listeners.change[0]();
assert.strictEqual(targetModel.hidden, true);
assert.strictEqual(state.dirty, true);

controls['.m-hidden'].checked = false;
controls['.m-hidden'].listeners.change[0]();
assert.strictEqual(targetModel.hidden, false);

// 5. formSig includes m.hidden so background poll refreshes routing form when m.hidden changes.
state.dirty = false;
state.lastFormSig = '';
ctx.__routingRenders = 0;
renderAll(true);
assert.strictEqual(ctx.__routingRenders, 1);
renderAll(true);
assert.strictEqual(ctx.__routingRenders, 1, 'identical formSig should skip redundant routing rerender');
targetModel.hidden = true;
renderAll(true);
assert.strictEqual(ctx.__routingRenders, 2, 'changing m.hidden must invalidate formSig and rerender routing form');
`

	cmd := exec.Command(
		node,
		"-e",
		script,
		"../../plugin/sidecars/byom_studio/ui.html",
		"../../plugin/sidecars/byom_studio/src/en.json",
		"../../plugin/sidecars/byom_studio/src/vi.json",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio hidden model test failed: %v\n%s", err, out)
	}
}
