package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	codexVersionLocalTTL       = 5 * time.Minute
	codexVersionRemoteTTL      = 6 * time.Hour
	codexVersionRemoteRetryTTL = 15 * time.Minute
	codexNPMLatestURL          = "https://registry.npmjs.org/@openai/codex/latest"
	codexGHLatestURL           = "https://api.github.com/repos/openai/codex/releases/latest"
)

type codexVersionCache struct {
	mu             sync.Mutex
	localVer       string
	localChecked   time.Time
	remoteVer      string
	remoteChecked  time.Time
	remoteNextTTL  time.Duration
	remoteInFlight bool

	now         func() time.Time
	homeDir     func() (string, error)
	fetchRemote func(ctx context.Context) string
}

var defaultCodexVersionCache = &codexVersionCache{
	now:         time.Now,
	homeDir:     os.UserHomeDir,
	fetchRemote: fetchLatestCodexVersionRemote,
}

// ResolveCodexCLIVersion returns the newest known Codex CLI version for
// chatgpt.com/backend-api/codex headers and /models queries:
//  1. Explicit AGY_BYOM_CODEX_VERSION env override (when valid X.Y.Z).
//  2. Highest stable semver among the compiled-in floor (CodexCLIVersion),
//     local Codex files (~/.codex/version.json, ~/.codex/models_cache.json),
//     and a non-blocking cached lookup of @openai/codex latest (npm / GitHub).
func ResolveCodexCLIVersion() string {
	if env := strings.TrimSpace(os.Getenv("AGY_BYOM_CODEX_VERSION")); env != "" {
		if _, _, _, clean, ok := parseCodexSemver(env); ok {
			return clean
		}
	}
	if !codexLookupOn() {
		return CodexCLIVersion
	}
	return defaultCodexVersionCache.resolve()
}

// The lookup past the compiled-in floor is off until the gateway turns it on,
// so tests and one-shot CLI commands never read ~/.codex or reach the network.
var (
	codexLookupMu      sync.RWMutex
	codexLookupEnabled bool
	codexLookupHTTP    = &http.Client{Timeout: 3 * time.Second}
)

// EnableCodexVersionLookup lets ResolveCodexCLIVersion use local Codex files
// and a background npm/GitHub check sent through rt, the gateway's outbound
// transport, so server.proxyUrl applies. nil keeps Go's default transport.
func EnableCodexVersionLookup(rt http.RoundTripper) {
	codexLookupMu.Lock()
	codexLookupEnabled = true
	codexLookupHTTP = &http.Client{Timeout: 3 * time.Second, Transport: rt}
	codexLookupMu.Unlock()
}

func codexLookupOn() bool {
	codexLookupMu.RLock()
	defer codexLookupMu.RUnlock()
	return codexLookupEnabled
}

func codexLookupClient() *http.Client {
	codexLookupMu.RLock()
	defer codexLookupMu.RUnlock()
	return codexLookupHTTP
}

func (c *codexVersionCache) resolve() string {
	now := c.now()

	c.mu.Lock()
	needLocal := c.localChecked.IsZero() || now.Sub(c.localChecked) >= codexVersionLocalTTL
	localVer := c.localVer
	remoteVer := c.remoteVer
	ttl := c.remoteNextTTL
	if ttl <= 0 {
		ttl = codexVersionRemoteTTL
	}
	needRemote := !c.remoteInFlight &&
		os.Getenv("AGY_BYOM_NO_UPDATE_CHECK") != "1" &&
		(c.remoteChecked.IsZero() || now.Sub(c.remoteChecked) >= ttl)
	if needRemote {
		c.remoteInFlight = true
	}
	c.mu.Unlock()

	if needLocal {
		detected := detectLocalCodexVersion(c.homeDir)
		c.mu.Lock()
		c.localVer = detected
		c.localChecked = now
		localVer = detected
		c.mu.Unlock()
	}

	if needRemote {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			ver := c.fetchRemote(ctx)
			c.mu.Lock()
			if ver != "" {
				c.remoteVer = newerSemver(c.remoteVer, ver)
				c.remoteNextTTL = codexVersionRemoteTTL
			} else {
				c.remoteNextTTL = codexVersionRemoteRetryTTL
			}
			c.remoteChecked = c.now()
			c.remoteInFlight = false
			c.mu.Unlock()
		}()
	}

	best := newerSemver(CodexCLIVersion, localVer)
	return newerSemver(best, remoteVer)
}

func detectLocalCodexVersion(homeDir func() (string, error)) string {
	home, err := homeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	codexDir := filepath.Join(home, ".codex")
	best := ""

	if raw, err := readBoundedRegularFile(filepath.Join(codexDir, "version.json"), 64<<10); err == nil {
		var doc struct {
			LatestVersion string `json:"latest_version"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			best = newerSemver(best, doc.LatestVersion)
		}
	}

	if raw, err := readBoundedRegularFile(filepath.Join(codexDir, "models_cache.json"), 2<<20); err == nil {
		var doc struct {
			ClientVersion string `json:"client_version"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			best = newerSemver(best, doc.ClientVersion)
		}
	}

	return best
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxBytes {
		return nil, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, os.ErrInvalid
	}
	return data, nil
}

func fetchLatestCodexVersionRemote(ctx context.Context) string {
	client := codexLookupClient()

	if ver := fetchCodexVersionFromURL(ctx, client, codexNPMLatestURL, func(raw []byte) string {
		var doc struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			return doc.Version
		}
		return ""
	}); ver != "" {
		return ver
	}

	return fetchCodexVersionFromURL(ctx, client, codexGHLatestURL, func(raw []byte) string {
		var doc struct {
			TagName string `json:"tag_name"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			return doc.TagName
		}
		return ""
	})
}

func fetchCodexVersionFromURL(ctx context.Context, client *http.Client, url string, extract func([]byte) string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "agy-byom")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return ""
	}
	if _, _, _, clean, ok := parseCodexSemver(extract(raw)); ok {
		return clean
	}
	return ""
}

// parseCodexSemver parses stable X.Y.Z versions (accepting optional "rust-v"
// or "v" prefixes) and rejects prerelease or malformed tags.
func parseCodexSemver(raw string) (major, minor, patch int, clean string, ok bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "rust-v")
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return 0, 0, 0, "", false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return 0, 0, 0, "", false
	}
	return maj, min, pat, strconv.Itoa(maj) + "." + strconv.Itoa(min) + "." + strconv.Itoa(pat), true
}

func newerSemver(a, b string) string {
	amaj, amin, apat, aclean, aok := parseCodexSemver(a)
	bmaj, bmin, bpat, bclean, bok := parseCodexSemver(b)
	switch {
	case !aok && !bok:
		return ""
	case !aok:
		return bclean
	case !bok:
		return aclean
	}
	if bmaj != amaj {
		if bmaj > amaj {
			return bclean
		}
		return aclean
	}
	if bmin != amin {
		if bmin > amin {
			return bclean
		}
		return aclean
	}
	if bpat > apat {
		return bclean
	}
	return aclean
}
