package webkit

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func TestDisplayHost(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"cobalt://home", ""},
		{"cobalt://home/", ""},
		{"about:blank", ""},
		{"cobalt://about", "about"},
		{"cobalt://mods", "mods"},
		{"cobalt://poison", "poison"},
		{"cobalt://poisoning", "poison"},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "youtube.com"},
		{"https://search.brave.com/search?q=cobalt", "search.brave.com"},
		{"https://GitHub.com/cinderflaer/cobalt", "github.com"},
		{"https://www.example.com:443/path", "example.com"},
		{"http://www.example.com:80/path", "example.com"},
		{"http://localhost:8080/api", "localhost:8080"},
		{"https://example.com:8443/app", "example.com:8443"},
		{"http://[::1]:3000/test", "[::1]:3000"},
		{"http://[::1]/test", "[::1]"},
	}
	for _, tc := range cases {
		if got := DisplayHost(tc.in); got != tc.want {
			t.Errorf("DisplayHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEditableOmniboxURL(t *testing.T) {
	if got := EditableOmniboxURL("cobalt://home"); got != "" {
		t.Fatalf("EditableOmniboxURL(cobalt://home) = %q, want empty", got)
	}
	if got := EditableOmniboxURL("  https://github.com/org/repo  "); got != "https://github.com/org/repo" {
		t.Fatalf("EditableOmniboxURL web = %q", got)
	}
	if got := EditableOmniboxURL("cobalt://mods"); got != "cobalt://mods" {
		t.Fatalf("EditableOmniboxURL(cobalt://mods) = %q", got)
	}
}

func TestResolveNavigation(t *testing.T) {
	brave := config.DefaultSearchURL
	cases := []struct {
		input  string
		search string
		want   string
	}{
		{"", brave, "cobalt://home"},
		{"   ", brave, "cobalt://home"},
		{"cobalt://home", brave, "cobalt://home"},
		{"cobalt://poisoning", brave, "cobalt://poison"},
		{"cobalt://mods", brave, "cobalt://mods"},
		{"cobalt://about", brave, "cobalt://about"},
		{"https://youtube.com", brave, "https://youtube.com"},
		{"http://example.org/foo", brave, "http://example.org/foo"},
		{"github.com/cinderflaer/cobalt", brave, "https://github.com/cinderflaer/cobalt"},
		{"localhost:3000", brave, "http://localhost:3000"},
		{"127.0.0.1:8080/health", brave, "http://127.0.0.1:8080/health"},
		{"wayland frosted glass", brave, "https://search.brave.com/search?q=wayland+frosted+glass"},
		{"cobalt browser", "", "https://search.brave.com/search?q=cobalt+browser"},
		{"rust lang", "https://duckduckgo.com/?q=%s", "https://duckduckgo.com/?q=rust+lang"},
		{"singleword", brave, "https://search.brave.com/search?q=singleword"},
	}
	for _, tc := range cases {
		if got := ResolveNavigation(tc.input, tc.search); got != tc.want {
			t.Errorf("ResolveNavigation(%q, %q) = %q, want %q", tc.input, tc.search, got, tc.want)
		}
	}
}

func TestAllowWebNavigation(t *testing.T) {
	if !AllowWebNavigation("https://example.com", "https://github.com") {
		t.Fatal("expected web -> web navigation allowed")
	}
	if AllowWebNavigation("https://example.com", "cobalt://mods") {
		t.Fatal("expected web -> cobalt:// navigation blocked")
	}
	if AllowWebNavigation("https://example.com", "cobalt://poison") {
		t.Fatal("expected web -> cobalt://poison navigation blocked")
	}
	if !AllowWebNavigation("cobalt://home", "cobalt://mods") {
		t.Fatal("expected cobalt:// -> cobalt:// navigation allowed")
	}
	if !AllowWebNavigation("cobalt://home", "https://search.brave.com/search?q=hi") {
		t.Fatal("expected cobalt:// -> web navigation allowed")
	}
}

func TestFirefoxStealthScript(t *testing.T) {
	id := types.FirefoxIdentity{
		UserAgent:  `Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0`,
		Platform:   "Linux x86_64",
		AppVersion: "5.0 (X11)",
		DoNotTrack: "1",
	}
	js := FirefoxStealthScript(id)

	wantSubstrings := []string{
		`define('userAgent', "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0")`,
		`define('platform', "Linux x86_64")`,
		`define('appVersion', "5.0 (X11)")`,
		`define('vendor', "")`,
		`define('product', "Gecko")`,
		`define('webdriver', false)`,
		`define('doNotTrack', "1")`,
	}
	for _, sub := range wantSubstrings {
		if !strings.Contains(js, sub) {
			t.Errorf("FirefoxStealthScript missing %q in:\n%s", sub, js)
		}
	}

	// Verify defaults & safe JSON quoting against quotes/newlines.
	injected := FirefoxStealthScript(types.FirefoxIdentity{
		UserAgent: "UA\"');alert(1)//",
	})
	if strings.Contains(injected, `alert(1)//"`) && !strings.Contains(injected, `\"`) {
		t.Fatalf("expected JSON-escaped quote in stealth script, got:\n%s", injected)
	}
	if !strings.Contains(injected, `define('platform', "Linux x86_64")`) {
		t.Fatalf("expected fallback default platform in stealth script")
	}
}

func TestBuildCobaltPageHTMLRoutesAndEscaping(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 22, 10, 0, time.UTC)
	data := CobaltPageData{
		Identity: types.FirefoxIdentity{
			UserAgent:      `Firefox/133.0 <script>alert("ua")</script>`,
			TLSProfile:     "Firefox_133",
			Platform:       "Linux x86_64",
			AppVersion:     "5.0 (X11)",
			AcceptLanguage: "en-US,en;q=0.5",
			AcceptEncoding: "gzip, deflate, br, zstd",
			DoNotTrack:     "1",
			SecGPC:         "1",
		},
		PoisonStats: types.PoisonStats{
			Enabled:                true,
			TotalEvents:            42,
			DecoysSent:             15,
			TrackerParamsPoisoned:  12,
			CookiesPoisoned:        8,
			TrackersShortCircuited: 7,
			RecentEvents: []types.PoisonEvent{
				{
					Timestamp:  now,
					Kind:       types.PoisonShortCircuit,
					Target:     "https://tracker.test/<img src=x onerror=alert(1)>",
					Detail:     "blocked <script>xss</script>",
					StatusCode: 204,
				},
			},
		},
		Mods: []types.ModInfo{
			{
				ID:          "core-firefox-identity",
				Name:        "Firefox 133 Identity",
				Version:     "1.0.0",
				Author:      "Cobalt",
				Description: "Core network fingerprint",
				Enabled:     true,
				Hooks:       []string{"core"},
			},
			{
				ID:          "ublock-origin",
				Name:        `uBlock <script>evil()</script>`,
				Version:     "1.5",
				Author:      `Author <b>1</b>`,
				Description: `Blocks ads & <img onerror=1>`,
				Enabled:     true,
				HasCSS:      true,
				HasJS:       true,
				Matches:     []string{"*://*/*"},
				LastError:   `<svg onload=alert(1)>`,
			},
		},
		LastLoadMs: 37.4,
		ProxyURL:   "http://127.0.0.1:41234",
	}

	// 1. cobalt://home — ultra-clean transparent frosted glass page with centered Cobalt + search bar
	homeHTML := BuildCobaltPageHTML("cobalt://home", data)
	for _, want := range []string{
		"rgba(18, 26, 38, 0.38)",
		"<h1 class=\"wordmark\">Cobalt</h1>",
		"Search or enter URL...",
		"window.webkit.messageHandlers.cobalt.postMessage",
	} {
		if !strings.Contains(homeHTML, want) {
			t.Errorf("home HTML missing %q", want)
		}
	}

	// 2. cobalt://about — identity + timings + safe HTML escaping
	aboutHTML := BuildCobaltPageHTML("cobalt://about", data)
	if !strings.Contains(aboutHTML, "rgba(18, 26, 38, 0.38)") {
		t.Error("about HTML missing transparent glass background")
	}
	if !strings.Contains(aboutHTML, "Firefox_133") || !strings.Contains(aboutHTML, "37.4 ms") {
		t.Error("about HTML missing identity or load timing")
	}
	if strings.Contains(aboutHTML, `<script>alert("ua")</script>`) {
		t.Fatal("about HTML failed to escape untrusted User-Agent")
	}

	// 3. cobalt://mods — core pill, toggle button, safe HTML escaping
	modsHTML := BuildCobaltPageHTML("cobalt://mods", data)
	if !strings.Contains(modsHTML, "CORE") || !strings.Contains(modsHTML, `data-mod-id="ublock-origin"`) {
		t.Error("mods HTML missing CORE pill or toggle button")
	}
	if strings.Contains(modsHTML, `<script>evil()</script>`) || strings.Contains(modsHTML, `<svg onload=alert(1)>`) {
		t.Fatal("mods HTML failed to escape untrusted mod metadata")
	}

	// 4. cobalt://poison — counters, decoy burst action, recent events, safe HTML escaping
	poisonHTML := BuildCobaltPageHTML("cobalt://poison", data)
	for _, want := range []string{"Data Poisoning", "Send Decoy Burst", ">42<", ">15<", "14:22:10"} {
		if !strings.Contains(poisonHTML, want) {
			t.Errorf("poison HTML missing %q", want)
		}
	}
	if strings.Contains(poisonHTML, `<img src=x onerror=alert(1)>`) || strings.Contains(poisonHTML, `<script>xss</script>`) {
		t.Fatal("poison HTML failed to escape untrusted event fields")
	}
}

func TestLoadSavePins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "pins.json")

	// Missing file returns empty slice and nil error (zero pre-pinned sites by default).
	pins, err := LoadPins(path)
	if err != nil {
		t.Fatalf("LoadPins missing file err = %v", err)
	}
	if len(pins) != 0 {
		t.Fatalf("LoadPins missing file len = %d, want 0", len(pins))
	}

	// Save filters non-web URLs, deduplicates canonical keys, fills empty title with DisplayHost.
	input := []PinnedTab{
		{URL: "https://www.youtube.com/", Title: "YouTube"},
		{URL: "https://www.youtube.com#frag", Title: "Duplicate YouTube"},
		{URL: "cobalt://home", Title: "Should Not Save"},
		{URL: "https://github.com/cinderflaer/cobalt", Title: ""},
		{URL: "javascript:alert(1)", Title: "XSS"},
	}
	if err := SavePins(path, input); err != nil {
		t.Fatalf("SavePins err = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("pins.json not written: %v", err)
	}

	loaded, err := LoadPins(path)
	if err != nil {
		t.Fatalf("LoadPins roundtrip err = %v", err)
	}
	if len(loaded) != 2 {
		t.Fatalf("loaded len = %d, want 2: %+v", len(loaded), loaded)
	}
	if loaded[0].URL != "https://www.youtube.com/" || loaded[0].Title != "YouTube" {
		t.Errorf("pin[0] = %+v", loaded[0])
	}
	if loaded[1].URL != "https://github.com/cinderflaer/cobalt" || loaded[1].Title != "github.com" {
		t.Errorf("pin[1] = %+v", loaded[1])
	}

	// Enforce maxPinnedTabs cap.
	var many []PinnedTab
	for i := 0; i < 20; i++ {
		many = append(many, PinnedTab{URL: "https://site" + string(rune('a'+i)) + ".example.com"})
	}
	if err := SavePins(path, many); err != nil {
		t.Fatalf("SavePins many err = %v", err)
	}
	capped, err := LoadPins(path)
	if err != nil {
		t.Fatalf("LoadPins capped err = %v", err)
	}
	if len(capped) != maxPinnedTabs {
		t.Fatalf("capped len = %d, want %d", len(capped), maxPinnedTabs)
	}
}

func TestEmbeddedIconsAndTinting(t *testing.T) {
	allIcons := []IconName{
		IconSidebar, IconBack, IconForward, IconReload, IconClose, IconPlus,
		IconPin, IconPoison, IconMods, IconSpeed, IconHome, IconSearch,
	}
	for _, name := range allIcons {
		raw, ok := RawIconPNG(name)
		if !ok || len(raw) == 0 {
			t.Fatalf("RawIconPNG(%q) missing", name)
		}
		tinted, ok := TintedIconPNG(name, IconColorMuted)
		if !ok || len(tinted) == 0 {
			t.Fatalf("TintedIconPNG(%q) failed", name)
		}
		img, err := png.Decode(bytes.NewReader(tinted))
		if err != nil {
			t.Fatalf("TintedIconPNG(%q) invalid PNG: %v", name, err)
		}
		b := img.Bounds()
		if b.Dx() != 64 || b.Dy() != 64 {
			t.Errorf("icon %q size = %dx%d, want 64x64", name, b.Dx(), b.Dy())
		}
	}
}

func TestIsCoreModAndFormatSpeedLabel(t *testing.T) {
	if !IsCoreMod(types.ModInfo{ID: "core-firefox-identity"}, nil) {
		t.Error("expected core-firefox-identity to be core")
	}
	if !IsCoreMod(types.ModInfo{ID: "data-poisoning"}, nil) {
		t.Error("expected data-poisoning to be core")
	}
	if !IsCoreMod(types.ModInfo{ID: "custom", Hooks: []string{"core"}}, nil) {
		t.Error("expected hook=core to be core")
	}
	if IsCoreMod(types.ModInfo{ID: "ublock-origin"}, nil) {
		t.Error("expected ublock-origin to be toggleable")
	}
	if got := FormatSpeedLabel(0); got != "FF 133" {
		t.Errorf("FormatSpeedLabel(0) = %q", got)
	}
	if got := FormatSpeedLabel(4.25); got != "FF 133 · 4.2ms" && got != "FF 133 · 4.3ms" {
		t.Errorf("FormatSpeedLabel(4.25) = %q", got)
	}
	if got := FormatSpeedLabel(128.4); got != "FF 133 · 128ms" {
		t.Errorf("FormatSpeedLabel(128.4) = %q", got)
	}
}

func TestNewAppAndCloseHeadless(t *testing.T) {
	app := NewApp(nil, nil, nil, "http://127.0.0.1:9999")
	if app == nil {
		t.Fatal("NewApp returned nil")
	}
	if app.proxyURL != "http://127.0.0.1:9999" {
		t.Errorf("proxyURL = %q", app.proxyURL)
	}
	app.Close()
	if err := app.Run("cobalt://home"); err == nil {
		t.Fatal("expected Run after Close to return error")
	}
}
