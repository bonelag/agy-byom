package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
)

// Listings that say a model has no vision must not fall through to the
// text+image default (#141).
func TestDiscoveredModelNoVisionStaysTextOnly(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      []string
	}{
		{"nothing known", `{"id":"m"}`, nil},
		{"supports_vision false", `{"id":"m","supports_vision":false}`, []string{"text"}},
		{"capabilities.vision false", `{"id":"m","capabilities":{"vision":false}}`, []string{"text"}},
		{"capabilities.vision true", `{"id":"m","capabilities":{"vision":true}}`, []string{"text", "image"}},
		{"listed modalities win", `{"id":"m","input_modalities":["text","image"],"supports_vision":false}`, []string{"text", "image"}},
	} {
		var raw any
		if err := json.Unmarshal([]byte(tc.raw), &raw); err != nil {
			t.Fatal(err)
		}
		m, ok := parseDiscoveredModel(raw, "openai-compatible", false)
		if !ok || !reflect.DeepEqual(m.Inputs, tc.want) {
			t.Errorf("%s: inputs = %v (ok=%v), want %v", tc.name, m.Inputs, ok, tc.want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestKiroDiscoveryDefaultInputs(t *testing.T) {
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{ID: "kiro", Enabled: true, API: "kiro", AuthType: "none",
		BaseURL: "https://kiro.dev", APIKey: config.NewSecret("ksk_default_inputs")}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	srv := New(store, nil)
	auth.SetKiroTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"profile":{"arn":"arn:aws:codewhisperer:us-east-1:1:profile/ABC"}}`
		if strings.HasSuffix(r.URL.Path, "/List-Available-Models") {
			body = `{"models":[{"modelId":"unsaid"},{"modelId":"textonly","supportedInputTypes":["TEXT"]}]}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}))
	t.Cleanup(func() { auth.SetKiroTransport(nil) })

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/models", strings.NewReader(`{"providerId":"kiro"}`))
	req.Host = "127.0.0.1:24180"
	req.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, req)
	var out struct {
		Models []struct {
			ID     string   `json:"id"`
			Inputs []string `json:"inputs"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, m := range out.Models {
		got[m.ID] = m.Inputs
	}
	want := map[string][]string{"unsaid": {"text", "image"}, "textonly": {"text"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Kiro inputs = %v, want %v (%s)", got, want, rec.Body.String())
	}
}

// Every way Studio creates a model uses text+image unless something says
// otherwise (#141).
func TestStudioNewModelDefaultInputs(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');

const element = () => {
  const found = {};
  return {
    value: '', checked: false, dataset: {}, matches: () => false, addEventListener() {},
    querySelector(s) { return found[s] ??= element(); },
    querySelectorAll: () => [],
  };
};
const card = element(), chip = element();
card.dataset.pi = '0';
const picker = card.querySelector('.picker-box');
const ctx = { console, setInterval: () => {}, setTimeout: () => {},
  document: { querySelector: () => null, getElementById: () => null, querySelectorAll: (s) => s === '.prov-card' ? [card] : [] } };
vm.runInNewContext(source + '\nrenderProviders = renderRoutingForm = rerenderRoutingFormPreservingDrafts = markDirty = toast = () => {};\n' +
  'api = async () => ({ runtimes: [{ id: "ollama", name: "Ollama", api: "openai-compatible", baseUrl: "u", models: ["found"] }] });\n' +
  'globalThis.test = { state, bindProviderEvents, addProviderPreset, detectLocalRuntimes, renderModelRow };', ctx);
const { state, bindProviderEvents, addProviderPreset, detectLocalRuntimes, renderModelRow } = ctx.test;
const inputs = (m) => JSON.parse(JSON.stringify(m.inputs));
const both = ['text', 'image'], text = ['text'];

const p = { id: 'x', enabled: true, api: 'openai-compatible', baseUrl: 'u', models: [] };
state.config = { providers: [p], routing: {} };
state.discovered.x = { filter: '', models: [{ id: 'unsaid' }, { id: 'textonly', inputs: ['text'] }] };
bindProviderEvents();
card.querySelector('.m-quick-id').value = 'typed';
card.querySelector('.m-quick-add').onclick();
assert.deepStrictEqual(inputs(p.models[0]), both, 'quick add');
picker.querySelector('.picker-add-all').onclick();
assert.deepStrictEqual(inputs(p.models[1]), both, 'discovered without metadata');
assert.deepStrictEqual(inputs(p.models[2]), text, 'discovered text-only');

const checked = (m) => /class="m-in-img" checked/.test(renderModelRow(p, m, 0));
assert(checked({ id: 'a' }), 'row without inputs ticks image');
assert(!checked({ id: 'b', inputs: ['text'] }), 'unticked row stays unticked');

const added = (kind) => { addProviderPreset(kind); return state.config.providers.at(-1).models[0]; };
assert.deepStrictEqual(inputs(added('openai')), both, 'offline openai preset');
for (const kind of ['deepseek', 'groq', 'together', 'fireworks', 'qwen', 'zai', 'ollama', 'lmstudio']) {
  assert.deepStrictEqual(inputs(added(kind)), text, 'offline text-only preset ' + kind);
}
state.presets = { curated: { id: 'curated', name: 'C', api: 'openai-compatible', defaultModels: [{ id: 'c', inputs: ['text'] }] },
  bare: { id: 'bare', name: 'B', api: 'openai-compatible', defaultModels: [{ id: 'b' }] } };
assert.deepStrictEqual(inputs(added('curated')), text, 'curated text-only preset');
assert.deepStrictEqual(inputs(added('bare')), both, 'preset without inputs');

state.config = { providers: [], routing: {} };
detectLocalRuntimes(element()).then(() => {
  assert.deepStrictEqual(inputs(state.config.providers[0].models[0]), both, 'detected local model');
}).catch((e) => { console.error(e); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio default inputs: %v\n%s", err, out)
	}
}
