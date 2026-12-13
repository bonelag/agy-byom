package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
)

// repeatedFlag collects every occurrence of a repeatable string flag.
type repeatedFlag []string

func (r *repeatedFlag) String() string { return strings.Join(*r, ",") }

func (r *repeatedFlag) Set(v string) error {
	*r = append(*r, v)
	return nil
}

// cmdSettings is the CLI counterpart of the Studio controls for the outbound
// proxy, extra fallback statuses and hidden models.
func cmdSettings(args []string) error {
	fs := flag.NewFlagSet("settings", flag.ContinueOnError)
	if transferJSONRequested(args) {
		fs.SetOutput(io.Discard)
	}
	cfgPath := fs.String("config", "", "Path to config.json vault")
	proxyFlag := fs.String("proxy-url", "", "Outbound proxy for upstream requests (http, https, socks5, socks5h)")
	clearProxy := fs.Bool("clear-proxy", false, "Remove the outbound proxy (HTTP_PROXY/HTTPS_PROXY still apply)")
	statusesFlag := fs.String("fallback-on-statuses", "", "Extra fallback triggers on top of 408/429: comma-separated codes (400-599), 4xx, 5xx or any")
	clearStatuses := fs.Bool("clear-fallback-on-statuses", false, "Remove extra fallback triggers (408/429 defaults stay)")
	var hide, unhide repeatedFlag
	fs.Var(&hide, "hide", "Hide provider/model from the Antigravity picker but keep it routable (repeatable)")
	fs.Var(&unhide, "unhide", "Show a hidden provider/model in the Antigravity picker again (repeatable)")
	syncFlag := fs.Bool("sync", false, "Apply Antigravity sync after saving")
	jsonOut := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return transferCLIError(transferJSONRequested(args), err)
	}
	fail := func(err error) error { return transferCLIError(*jsonOut, err) }
	if fs.NArg() > 0 {
		return fail(fmt.Errorf("unexpected argument %q (see agy-byom settings --help)", fs.Arg(0)))
	}

	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["proxy-url"] && *clearProxy {
		return fail(errors.New("use either --proxy-url or --clear-proxy, not both"))
	}
	if set["fallback-on-statuses"] && *clearStatuses {
		return fail(errors.New("use either --fallback-on-statuses or --clear-fallback-on-statuses, not both"))
	}

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return fail(err)
	}
	cfg := store.Get()
	changed := false
	if set["proxy-url"] {
		cfg.Server.ProxyURL = strings.TrimSpace(*proxyFlag)
		changed = true
	}
	if *clearProxy {
		cfg.Server.ProxyURL = ""
		changed = true
	}
	if set["fallback-on-statuses"] {
		var statuses []string
		for _, tok := range strings.Split(*statusesFlag, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				statuses = append(statuses, tok)
			}
		}
		cfg.Routing.FallbackOnStatuses = statuses
		changed = true
	}
	if *clearStatuses {
		cfg.Routing.FallbackOnStatuses = nil
		changed = true
	}
	for _, ref := range hide {
		if err := setModelHidden(&cfg, ref, true); err != nil {
			return fail(err)
		}
		changed = true
	}
	for _, ref := range unhide {
		if err := setModelHidden(&cfg, ref, false); err != nil {
			return fail(err)
		}
		changed = true
	}

	if changed {
		if err := store.Save(cfg); err != nil {
			return fail(err)
		}
		notifyGatewayReload(store.Get())
	}
	var syncSt *antigravity.SyncStatus
	if *syncFlag {
		st, serr := antigravity.ApplySync(store.Get())
		if serr != nil {
			return fail(serr)
		}
		syncSt = &st
	}

	saved := store.Get()
	hidden := hiddenModelRefs(saved)
	if *jsonOut {
		out := map[string]any{
			"ok":                 true,
			"changed":            changed,
			"proxyUrl":           config.MaskProxyURL(saved.Server.ProxyURL),
			"fallbackOnStatuses": saved.Routing.FallbackOnStatuses,
			"hiddenModels":       hidden,
			"configPath":         store.Path(),
		}
		if syncSt != nil {
			out["antigravity"] = syncSt
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if changed {
		fmt.Printf("✓ Saved settings to %s\n", store.Path())
	}
	proxy := config.MaskProxyURL(saved.Server.ProxyURL)
	if proxy == "" {
		proxy = "(none; HTTP_PROXY/HTTPS_PROXY apply)"
	}
	statuses := strings.Join(saved.Routing.FallbackOnStatuses, ",")
	if statuses == "" {
		statuses = "(defaults only: 408, 429)"
	}
	fmt.Printf("Outbound proxy        : %s\n", proxy)
	fmt.Printf("Extra fallback status : %s\n", statuses)
	hiddenText := strings.Join(hidden, ", ")
	if hiddenText == "" {
		hiddenText = "(none)"
	}
	fmt.Printf("Hidden models         : %s\n", hiddenText)
	if syncSt != nil {
		fmt.Printf("✓ Synced %d model(s) to Antigravity\n", len(syncSt.SyncedKeys))
	}
	return nil
}

// setModelHidden flips ModelConfig.Hidden for "provider/model", where model is
// the upstream ID or alias (model IDs may themselves contain '/').
func setModelHidden(cfg *config.Config, ref string, hidden bool) error {
	providerID, modelID, ok := strings.Cut(strings.TrimSpace(ref), "/")
	if !ok || providerID == "" || modelID == "" {
		return fmt.Errorf("model reference %q must look like provider/model", ref)
	}
	for i := range cfg.Providers {
		if cfg.Providers[i].ID != providerID {
			continue
		}
		for j := range cfg.Providers[i].Models {
			m := &cfg.Providers[i].Models[j]
			if m.ID == modelID || (m.Alias != "" && m.Alias == modelID) {
				m.Hidden = hidden
				return nil
			}
		}
		return fmt.Errorf("provider %q has no model %q", providerID, modelID)
	}
	return fmt.Errorf("unknown provider %q", providerID)
}

func hiddenModelRefs(cfg config.Config) []string {
	refs := []string{}
	for _, p := range cfg.Providers {
		for _, m := range p.Models {
			if m.Hidden {
				refs = append(refs, p.ID+"/"+m.ID)
			}
		}
	}
	return refs
}
