package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// The Antigravity App and IDE cannot be asked for their model list headlessly.
// What can be checked is the chain that fills their picker:
//
//  1. the running language_server got the gateway URL in its environment,
//  2. it then asked the gateway for the model catalog (the gateway records
//     every such request, see internal/server/catalogfetch.go),
//  3. Google answered, and the gateway added the BYOM models to the answer.

type appStatus int

const (
	appOK           appStatus = iota // the app asked, got an answer, BYOM models were in it
	appNotRunning                    // no Antigravity language_server process
	appNoEnv                         // running without the gateway environment
	appNoRequest                     // running with it, but never asked the gateway
	appUpstream                      // the gateway asked Google and Google did not answer 200
	appEmptyCatalog                  // answered, but no BYOM model was added
	appUnknown                       // not enough evidence either way
	appIdle                          // no BYOM model is enabled
)

func (s appStatus) String() string {
	return [...]string{"ok", "not-running", "missing-env", "no-request", "upstream-error", "empty-catalog", "unknown", "idle"}[s]
}

func (s appStatus) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

type appProcess struct {
	PID           int       `json:"pid"`
	Flavor        string    `json:"flavor,omitempty"`
	Started       time.Time `json:"started"`
	EnvKnown      bool      `json:"envKnown"`
	HasGatewayEnv bool      `json:"hasGatewayEnv"`
}

type appFetch struct {
	At             time.Time `json:"at"`
	UserAgent      string    `json:"userAgent"`
	Status         int       `json:"status"`
	InjectedModels int       `json:"injectedModels"`
	Count          int       `json:"count"`
}

type appInput struct {
	Procs            []appProcess
	ProcsInspectable bool // false where the process list or environment cannot be read
	Fetches          []appFetch
	FetchesAvailable bool // false when the running gateway predates the catalog log
	GatewayStarted   time.Time
	Expected         int // enabled, non-hidden BYOM models
}

type appReport struct {
	Status  appStatus    `json:"status"`
	Failed  bool         `json:"failed"`
	Procs   []appProcess `json:"processes,omitempty"`
	Fetch   *appFetch    `json:"lastCatalogRequest,omitempty"`
	Detail  string       `json:"detail"`
	Hint    string       `json:"hint,omitempty"`
	Checked bool         `json:"processesInspected"`
}

// isCLIUserAgent recognises the agy CLI ("antigravity/cli/1.5.31 (...)"). Its
// own requests, including the ones verify makes while probing, say nothing
// about whether the desktop App or IDE got its catalog.
func isCLIUserAgent(ua string) bool { return strings.Contains(strings.ToLower(ua), "/cli/") }

// isEditorMainUserAgent recognises the Antigravity IDE's Electron main process
// ("antigravity/2.10.0 windows/amd64 google-api-nodejs-client/10.3.0"). It
// reads the jetski.cloudCodeUrl setting and asks for the catalog, but the model
// picker is filled by the agent hub (agy --hub, "antigravity/hub/..."), which
// only reaches the gateway through its environment. Counting this request
// reported "ok" while the picker was empty (#84, #85).
func isEditorMainUserAgent(ua string) bool {
	return strings.Contains(strings.ToLower(ua), "google-api-nodejs-client")
}

// newestFetch returns the most recent catalog request at or after since from a
// process that fills the App or IDE model picker, ignoring the agy CLI and the
// IDE's Electron main process.
func newestFetch(fetches []appFetch, since time.Time) *appFetch {
	return newestFetchWhere(fetches, since, func(ua string) bool {
		return !isCLIUserAgent(ua) && !isEditorMainUserAgent(ua)
	})
}

func newestFetchWhere(fetches []appFetch, since time.Time, keep func(ua string) bool) *appFetch {
	var newest *appFetch
	for i := range fetches {
		f := &fetches[i]
		if f.At.Before(since) || !keep(f.UserAgent) {
			continue
		}
		if newest == nil || f.At.After(newest.At) {
			newest = f
		}
	}
	return newest
}

func evaluateApp(in appInput, now time.Time) appReport {
	rep := appReport{Procs: in.Procs, Checked: in.ProcsInspectable}
	if in.Expected == 0 {
		rep.Status, rep.Detail = appIdle, "no BYOM model is enabled, nothing to show"
		return rep
	}

	since := time.Time{}
	if in.ProcsInspectable {
		if len(in.Procs) == 0 {
			rep.Status, rep.Detail = appNotRunning, "Antigravity (language_server) is not running"
			return rep
		}
		var missing []string
		for _, p := range in.Procs {
			if p.EnvKnown && !p.HasGatewayEnv {
				missing = append(missing, fmt.Sprintf("pid %d", p.PID))
			}
			if since.IsZero() || p.Started.Before(since) {
				since = p.Started
			}
		}
		if len(missing) > 0 {
			rep.Status, rep.Failed = appNoEnv, true
			rep.Detail = "running without the gateway environment (" + strings.Join(missing, ", ") + ")"
			rep.Hint = "This Antigravity was started without CLOUD_CODE_URL, so it never asks the gateway for models. Quit it completely (not just the window), then reopen it from the desktop launcher or a fresh terminal. If it still does not work, run `agy-byom install` to reinstall the shell hook."
			return rep
		}
	}

	if !in.FetchesAvailable {
		rep.Status, rep.Detail = appUnknown, "the running gateway is older than this binary and cannot report model requests"
		rep.Hint = "Restart the gateway so it runs the installed version (`agy-byom install`, or restart the service), then run verify again."
		return rep
	}

	f := newestFetch(in.Fetches, since)
	if f == nil {
		switch {
		case newestFetchWhere(in.Fetches, since, isEditorMainUserAgent) != nil:
			rep.Status, rep.Failed = appNoRequest, true
			rep.Detail = "the Antigravity IDE window asked the gateway for models, but its agent hub (which fills the model picker) did not"
			rep.Hint = "The IDE was started without CLOUD_CODE_URL in its environment, so its agent hub asks Google directly. Run `agy-byom restart-antigravity` (or quit the IDE completely and reopen it). On Windows, `agy-byom sync-antigravity` writes the variable to your user environment first; programs started before that keep the old environment."
		case in.ProcsInspectable && in.GatewayStarted.After(since):
			rep.Status = appUnknown
			rep.Detail = "the gateway restarted after the app started, so the app's first request is not on record"
			rep.Hint = "The gateway restarted after the app started. Quit Antigravity completely and reopen it, then run verify again to confirm."
		case in.ProcsInspectable:
			rep.Status, rep.Failed = appNoRequest, true
			rep.Detail = "running with the gateway environment, but has not asked the gateway for models since it started"
			rep.Hint = "The app may use a hardcoded endpoint (see issue #50) or read its environment before the hook ran. Quit it completely and reopen it; if this repeats, open an issue with `agy-byom doctor --json`."
		default:
			rep.Status = appNoRequest
			rep.Detail = "no model request from Antigravity on record since the gateway started"
			rep.Hint = "Quit Antigravity completely and reopen it, then run verify again."
		}
		return rep
	}

	rep.Fetch = f
	switch {
	case f.Status != http.StatusOK:
		rep.Status, rep.Failed = appUpstream, true
		rep.Detail = fmt.Sprintf("asked %s, but the answer from Google was HTTP %d", agoText(now, f.At), f.Status)
		rep.Hint = fmt.Sprintf("Google answered HTTP %d, so there was no catalog to add the BYOM models to. Check your network and proxy (`agy-byom settings --proxy-url`), and that Antigravity is signed in.", f.Status)
	case f.InjectedModels == 0:
		rep.Status, rep.Failed = appEmptyCatalog, true
		rep.Detail = fmt.Sprintf("asked %s and Google answered, but the gateway added no BYOM model", agoText(now, f.At))
		rep.Hint = "Run `agy-byom sync-antigravity`, make sure the models are enabled and not hidden, then reopen the app."
	default:
		rep.Status = appOK
		rep.Detail = fmt.Sprintf("asked %s, and the gateway added %d BYOM entries", agoText(now, f.At), f.InjectedModels)
	}
	return rep
}

func agoText(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < 0:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func printAppReport(w io.Writer, r appReport, now time.Time) {
	mark := map[appStatus]string{appOK: "✓", appNotRunning: "-", appIdle: "-", appUnknown: "!", appNoRequest: "!"}[r.Status]
	if r.Failed {
		mark = "✗"
	}
	if mark == "" {
		mark = "!"
	}
	fmt.Fprintf(w, "[Antigravity App]  %s %s\n", mark, r.Detail)
	for _, p := range r.Procs {
		env := "gateway env ✓"
		switch {
		case !p.EnvKnown:
			env = "environment not readable"
		case !p.HasGatewayEnv:
			env = "gateway env ✗"
		}
		fmt.Fprintf(w, "  language_server pid %d (%s), started %s: %s\n", p.PID, p.Flavor, agoText(now, p.Started), env)
	}
	if r.Fetch != nil {
		fmt.Fprintf(w, "  last model request: %s, client %q, %d request(s) on record\n", agoText(now, r.Fetch.At), r.Fetch.UserAgent, r.Fetch.Count)
	}
	if !r.Checked && r.Status != appIdle {
		fmt.Fprintln(w, "  (process environment is only inspected on Linux; relying on the gateway's request log)")
	}
	if r.Hint != "" {
		fmt.Fprintf(w, "  → %s\n", r.Hint)
	}
}

// fetchGatewayCatalogLog reads the gateway's record of model-catalog requests.
// ok is false when the gateway is unreachable or too old to have the endpoint.
func fetchGatewayCatalogLog(base string) (fetches []appFetch, started time.Time, ok bool) {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(base + "/api/v1/catalog/fetches")
	if err != nil {
		return nil, time.Time{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, false
	}
	var doc struct {
		GatewayStartedAt time.Time  `json:"gatewayStartedAt"`
		Fetches          []appFetch `json:"fetches"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, time.Time{}, false
	}
	sort.Slice(doc.Fetches, func(i, j int) bool { return doc.Fetches[i].At.After(doc.Fetches[j].At) })
	return doc.Fetches, doc.GatewayStartedAt, true
}

// appInputFn gathers the App evidence; tests replace it to stay hermetic.
var appInputFn = collectAppInput

// collectAppInput gathers the evidence for evaluateApp.
func collectAppInput(base string, expected int) appInput {
	in := appInput{Expected: expected}
	in.Procs, in.ProcsInspectable = listLanguageServers(base)
	in.Fetches, in.GatewayStarted, in.FetchesAvailable = fetchGatewayCatalogLog(base)
	return in
}

// languageServerFlavor summarises a language_server command line (NUL
// separated) as "<ide name> <subclient> <version>".
func languageServerFlavor(cmdline string) string {
	args := strings.Split(strings.TrimRight(cmdline, "\x00"), "\x00")
	get := func(flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	var parts []string
	for _, f := range []string{"--override_ide_name", "--subclient_type", "--override_ide_version"} {
		if v := get(f); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, " ")
}

// envHasGateway reports whether a NUL-separated environment block points
// CLOUD_CODE_URL at the gateway.
func envHasGateway(environ, base string) bool {
	want := strings.TrimRight(base, "/")
	for _, kv := range strings.Split(environ, "\x00") {
		if v, ok := strings.CutPrefix(kv, "CLOUD_CODE_URL="); ok {
			return strings.TrimRight(v, "/") == want
		}
	}
	return false
}
