package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

const testSearchURL = "https://html.duckduckgo.com/html/?q=%s"

// ---------------------------------------------------------------------------
// Mocks
// ---------------------------------------------------------------------------

type mockNet struct {
	mu       sync.Mutex
	pages    map[string]*types.FetchResponse
	block    map[string]chan struct{} // fetch of URL blocks until closed or ctx done
	fetched  []string
	poisonOn bool
	events   []types.PoisonEvent
}

func newMockNet() *mockNet {
	return &mockNet{pages: map[string]*types.FetchResponse{}, block: map[string]chan struct{}{}, poisonOn: true}
}

func (m *mockNet) Fetch(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
	m.mu.Lock()
	m.fetched = append(m.fetched, req.URL)
	resp, ok := m.pages[req.URL]
	blk := m.block[req.URL]
	m.mu.Unlock()
	if blk != nil {
		select {
		case <-blk:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if !ok {
		return nil, errors.New("mock: not found " + req.URL)
	}
	cp := *resp
	return &cp, nil
}
func (m *mockNet) fetchedURLs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.fetched...)
}
func (m *mockNet) Identity() types.FirefoxIdentity {
	return config.Default().Firefox.ToIdentity()
}
func (m *mockNet) PoisonStats() types.PoisonStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return types.PoisonStats{Enabled: m.poisonOn, TotalEvents: uint64(len(m.events)), DecoysSent: 3,
		LastEventAt: time.Now(), RecentEvents: append([]types.PoisonEvent(nil), m.events...)}
}
func (m *mockNet) SetPoisoningEnabled(e bool) { m.mu.Lock(); m.poisonOn = e; m.mu.Unlock() }
func (m *mockNet) IsPoisoningEnabled() bool   { m.mu.Lock(); defer m.mu.Unlock(); return m.poisonOn }
func (m *mockNet) TriggerDecoyBurst(context.Context) error {
	return nil
}
func (m *mockNet) Close() error { return nil }

type mockEngine struct {
	mu        sync.Mutex
	cssBodies []string
	pages     []string
}

func (e *mockEngine) ParseAndLayout(html []byte, base string, f types.CSSFetcher, w float32, inj []string) (*types.RenderedPage, error) {
	if f != nil {
		if b, err := f("/style.css"); err == nil {
			e.mu.Lock()
			e.cssBodies = append(e.cssBodies, string(b))
			e.mu.Unlock()
		}
	}
	e.mu.Lock()
	e.pages = append(e.pages, base)
	e.mu.Unlock()
	title := "Mock Title"
	if strings.Contains(base, "custom-mod") {
		title = "Custom Mod Page"
	}
	return &types.RenderedPage{
		URL: base, Title: title,
		Timings: types.PageTimings{ParseUs: 7, StyleUs: 3},
		DisplayList: types.DisplayList{
			Commands:      []types.DrawCmd{{Op: types.DrawText, Text: string(html), Rect: types.Rect{X: 1, Y: 1, W: 100, H: 20}}},
			ContentWidth:  800,
			ContentHeight: 1600,
		},
	}, nil
}

type mockMods struct {
	mu     sync.Mutex
	mods   []types.ModInfo
	calls  map[string]int
	enable map[string]bool
}

func newMockMods() *mockMods {
	return &mockMods{
		calls:  map[string]int{},
		enable: map[string]bool{"cobalt-core": true, "ublock-origin": true, "cobalt-reader": true},
		mods: []types.ModInfo{
			{ID: "cobalt-core", Name: "Cobalt Core", Enabled: true, Hooks: []string{"core", "request"}},
			{ID: "ublock-origin", Name: "uBlock Origin", Enabled: true, Hooks: []string{"request"}},
			{ID: "cobalt-reader", Name: "Reader", Enabled: false, HasCSS: true, LastError: "boom"},
		},
	}
}
func (m *mockMods) bump(k string) { m.mu.Lock(); m.calls[k]++; m.mu.Unlock() }
func (m *mockMods) count(k string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[k]
}
func (m *mockMods) ListMods() []types.ModInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]types.ModInfo(nil), m.mods...)
	for i := range out {
		out[i].Enabled = m.enable[out[i].ID]
	}
	return out
}
func (m *mockMods) SetEnabled(id string, e bool) error {
	m.mu.Lock()
	m.enable[id] = e
	m.mu.Unlock()
	return nil
}
func (m *mockMods) Reload() error                                { m.bump("reload"); return nil }
func (m *mockMods) RunRequestHooks(*types.ModHookContext) error  { m.bump("request"); return nil }
func (m *mockMods) RunResponseHooks(*types.ModHookContext) error { m.bump("response"); return nil }
func (m *mockMods) RunDOMHooks(*types.ModHookContext) error      { m.bump("dom"); return nil }
func (m *mockMods) CollectInjectedCSS(string) []string           { m.bump("css"); return []string{"body{}"} }
func (m *mockMods) IsCore(id string) bool                        { return id == "cobalt-core" }
func (m *mockMods) RunDisplayListHooks(dl *types.DisplayList, _ string) error {
	m.bump("displaylist")
	dl.Commands = append(dl.Commands, types.DrawCmd{Op: types.DrawFillRect, Rect: types.Rect{W: 1, H: 1}})
	return nil
}
func (m *mockMods) ResolveModPage(route string) (string, bool) {
	if route == "cobalt://custom-mod" {
		return "<h1>custom</h1>", true
	}
	return "", false
}

func newTestApp(t *testing.T) (*BrowserApp, *mockNet, *mockEngine, *mockMods) {
	t.Helper()
	n, e, m := newMockNet(), &mockEngine{}, newMockMods()
	a := NewApp(config.Default(), n, e, m)
	t.Cleanup(a.Close)
	return a, n, e, m
}

func waitFor(t *testing.T, a *BrowserApp, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.DrainEvents()
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for i := 0; i < 4; i++ {
		img.Set(i%2, i/2, color.NRGBA{R: 200, G: 10, B: 10, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newGtx(w, h int, metric unit.Metric) layout.Context {
	return layout.Context{
		Ops:         new(op.Ops),
		Metric:      metric,
		Constraints: layout.Exact(image.Pt(w, h)),
		Now:         time.Now(),
	}
}

var unitMetric = unit.Metric{PxPerDp: 1, PxPerSp: 1}

// ---------------------------------------------------------------------------
// 1. Tabs & history
// ---------------------------------------------------------------------------

func TestInitialState(t *testing.T) {
	s := NewBrowserState(config.Default())
	if len(s.Tabs) != 1 || s.CurrentTab().Page.URL != "cobalt://home" {
		t.Fatalf("want one home tab, got %d %q", len(s.Tabs), s.CurrentTab().Page.URL)
	}
	if !s.SidebarOpen {
		t.Error("sidebar should start expanded")
	}
	if s.ShouldShowFooter() {
		t.Error("footer must be hidden by default")
	}
	if len(DefaultQuickTiles()) != 6 || len(s.QuickTiles) != 6 {
		t.Error("want 6 quick tiles")
	}
	if NewBrowserState(nil).CurrentTab().Page.URL != "cobalt://home" {
		t.Error("nil cfg should default to home")
	}
}

func TestTabLifecycle(t *testing.T) {
	s := NewBrowserState(config.Default())
	t1 := s.NewTab("cobalt://mods")
	t2 := s.NewTab("example.com")
	if s.ActiveTab != 2 || len(s.Tabs) != 3 {
		t.Fatalf("active=%d len=%d", s.ActiveTab, len(s.Tabs))
	}
	if t1.ID == t2.ID || s.TabByID(t2.ID) != t2 || s.TabByID(999) != nil {
		t.Error("tab ids")
	}
	if t2.Page.URL != "https://example.com" {
		t.Errorf("got %q", t2.Page.URL)
	}
	if s.SelectTab(5) || s.SelectTab(-1) {
		t.Error("invalid select should fail")
	}
	if !s.SelectTab(1) || s.CurrentTab() != t1 {
		t.Error("select 1")
	}
	// Close earlier tab: active index shifts.
	if !s.CloseTab(0) || s.CurrentTab() != t1 || s.ActiveTab != 0 {
		t.Errorf("close earlier: active=%d", s.ActiveTab)
	}
	// Close active tab (index 0), remaining t2.
	s.CloseTab(0)
	if len(s.Tabs) != 1 || s.CurrentTab() != t2 {
		t.Error("close active")
	}
	// Close last tab -> fresh home tab.
	s.CloseTab(0)
	if len(s.Tabs) != 1 || s.CurrentTab().Page.URL != "cobalt://home" || s.CurrentTab() == t2 {
		t.Error("closing last tab must open fresh home")
	}
	if s.CloseTab(7) {
		t.Error("invalid close")
	}
	// Close later-than-active tab while active is last.
	s.NewTab("")
	s.NewTab("")
	s.CloseTab(2)
	if s.ActiveTab != 1 {
		t.Errorf("active clamped, got %d", s.ActiveTab)
	}
}

func TestHistory(t *testing.T) {
	s := NewBrowserState(config.Default())
	s.NavigateActive("a.com")
	s.NavigateActive("b.com")
	s.NavigateActive("c.com")
	tab := s.CurrentTab()
	if len(tab.History) != 4 || tab.HistoryIndex != 3 || !tab.CanGoBack() || tab.CanGoForward() {
		t.Fatalf("hist=%v idx=%d", tab.History, tab.HistoryIndex)
	}
	u, _, ok := s.GoBack()
	if !ok || u != "https://b.com" {
		t.Fatalf("back got %q", u)
	}
	u, _, _ = s.GoBack()
	if u != "https://a.com" {
		t.Fatal(u)
	}
	u, _, ok = s.GoForward()
	if !ok || u != "https://b.com" {
		t.Fatal(u)
	}
	// Navigate from middle truncates forward stack.
	s.NavigateActive("d.com")
	if got := strings.Join(tab.History, ","); got != "cobalt://home,https://a.com,https://b.com,https://d.com" {
		t.Fatalf("history %s", got)
	}
	if tab.CanGoForward() {
		t.Error("forward stack should be gone")
	}
	if _, _, ok := s.GoForward(); ok {
		t.Error("forward at end")
	}
	for s.CurrentTab().CanGoBack() {
		s.GoBack()
	}
	if _, _, ok := s.GoBack(); ok {
		t.Error("back at start")
	}
	if s.CurrentTab().Page.URL != "cobalt://home" {
		t.Error("back to home")
	}
	var nilTab *Tab
	if nilTab.CanGoBack() || nilTab.CanGoForward() || nilTab.Route() != RouteHome || nilTab.DisplayTitle() == "" {
		t.Error("nil tab safety")
	}
}

func TestDisplayTitle(t *testing.T) {
	tab := &Tab{Page: types.PageState{URL: "https://host.test/x"}}
	if tab.DisplayTitle() != "host.test" {
		t.Error(tab.DisplayTitle())
	}
	tab.Page.Title = "  T "
	if tab.DisplayTitle() != "T" {
		t.Error(tab.DisplayTitle())
	}
	if (&Tab{Page: types.PageState{URL: "cobalt://mods"}}).DisplayTitle() != "Mods" {
		t.Error("mods title")
	}
}

// ---------------------------------------------------------------------------
// 2. Omnibox
// ---------------------------------------------------------------------------

func TestNormalizeInput(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "cobalt://home"},
		{"   ", "cobalt://home"},
		{"cobalt://poison", "cobalt://poison"},
		{"COBALT://Mods/", "cobalt://mods"},
		{"cobalt://about", "cobalt://about"},
		{"about:home", "cobalt://home"},
		{"http://example.com/a", "http://example.com/a"},
		{"https://example.com", "https://example.com"},
		{"example.com", "https://example.com"},
		{"pkg.go.dev/net/http", "https://pkg.go.dev/net/http"},
		{"localhost:8080", "http://localhost:8080"},
		{"127.0.0.1:3000", "http://127.0.0.1:3000"},
		{"golang gio ui", "https://html.duckduckgo.com/html/?q=golang+gio+ui"},
		{"cats", "https://html.duckduckgo.com/html/?q=cats"},
	}
	for _, c := range cases {
		if got := NormalizeInput(c.in, testSearchURL); got != c.want {
			t.Errorf("NormalizeInput(%q)=%q want %q", c.in, got, c.want)
		}
	}
	if got := NormalizeInput("a b", "https://s/?q="); got != "https://s/?q=a+b" {
		t.Errorf("no %%s search: %q", got)
	}
	if got := NormalizeInput("a b", ""); !strings.Contains(got, "q=a+b") {
		t.Errorf("default search: %q", got)
	}
}

func TestParseInternalRouteAndResolve(t *testing.T) {
	for in, want := range map[string]InternalRoute{
		"": RouteHome, "cobalt://home": RouteHome, "about:blank": RouteHome, "cobalt://newtab": RouteHome,
		"cobalt://poison": RoutePoison, "cobalt://poisoning/": RoutePoison, "cobalt://mods": RouteMods,
		"cobalt://about": RouteAbout, "https://x.com": RouteWeb, "cobalt://custom-mod": RouteWeb,
	} {
		if got := ParseInternalRoute(in); got != want {
			t.Errorf("route(%q)=%v want %v", in, got, want)
		}
	}
	for r, u := range map[InternalRoute]string{RouteHome: "cobalt://home", RoutePoison: "cobalt://poison", RouteMods: "cobalt://mods", RouteAbout: "cobalt://about", RouteWeb: ""} {
		if CanonicalRouteURL(r) != u {
			t.Errorf("canon %v", r)
		}
	}
	base := "https://example.com/a/b/page.html?x=1"
	for href, want := range map[string]string{
		"":                   base,
		"/root":              "https://example.com/root",
		"other.html":         "https://example.com/a/b/other.html",
		"../up.css":          "https://example.com/a/up.css",
		"//cdn.test/s.css":   "https://cdn.test/s.css",
		"https://abs.test/z": "https://abs.test/z",
		"?q=2":               "https://example.com/a/b/page.html?q=2",
		"cobalt://mods":      "cobalt://mods",
		"  /trim  ":          "https://example.com/trim",
	} {
		if got := ResolveRelativeURL(base, href); got != want {
			t.Errorf("resolve(%q)=%q want %q", href, got, want)
		}
	}
}

// ---------------------------------------------------------------------------
// 3. Shortcuts
// ---------------------------------------------------------------------------

func TestResolveShortcut(t *testing.T) {
	cases := []struct {
		k                string
		ctrl, shift, alt bool
		want             ShortcutAction
	}{
		{"B", true, false, false, ShortcutToggleSidebar},
		{"L", true, false, false, ShortcutFocusOmnibox},
		{"T", true, false, false, ShortcutNewTab},
		{"W", true, false, false, ShortcutCloseTab},
		{"R", true, false, false, ShortcutReload},
		{"P", true, true, false, ShortcutTogglePoisonDrawer},
		{"M", true, true, false, ShortcutToggleModsDrawer},
		{"⎋", false, false, false, ShortcutCloseDrawer},
		{"Escape", false, false, false, ShortcutCloseDrawer},
		{"←", false, false, true, ShortcutGoBack},
		{"Left", false, false, true, ShortcutGoBack},
		{"→", false, false, true, ShortcutGoForward},
		{"Right", false, false, true, ShortcutGoForward},
		{"b", true, false, false, ShortcutToggleSidebar},
		{"B", false, false, false, ShortcutNone},
		{"P", true, false, false, ShortcutNone},
		{"Left", true, false, true, ShortcutNone},
		{"Z", true, false, false, ShortcutNone},
	}
	for _, c := range cases {
		if got := ResolveShortcut(c.k, c.ctrl, c.shift, c.alt); got != c.want {
			t.Errorf("ResolveShortcut(%q,%v,%v,%v)=%v want %v", c.k, c.ctrl, c.shift, c.alt, got, c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// 4. Footer & drawers
// ---------------------------------------------------------------------------

func TestFooterAndDrawers(t *testing.T) {
	s := NewBrowserState(nil)
	if s.ShouldShowFooter() {
		t.Fatal("default footer visible")
	}
	s.SetFooterHover(true)
	if !s.ShouldShowFooter() {
		t.Fatal("hover should reveal")
	}
	s.SetFooterHover(false)
	if s.ShouldShowFooter() {
		t.Fatal("unhover should hide")
	}
	for _, k := range []DrawerKind{DrawerPoison, DrawerMods} {
		s.ToggleDrawer(k)
		if s.ActiveDrawer != k || !s.ShouldShowFooter() {
			t.Errorf("drawer %v open: footer must show", k)
		}
		s.ToggleDrawer(k)
		if s.ActiveDrawer != DrawerNone || s.ShouldShowFooter() {
			t.Errorf("drawer %v toggle close", k)
		}
	}
	s.ToggleDrawer(DrawerPoison)
	s.ToggleDrawer(DrawerMods)
	if s.ActiveDrawer != DrawerMods {
		t.Error("switch drawers")
	}
	s.CloseDrawer()
	if s.ActiveDrawer != DrawerNone || s.ShouldShowFooter() {
		t.Error("CloseDrawer")
	}
	s.ToggleSidebar()
	if s.SidebarOpen {
		t.Error("toggle sidebar")
	}
}

func TestFormatSpeedPill(t *testing.T) {
	for ms, want := range map[float64]string{0: "FF 133 · ready", 0.5: "FF 133 · 0.50 ms", 5: "FF 133 · 5.0 ms", 42: "FF 133 · 42 ms"} {
		if got := FormatSpeedPill(types.PageTimings{TotalMs: ms}); got != want {
			t.Errorf("%v: %q want %q", ms, got, want)
		}
	}
}

// ---------------------------------------------------------------------------
// 5. Viewport helpers
// ---------------------------------------------------------------------------

func TestClampScroll(t *testing.T) {
	for _, c := range []struct{ s, c, v, want float32 }{
		{-50, 2000, 800, 0}, {300, 2000, 800, 300}, {5000, 2000, 800, 1200}, {100, 500, 800, 0}, {0, 0, 0, 0},
	} {
		if got := ClampScroll(c.s, c.c, c.v); got != c.want {
			t.Errorf("ClampScroll%v=%v want %v", c, got, c.want)
		}
	}
}

func TestHitTest(t *testing.T) {
	regions := []types.HitRegion{
		{ID: "bottom", Kind: types.HitLink, Rect: types.Rect{X: 0, Y: 0, W: 100, H: 100}},
		{ID: "top", Kind: types.HitButton, Rect: types.Rect{X: 50, Y: 50, W: 100, H: 100}},
	}
	if HitTest(regions, 500, 500) != nil || HitTest(nil, 1, 1) != nil {
		t.Error("miss")
	}
	if r := HitTest(regions, 10, 10); r == nil || r.ID != "bottom" {
		t.Error("single hit")
	}
	if r := HitTest(regions, 75, 75); r == nil || r.ID != "top" {
		t.Error("topmost/last must win")
	}
}

func TestBuildFormSubmissionURL(t *testing.T) {
	vals := map[string]string{"q": "go ui", "n": "1"}
	u, body, post := BuildFormSubmissionURL("https://ex.com/dir/p.html", "/search?old=1#frag", "GET", vals)
	if post || body != nil {
		t.Fatal("GET has no body")
	}
	pu, err := url.Parse(u)
	if err != nil || pu.Host != "ex.com" || pu.Path != "/search" || pu.Fragment != "" {
		t.Fatalf("bad url %q", u)
	}
	if pu.Query().Get("q") != "go ui" || pu.Query().Get("n") != "1" || pu.Query().Get("old") != "" {
		t.Errorf("query %q", pu.RawQuery)
	}
	u, body, post = BuildFormSubmissionURL("https://ex.com/dir/p.html", "submit.php", "post", vals)
	if !post || u != "https://ex.com/dir/submit.php" {
		t.Fatalf("post url %q", u)
	}
	parsed, _ := url.ParseQuery(string(body))
	if parsed.Get("q") != "go ui" || parsed.Get("n") != "1" {
		t.Errorf("body %q", body)
	}
}

// ---------------------------------------------------------------------------
// 6. Core mods
// ---------------------------------------------------------------------------

func TestIsCoreMod(t *testing.T) {
	if !IsCoreMod(types.ModInfo{ID: "x", Hooks: []string{"request", " CoRe "}}, nil) {
		t.Error("hook tag, case-insensitive")
	}
	if !IsCoreMod(types.ModInfo{ID: "engine"}, func(id string) bool { return id == "engine" }) {
		t.Error("isCoreFn")
	}
	for _, id := range []string{"ublock-origin", "cobalt-reader"} {
		if IsCoreMod(types.ModInfo{ID: id, Hooks: []string{"request"}}, func(string) bool { return false }) {
			t.Errorf("%s not core", id)
		}
		if IsCoreMod(types.ModInfo{ID: id}, nil) {
			t.Errorf("%s not core (nil fn)", id)
		}
	}
}

// ---------------------------------------------------------------------------
// 7. ImageCache
// ---------------------------------------------------------------------------

func TestImageCacheDecodeBytes(t *testing.T) {
	c := NewImageCache(nil, nil)
	_, sz, ok := c.DecodeBytes("k", testPNG(t))
	if !ok || sz != image.Pt(2, 2) {
		t.Fatalf("ok=%v sz=%v", ok, sz)
	}
	if _, sz2, ok := c.DecodeBytes("k", nil); !ok || sz2 != image.Pt(2, 2) {
		t.Error("should be served from cache")
	}
	if _, _, ok := c.DecodeBytes("bad", []byte("not an image")); ok {
		t.Error("invalid bytes must fail")
	}
	c.mu.Lock()
	failed := c.failed["bad"]
	c.mu.Unlock()
	if !failed {
		t.Error("bad key must be marked failed")
	}
	if _, _, ok := c.DecodeBytes("bad", testPNG(t)); ok {
		t.Error("failed key stays failed")
	}
	if _, _, ok := c.DecodeBytes("empty", nil); ok {
		t.Error("empty")
	}
	c.Clear()
	if _, _, ok := c.DecodeBytes("k", nil); ok {
		t.Error("cleared")
	}
}

func TestImageCacheGetOrFetch(t *testing.T) {
	n := newMockNet()
	n.pages["https://img.test/a.png"] = &types.FetchResponse{Body: testPNG(t)}
	ready := make(chan struct{}, 4)
	c := NewImageCache(n, func() { ready <- struct{}{} })
	if _, _, ok := c.GetOrFetch(context.Background(), "https://img.test/a.png"); ok {
		t.Fatal("first call is async miss")
	}
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("onReady not called")
	}
	_, sz, ok := c.GetOrFetch(context.Background(), "https://img.test/a.png")
	if !ok || sz != image.Pt(2, 2) {
		t.Fatalf("ok=%v sz=%v", ok, sz)
	}
	// Failing fetch -> failed, onReady still called, no retry.
	c.GetOrFetch(context.Background(), "https://img.test/missing.png")
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("onReady (failure) not called")
	}
	if _, _, ok := c.GetOrFetch(context.Background(), "https://img.test/missing.png"); ok {
		t.Error("missing must not appear")
	}
	if _, _, ok := c.GetOrFetch(context.Background(), ""); ok {
		t.Error("empty url")
	}
}

// ---------------------------------------------------------------------------
// 8. Async pipeline
// ---------------------------------------------------------------------------

func TestAsyncNavigatePipeline(t *testing.T) {
	a, n, e, m := newTestApp(t)
	n.pages["https://site.test/"] = &types.FetchResponse{
		URL: "https://site.test/", StatusCode: 200, Body: []byte("<html>hi</html>"), DNSMs: 1.5, TLSMs: 2.5, TTFBMs: 3.5, FromCache: true,
	}
	n.pages["https://site.test/style.css"] = &types.FetchResponse{Body: []byte("p{color:red}")}

	a.Navigate("https://site.test/")
	tab := a.State().CurrentTab()
	if !tab.Page.Loading {
		t.Error("should be loading immediately")
	}
	waitFor(t, a, func() bool { return !tab.Page.Loading && len(tab.Page.DisplayList.Commands) > 0 })

	if tab.Page.Title != "Mock Title" {
		t.Errorf("title %q", tab.Page.Title)
	}
	if tab.Page.Timings.ParseUs != 7 || tab.Page.Timings.DNSMs != 1.5 || tab.Page.Timings.TTFBMs != 3.5 ||
		tab.Page.Timings.SubresourcesFetched != 1 || tab.Page.Timings.CacheHits != 1 || tab.Page.Timings.TotalMs <= 0 {
		t.Errorf("timings %+v", tab.Page.Timings)
	}
	if a.State().LastTimings != tab.Page.Timings {
		t.Error("LastTimings should match")
	}
	if got := len(tab.Page.DisplayList.Commands); got != 2 {
		t.Errorf("display list hook should append cmd; got %d", got)
	}
	for _, k := range []string{"request", "response", "dom", "css", "displaylist"} {
		if m.count(k) == 0 {
			t.Errorf("hook %s not run", k)
		}
	}
	e.mu.Lock()
	css := append([]string(nil), e.cssBodies...)
	e.mu.Unlock()
	if len(css) != 1 || css[0] != "p{color:red}" {
		t.Errorf("css fetcher %v", css)
	}
	if string(tab.RawHTML) != "<html>hi</html>" || string(tab.CSSCache["https://site.test/style.css"]) != "p{color:red}" {
		t.Error("raw html / css cache")
	}
	if tab.Page.Error != "" {
		t.Error(tab.Page.Error)
	}
}

func TestAsyncFetchError(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.Navigate("https://nowhere.test/")
	tab := a.State().CurrentTab()
	waitFor(t, a, func() bool { return tab.Page.Error != "" })
	if tab.Page.Loading {
		t.Error("loading should clear")
	}
	if a.LayoutFrame(newGtx(1280, 840, unitMetric)).Size.X == 0 {
		t.Error("error frame should lay out")
	}
}

func TestSupersededNavigationDiscardsStale(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	gate := make(chan struct{})
	n.block["https://slow.test/"] = gate
	n.pages["https://slow.test/"] = &types.FetchResponse{URL: "https://slow.test/", Body: []byte("SLOW")}
	n.pages["https://fast.test/"] = &types.FetchResponse{URL: "https://fast.test/", Body: []byte("FAST")}

	a.Navigate("https://slow.test/")
	a.Navigate("https://fast.test/")
	tab := a.State().CurrentTab()
	waitFor(t, a, func() bool { return len(tab.Page.DisplayList.Commands) > 0 })
	close(gate) // release first anyway
	time.Sleep(50 * time.Millisecond)
	a.DrainEvents()
	if tab.Page.URL != "https://fast.test/" || string(tab.RawHTML) != "FAST" || tab.Page.DisplayList.Commands[0].Text != "FAST" {
		t.Errorf("stale result leaked: url=%q html=%q", tab.Page.URL, tab.RawHTML)
	}
	// Directly inject a stale event.
	a.postEvent(uiEvent{tabID: tab.ID, loadSeq: tab.LoadSeq - 1, finalURL: "https://stale/", err: errors.New("stale")})
	a.DrainEvents()
	if tab.Page.Error != "" || tab.Page.URL != "https://fast.test/" {
		t.Error("stale event applied")
	}
}

func TestCustomModPage(t *testing.T) {
	a, n, e, _ := newTestApp(t)
	a.Navigate("cobalt://custom-mod")
	tab := a.State().CurrentTab()
	waitFor(t, a, func() bool { return len(tab.Page.DisplayList.Commands) > 0 })
	if tab.Page.Title != "Custom Mod Page" || tab.Page.DisplayList.Commands[0].Text != "<h1>custom</h1>" {
		t.Errorf("title=%q", tab.Page.Title)
	}
	if len(n.fetchedURLs()) != 0 {
		t.Error("custom mod page must not hit network")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.pages) != 1 || e.pages[0] != "cobalt://custom-mod" {
		t.Error("engine should render it")
	}
}

func TestNilDependenciesDegradeGracefully(t *testing.T) {
	a := NewApp(nil, nil, nil, nil)
	defer a.Close()
	a.Navigate("https://x.test")
	tab := a.State().CurrentTab()
	waitFor(t, a, func() bool { return tab.Page.Error != "" })
	a.setModEnabled("x", false)
	if a.isCoreMod("x") {
		t.Error("nil mods")
	}
	a.LayoutFrame(newGtx(1280, 840, unitMetric))
}

func TestCoreModCannotBeDisabled(t *testing.T) {
	a, _, _, m := newTestApp(t)
	a.setModEnabled("cobalt-core", false)
	if !m.enable["cobalt-core"] {
		t.Error("core mod disabled!")
	}
	a.setModEnabled("ublock-origin", false)
	m.mu.Lock()
	off := !m.enable["ublock-origin"]
	m.mu.Unlock()
	if !off {
		t.Error("non-core should toggle off")
	}
	a.setModEnabled("ublock-origin", true)
	a.setModEnabled("cobalt-core", true)
	if !a.isCoreMod("cobalt-core") || a.isCoreMod("ublock-origin") {
		t.Error("isCoreMod")
	}
	a.reloadMods()
	if m.count("reload") != 1 {
		t.Error("reload")
	}
	a.setPoisoningEnabled(false)
	a.triggerDecoyBurst()
}

func TestShortcutsDriveAppState(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	st := a.State()
	st.ToggleDrawer(DrawerPoison)
	a.LayoutFrame(newGtx(1280, 840, unitMetric))
	a.goBack() // no history: no-op
	a.goForward()
	a.ReloadOrStop() // home: no-op
}

// ---------------------------------------------------------------------------
// 9. Headless layout smoke tests
// ---------------------------------------------------------------------------

func richDisplayList(t *testing.T) types.DisplayList {
	r := func(x, y, w, h float32) types.Rect { return types.Rect{X: x, Y: y, W: w, H: h} }
	c := types.Color{R: 30, G: 60, B: 200, A: 255}
	txt := func(s string, st types.TextStyle) types.DrawCmd {
		st.FontSize = 16
		st.Color = types.Color{A: 255}
		return types.DrawCmd{Op: types.DrawText, Text: s, Rect: r(10, 100, 300, 24), Style: st}
	}
	return types.DisplayList{
		ContentWidth: 1000, ContentHeight: 3000, Background: types.Color{R: 255, G: 255, B: 255, A: 255},
		Commands: []types.DrawCmd{
			{Op: types.DrawFillRect, Rect: r(0, 0, 500, 50), Color: c},
			{Op: types.DrawRoundedRect, Rect: r(0, 60, 200, 30), Color: c, Radius: 8},
			{Op: types.DrawBorder, Rect: r(0, 60, 200, 30), Color: c, BorderWidth: 2, Radius: 4},
			{Op: types.DrawClipPush, Rect: r(0, 0, 400, 400)},
			txt("plain", types.TextStyle{}),
			txt("bold", types.TextStyle{FontWeight: 700}),
			txt("italic", types.TextStyle{Italic: true}),
			txt("mono", types.TextStyle{Monospace: true}),
			txt("underline", types.TextStyle{Underline: true, Align: types.TextAlignCenter}),
			txt("strike", types.TextStyle{Strikethrough: true, Align: types.TextAlignRight}),
			txt("", types.TextStyle{}),
			{Op: types.DrawLine, Rect: r(0, 200, 300, 2), Color: c, BorderWidth: 1},
			{Op: types.DrawClipPop},
			{Op: types.DrawClipPop}, // unbalanced extra pop
			{Op: types.DrawImage, Rect: r(10, 300, 64, 64), ImageBytes: testPNG(t)},
			{Op: types.DrawImage, Rect: r(100, 300, 64, 64), ImageURL: "https://img.test/x.png"},
			{Op: types.DrawImage, Rect: r(200, 300, 64, 64), ImageAlt: "alt text"},
			{Op: types.DrawImage, Rect: r(300, 300, 64, 64), ImageBytes: []byte("garbage"), ImageAlt: "bad"},
			{Op: types.DrawFillRect, Rect: r(0, 0, 0, 0)},
			{Op: types.DrawFillRect, Rect: r(-50, -50, 20, 20), Color: c},
			{Op: types.DrawClipPush, Rect: r(0, 500, 100, 100)}, // unbalanced extra push (never popped)
		},
		HitRegions: []types.HitRegion{
			{ID: "l", Kind: types.HitLink, Rect: r(10, 100, 100, 20), Href: "/next"},
			{ID: "i", Kind: types.HitInput, Name: "q", Rect: r(10, 400, 200, 28), Value: "hello", Placeholder: "type", FormAction: "/s", FormMethod: "get"},
			{ID: "pw", Kind: types.HitInput, Name: "pw", InputType: "password", Rect: r(10, 440, 200, 28), Value: "secret"},
			{ID: "ta", Kind: types.HitTextarea, Name: "msg", Rect: r(10, 480, 200, 80), Placeholder: "msg"},
			{ID: "cb", Kind: types.HitCheckbox, Name: "c", Rect: r(10, 570, 18, 18), Checked: true},
			{ID: "btn", Kind: types.HitButton, Name: "go", Value: "Go", Label: "Go", Rect: r(10, 600, 80, 30), FormAction: "/s", FormMethod: "get"},
			{ID: "sub", Kind: types.HitSubmit, Label: "Submit", Rect: r(100, 600, 80, 30)},
		},
	}
}

func webTab(a *BrowserApp, t *testing.T) *Tab {
	tab := a.State().CurrentTab()
	tab.Page.URL = "https://page.test/"
	tab.BaseURL = tab.Page.URL
	tab.Page.Title = "Page"
	tab.Page.DisplayList = richDisplayList(t)
	tab.Page.FocusedInputID = "i"
	tab.Page.FormValues["i"] = "typed"
	tab.HoverURL = "https://hovered.test/very/long/link"
	return tab
}

func frames(t *testing.T, a *BrowserApp, n int, w, h int, metric unit.Metric) {
	t.Helper()
	for i := 0; i < n; i++ {
		dims := a.LayoutFrame(newGtx(w, h, metric))
		if dims.Size.X < 0 || dims.Size.Y < 0 {
			t.Fatalf("negative dims %v", dims.Size)
		}
	}
}

func TestLayoutInternalRoutes(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	n.events = []types.PoisonEvent{
		{Timestamp: time.Now(), Kind: types.PoisonDecoyTraffic, Target: "https://decoy.test", Detail: "GET 200", StatusCode: 200},
		{Timestamp: time.Now().Add(-time.Hour), Kind: types.PoisonTrackerParam, Target: "https://t.test?utm=1", Detail: "stripped"},
		{Kind: types.PoisonShortCircuit, Target: "x"},
	}
	for _, open := range []bool{true, false} {
		a.State().SidebarOpen = open
		for _, route := range []string{"cobalt://home", "cobalt://poison", "cobalt://mods", "cobalt://about"} {
			a.State().NavigateActive(route)
			if route == "cobalt://about" {
				a.State().LastTimings = types.PageTimings{DNSMs: 1, TLSMs: 2, TTFBMs: 3, ParseUs: 4, StyleUs: 5, LayoutUs: 6, PaintUs: 7, TotalMs: 12.5, SubresourcesFetched: 2, CacheHits: 1, TrackersShortCircuited: 4}
			}
			frames(t, a, 2, 1280, 840, unitMetric)
		}
	}
	// Tiny and large windows, hi-dpi.
	frames(t, a, 1, 200, 150, unitMetric)
	frames(t, a, 1, 2560, 1600, unit.Metric{PxPerDp: 2, PxPerSp: 2})
	frames(t, a, 1, 1, 1, unitMetric)
}

func TestLayoutHoverFooterAndTabs(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.State().NewTab("https://b.test")
	a.State().NewTab("cobalt://mods")
	a.State().SetFooterHover(true)
	frames(t, a, 2, 1280, 840, unitMetric)
	a.State().SetFooterHover(false)
	frames(t, a, 2, 1280, 840, unitMetric)
	// footer visibility is recomputed from pointer state each frame (no pointer => hidden)
	if a.State().ShouldShowFooter() {
		t.Error("footer should be hidden after frame with no pointer hover")
	}
}

func TestLayoutWebPageAllOps(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	n.pages["https://img.test/x.png"] = &types.FetchResponse{Body: testPNG(t)}
	tab := webTab(a, t)
	tab.Page.Loading = true
	tab.LoadProgress = 0.5
	tab.Page.ScrollY = 99999 // must clamp
	for _, open := range []bool{true, false} {
		a.State().SidebarOpen = open
		frames(t, a, 3, 1280, 840, unitMetric)
	}
	if tab.Page.ScrollY > tab.Page.DisplayList.ContentHeight {
		t.Errorf("scroll not clamped: %v", tab.Page.ScrollY)
	}
	time.Sleep(50 * time.Millisecond) // let async image fetch finish
	frames(t, a, 1, 1280, 840, unitMetric)
	frames(t, a, 1, 300, 200, unitMetric)
	frames(t, a, 1, 1280, 840, unit.Metric{PxPerDp: 1.75, PxPerSp: 1.75})
}

func TestLayoutWebPageEmptyAndError(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	tab := a.State().CurrentTab()
	tab.Page.URL = "https://empty.test/"
	frames(t, a, 1, 1280, 840, unitMetric) // empty display list
	tab.Page.Error = "connection refused"
	frames(t, a, 2, 1280, 840, unitMetric)
	tab.Page.DisplayList = richDisplayList(t) // error + content
	frames(t, a, 1, 1280, 840, unitMetric)
}

func TestLayoutDrawers(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	n.events = []types.PoisonEvent{{Timestamp: time.Now(), Kind: types.PoisonCookie, Target: "c", Detail: "d"}}
	webTab(a, t)
	for _, d := range []DrawerKind{DrawerPoison, DrawerMods} {
		a.State().ActiveDrawer = d
		frames(t, a, 2, 1280, 840, unitMetric)
		a.State().SidebarOpen = false
		frames(t, a, 1, 1280, 840, unitMetric)
		a.State().SidebarOpen = true
		if !a.State().ShouldShowFooter() {
			t.Error("footer must show with drawer open")
		}
	}
	a.State().SetFooterHover(true)
	frames(t, a, 1, 1280, 840, unitMetric)
	a.State().CloseDrawer()
	frames(t, a, 1, 1280, 840, unitMetric)
}

func TestViewportZeroMetric(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	tab := webTab(a, t)
	v := NewViewportWidget(a.imgCache)
	th := NewUITheme()
	for _, m := range []unit.Metric{{}, unitMetric} {
		gtx := newGtx(800, 600, m)
		v.Layout(gtx, th, tab, ViewportCallbacks{})
	}
	// Tiny constraint & nil callbacks.
	v.Layout(newGtx(0, 0, unit.Metric{}), th, tab, ViewportCallbacks{})
	tab.Page.Error = "x"
	v.Layout(newGtx(800, 600, unit.Metric{}), th, tab, ViewportCallbacks{})
}

// ---------------------------------------------------------------------------
// 10. Visual spec audit (source-level)
// ---------------------------------------------------------------------------

func readSrc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestVisualSpecAudit(t *testing.T) {
	pages := readSrc(t, "pages.go")
	start := strings.Index(pages, "if route == RouteHome {")
	if start < 0 {
		t.Fatal("home branch not found")
	}
	end := strings.Index(pages[start:], "var items []layout.Widget")
	if end < 0 {
		t.Fatal("home branch end not found")
	}
	home := pages[start : start+end]
	if got := strings.Count(home, "pgLabel("); got != 1 || !strings.Contains(home, `"Cobalt"`) {
		t.Errorf("home must render exactly one label \"Cobalt\" (labels=%d)", got)
	}
	for _, banned := range []string{"Search", "search", "Logo", "logo", "pgMetric", "Poison", "Telemetry", "DrawIcon", "LayoutIcon", "Editor"} {
		if strings.Contains(home, banned) {
			t.Errorf("home page must be wordmark-only; found %q", banned)
		}
	}

	sb := readSrc(t, "sidebar.go")
	ts := strings.Index(sb, "for i := 0; i < 6 && i < len(state.QuickTiles); i++ {")
	if ts < 0 {
		t.Fatal("tile loop not found")
	}
	te := strings.Index(sb[ts:], "func (s *SidebarWidget) tabs(")
	if te < 0 {
		t.Fatal("tile loop end not found")
	}
	tiles := sb[ts : ts+te]
	for _, banned := range []string{"label(", "material.Label", "pgLabel", ".Name"} {
		if strings.Contains(tiles, banned) {
			t.Errorf("quick tiles must be icon-only; found %q", banned)
		}
	}
	if !strings.Contains(tiles, "DrawIcon(") {
		t.Error("tiles should draw icons")
	}
}

func TestFooterGatedBySidebar(t *testing.T) {
	sb := readSrc(t, "sidebar.go")
	if !strings.Contains(sb, "state.ShouldShowFooter()") {
		t.Error("sidebar must gate its footer on state.ShouldShowFooter()")
	}
	// The default state hides it.
	if NewBrowserState(nil).ShouldShowFooter() {
		t.Error("default footer must be hidden")
	}
	_ = http.MethodGet
}
