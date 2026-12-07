// Update notification support for agy-byom.
//
// The checker is intentionally defensive: it never blocks a gateway request,
// never panics, and never reports a bogus "update available" when GitHub is
// unreachable, rate limited, or returns an unexpected payload.
package version

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"time"
)

const (
	// DefaultReleaseAPIURL is the GitHub REST endpoint for the latest release.
	DefaultReleaseAPIURL = "https://api.github.com/repos/minhdevtry/agy-byom/releases/latest"

	// UpdateCheckEnvVar disables every update check when set to a truthy value.
	UpdateCheckEnvVar = "AGY_BYOM_NO_UPDATE_CHECK"

	// DefaultUpdateCacheTTL is how long a successful (or failed) check stays
	// fresh before the background refresher is allowed to hit GitHub again.
	DefaultUpdateCacheTTL = 6 * time.Hour

	// updateCheckTimeout bounds a single GitHub round trip.
	updateCheckTimeout = 8 * time.Second

	// maxUpdateResponseBytes bounds the release payload we read.
	maxUpdateResponseBytes = 64 << 10

	// errorRetryTTL is the shorter freshness window applied to failed checks
	// so a transient GitHub outage is retried sooner than a full TTL.
	errorRetryTTL = 15 * time.Minute
)

// UpdateInfo describes the result of an update check. It is embedded in the
// gateway overview payload and in the MCP `byom_status` tool output.
type UpdateInfo struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable"`
	ReleaseURL      string `json:"releaseUrl,omitempty"`
	CheckedAt       string `json:"checkedAt,omitempty"`
	Error           string `json:"error,omitempty"`
}

// UpdateCheckDisabled reports whether the user opted out of update checks
// via AGY_BYOM_NO_UPDATE_CHECK=1|true|yes.
func UpdateCheckDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(UpdateCheckEnvVar))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// CompareSemver compares two semantic versions and returns -1 when a < b,
// 0 when they are equal, and 1 when a > b.
//
// Leading "v" prefixes are ignored, missing minor/patch components default to
// zero ("1.2" == "1.2.0"), build metadata after "+" is ignored, and
// prerelease identifiers follow semver precedence (1.0.0-rc.1 < 1.0.0).
func CompareSemver(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa.nums[i] != pb.nums[i] {
			if pa.nums[i] < pb.nums[i] {
				return -1
			}
			return 1
		}
	}
	return comparePrerelease(pa.pre, pb.pre)
}

type semverParts struct {
	nums [3]int
	pre  string
}

func parseSemver(v string) semverParts {
	var out semverParts
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	pre := ""
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre = v[i+1:]
		v = v[:i]
	}
	out.pre = pre
	parts := strings.Split(v, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		if err != nil {
			continue
		}
		out.nums[i] = n
	}
	return out
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1 // a release outranks any prerelease of the same version
	}
	if b == "" {
		return -1
	}
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if an < bn {
				return -1
			}
			return 1
		case aerr == nil:
			return -1 // numeric identifiers always have lower precedence
		case berr == nil:
			return 1
		default:
			if as[i] < bs[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(as) < len(bs):
		return -1
	case len(as) > len(bs):
		return 1
	default:
		return 0
	}
}

// CheckLatest queries the GitHub releases API and reports whether a newer
// release exists. It always fails open: any network, rate-limit, status, or
// parse problem yields UpdateAvailable=false plus a human readable Error.
func CheckLatest(ctx context.Context, client *http.Client, apiURL, currentVersion string) UpdateInfo {
	info := UpdateInfo{CurrentVersion: currentVersion}
	if UpdateCheckDisabled() {
		info.Error = "update checks are disabled via " + UpdateCheckEnvVar
		return info
	}
	if apiURL == "" {
		apiURL = DefaultReleaseAPIURL
	}
	if client == nil {
		client = &http.Client{Timeout: updateCheckTimeout}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		info.Error = "update check failed: " + err.Error()
		return info
	}
	req.Header.Set("User-Agent", "agy-byom/"+currentVersion)
	req.Header.Set("Accept", "application/vnd.github+json")

	res, err := client.Do(req)
	if err != nil {
		info.Error = "update check failed: " + err.Error()
		return info
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		info.Error = fmt.Sprintf("update check failed: unexpected status %d", res.StatusCode)
		return info
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxUpdateResponseBytes))
	if err != nil {
		info.Error = "update check failed: " + err.Error()
		return info
	}
	var release struct {
		TagName    string `json:"tag_name"`
		HTMLURL    string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		info.Error = "update check failed: " + err.Error()
		return info
	}
	latest := strings.TrimSpace(release.TagName)
	if latest == "" {
		info.Error = "update check failed: release payload has no tag_name"
		return info
	}
	info.LatestVersion = strings.TrimPrefix(strings.TrimPrefix(latest, "v"), "V")
	info.ReleaseURL = release.HTMLURL
	info.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	if release.Draft || release.Prerelease {
		// Drafts and prereleases are never offered as a stable upgrade.
		info.UpdateAvailable = false
		return info
	}
	info.UpdateAvailable = CompareSemver(info.LatestVersion, currentVersion) > 0
	return info
}

// UpdateChecker caches the latest update check result and refreshes it in the
// background. Every accessor is non-blocking with respect to the network:
// Cached() never performs I/O and Refresh() only issues one request at a time.
type UpdateChecker struct {
	mu             sync.RWMutex
	client         *http.Client
	apiURL         string
	currentVersion string
	ttl            time.Duration

	info        UpdateInfo
	fetchedAt   time.Time
	hasResult   bool
	refreshMu   sync.Mutex
	refreshDone chan struct{}
	bgMu        sync.Mutex
	bgCancel    context.CancelFunc
}

// NewUpdateChecker returns a checker for currentVersion using the default
// GitHub endpoint, a bounded HTTP client, and the default 6h cache TTL.
func NewUpdateChecker(currentVersion string) *UpdateChecker {
	return NewUpdateCheckerWithConfig(currentVersion, DefaultReleaseAPIURL, &http.Client{Timeout: updateCheckTimeout}, DefaultUpdateCacheTTL)
}

// NewUpdateCheckerWithConfig returns a checker with an explicit endpoint,
// HTTP client, and cache TTL. It is used by tests and by mirrors that proxy
// the GitHub API.
func NewUpdateCheckerWithConfig(currentVersion, apiURL string, client *http.Client, ttl time.Duration) *UpdateChecker {
	if apiURL == "" {
		apiURL = DefaultReleaseAPIURL
	}
	if client == nil {
		client = &http.Client{Timeout: updateCheckTimeout}
	}
	if ttl <= 0 {
		ttl = DefaultUpdateCacheTTL
	}
	return &UpdateChecker{
		client:         client,
		apiURL:         apiURL,
		currentVersion: currentVersion,
		ttl:            ttl,
	}
}

// TTL returns the cache freshness window.
func (c *UpdateChecker) TTL() time.Duration { return c.ttl }

// Cached returns the last known update information without touching the
// network. It always reports the current version so callers can render a
// meaningful payload even before the first check completes.
func (c *UpdateChecker) Cached() UpdateInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.hasResult {
		return UpdateInfo{CurrentVersion: c.currentVersion}
	}
	return c.info
}

// Stale reports whether the cached result is older than the TTL. Failed
// checks use a shorter retry window so a transient GitHub outage does not
// suppress update notifications for a full TTL.
func (c *UpdateChecker) Stale() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.hasResult {
		return true
	}
	age := time.Since(c.fetchedAt)
	if c.info.Error != "" {
		return age >= errorRetryTTL
	}
	return age >= c.ttl
}

// Refresh performs an on-demand check and returns the fresh result. When a
// check is already in flight the caller waits for that result (bounded by the
// context and the check timeout) instead of issuing a second request, so
// callers never pile up GitHub requests.
func (c *UpdateChecker) Refresh(ctx context.Context) UpdateInfo {
	if ctx == nil {
		ctx = context.Background()
	}
	c.refreshMu.Lock()
	if c.refreshDone != nil {
		done := c.refreshDone
		c.refreshMu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		return c.Cached()
	}
	done := make(chan struct{})
	c.refreshDone = done
	c.refreshMu.Unlock()

	info := CheckLatest(ctx, c.client, c.apiURL, c.currentVersion)

	c.mu.Lock()
	c.info = info
	c.fetchedAt = time.Now()
	c.hasResult = true
	c.mu.Unlock()

	c.refreshMu.Lock()
	c.refreshDone = nil
	c.refreshMu.Unlock()
	close(done)
	return info
}

// RefreshIfStale refreshes only when the cached result expired. It is safe to
// call from hot paths such as the gateway overview endpoint.
func (c *UpdateChecker) RefreshIfStale(ctx context.Context) UpdateInfo {
	if !c.Stale() {
		return c.Cached()
	}
	return c.Refresh(ctx)
}

// StartBackground kicks off a non-blocking refresher goroutine that keeps the
// cached result fresh. Calling it again rebinds the loop to the new context:
// the previous ticker is stopped and a new one is started. The goroutine stops
// when ctx is cancelled.
//
// The in-flight HTTP request is deliberately not tied to ctx so that stopping
// the loop never turns a successful lookup into a cached error.
func (c *UpdateChecker) StartBackground(ctx context.Context) {
	if UpdateCheckDisabled() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	c.bgMu.Lock()
	if c.bgCancel != nil {
		c.bgCancel()
	}
	loopCtx, cancel := context.WithCancel(ctx)
	c.bgCancel = cancel
	c.bgMu.Unlock()

	go func() {
		defer cancel()
		c.RefreshIfStale(context.Background())
		ticker := time.NewTicker(c.ttl)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				c.RefreshIfStale(context.Background())
			}
		}
	}()
}

// StopBackground stops the background refresher loop, if one is running.
func (c *UpdateChecker) StopBackground() {
	c.bgMu.Lock()
	cancel := c.bgCancel
	c.bgCancel = nil
	c.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
}
