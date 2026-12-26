package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestRedactText(t *testing.T) {
	cases := map[string]string{
		"key sk-abcdefghijklmnop1234 here":                    "sk-",
		"token ghp_abcdefghijklmnopqrstuvwxyz0123456789":      "ghp_",
		"Authorization: Bearer abc.def.ghi":                   "abc.def.ghi",
		"mail me at someone@example.com":                      "someone@example.com",
		"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.sgn": "eyJhbGci",
		"url https://user:hunter2@host.example/v1":            "hunter2",
		"google AIzaSyA1234567890abcdefghijklmnopqrstu":       "AIzaSy",
		"kiro ksk_abcdefghijklmnopqrstuvwx":                   "ksk_abcdef",
	}
	for in, leak := range cases {
		got := redactText(in, "/home/someone")
		if strings.Contains(got, leak) {
			t.Errorf("redactText(%q) = %q still contains %q", in, got, leak)
		}
	}
	if got := redactText("config at /home/someone/.config/agy-byom/config.json", "/home/someone"); got != "config at ~/.config/agy-byom/config.json" {
		t.Errorf("home directory must become ~: %q", got)
	}
	if got := redactText("plain text stays", "/home/someone"); got != "plain text stays" {
		t.Errorf("ordinary text must be untouched: %q", got)
	}
}

func sampleReport() reportInput {
	return reportInput{
		Version: "1.5.6", Origin: "release", OS: "linux", Arch: "amd64", AgyVersion: "1.5.31",
		GatewayOnline: true, Home: "/home/someone",
		Providers: []reportProvider{{API: "openai-compatible", Models: 3, Enabled: 2}},
		Fix: []fixResult{
			{Name: "gateway", Status: fixOK},
			{Name: "routing-refs", Status: fixManual, Detail: "routing.defaultModel points at \"muagi/secret-model\""},
			{Name: "antigravity-sync", Status: fixFailed, Detail: "open /home/someone/.gemini/antigravity/settings.json: permission denied"},
		},
	}
}

func TestBuildReportOmitsPrivateData(t *testing.T) {
	out := buildReport(sampleReport())
	for _, leak := range []string{"muagi", "secret-model", "/home/someone", "sk-"} {
		if strings.Contains(out, leak) {
			t.Fatalf("report leaks %q:\n%s", leak, out)
		}
	}
	for _, want := range []string{"1.5.6", "linux/amd64", "1.5.31", "openai-compatible", "antigravity-sync", "permission denied", "~/.gemini"} {
		if !strings.Contains(out, want) {
			t.Fatalf("report should contain %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "Nothing in this report was sent") {
		t.Fatalf("report must say it was not sent automatically:\n%s", out)
	}
}

func TestReportTitlePicksFirstUnresolved(t *testing.T) {
	title := reportTitle(sampleReport())
	if !strings.Contains(title, "agy-byom 1.5.6") || !strings.Contains(title, "antigravity-sync") && !strings.Contains(title, "routing-refs") {
		t.Fatalf("title = %q", title)
	}
}

func TestIssueURLRoundTripsAndStaysShort(t *testing.T) {
	body := strings.Repeat("line of the report\n", 2000)
	u := issueURL("title with spaces & symbols", body)
	if !strings.HasPrefix(u, "https://github.com/minhdevtry/agy-byom/issues/new?") {
		t.Fatalf("url = %q", u)
	}
	if len(u) > 7000 {
		t.Fatalf("url too long for browsers: %d", len(u))
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Query().Get("title") != "title with spaces & symbols" {
		t.Fatalf("title did not round-trip: %q", parsed.Query().Get("title"))
	}
	if !strings.Contains(parsed.Query().Get("body"), "truncated") {
		t.Fatal("a cut body must say it was truncated and point at the full file")
	}
}

func TestMailtoURL(t *testing.T) {
	u := mailtoURL("[agy-byom][bug] x", "body text")
	if !strings.HasPrefix(u, "mailto:minhdevtry+bug@gmail.com?") {
		t.Fatalf("mailto = %q", u)
	}
}
