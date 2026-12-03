package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/mod"
	cnet "github.com/cinderflaer/cobalt/internal/net"
	"github.com/cinderflaer/cobalt/internal/types"
)

func newTestFrame(t *testing.T, rt http.RoundTripper, extra ...Option) *Frame {
	t.Helper()
	cfg := config.Default()
	cfg.Mods.Dirs = nil // isolate from any user ~/.config/cobalt/mods on host

	opts := []Option{
		WithDisableBackgroundDecoys(),
		WithModOptions(mod.WithStatePath(filepath.Join(t.TempDir(), "mods-state.json"))),
	}
	if rt != nil {
		opts = append(opts, WithNetOptions(cnet.WithTransport(rt)))
	}
	opts = append(opts, extra...)

	f, err := NewFrame(cfg, opts...)
	if err != nil {
		t.Fatalf("NewFrame failed: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestFrameMountsCoreModulesAndBuiltins(t *testing.T) {
	f := newTestFrame(t, nil)

	mods := f.ModManager.ListMods()
	byID := make(map[string]types.ModInfo, len(mods))
	for _, m := range mods {
		byID[m.ID] = m
	}

	coreIDs := []string{
		CoreModFirefoxIdentity,
		CoreModRenderEngine,
		CoreModJSRuntime,
		CoreModMediaPlayer,
		CoreModDataPoisoning,
	}
	for _, id := range coreIDs {
		info, ok := byID[id]
		if !ok {
			t.Fatalf("expected core module %q to be registered", id)
		}
		if !info.Enabled {
			t.Fatalf("expected core module %q to be enabled", id)
		}
		if !f.ModManager.IsCore(id) {
			t.Fatalf("expected IsCore(%q) == true", id)
		}
		if !slices.Contains(info.Hooks, mod.PermCore) {
			t.Fatalf("expected core module %q to carry %q in Hooks, got %v", id, mod.PermCore, info.Hooks)
		}
		if err := f.ModManager.SetEnabled(id, false); !errors.Is(err, mod.ErrCoreModLocked) {
			t.Fatalf("expected ErrCoreModLocked disabling %q, got %v", id, err)
		}
	}

	if !f.NetClient.IsPoisoningEnabled() {
		t.Fatalf("expected core data poisoning to be enabled on NetClient")
	}
	if f.MediaPlayer == nil {
		t.Fatalf("expected Frame.MediaPlayer to be initialized")
	}

	// Built-in toggleable mods live on the exact same ModManager.
	cleanLinks, ok := byID["clean-links"]
	if !ok || !cleanLinks.Enabled || f.ModManager.IsCore("clean-links") {
		t.Fatalf("expected toggleable enabled clean-links mod, got %+v", cleanLinks)
	}
	if err := f.ModManager.SetEnabled("clean-links", false); err != nil {
		t.Fatalf("expected clean-links to be toggleable: %v", err)
	}

	ublock, ok := byID["ublock-origin"]
	if !ok || !ublock.Enabled || f.ModManager.IsCore("ublock-origin") {
		t.Fatalf("expected toggleable enabled ublock-origin mod, got %+v", ublock)
	}
	if err := f.ModManager.SetEnabled("ublock-origin", false); err != nil {
		t.Fatalf("expected ublock-origin to be toggleable: %v", err)
	}

	reader, ok := byID["cobalt-reader"]
	if !ok || reader.Enabled || f.ModManager.IsCore("cobalt-reader") {
		t.Fatalf("expected toggleable default-off cobalt-reader mod, got %+v", reader)
	}
	if err := f.ModManager.SetEnabled("cobalt-reader", true); err != nil {
		t.Fatalf("expected cobalt-reader to be toggleable: %v", err)
	}

	ytNative, ok := byID["youtube-native"]
	if !ok || ytNative.Enabled || f.ModManager.IsCore("youtube-native") {
		t.Fatalf("expected toggleable default-off youtube-native mod, got %+v", ytNative)
	}
	if err := f.ModManager.SetEnabled("youtube-native", true); err != nil {
		t.Fatalf("expected youtube-native to be toggleable: %v", err)
	}
}

func TestFrameLoadPageEndToEndAndCaching(t *testing.T) {
	var seenUA atomic.Value
	var seenQuery atomic.Value
	var cssHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/style.css":
			cssHits.Add(1)
			w.Header().Set("Content-Type", "text/css")
			w.Header().Set("Cache-Control", "public, max-age=300")
			_, _ = w.Write([]byte(`body { color: #112233; } h1 { font-size: 28px; }`))
		default:
			seenUA.Store(r.Header.Get("User-Agent"))
			seenQuery.Store(r.URL.RawQuery)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=300")
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
  <title>Cobalt Frame Test</title>
  <link rel="stylesheet" href="/style.css">
</head>
<body>
  <main>
    <h1>Hello Cobalt</h1>
    <p>Fast privacy-first rendering.</p>
    <a href="/next">Next Page</a>
  </main>
</body>
</html>`))
		}
	}))
	defer srv.Close()

	f := newTestFrame(t, srv.Client().Transport)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// With clean-links enabled (default), tracking params are stripped cleanly on the wire.
	page, err := f.LoadPage(ctx, srv.URL+"/?utm_source=adnetwork&keep=1", 1024)
	if err != nil {
		t.Fatalf("LoadPage failed: %v", err)
	}

	if page.Title != "Cobalt Frame Test" {
		t.Fatalf("expected title %q, got %q", "Cobalt Frame Test", page.Title)
	}
	if len(page.DisplayList.Commands) == 0 {
		t.Fatalf("expected non-empty DisplayList commands")
	}
	if len(page.DisplayList.HitRegions) == 0 {
		t.Fatalf("expected at least one HitRegion for link")
	}
	if page.Timings.TotalMs <= 0 {
		t.Fatalf("expected positive TotalMs, got %v", page.Timings.TotalMs)
	}
	if cssHits.Load() == 0 {
		t.Fatalf("expected stylesheet /style.css to be fetched")
	}

	ua, _ := seenUA.Load().(string)
	if !strings.Contains(ua, "Firefox/133.0") {
		t.Fatalf("expected Firefox 133 User-Agent on wire, got %q", ua)
	}

	rawQuery, _ := seenQuery.Load().(string)
	if strings.Contains(rawQuery, "utm_source") {
		t.Fatalf("expected clean-links to strip utm_source tracking param, got query %q", rawQuery)
	}
	if !strings.Contains(rawQuery, "keep=1") {
		t.Fatalf("expected non-tracking param keep=1 preserved, got query %q", rawQuery)
	}

	// With clean-links disabled, core Data Poisoning rewrites tracking params on the wire.
	if err := f.ModManager.SetEnabled("clean-links", false); err != nil {
		t.Fatalf("SetEnabled(clean-links, false) failed: %v", err)
	}
	if _, err := f.LoadPage(ctx, srv.URL+"/poison-check?utm_source=adnetwork&keep=1", 1024); err != nil {
		t.Fatalf("LoadPage /poison-check failed: %v", err)
	}
	poisonQuery, _ := seenQuery.Load().(string)
	if strings.Contains(poisonQuery, "utm_source=adnetwork") {
		t.Fatalf("expected utm_source tracking param to be poisoned, got query %q", poisonQuery)
	}
	if !strings.Contains(poisonQuery, "keep=1") {
		t.Fatalf("expected non-tracking param keep=1 preserved, got query %q", poisonQuery)
	}
	if stats := f.NetClient.PoisonStats(); stats.TrackerParamsPoisoned == 0 {
		t.Fatalf("expected PoisonStats.TrackerParamsPoisoned > 0, got %+v", stats)
	}
	_ = f.ModManager.SetEnabled("clean-links", true)

	// Second load of a stable URL should hit the HTTP cache.
	page1, err := f.LoadPage(ctx, srv.URL+"/cached", 1024)
	if err != nil {
		t.Fatalf("first /cached load failed: %v", err)
	}
	if page1.Title != "Cobalt Frame Test" {
		t.Fatalf("unexpected title: %q", page1.Title)
	}
	page2, err := f.LoadPage(ctx, srv.URL+"/cached", 1024)
	if err != nil {
		t.Fatalf("second /cached load failed: %v", err)
	}
	if page2.Timings.CacheHits == 0 {
		t.Fatalf("expected cached second load to record CacheHits > 0, got %+v", page2.Timings)
	}
}

func TestFrameDeepModHooksSyntheticDisplayListAndUIPage(t *testing.T) {
	f := newTestFrame(t, nil)

	var dlHookCalled atomic.Bool
	err := f.ModManager.RegisterNativeMod(mod.NativeMod{
		ID:               "test-deep-mod",
		Name:             "Test Deep Mod",
		Version:          "1.0.0",
		EnabledByDefault: true,
		Permissions:      []string{"engine.net", "engine.displaylist", "engine.ui"},
		Matches:          []string{"*"},
		OnRequest: func(ctx *types.ModHookContext) error {
			if strings.Contains(ctx.URL, "synthetic.local") {
				mod.SetSyntheticResponse(ctx, http.StatusOK, "text/html", "<html><head><title>Synthetic OK</title></head><body><h1>Intercepted</h1></body></html>")
			}
			return nil
		},
		OnDisplayList: func(dl *types.DisplayList, pageURL string) error {
			dlHookCalled.Store(true)
			dl.Commands = append(dl.Commands, types.DrawCmd{
				Op:    types.DrawFillRect,
				Rect:  types.Rect{X: 0, Y: 0, W: 4, H: 4},
				Color: types.Color{R: 59, G: 130, B: 246, A: 255},
			})
			return nil
		},
		OnUIPage: func(route string) (string, bool) {
			if route == "cobalt://frame-test" {
				return "<html><head><title>Mod UI Page</title></head><body><h1>Custom Mod Route</h1></body></html>", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatalf("RegisterNativeMod failed: %v", err)
	}

	ctx := context.Background()

	// 1. SyntheticResponse bypasses network completely.
	synPage, err := f.LoadPage(ctx, "https://synthetic.local/demo", 800)
	if err != nil {
		t.Fatalf("LoadPage synthetic failed: %v", err)
	}
	if synPage.Title != "Synthetic OK" {
		t.Fatalf("expected Synthetic OK title, got %q", synPage.Title)
	}
	if !dlHookCalled.Load() {
		t.Fatalf("expected OnDisplayList hook to run")
	}

	// 2. Custom cobalt:// route resolved by deep mod.
	dlHookCalled.Store(false)
	modPage, err := f.LoadPage(ctx, "cobalt://frame-test", 800)
	if err != nil {
		t.Fatalf("LoadPage cobalt://frame-test failed: %v", err)
	}
	if modPage.Title != "Mod UI Page" {
		t.Fatalf("expected Mod UI Page title, got %q", modPage.Title)
	}
	if !dlHookCalled.Load() {
		t.Fatalf("expected OnDisplayList hook to run on custom mod UI page")
	}
}

func TestFrameUIAppWiring(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>UI Wired</title></head><body><h1>Works</h1></body></html>`))
	}))
	defer srv.Close()

	f := newTestFrame(t, srv.Client().Transport)
	browserApp := f.NewUIApp()
	defer browserApp.Close()

	browserApp.Navigate(srv.URL)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		browserApp.DrainEvents()
		tab := browserApp.State().CurrentTab()
		if !tab.Page.Loading && tab.Page.Title == "UI Wired" {
			if len(tab.Page.DisplayList.Commands) == 0 {
				t.Fatalf("expected UI tab DisplayList to be populated")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for UI tab to load %s (state: %+v)", srv.URL, browserApp.State().CurrentTab().Page)
}

func TestFrameJSOnRequestHeaderMutation(t *testing.T) {
	modsDir := t.TempDir()
	modPath := filepath.Join(modsDir, "header-mutator")
	if err := os.MkdirAll(modPath, 0o755); err != nil {
		t.Fatalf("mkdir mod dir: %v", err)
	}
	manifest := `{
  "id": "header-mutator",
  "name": "Header Mutator",
  "version": "1.0.0",
  "enabled_by_default": true,
  "permissions": ["engine.net", "network"],
  "matches": ["*"]
}`
	script := `cobalt.registerHook("onRequest", function(req) {
  req.setHeader("X-Custom-JS-Mod", "propagated");
});`
	if err := os.WriteFile(filepath.Join(modPath, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(modPath, "mod.js"), []byte(script), 0o644); err != nil {
		t.Fatalf("write mod.js: %v", err)
	}

	var docHeader atomic.Value
	var cssHeader atomic.Value
	var uiDocHeader atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mod.css":
			cssHeader.Store(r.Header.Get("X-Custom-JS-Mod"))
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte(`body { color: #222; }`))
		case "/ui-check":
			uiDocHeader.Store(r.Header.Get("X-Custom-JS-Mod"))
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>UI Header Check</title><link rel="stylesheet" href="/mod.css"></head><body><h1>OK</h1></body></html>`))
		default:
			docHeader.Store(r.Header.Get("X-Custom-JS-Mod"))
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>Header Check</title><link rel="stylesheet" href="/mod.css"></head><body><h1>OK</h1></body></html>`))
		}
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.Mods.Dirs = []string{modsDir}
	cfg.Net.EnableHTTPCache = false

	f, err := NewFrame(
		cfg,
		WithDisableBackgroundDecoys(),
		WithNetOptions(cnet.WithTransport(srv.Client().Transport)),
		WithModOptions(mod.WithStatePath(filepath.Join(t.TempDir(), "state.json"))),
	)
	if err != nil {
		t.Fatalf("NewFrame failed: %v", err)
	}
	defer func() { _ = f.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := f.LoadPage(ctx, srv.URL+"/doc", 1024); err != nil {
		t.Fatalf("LoadPage failed: %v", err)
	}
	if got, _ := docHeader.Load().(string); got != "propagated" {
		t.Fatalf("Frame.LoadPage document missing JS mod header: got %q, want %q", got, "propagated")
	}
	if got, _ := cssHeader.Load().(string); got != "propagated" {
		t.Fatalf("Frame.LoadPage stylesheet missing JS mod header: got %q, want %q", got, "propagated")
	}

	// Verify UI async loader propagates JS mod headers too.
	browserApp := f.NewUIApp()
	defer browserApp.Close()
	browserApp.Navigate(srv.URL + "/ui-check")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		browserApp.DrainEvents()
		tab := browserApp.State().CurrentTab()
		if !tab.Page.Loading && tab.Page.Title == "UI Header Check" {
			if got, _ := uiDocHeader.Load().(string); got != "propagated" {
				t.Fatalf("UI async loader missing JS mod header: got %q, want %q", got, "propagated")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for UI Header Check load")
}
