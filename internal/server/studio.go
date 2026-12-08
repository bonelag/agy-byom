package server

import (
	"io"
	"net/http"
	"strings"

	byomplugin "agy-byom/internal/plugin"
)

// studioPrelude makes the sidecar's page work in an ordinary browser: the
// sidecar host provides window.sidecar.fetch, so this stands in for it and
// points /api/* at the gateway's /api/v1/*.
const studioPrelude = `<script>
(function () {
  const exact = {
    '/api/test': '/api/v1/providers/test',
    '/api/test-tools': '/api/v1/providers/test-tools',
    '/api/models': '/api/v1/providers/models',
    '/api/detect-local': '/api/v1/providers/detect-local',
    '/api/presets': '/api/v1/presets',
    '/api/config/export': '/api/v1/config/export?format=json',
    '/api/config/export/base64': '/api/v1/config/export?format=base64',
    '/api/config/import': '/api/v1/config/import',
  };
  const mapPath = (path, method) => {
    if (typeof path !== 'string' || !path.startsWith('/api/')) return path;
    if (exact[path]) return exact[path];
    if (path === '/api/config' && method === 'PUT') return '/api/v1/config?sync=1';
    return '/api/v1/' + path.slice('/api/'.length);
  };
  window.sidecar = {
    fetch: (path, opts) => {
      const method = String((opts && opts.method) || 'GET').toUpperCase();
      return window.fetch(mapPath(path, method), opts);
    },
  };
})();
</script>`

// handleStudioUI serves BYOM Studio at /studio for users who want it in a
// browser instead of the Antigravity sidecar panel.
func (s *Server) handleStudioUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	b, err := byomplugin.Assets.ReadFile("dist/sidecars/byom_studio/ui.html")
	if err != nil {
		http.Error(w, "BYOM Studio UI is not embedded in this build", http.StatusInternalServerError)
		return
	}
	html := strings.Replace(string(b), `<script src="/preload.js"></script>`, "", 1)
	html = strings.Replace(html, "<head>", "<head>"+studioPrelude, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, html)
}
