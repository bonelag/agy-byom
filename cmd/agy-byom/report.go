package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
	"agy-byom/internal/version"
)

// A report is prepared locally and never sent by agy-byom. The user reads it,
// then chooses to send it (GitHub issue or email), as docs/BUG_REPORTING.md
// describes: strictly opt-in.

const (
	issueNewURL = "https://github.com/minhdevtry/agy-byom/issues/new"
	bugMailTo   = "minhdevtry+bug@gmail.com"
)

type reportProvider struct {
	API     string
	Models  int
	Enabled int
}

type reportInput struct {
	Version       string
	Origin        string
	OS, Arch      string
	AgyVersion    string
	GatewayOnline bool
	Home          string
	Providers     []reportProvider
	Fix           []fixResult
	Picker        *pickerReport
	App           *appReport
}

var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`eyJ[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{3,}`), "<jwt>"},
	{regexp.MustCompile(`(?i)(https?://)[^/\s:@]+:[^/\s@]+@`), "${1}<redacted>@"},
	{regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._\-]+`), "Bearer <redacted>"},
	{regexp.MustCompile(`\b(?:sk-|ksk_|ghp_|gho_|ghu_|ghs_|github_pat_|xox[baprs]-)[A-Za-z0-9_\-]{10,}`), "<secret>"},
	{regexp.MustCompile(`AIza[0-9A-Za-z_\-]{20,}`), "<secret>"},
	{regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`), "<email>"},
}

// redactText removes credentials, e-mail addresses and the home directory from
// free text before it goes into a report.
func redactText(s, home string) string {
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.with)
	}
	if len(home) > 1 {
		s = strings.ReplaceAll(s, home, "~")
	}
	return s
}

func reportTitle(in reportInput) string {
	problem := "problem report"
	for _, r := range in.Fix {
		if r.Status == fixFailed || r.Status == fixManual {
			problem = r.Name + " " + r.Status.String()
			break
		}
	}
	return fmt.Sprintf("[bug] agy-byom %s (%s/%s): %s", in.Version, in.OS, in.Arch, problem)
}

func buildReport(in reportInput) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("# agy-byom report")
	w("")
	w("_Prepared locally by `agy-byom report`. Nothing in this report was sent automatically. Read it, remove anything you do not want to share, then send it._")
	w("")
	w("## Environment")
	w("- agy-byom %s (%s)", in.Version, in.Origin)
	w("- OS: %s/%s", in.OS, in.Arch)
	if in.AgyVersion != "" {
		w("- agy CLI: %s", redactText(in.AgyVersion, in.Home))
	}
	w("- Gateway answering: %v", in.GatewayOnline)
	w("")
	w("## Providers (names, URLs and model IDs are left out)")
	if len(in.Providers) == 0 {
		w("- none configured")
	}
	for i, p := range in.Providers {
		w("- provider %d: API %s, %d model(s), %d enabled", i+1, p.API, p.Models, p.Enabled)
	}
	w("")
	w("## Health checks")
	for _, r := range in.Fix {
		detail := r.Detail
		if r.Name == "routing" || r.Name == "routing-refs" {
			detail = "references to models that are not configured (names omitted)"
			if r.Status == fixOK {
				detail = ""
			}
		}
		line := fmt.Sprintf("- %s: %s", r.Name, r.Status)
		if detail != "" {
			line += " — " + redactText(detail, in.Home)
		}
		w("%s", line)
	}
	if in.Picker != nil && !in.Picker.Skipped {
		w("")
		w("## Model picker (agy CLI)")
		w("- through the gateway environment: %s (%d listed, %d enabled)", in.Picker.Gateway.Status, in.Picker.Gateway.Seen, in.Picker.Gateway.Expected)
		w("- as typed in the shell: %s", in.Picker.AsTyped.Status)
		if in.Picker.Gateway.Error != "" {
			w("- error: %s", redactText(in.Picker.Gateway.Error, in.Home))
		}
	}
	if in.App != nil {
		w("")
		w("## Antigravity App")
		w("- %s", redactText(in.App.Detail, in.Home))
		if in.App.Fetch != nil {
			w("- last catalog request: HTTP %d, %d BYOM entries added", in.App.Fetch.Status, in.App.Fetch.InjectedModels)
		}
	}
	w("")
	w("## What happened")
	w("<describe what you did and what you expected>")
	return b.String()
}

func shortenForURL(title, body string, build func(title, body string) string, limit int) string {
	u := build(title, body)
	if len(u) <= limit {
		return u
	}
	const note = "\n\n…(truncated; the full report is saved on your machine, attach it)"
	for len(u) > limit && len(body) > 200 {
		body = body[:len(body)*9/10]
		u = build(title, body+note)
	}
	return u
}

func issueURL(title, body string) string {
	return shortenForURL(title, body, func(t, b string) string {
		q := url.Values{}
		q.Set("title", t)
		q.Set("body", b)
		return issueNewURL + "?" + q.Encode()
	}, 6500)
}

func mailtoURL(subject, body string) string {
	enc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return shortenForURL(subject, body, func(s, b string) string {
		return "mailto:" + bugMailTo + "?subject=" + enc(s) + "&body=" + enc(b)
	}, 1800)
}

// dryRunChecks reads the same conditions runFixes repairs, without changing
// anything, so a report can describe the current state.
func dryRunChecks(e fixEnv) []fixResult {
	var out []fixResult
	if e.GatewayUp() {
		out = append(out, fixResult{Name: "gateway"})
	} else {
		out = append(out, fixResult{"gateway", fixFailed, "gateway is not answering"})
	}
	cfg := e.Config()
	if n := e.PendingSync(cfg); n > 0 {
		out = append(out, fixResult{"antigravity-sync", fixFailed, fmt.Sprintf("%d item(s) not synced to Antigravity", n)})
	} else {
		out = append(out, fixResult{Name: "antigravity-sync"})
	}
	if outdated, why := e.PluginOutdated(); outdated {
		out = append(out, fixResult{"plugin", fixFailed, why})
	} else {
		out = append(out, fixResult{Name: "plugin"})
	}
	if n := len(danglingRoutingRefs(cfg)); n > 0 {
		out = append(out, fixResult{"routing-refs", fixManual, fmt.Sprintf("%d routing reference(s) to models that are not configured", n)})
	} else {
		out = append(out, fixResult{Name: "routing-refs"})
	}
	return out
}

func cmdReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	printOnly := fs.Bool("print", false, "Print the report instead of saving it")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	cfg := store.Get()
	home, _ := os.UserHomeDir()
	env := realFixEnv(store)
	bi := version.CurrentBuildInfo()
	in := reportInput{
		Version: bi.Version, Origin: bi.Origin, OS: runtime.GOOS, Arch: runtime.GOARCH,
		GatewayOnline: env.GatewayUp(), Home: home, Fix: dryRunChecks(env),
	}
	for _, p := range cfg.Providers {
		rp := reportProvider{API: p.API, Models: len(p.Models)}
		for _, m := range p.Models {
			if p.Enabled && m.Enabled {
				rp.Enabled++
			}
		}
		in.Providers = append(in.Providers, rp)
	}
	if in.GatewayOnline {
		base := antigravity.EndpointBase(cfg)
		pr := probeAgyPicker(context.Background(), cfg, base, existingCertBundle(store.Path()), defaultPickerDeps())
		in.Picker, in.AgyVersion = &pr, pr.AgyVersion
		app := evaluateApp(appInputFn(base, len(expectedPickerModels(cfg))), time.Now())
		in.App = &app
	}
	body := buildReport(in)
	if *printOnly {
		fmt.Print(body)
		return nil
	}
	dir := filepath.Join(filepath.Dir(store.Path()), "reports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "agy-byom-report-"+time.Now().UTC().Format("20060102T150405")+".md")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return err
	}
	title := reportTitle(in)
	fmt.Println("agy-byom report")
	fmt.Println("===============")
	fmt.Printf("Saved: %s\n", path)
	fmt.Println("Nothing was sent. Provider names, URLs, model IDs, keys, e-mail addresses and your home path are left out. Open the file and check it first.")
	fmt.Println("\nTo send it to the maintainer, pick one:")
	fmt.Printf("  GitHub issue (opens a pre-filled form in your browser):\n    %s\n", issueURL(title, body))
	fmt.Printf("  Email (no GitHub account needed):\n    %s\n", mailtoURL(title, body))
	return nil
}
