package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestConfigTransferCLI(t *testing.T) {
	if os.Getenv("BYOM_TRANSFER_CLI_CHILD") == "1" {
		var args []string
		if err := json.Unmarshal([]byte(os.Getenv("BYOM_TRANSFER_CLI_ARGS")), &args); err != nil {
			t.Fatal(err)
		}
		os.Args = append([]string{"agy-byom"}, args...)
		main()
		return
	}
	home := cliEnv(t)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) }))
	defer gateway.Close()
	cfgPath := writeVault(t, home, portOf(t, gateway.URL), func(cfg *config.Config) {
		cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, API: "openai-compatible", AuthType: "bearer", BaseURL: "https://api.example.test/v1", APIKey: config.NewSecret("fake-api-secret"), CustomHeaders: map[string]string{"X-Secret": "fake-header-secret"}, Models: []config.ModelConfig{{ID: "m", Enabled: true}}}}
	})
	run := func(args ...string) (string, error) {
		encoded, _ := json.Marshal(args)
		cmd := exec.Command(os.Args[0], "-test.run=^TestConfigTransferCLI$")
		cmd.Env = append(os.Environ(), "BYOM_TRANSFER_CLI_CHILD=1", "BYOM_TRANSFER_CLI_ARGS="+string(encoded))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	exportPath := filepath.Join(home, "export.txt")
	if out, err := run("export-config", "--config", cfgPath, "--format", "base64", "--out", exportPath, "--json"); err != nil {
		t.Fatalf("export failed: %v %s", err, out)
	}
	encoded, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || strings.Contains(string(data), "fake-api-secret") || strings.Contains(string(data), "fake-header-secret") {
		t.Fatal("CLI export invalid or contains secrets")
	}
	if out, err := run("import-config", "--config", cfgPath, "--file", exportPath, "--mode", "replace", "--json"); err != nil {
		t.Fatalf("import failed: %v %s", err, out)
	}
	store, err := config.NewStore(cfgPath)
	if err != nil || store.Get().Providers[0].APIKey.Expose() != "fake-api-secret" {
		t.Fatalf("CLI import lost secret: %v", err)
	}
	if out, err := run("import-config", "--config", cfgPath, "--data", "{}", "--mode", "bad", "--json"); err == nil || !strings.Contains(out, `"ok": false`) {
		t.Fatalf("invalid mode must return JSON failure: %s", out)
	}
	if out, err := run("import-config", "--bad-flag", "--json"); err == nil || !json.Valid([]byte(out)) {
		t.Fatalf("flag error must return JSON failure: %s", out)
	}
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run("export-config", "--config", cfgPath, "--out", cfgPath, "--json"); err == nil || !json.Valid([]byte(out)) {
		t.Fatalf("export must refuse to overwrite the vault: %s", out)
	}
	after, err := os.ReadFile(cfgPath)
	if err != nil || string(before) != string(after) {
		t.Fatal("refused export modified the config vault")
	}
	symOut := filepath.Join(home, "sym-out.json")
	if err := os.Symlink(cfgPath, symOut); err == nil {
		if out, err := run("export-config", "--config", cfgPath, "--out", symOut, "--json"); err == nil || !json.Valid([]byte(out)) {
			t.Fatalf("export must refuse symlink destination: %s", out)
		}
	}
	casePath := filepath.Join(filepath.Dir(cfgPath), "Config.json")
	out, caseErr := run("export-config", "--config", cfgPath, "--out", casePath, "--json")
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if caseErr == nil {
			t.Fatalf("case-insensitive OS must refuse Config.json: %s", out)
		}
	} else if caseErr != nil {
		t.Fatalf("case-sensitive OS falsely rejected Config.json: %v %s", caseErr, out)
	}
}
