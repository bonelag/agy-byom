package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestPresetsListsSortedRegistryKeysWithoutSecrets(t *testing.T) {
	t.Setenv("BYOM_TEST_PRESET_SECRET", "sensitive-preset-value")
	want := make([]string, 0, len(config.ProviderPresets()))
	for key := range config.ProviderPresets() {
		want = append(want, key)
	}
	sort.Strings(want)
	for _, args := range [][]string{nil, {"--json"}} {
		out, _, err := runCLI(t, func() error { return cmdPresets(args) })
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "sensitive-preset-value") {
			t.Fatal("preset listing exposed a secret")
		}
		var got []string
		if len(args) > 0 {
			var payload struct {
				Presets []string `json:"presets"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatal(err)
			}
			got = payload.Presets
		} else {
			got = strings.Split(strings.TrimSpace(out), "\n")
			for i := range got {
				got[i] = strings.TrimSpace(got[i])
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("preset keys = %v, want %v", got, want)
		}
		if !strings.Contains(out, "workers-ai") || !strings.Contains(out, "nvidia") {
			t.Fatal("expected Workers AI and NVIDIA presets")
		}
	}
}

func TestAddNvidiaPresetUsesSharedProviderConfiguration(t *testing.T) {
	home := cliEnv(t)
	t.Setenv("BYOM_TEST_NVIDIA_KEY", "test-only-key")
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/reload" {
			_, _ = io.WriteString(w, `{"ok":true}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer gateway.Close()
	cfgPath := writeVault(t, home, portOf(t, gateway.URL), nil)
	_, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{"--config", cfgPath, "--preset", "nvidia", "--model", "test-model", "--api-key-env", "BYOM_TEST_NVIDIA_KEY", "--json"})
	})
	if err != nil {
		t.Fatalf("add NVIDIA preset: %v", err)
	}
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	providers := store.Get().Providers
	if len(providers) != 1 || providers[0].ID != "nvidia" || providers[0].BaseURL != "https://integrate.api.nvidia.com/v1" {
		t.Fatalf("unexpected saved provider: %+v", providers)
	}
}

func TestAddProviderBindsSavedCredentialsToOrigin(t *testing.T) {
	home := cliEnv(t)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) }))
	defer gateway.Close()
	a := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer b.Close()
	cfgPath := writeVault(t, home, portOf(t, gateway.URL), func(cfg *config.Config) {
		cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, API: "openai-compatible", AuthType: "bearer", BaseURL: a.URL + "/v1", APIKey: config.NewSecret("fake-api-secret"), CustomHeaders: map[string]string{"X-Test-Secret": "fake-header-secret"}, Models: []config.ModelConfig{{ID: "m", Enabled: true}}}}
	})
	run := func(base string, extra ...string) error {
		args := append([]string{"--config", cfgPath, "--id", "p", "--base-url", base, "--model", "m", "--json"}, extra...)
		_, _, err := runCLI(t, func() error { return cmdAddProvider(args) })
		return err
	}
	if err := run(b.URL + "/v1"); err == nil {
		t.Fatal("changed origin inherited saved key")
	}
	if err := run(b.URL+"/v1", "--api-key", "fake••••cret"); err == nil {
		t.Fatal("changed origin accepted masked key")
	}
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if store.Get().Providers[0].BaseURL != a.URL+"/v1" {
		t.Fatal("failed update changed saved provider")
	}
	if err := run(a.URL + "/different"); err != nil {
		t.Fatal(err)
	}
	store, err = config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	p := store.Get().Providers[0]
	if p.APIKey.Expose() != "fake-api-secret" || p.CustomHeaders["X-Test-Secret"] != "fake-header-secret" {
		t.Fatal("same-origin credentials not preserved")
	}
	if err := run(b.URL+"/v1", "--api-key", "fresh-key"); err != nil {
		t.Fatal(err)
	}
	store, err = config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	p = store.Get().Providers[0]
	if p.APIKey.Expose() != "fresh-key" || len(p.CustomHeaders) != 0 {
		t.Fatal("changed origin inherited custom headers")
	}
}

func TestWorkersAICLIAccountID(t *testing.T) {
	if os.Getenv("BYOM_WORKERS_CLI_CHILD") == "1" {
		if err := cmdAddProvider([]string{"--config", os.Getenv("BYOM_TEST_CONFIG"), "--preset", "workers-ai", "--account-id", "account123", "--model", "test-model", "--api-key-env", "BYOM_TEST_WORKERS_KEY", "--json"}); err != nil {
			t.Fatal(err)
		}
		return
	}
	home := cliEnv(t)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) }))
	defer gateway.Close()
	cfgPath := writeVault(t, home, portOf(t, gateway.URL), nil)
	cmd := exec.Command(os.Args[0], "-test.run=^TestWorkersAICLIAccountID$")
	cmd.Env = append(os.Environ(), "BYOM_WORKERS_CLI_CHILD=1", "BYOM_TEST_CONFIG="+cfgPath, "BYOM_TEST_WORKERS_KEY=test-only-key")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("add Workers AI: %v\n%s", err, output)
	}
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	providers := store.Get().Providers
	if len(providers) != 1 || providers[0].BaseURL != "https://api.cloudflare.com/client/v4/accounts/{accountId}/ai/v1" || providers[0].AccountID != "account123" {
		t.Fatalf("unexpected Workers AI provider: %+v", providers)
	}
}

func TestPresetExplicitModelGetsDefaultInputs(t *testing.T) {
	home := cliEnv(t)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) }))
	defer gateway.Close()
	cfgPath := writeVault(t, home, portOf(t, gateway.URL), nil)
	_, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{"--config", cfgPath, "--preset", "chatgpt", "--model", "custom", "--json"})
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !store.Get().Providers[0].Models[0].SupportsMedia("image") {
		t.Fatal("a model the preset does not describe takes the default text+image inputs")
	}
}

func TestPresetWithoutDefaultModelExplainsRequirement(t *testing.T) {
	stdout, stderr, err := runCLI(t, func() error { return cmdAddProvider([]string{"--preset", "nvidia", "--json"}) })
	if !errors.Is(err, errSilent) || stderr != "" || !strings.Contains(stdout, "--model is required (preset has no default model)") || !json.Valid([]byte(stdout)) {
		t.Fatalf("unexpected json error output: err=%v stderr=%q stdout=%q", err, stderr, stdout)
	}
	_, _, plainErr := runCLI(t, func() error { return cmdAddProvider([]string{"--preset", "nvidia"}) })
	if plainErr == nil || !strings.Contains(plainErr.Error(), "--model is required (preset has no default model)") {
		t.Fatalf("unexpected plain error: %v", plainErr)
	}
	flagOut, flagStderr, flagErr := runCLI(t, func() error { return cmdAddProvider([]string{"--bad-flag", "--json"}) })
	if !errors.Is(flagErr, errSilent) || flagStderr != "" || !json.Valid([]byte(flagOut)) {
		t.Fatalf("unexpected flag error output: err=%v stderr=%q stdout=%q", flagErr, flagStderr, flagOut)
	}
	commaOut, _, commaErr := runCLI(t, func() error { return cmdAddProvider([]string{"--preset", "nvidia", "--model", ",", "--json"}) })
	if !errors.Is(commaErr, errSilent) || !strings.Contains(commaOut, "--model must contain at least one model ID") {
		t.Fatalf("comma-only --model output = %q err = %v", commaOut, commaErr)
	}
}

func TestSubscriptionPresetsDeclareImageInput(t *testing.T) {
	for _, preset := range []string{"chatgpt", "kiro"} {
		t.Run(preset, func(t *testing.T) {
			home := cliEnv(t)
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"ok":true}`)
			}))
			defer gateway.Close()
			cfgPath := writeVault(t, home, portOf(t, gateway.URL), nil)
			_, _, err := runCLI(t, func() error {
				return cmdAddProvider([]string{"--config", cfgPath, "--preset", preset, "--json"})
			})
			if err != nil {
				t.Fatal(err)
			}
			store, err := config.NewStore(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			providers := store.Get().Providers
			if len(providers) != 1 || len(providers[0].Models) != 1 || !providers[0].Models[0].SupportsMedia("image") {
				t.Fatalf("subscription preset does not support images: %+v", providers)
			}
		})
	}
}
