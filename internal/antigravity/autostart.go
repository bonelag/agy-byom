package antigravity

import (
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ensureGatewayRunning probes <gatewayBaseURL>/healthz and, if the local
// gateway is offline, spawns the current agy-byom executable in detached
// background `serve` mode. Called asynchronously by the MCP server so opening
// Antigravity directly automatically brings the gateway up even if the Startup
// daemon was stopped.
func ensureGatewayRunning(gatewayBaseURL string) {
	if isTestBinary() {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(gatewayBaseURL), "/")
	if base == "" {
		return
	}
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Get(base + "/healthz")
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return
		}
	}
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return
	}
	if startGatewayViaService() {
		return
	}
	cmd := exec.Command(exe, "serve")
	configureDetachedProcess(cmd)
	_ = cmd.Start()
}
