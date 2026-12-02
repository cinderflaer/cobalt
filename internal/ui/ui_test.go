package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

const testSearchURL = config.DefaultSearchURL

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
	if s.PinnedCount() != 0 {
		t.Fatalf("want 0 pre-pinned tabs by default, got %d", s.PinnedCount())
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
		{"golang gio ui", "https://search.brave.com/search?q=golang+gio+ui"},
		{"cats", "https://search.brave.com/search?q=cats"},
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
		t.Errorf("home must render exactly one wordmark label \"Cobalt\" (labels=%d)", got)
	}
	if !strings.Contains(home, "layoutHomeSearch(") {
		t.Error("home must render the frosted search/URL bar under \"Cobalt\"")
	}
	for _, banned := range []string{"Logo", "logo", "pgMetric", "Poison", "Telemetry", "pgSurface", "pgButton"} {
		if strings.Contains(home, banned) {
			t.Errorf("home page must stay clean (wordmark + search bar only); found %q", banned)
		}
	}
	if !strings.Contains(pages, `"Search or enter URL..."`) {
		t.Error("home search bar should show subtle placeholder \"Search or enter URL...\"")
	}

	sb := readSrc(t, "sidebar.go")
	ts := strings.Index(sb, "func (s *SidebarWidget) tileGrid(")
	if ts < 0 {
		t.Fatal("tileGrid not found")
	}
	te := strings.Index(sb[ts:], "func (s *SidebarWidget) tabs(")
	if te < 0 {
		t.Fatal("tileGrid end not found")
	}
	tiles := sb[ts : ts+te]
	for _, banned := range []string{"label(", "material.Label", "pgLabel", ".Title"} {
		if strings.Contains(tiles, banned) {
			t.Errorf("quick tiles must be icon-only; found %q", banned)
		}
	}
	if !strings.Contains(tiles, "DrawFavicon(") || !strings.Contains(tiles, "DrawIcon(") {
		t.Error("tiles should draw real favicons with vector fallback")
	}
}

func TestFooterAlwaysAccessibleDock(t *testing.T) {
	sb := readSrc(t, "sidebar.go")
	if strings.Contains(sb, "footerTag") || strings.Contains(sb, "state.ShouldShowFooter()") {
		t.Error("sidebar bottom icon dock must always remain accessible and never vanish via footerTag/ShouldShowFooter gating")
	}
	for _, want := range []string{"IconPoison", "IconMods", "IconSpeed", "ColorHoverBright"} {
		if !strings.Contains(sb, want) {
			t.Errorf("sidebar bottom dock missing %q", want)
		}
	}
	_ = http.MethodGet
}

// ---------------------------------------------------------------------------
// 11. User Pins & Persistence
// ---------------------------------------------------------------------------

func TestPinUnpinAndPersistence(t *testing.T) {
	tmpDir := t.TempDir()
	pinsFile := filepath.Join(tmpDir, "pins.json")

	s := NewBrowserState(config.Default())
	s.PinsPath = pinsFile
	if s.PinnedCount() != 0 {
		t.Fatalf("expected 0 initial pins, got %d", s.PinnedCount())
	}

	// Internal tabs (cobalt://home, cobalt://mods) must never be pinnable.
	if s.TogglePinTab(0) {
		t.Fatal("cobalt://home tab must not be pinnable")
	}
	s.NewTab("cobalt://mods")
	if s.TogglePinTab(len(s.Tabs) - 1) {
		t.Fatal("cobalt://mods tab must not be pinnable")
	}
	if s.PinnedCount() != 0 {
		t.Fatalf("expected 0 pins after invalid attempts, got %d", s.PinnedCount())
	}

	// Pinning a web tab MOVES it (does not copy it) from unpinned list to pinned tile grid.
	ghTab := s.NewTab("https://github.com/")
	ghTab.Page.Title = "GitHub"
	ghTab.Page.FaviconURL = "https://github.githubassets.com/favicons/favicon.png"
	ghIdx := len(s.Tabs) - 1
	totalBefore := len(s.Tabs)

	if !s.TogglePinTab(ghIdx) || !ghTab.Pinned {
		t.Fatal("expected TogglePinTab to pin GitHub tab")
	}
	if len(s.Tabs) != totalBefore {
		t.Fatalf("pinning must MOVE tab, not duplicate it: len=%d want %d", len(s.Tabs), totalBefore)
	}
	if pinned := s.PinnedTabIndices(); len(pinned) != 1 || pinned[0] != ghIdx {
		t.Fatalf("PinnedTabIndices=%v want [%d]", pinned, ghIdx)
	}
	for _, idx := range s.UnpinnedTabIndices() {
		if idx == ghIdx {
			t.Fatal("pinned tab must disappear from UnpinnedTabIndices")
		}
	}

	// Pin a second web tab (Hacker News).
	hnTab := s.NewTab("https://news.ycombinator.com/")
	hnTab.Page.Title = "Hacker News"
	hnTab.Page.FaviconURL = "https://news.ycombinator.com/favicon.ico"
	hnIdx := len(s.Tabs) - 1
	if !s.TogglePinTab(hnIdx) || !hnTab.Pinned {
		t.Fatal("expected TogglePinTab to pin HN tab")
	}
	if s.PinnedCount() != 2 {
		t.Fatalf("expected 2 pinned tabs, got %d", s.PinnedCount())
	}

	// Verify JSON persisted to isolated temp path and restores as Pinned: true tabs on startup.
	s2 := NewBrowserState(config.Default())
	if err := s2.LoadPins(pinsFile); err != nil {
		t.Fatalf("LoadPins error: %v", err)
	}
	if s2.PinnedCount() != 2 {
		t.Fatalf("expected 2 restored pinned tabs, got %d", s2.PinnedCount())
	}
	// Initial home tab stays active and unpinned.
	if s2.CurrentTab().Page.URL != "cobalt://home" || s2.CurrentTab().Pinned {
		t.Fatalf("startup active tab should remain unpinned home, got %+v", s2.CurrentTab())
	}
	pIdx := s2.PinnedTabIndices()
	if s2.Tabs[pIdx[0]].Page.URL != "https://github.com/" || s2.Tabs[pIdx[1]].Page.URL != "https://news.ycombinator.com/" {
		t.Fatalf("reloaded pinned tabs mismatch: %q, %q", s2.Tabs[pIdx[0]].Page.URL, s2.Tabs[pIdx[1]].Page.URL)
	}
	// Selecting a pinned tile activates THAT exact tab.
	if !s2.SelectTab(pIdx[0]) || s2.CurrentTab() != s2.Tabs[pIdx[0]] {
		t.Fatal("selecting pinned tile must activate that tab")
	}

	// Unpin moves tab right back into the vertical unpinned tab list.
	if s.TogglePinTab(hnIdx) || hnTab.Pinned {
		t.Fatal("second TogglePinTab should unpin HN tab")
	}
	if s.PinnedCount() != 1 {
		t.Fatalf("expected 1 pin left, got %d", s.PinnedCount())
	}
	foundUnpinned := false
	for _, idx := range s.UnpinnedTabIndices() {
		if idx == hnIdx {
			foundUnpinned = true
		}
	}
	if !foundUnpinned {
		t.Fatal("unpinned tab must reappear in UnpinnedTabIndices")
	}
	if !s.UnpinTab(ghIdx) || s.PinnedCount() != 0 {
		t.Fatalf("expected 0 pins after UnpinTab, got %d", s.PinnedCount())
	}

	// All-tabs-pinned safety: pinning the sole web tab leaves it active cleanly.
	sOnly := NewBrowserState(config.Default())
	sOnly.NavigateActive("https://go.dev/")
	if !sOnly.TogglePinTab(0) || len(sOnly.UnpinnedTabIndices()) != 0 || sOnly.CurrentTab().Page.URL != "https://go.dev/" {
		t.Fatal("all-tabs-pinned state should remain valid and active")
	}

	// Missing pins file loads cleanly with zero pinned tabs.
	s3 := NewBrowserState(config.Default())
	if err := s3.LoadPins(filepath.Join(tmpDir, "does-not-exist.json")); err != nil {
		t.Fatalf("missing pins file should not error: %v", err)
	}
	if s3.PinnedCount() != 0 {
		t.Fatalf("expected 0 pins on missing file, got %d", s3.PinnedCount())
	}

	// Tampered pins file with disallowed schemes must filter them out.
	tampered := filepath.Join(tmpDir, "tampered.json")
	if err := os.WriteFile(tampered, []byte(`[{"url":"cobalt://poison","title":"bad"},{"url":"file:///etc/passwd","title":"bad"},{"url":"https://go.dev/","title":"Go","favicon_url":"file:///x"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s3.LoadPins(tampered); err != nil {
		t.Fatalf("LoadPins tampered: %v", err)
	}
	tp := s3.PinnedTabIndices()
	if len(tp) != 1 || s3.Tabs[tp[0]].Page.URL != "https://go.dev/" || s3.Tabs[tp[0]].Page.FaviconURL != "https://go.dev/favicon.ico" {
		t.Fatalf("tampered pins not sanitized: %+v", tp)
	}
}

// ---------------------------------------------------------------------------
// 12. Pure-Go Bounded ICO Decoder & Favicon Pipeline
// ---------------------------------------------------------------------------

type icoTestEntry struct {
	w, h    int
	bpp     uint16
	payload []byte
}

func buildTestICO(entries ...icoTestEntry) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // type ICO
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(entries)))

	offset := uint32(6 + len(entries)*16)
	for _, e := range entries {
		bw := uint8(e.w)
		if e.w == 256 {
			bw = 0
		}
		bh := uint8(e.h)
		if e.h == 256 {
			bh = 0
		}
		buf.Write([]byte{bw, bh, 0, 0})
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // planes
		_ = binary.Write(&buf, binary.LittleEndian, e.bpp)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(e.payload)))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(e.payload))
	}
	for _, e := range entries {
		buf.Write(e.payload)
	}
	return buf.Bytes()
}

func buildTestPNGSize(t *testing.T, w, h int, col color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestDIB32(w, h int, topLeft, bottomRight color.NRGBA, zeroAlphaWithAND bool) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))   // biSize
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))     // biWidth
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))   // biHeight (XOR + AND)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))    // biPlanes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))   // biBitCount
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // biCompression = BI_RGB
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // biSizeImage
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))     // biXPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))     // biYPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // biClrUsed
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // biClrImportant

	// Bottom-up XOR pixels (BGRA).
	for row := 0; row < h; row++ {
		y := h - 1 - row
		for x := 0; x < w; x++ {
			c := bottomRight
			if x == 0 && y == 0 {
				c = topLeft
			}
			a := c.A
			if zeroAlphaWithAND {
				a = 0
			}
			buf.Write([]byte{c.B, c.G, c.R, a})
		}
	}
	// 1bpp AND mask (padded to 4 bytes per row). Mark bottom-right (x=w-1, y=h-1 -> row=0) transparent if zeroAlphaWithAND.
	andStride := ((w + 31) / 32) * 4
	andMask := make([]byte, andStride*h)
	if zeroAlphaWithAND {
		// row 0 corresponds to y = h - 1.
		andMask[(w-1)/8] |= 1 << uint(7-((w-1)%8))
	}
	buf.Write(andMask)
	return buf.Bytes()
}

func buildTestDIB24(w, h int, col color.NRGBA) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(24))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))

	xorStride := ((w*24 + 31) / 32) * 4
	for row := 0; row < h; row++ {
		line := make([]byte, xorStride)
		for x := 0; x < w; x++ {
			line[x*3] = col.B
			line[x*3+1] = col.G
			line[x*3+2] = col.R
		}
		buf.Write(line)
	}
	// Mark (x=0, y=0) => row = h-1 transparent in AND mask.
	andStride := ((w + 31) / 32) * 4
	andMask := make([]byte, andStride*h)
	andMask[(h-1)*andStride] = 0x80
	buf.Write(andMask)
	return buf.Bytes()
}

func buildTestDIBPaletted(w, h int, bpp uint16) []byte {
	var buf bytes.Buffer
	palCount := 1 << bpp
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, bpp)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(palCount))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))

	// Palette: index 0 = blue, index 1 = orange (BGRA order).
	for i := 0; i < palCount; i++ {
		if i == 1 {
			buf.Write([]byte{0x00, 0x66, 0xFF, 0x00}) // RGB(255, 102, 0)
		} else {
			buf.Write([]byte{0xEE, 0x55, 0x11, 0x00}) // RGB(17, 85, 238)
		}
	}
	xorStride := ((w*int(bpp) + 31) / 32) * 4
	for row := 0; row < h; row++ {
		line := make([]byte, xorStride)
		for x := 0; x < w; x++ {
			idx := 0
			if x == 1 {
				idx = 1
			}
			switch bpp {
			case 8:
				line[x] = byte(idx)
			case 4:
				if x%2 == 0 {
					line[x/2] |= byte(idx << 4)
				} else {
					line[x/2] |= byte(idx)
				}
			case 1:
				if idx != 0 {
					line[x/8] |= 1 << uint(7-(x%8))
				}
			}
		}
		buf.Write(line)
	}
	andStride := ((w + 31) / 32) * 4
	buf.Write(make([]byte, andStride*h))
	return buf.Bytes()
}

func TestICODecoderPNGAndBMPAndSecurityBounds(t *testing.T) {
	// 1. PNG-encoded ICO + multi-entry selection (must pick 32x32 over 16x16).
	png16 := buildTestPNGSize(t, 16, 16, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	png32 := buildTestPNGSize(t, 32, 32, color.NRGBA{R: 255, G: 102, B: 0, A: 255})
	multiICO := buildTestICO(
		icoTestEntry{w: 16, h: 16, bpp: 32, payload: png16},
		icoTestEntry{w: 32, h: 32, bpp: 32, payload: png32},
	)
	img, err := decodeBounded(multiICO)
	if err != nil {
		t.Fatalf("multi PNG-in-ICO decode failed: %v", err)
	}
	if img.Bounds().Size() != image.Pt(32, 32) {
		t.Fatalf("expected 32x32 entry selected, got %v", img.Bounds().Size())
	}
	gotR, gotG, gotB, gotA := img.At(0, 0).RGBA()
	if gotR>>8 != 255 || gotG>>8 != 102 || gotB>>8 != 0 || gotA>>8 != 255 {
		t.Fatalf("unexpected PNG-in-ICO pixel: (%d,%d,%d,%d)", gotR>>8, gotG>>8, gotB>>8, gotA>>8)
	}

	// 2. 32bpp BGRA BMP-in-ICO with real alpha + bottom-up row order verification.
	tl := color.NRGBA{R: 250, G: 10, B: 20, A: 200}
	br := color.NRGBA{R: 15, G: 220, B: 80, A: 255}
	dib32ICO := buildTestICO(icoTestEntry{w: 4, h: 4, bpp: 32, payload: buildTestDIB32(4, 4, tl, br, false)})
	img32, err := decodeBounded(dib32ICO)
	if err != nil {
		t.Fatalf("32bpp BMP-in-ICO decode failed: %v", err)
	}
	if img32.Bounds().Size() != image.Pt(4, 4) {
		t.Fatalf("expected 4x4, got %v", img32.Bounds().Size())
	}
	nrgba32 := img32.(*image.NRGBA)
	if nrgba32.NRGBAAt(0, 0) != tl || nrgba32.NRGBAAt(3, 3) != br {
		t.Fatalf("32bpp pixel mismatch: tl=%v br=%v", nrgba32.NRGBAAt(0, 0), nrgba32.NRGBAAt(3, 3))
	}

	// 3. 32bpp BGRA with all-zero alpha falling back to 1bpp AND mask.
	dib32AND := buildTestICO(icoTestEntry{w: 4, h: 4, bpp: 32, payload: buildTestDIB32(4, 4, tl, br, true)})
	img32AND, err := decodeBounded(dib32AND)
	if err != nil {
		t.Fatalf("32bpp AND-mask ICO failed: %v", err)
	}
	nrgbaAND := img32AND.(*image.NRGBA)
	if nrgbaAND.NRGBAAt(0, 0).A != 255 || nrgbaAND.NRGBAAt(3, 3).A != 0 {
		t.Fatalf("32bpp AND mask alpha mismatch: tlA=%d brA=%d", nrgbaAND.NRGBAAt(0, 0).A, nrgbaAND.NRGBAAt(3, 3).A)
	}

	// 4. 24bpp BGR + 1bpp AND mask.
	dib24ICO := buildTestICO(icoTestEntry{w: 4, h: 4, bpp: 24, payload: buildTestDIB24(4, 4, color.NRGBA{R: 40, G: 120, B: 210, A: 255})})
	img24, err := decodeBounded(dib24ICO)
	if err != nil {
		t.Fatalf("24bpp ICO failed: %v", err)
	}
	nrgba24 := img24.(*image.NRGBA)
	if nrgba24.NRGBAAt(0, 0).A != 0 || nrgba24.NRGBAAt(1, 1) != (color.NRGBA{R: 40, G: 120, B: 210, A: 255}) {
		t.Fatalf("24bpp mismatch: (0,0)=%v (1,1)=%v", nrgba24.NRGBAAt(0, 0), nrgba24.NRGBAAt(1, 1))
	}

	// 5. 8bpp, 4bpp, 1bpp paletted BMP-in-ICO.
	for _, bpp := range []uint16{8, 4, 1} {
		icoBytes := buildTestICO(icoTestEntry{w: 4, h: 4, bpp: bpp, payload: buildTestDIBPaletted(4, 4, bpp)})
		pimg, err := decodeBounded(icoBytes)
		if err != nil {
			t.Fatalf("%dbpp paletted ICO failed: %v", bpp, err)
		}
		pn := pimg.(*image.NRGBA)
		want0 := color.NRGBA{R: 0x11, G: 0x55, B: 0xEE, A: 0xFF}
		want1 := color.NRGBA{R: 0xFF, G: 0x66, B: 0x00, A: 0xFF}
		if pn.NRGBAAt(0, 0) != want0 || pn.NRGBAAt(1, 0) != want1 {
			t.Fatalf("%dbpp palette pixel mismatch: (0,0)=%v (1,0)=%v", bpp, pn.NRGBAAt(0, 0), pn.NRGBAAt(1, 0))
		}
	}

	// 6. Malformed & oversized ICO rejection.
	excessCount := []byte{0, 0, 1, 0, 65, 0} // 65 > maxICOEntries (64)
	if _, err := decodeBounded(excessCount); err == nil {
		t.Fatal("ICO with >64 entries must be rejected")
	}
	zeroCount := []byte{0, 0, 1, 0, 0, 0}
	if _, err := decodeBounded(zeroCount); err == nil {
		t.Fatal("ICO with 0 entries must be rejected")
	}
	// Oversized DIB inside ICO (600x600 > 512x512).
	var bigHdr bytes.Buffer
	_ = binary.Write(&bigHdr, binary.LittleEndian, uint32(40))
	_ = binary.Write(&bigHdr, binary.LittleEndian, int32(600))
	_ = binary.Write(&bigHdr, binary.LittleEndian, int32(1200))
	_ = binary.Write(&bigHdr, binary.LittleEndian, uint16(1))
	_ = binary.Write(&bigHdr, binary.LittleEndian, uint16(32))
	bigHdr.Write(make([]byte, 24))
	oversizedICO := buildTestICO(icoTestEntry{w: 32, h: 32, bpp: 32, payload: bigHdr.Bytes()})
	if _, err := decodeBounded(oversizedICO); err == nil {
		t.Fatal("oversized 600x600 ICO DIB must be rejected")
	}
	// Out-of-bounds offset in ICO directory.
	oobICO := []byte{
		0, 0, 1, 0, 1, 0,
		16, 16, 0, 0, 1, 0, 32, 0,
		0xFF, 0x00, 0x00, 0x00, // size 255
		0xFF, 0xFF, 0x00, 0x00, // offset 65535 (past EOF)
	}
	if _, err := decodeBounded(oobICO); err == nil {
		t.Fatal("out-of-bounds ICO offset must be rejected")
	}
	// Pixel-bomb PNG embedded inside ICO.
	bombICO := buildTestICO(icoTestEntry{w: 32, h: 32, bpp: 32, payload: buildFakePNGHeader(65535, 65535)})
	if _, err := decodeBounded(bombICO); err == nil {
		t.Fatal("pixel-bomb PNG inside ICO must be rejected")
	}
}

func TestFaviconFetchFallbackAndLayoutRender(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	icoBytes := buildTestICO(icoTestEntry{w: 32, h: 32, bpp: 32, payload: buildTestDIB32(32, 32,
		color.NRGBA{R: 255, G: 102, B: 0, A: 255}, color.NRGBA{R: 255, G: 102, B: 0, A: 255}, false)})

	// Primary link is SVG (unsupported raster) -> must automatically fall back to /favicon.ico once!
	n.pages["https://hn.test/y18.svg"] = &types.FetchResponse{StatusCode: 200, Body: []byte("<svg></svg>")}
	n.pages["https://hn.test/favicon.ico"] = &types.FetchResponse{StatusCode: 200, Body: icoBytes}

	cache := a.ImageCache()
	if _, _, ok := cache.GetOrFetchFavicon(context.Background(), "https://hn.test/y18.svg", "https://hn.test/news"); ok {
		t.Fatal("expected initial async miss")
	}
	waitFor(t, a, func() bool {
		_, sz, ok := cache.GetOrFetchFavicon(context.Background(), "https://hn.test/y18.svg", "https://hn.test/news")
		return ok && sz == image.Pt(32, 32)
	})

	// Non-web favicon scheme must never fetch over network.
	beforeCalls := len(n.fetchedURLs())
	cache.GetOrFetchFavicon(context.Background(), "file:///etc/passwd", "cobalt://home")
	if len(n.fetchedURLs()) != beforeCalls {
		t.Fatal("non-web favicon URL triggered network fetch")
	}

	// Render frames with both zero pins and with a pinned tab + real decoded favicon.
	frames(t, a, 2, 1280, 840, unitMetric)
	tab := a.State().NewTab("https://hn.test/news")
	tab.Page.Title = "Hacker News"
	tab.Page.FaviconURL = "https://hn.test/y18.svg"
	a.State().TogglePinTab(len(a.State().Tabs) - 1)
	frames(t, a, 2, 1280, 840, unitMetric)
}

// ---------------------------------------------------------------------------
// 13. Omnibox DisplayHost, Focus/Blur UX, Home Search Bar, Meta-Refresh
// ---------------------------------------------------------------------------

func TestDisplayHostAndEditableOmnibox(t *testing.T) {
	cases := []struct {
		raw      string
		wantDisp string
		wantEdit string
	}{
		{"", "", ""},
		{"cobalt://home", "", ""},
		{"about:home", "", ""},
		{"about:blank", "", ""},
		{"cobalt://newtab", "", ""},
		{"cobalt://mods", "mods", "cobalt://mods"},
		{"cobalt://poison", "poison", "cobalt://poison"},
		{"cobalt://about", "about", "cobalt://about"},
		{"cobalt://custom-mod", "custom-mod", "cobalt://custom-mod"},
		{"https://www.github.com/cinderflaer/cobalt/pulls?foo=1", "github.com", "https://www.github.com/cinderflaer/cobalt/pulls?foo=1"},
		{"https://news.ycombinator.com/item?id=123", "news.ycombinator.com", "https://news.ycombinator.com/item?id=123"},
		{"http://localhost:8080/foo", "localhost:8080", "http://localhost:8080/foo"},
		{"http://127.0.0.1:3000/bar", "127.0.0.1:3000", "http://127.0.0.1:3000/bar"},
		{"https://example.com:443/x", "example.com", "https://example.com:443/x"},
		{"http://example.com:80/x", "example.com", "http://example.com:80/x"},
		{"https://example.com:8443/x", "example.com:8443", "https://example.com:8443/x"},
		{"http://[::1]:8080/x", "[::1]:8080", "http://[::1]:8080/x"},
		{"https://WWW.Wikipedia.ORG/wiki/Go", "wikipedia.org", "https://WWW.Wikipedia.ORG/wiki/Go"},
	}
	for _, c := range cases {
		if got := DisplayHost(c.raw); got != c.wantDisp {
			t.Errorf("DisplayHost(%q) = %q, want %q", c.raw, got, c.wantDisp)
		}
		if got := EditableOmniboxURL(c.raw); got != c.wantEdit {
			t.Errorf("EditableOmniboxURL(%q) = %q, want %q", c.raw, got, c.wantEdit)
		}
	}
}

func runRouterFrame(a *BrowserApp, r *input.Router, ops *op.Ops) {
	ops.Reset()
	gtx := layout.Context{
		Ops:         ops,
		Source:      r.Source(),
		Metric:      unitMetric,
		Constraints: layout.Exact(image.Pt(1280, 800)),
		Now:         time.Now(),
	}
	a.LayoutFrame(gtx)
	r.Frame(ops)
}

func TestOmniboxFocusBlurAndSubmit(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	n.pages["https://www.github.com/cinderflaer/cobalt/pulls?foo=1"] = &types.FetchResponse{
		URL: "https://www.github.com/cinderflaer/cobalt/pulls?foo=1", StatusCode: 200, Body: []byte("<html>gh</html>"),
	}
	n.pages["https://news.ycombinator.com/news"] = &types.FetchResponse{
		URL: "https://news.ycombinator.com/news", StatusCode: 200, Body: []byte("<html>hn</html>"),
	}

	var r input.Router
	var ops op.Ops

	// 1. Initial cobalt://home shows empty text (placeholder "Search or URL").
	runRouterFrame(a, &r, &ops)
	if got := a.sidebar.omnibox.Text(); got != "" {
		t.Fatalf("home omnibox should be empty (placeholder only), got %q", got)
	}

	// 2. Navigate to GitHub URL -> unfocused omnibox shows ONLY "github.com".
	a.Navigate("https://www.github.com/cinderflaer/cobalt/pulls?foo=1")
	waitFor(t, a, func() bool { return !a.State().CurrentTab().Page.Loading })
	runRouterFrame(a, &r, &ops)
	if got := a.sidebar.omnibox.Text(); got != "github.com" {
		t.Fatalf("unfocused omnibox = %q, want %q", got, "github.com")
	}

	// 3. Focus via Ctrl+L (FocusOmniboxPending) -> populates full URL and selects all.
	a.State().FocusOmniboxPending = true
	runRouterFrame(a, &r, &ops)
	runRouterFrame(a, &r, &ops)
	fullURL := "https://www.github.com/cinderflaer/cobalt/pulls?foo=1"
	if got := a.sidebar.omnibox.Text(); got != fullURL {
		t.Fatalf("focused omnibox = %q, want %q", got, fullURL)
	}
	if selStart, selEnd := a.sidebar.omnibox.Selection(); selStart != 0 || selEnd != len(fullURL) {
		t.Fatalf("focused omnibox selection = (%d,%d), want (0,%d)", selStart, selEnd, len(fullURL))
	}

	// 4. SyncOmnibox while focused must NOT clobber user's text.
	a.sidebar.SyncOmnibox("https://other.test/path")
	if got := a.sidebar.omnibox.Text(); got != fullURL {
		t.Fatalf("SyncOmnibox clobbered focused omnibox: got %q", got)
	}

	// 5. Blur -> immediately switches back to DisplayHost ("github.com").
	r.Source().Execute(key.FocusCmd{Tag: nil})
	runRouterFrame(a, &r, &ops)
	runRouterFrame(a, &r, &ops)
	if got := a.sidebar.omnibox.Text(); got != "github.com" {
		t.Fatalf("blurred omnibox = %q, want %q", got, "github.com")
	}

	// 6. Focus via router (simulating click) -> expands to full URL with all text selected, then type & submit Enter.
	r.Source().Execute(key.FocusCmd{Tag: &a.sidebar.omnibox})
	runRouterFrame(a, &r, &ops)
	runRouterFrame(a, &r, &ops)
	if got := a.sidebar.omnibox.Text(); got != fullURL {
		t.Fatalf("click-focused omnibox = %q, want %q", got, fullURL)
	}
	if selStart, selEnd := a.sidebar.omnibox.Selection(); selStart != 0 || selEnd != len(fullURL) {
		t.Fatalf("click-focused omnibox selection = (%d,%d), want (0,%d)", selStart, selEnd, len(fullURL))
	}
	a.sidebar.omnibox.Insert("news.ycombinator.com/news")
	r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	runRouterFrame(a, &r, &ops)
	if a.State().CurrentTab().Page.URL != "https://news.ycombinator.com/news" {
		t.Fatalf("omnibox submit did not navigate, url=%q", a.State().CurrentTab().Page.URL)
	}
	if got := a.sidebar.omnibox.Text(); got != "news.ycombinator.com" {
		t.Fatalf("post-submit omnibox = %q, want %q", got, "news.ycombinator.com")
	}
}

func TestHomeSearchBarSubmit(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	searchDest := NormalizeInput("cobalt browser", a.State().SearchURL)
	n.pages[searchDest] = &types.FetchResponse{URL: searchDest, StatusCode: 200, Body: []byte("<html>results</html>")}

	var r input.Router
	var ops op.Ops

	runRouterFrame(a, &r, &ops)
	// Focus home search bar, type a query, and press Enter.
	r.Source().Execute(key.FocusCmd{Tag: &a.pages.homeSearch})
	runRouterFrame(a, &r, &ops)
	r.Queue(
		key.EditEvent{Text: "cobalt browser"},
		key.Event{Name: key.NameReturn, State: key.Press},
	)
	runRouterFrame(a, &r, &ops)

	if got := a.State().CurrentTab().Page.URL; got != searchDest {
		t.Fatalf("home search submit url = %q, want %q", got, searchDest)
	}
	if got := a.pages.homeSearch.Text(); got != "" {
		t.Fatalf("home search bar should clear after submit, got %q", got)
	}
}

func TestExtractMetaRefreshURLAndAsyncPipeline(t *testing.T) {
	// 1. Direct helper tests.
	ddgHTML := []byte(`<html><head><meta name="referrer" content="origin"><meta http-equiv="refresh" content="0; url=https://www.youtube.com/watch?v=abc&amp;t=10"></head><body></body></html>`)
	if got := extractMetaRefreshURL(ddgHTML, "https://duckduckgo.com/l/?uddg=x"); got != "https://www.youtube.com/watch?v=abc&t=10" {
		t.Fatalf("DDG meta refresh = %q", got)
	}
	quotedHTML := []byte(`<meta HTTP-EQUIV="Refresh" CONTENT="0; URL='https://example.com/dest'">`)
	if got := extractMetaRefreshURL(quotedHTML, "https://bounce.test/"); got != "https://example.com/dest" {
		t.Fatalf("quoted meta refresh = %q", got)
	}
	relHTML := []byte(`<meta http-equiv="refresh" content="1; url=/next/page">`)
	if got := extractMetaRefreshURL(relHTML, "https://site.test/start"); got != "https://site.test/next/page" {
		t.Fatalf("relative meta refresh = %q", got)
	}
	// Unsafe schemes & periodic reloads MUST be blocked/ignored.
	for _, blocked := range []string{
		`<meta http-equiv="refresh" content="0; url=cobalt://poison">`,
		`<meta http-equiv="refresh" content="0; url=file:///etc/passwd">`,
		`<meta http-equiv="refresh" content="0; url=javascript:alert(1)">`,
		`<meta http-equiv="refresh" content="0; url=data:text/html,hi">`,
		`<meta http-equiv="refresh" content="300; url=https://example.com/slow">`,
		`<meta http-equiv="refresh" content="0">`,
	} {
		if got := extractMetaRefreshURL([]byte(blocked), "https://evil.test/"); got != "" {
			t.Errorf("blocked/ignored meta refresh %q unexpectedly returned %q", blocked, got)
		}
	}

	// 2. Async load follows safe https meta-refresh redirect and updates tab URL.
	a, n, _, _ := newTestApp(t)
	n.pages["https://duckduckgo.com/l/?uddg=dest"] = &types.FetchResponse{
		URL: "https://duckduckgo.com/l/?uddg=dest", StatusCode: 200,
		Body: []byte(`<html><head><meta http-equiv="refresh" content="0; url=https://dest.test/video?v=1&amp;t=5"></head></html>`),
	}
	n.pages["https://dest.test/video?v=1&t=5"] = &types.FetchResponse{
		URL: "https://dest.test/video?v=1&t=5", StatusCode: 200,
		Body: []byte(`<html><body>FINAL DEST</body></html>`),
	}
	n.pages["https://evil.test/bounce"] = &types.FetchResponse{
		URL: "https://evil.test/bounce", StatusCode: 200,
		Body: []byte(`<html><head><meta http-equiv="refresh" content="0; url=cobalt://poison"></head><body>STAY</body></html>`),
	}
	n.pages["https://hop.test/0"] = &types.FetchResponse{URL: "https://hop.test/0", StatusCode: 200, Body: []byte(`<meta http-equiv="refresh" content="0; url=https://hop.test/1">`)}
	n.pages["https://hop.test/1"] = &types.FetchResponse{URL: "https://hop.test/1", StatusCode: 200, Body: []byte(`<meta http-equiv="refresh" content="0; url=https://hop.test/2">`)}
	n.pages["https://hop.test/2"] = &types.FetchResponse{URL: "https://hop.test/2", StatusCode: 200, Body: []byte(`<meta http-equiv="refresh" content="0; url=https://hop.test/3">`)}
	n.pages["https://hop.test/3"] = &types.FetchResponse{URL: "https://hop.test/3", StatusCode: 200, Body: []byte(`<meta http-equiv="refresh" content="0; url=https://hop.test/4">HOP3`)}
	n.pages["https://hop.test/4"] = &types.FetchResponse{URL: "https://hop.test/4", StatusCode: 200, Body: []byte(`HOP4`)}

	a.Navigate("https://duckduckgo.com/l/?uddg=dest")
	tab := a.State().CurrentTab()
	waitFor(t, a, func() bool { return !tab.Page.Loading && len(tab.Page.DisplayList.Commands) > 0 })
	if tab.Page.URL != "https://dest.test/video?v=1&t=5" {
		t.Fatalf("tab URL after meta-refresh = %q, want destination", tab.Page.URL)
	}
	if !strings.Contains(tab.Page.DisplayList.Commands[0].Text, "FINAL DEST") {
		t.Fatalf("expected final destination HTML, got %q", tab.Page.DisplayList.Commands[0].Text)
	}

	// 3. Async load blocks meta-refresh redirect to cobalt://poison.
	a.Navigate("https://evil.test/bounce")
	waitFor(t, a, func() bool { return !tab.Page.Loading && strings.Contains(string(tab.RawHTML), "STAY") })
	if tab.Page.URL != "https://evil.test/bounce" {
		t.Fatalf("malicious meta-refresh escaped to %q", tab.Page.URL)
	}

	// 4. Redirect hop cap (max 3 hops).
	a.Navigate("https://hop.test/0")
	waitFor(t, a, func() bool { return !tab.Page.Loading && strings.Contains(string(tab.RawHTML), "HOP3") })
	if tab.Page.URL != "https://hop.test/3" {
		t.Fatalf("hop cap failed: landed at %q, want https://hop.test/3", tab.Page.URL)
	}
}

// ---------------------------------------------------------------------------
// 14. Sidebar Bottom Icon Dock, Tab Close/Pin Pills & Hover Luminance
// ---------------------------------------------------------------------------

func clickAt(a *BrowserApp, r *input.Router, ops *op.Ops, x, y float32) {
	pt := f32.Pt(x, y)
	r.Queue(pointer.Event{
		Kind:     pointer.Move,
		Source:   pointer.Mouse,
		Position: pt,
	})
	runRouterFrame(a, r, ops)
	r.Queue(
		pointer.Event{
			Kind:     pointer.Press,
			Source:   pointer.Mouse,
			Buttons:  pointer.ButtonPrimary,
			Position: pt,
		},
		pointer.Event{
			Kind:     pointer.Release,
			Source:   pointer.Mouse,
			Buttons:  0,
			Position: pt,
		},
	)
	runRouterFrame(a, r, ops)
	runRouterFrame(a, r, ops)
}

func TestSidebarFooterDockClicksNeverVanish(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	var r input.Router
	var ops op.Ops

	// Initial layout establishes clickable hit rects at 1280x800 (sidebar 216px wide, 10px bottom inset, 34px footer).
	runRouterFrame(a, &r, &ops)

	// Exact coordinates of bottom icon dock buttons (y = 800 - 10 - 17 = 773).
	const dockY = 773
	const poisonX = 12 + 17     // 29 (first 34px icon button)
	const modsX = 12 + 34 + 4 + 17 // 67 (second 34px icon button)
	const aboutX = 216 - 10 - 20   // 186 (right-aligned FF/speed pill)

	// 1. First click on Poison opens DrawerPoison immediately and never vanishes!
	clickAt(a, &r, &ops, poisonX, dockY)
	if a.State().ActiveDrawer != DrawerPoison {
		t.Fatalf("first click on Poison button: drawer=%v, want DrawerPoison", a.State().ActiveDrawer)
	}

	// Move pointer away and render several frames; dock must remain interactive on next click.
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(600, 400)})
	runRouterFrame(a, &r, &ops)
	runRouterFrame(a, &r, &ops)
	if a.State().ActiveDrawer != DrawerPoison {
		t.Fatalf("DrawerPoison closed unexpectedly on pointer leave: drawer=%v", a.State().ActiveDrawer)
	}

	// Clicking Poison a second time closes it cleanly (proving footer stayed rendered & hit-testable).
	clickAt(a, &r, &ops, poisonX, dockY)
	if a.State().ActiveDrawer != DrawerNone {
		t.Fatalf("second click on Poison button: drawer=%v, want DrawerNone", a.State().ActiveDrawer)
	}

	// 2. Click on Mods opens DrawerMods cleanly.
	clickAt(a, &r, &ops, modsX, dockY)
	if a.State().ActiveDrawer != DrawerMods {
		t.Fatalf("click on Mods button: drawer=%v, want DrawerMods", a.State().ActiveDrawer)
	}

	// 3. Click on About navigates to cobalt://about and closes open drawer.
	clickAt(a, &r, &ops, aboutX, dockY)
	if a.State().CurrentTab().Route() != RouteAbout {
		t.Fatalf("click on About button: url=%q route=%v, want RouteAbout", a.State().CurrentTab().Page.URL, a.State().CurrentTab().Route())
	}
	if a.State().ActiveDrawer != DrawerNone {
		t.Fatalf("click on About button should close open drawer, got %v", a.State().ActiveDrawer)
	}
}

func TestSidebarTabCloseAndPinPillClicks(t *testing.T) {
	a, n, _, _ := newTestApp(t)
	n.pages["https://example.com/"] = &types.FetchResponse{URL: "https://example.com/", StatusCode: 200, Body: []byte("<html>ex</html>")}
	n.pages["https://go.dev/"] = &types.FetchResponse{URL: "https://go.dev/", StatusCode: 200, Body: []byte("<html>go</html>")}

	a.State().NewTab("https://example.com/")
	a.State().NewTab("https://go.dev/")
	// Tabs: [0] cobalt://home, [1] https://example.com/ (inactive), [2] https://go.dev/ (active).
	if len(a.State().Tabs) != 3 || a.State().ActiveTab != 2 {
		t.Fatalf("setup tabs=%d active=%d", len(a.State().Tabs), a.State().ActiveTab)
	}

	var r input.Router
	var ops op.Ops
	runRouterFrame(a, &r, &ops)

	// Sidebar geometry (1280x800, unitMetric):
	// inset top=10, topRow=26, sp=10, omnibox=34, sp=10 => tabs start at y=90.
	// Row pitch = 34 (rowH) + 3 (bottom inset) = 37.
	// Row 0: y=90..124 (mid 107)
	// Row 1: y=127..161 (mid 144)
	// Row 2: y=164..198 (mid 181)
	// Inner width = 216 - 12 - 10 = 194, starting at x=12.
	// Close pill (26x24): closeX = 194 - 5 - 26 = 163 => center x = 12 + 163 + 13 = 188.
	// Pin pill (26x24):   pinX = 163 - 4 - 26 = 133   => center x = 12 + 133 + 13 = 158.
	const closePillX = 188
	const pinPillX = 158

	// 1. Click exact coordinates of inactive Row 1's close × pill: must close tab 1, NOT select it!
	clickAt(a, &r, &ops, closePillX, 144)
	if len(a.State().Tabs) != 2 {
		t.Fatalf("clicking tab 1 close × pill did not close tab: len=%d active=%d url=%q",
			len(a.State().Tabs), a.State().ActiveTab, a.State().CurrentTab().Page.URL)
	}
	if a.State().Tabs[1].Page.URL != "https://go.dev/" {
		t.Fatalf("expected https://example.com/ to be closed, remaining tab[1]=%q", a.State().Tabs[1].Page.URL)
	}
	if a.State().CurrentTab().Page.URL != "https://go.dev/" {
		t.Fatalf("tabClicks swallowed close click or shifted wrong tab: active=%q", a.State().CurrentTab().Page.URL)
	}

	// 2. Click exact coordinates of active Row 1's (https://go.dev/) pin pill: must pin it!
	clickAt(a, &r, &ops, pinPillX, 144)
	if a.State().PinnedCount() != 1 {
		t.Fatalf("clicking tab pin pill did not pin tab: pinned=%d", a.State().PinnedCount())
	}

	// 3. Click exact coordinates of the pinned tile's unpin × pill: must unpin it!
	// Tile 0 sits at x=12..72 (tw=(194-14)/3=60), y=90..126 (tl=36).
	// Unpin 20x20 pill at (tileW - 20 - 2, 2) => x=12+38..58 (mid 60), y=90+2..22 (mid 102).
	clickAt(a, &r, &ops, 60, 102)
	if a.State().PinnedCount() != 0 {
		t.Fatalf("clicking pinned tile unpin × pill did not unpin tab: pinned=%d", a.State().PinnedCount())
	}
}

func TestHoverColorsBrighterThanSurfaces(t *testing.T) {
	compositeOver := func(fg, bg color.NRGBA) float64 {
		a := float64(fg.A) / 255.0
		r := float64(fg.R)*a + float64(bg.R)*(1-a)
		g := float64(fg.G)*a + float64(bg.G)*(1-a)
		b := float64(fg.B)*a + float64(bg.B)*(1-a)
		return 0.2126*r + 0.7152*g + 0.0722*b
	}

	for _, bg := range []color.NRGBA{ColorSidebarTop, ColorSidebarBottom} {
		tileL := compositeOver(ColorTileBg, bg)
		hoverL := compositeOver(ColorHoverTint, bg)
		brightL := compositeOver(ColorHoverBright, bg)
		activeL := compositeOver(ColorActivePill, bg)

		if hoverL <= tileL {
			t.Errorf("ColorHoverTint (L=%.1f) must be brighter than ColorTileBg (L=%.1f) over %v", hoverL, tileL, bg)
		}
		if brightL <= activeL {
			t.Errorf("ColorHoverBright (L=%.1f) must be brighter than ColorActivePill (L=%.1f) over %v", brightL, activeL, bg)
		}
		if brightL <= hoverL {
			t.Errorf("ColorHoverBright (L=%.1f) must be brighter than ColorHoverTint (L=%.1f) over %v", brightL, hoverL, bg)
		}
	}
}

func TestEmbeddedPictureIconsDecodeAndTint(t *testing.T) {
	expectedFiles := []string{
		"assets/icons/sidebar.png",
		"assets/icons/back.png",
		"assets/icons/forward.png",
		"assets/icons/reload.png",
		"assets/icons/close.png",
		"assets/icons/plus.png",
		"assets/icons/pin.png",
		"assets/icons/poison.png",
		"assets/icons/mods.png",
		"assets/icons/speed.png",
		"assets/icons/home.png",
		"assets/icons/search.png",
	}

	masks := loadIconMasks()
	if len(masks) != len(expectedFiles) {
		t.Fatalf("decoded %d icon masks, want %d", len(masks), len(expectedFiles))
	}

	corners := []image.Point{{0, 0}, {63, 0}, {0, 63}, {63, 63}}
	for _, path := range expectedFiles {
		mask, ok := masks[path]
		if !ok || mask == nil {
			t.Fatalf("missing decoded icon mask for %s", path)
		}
		if sz := mask.Bounds().Size(); sz != image.Pt(64, 64) {
			t.Errorf("%s size=%v, want 64x64", path, sz)
		}
		for _, pt := range corners {
			if a := mask.NRGBAAt(pt.X, pt.Y).A; a != 0 {
				t.Errorf("%s corner %v alpha=%d, want 0 (transparent)", path, pt, a)
			}
		}
		nonZero := 0
		for y := 0; y < 64; y++ {
			for x := 0; x < 64; x++ {
				if mask.NRGBAAt(x, y).A > 0 {
					nonZero++
				}
			}
		}
		if nonZero < 64 {
			t.Errorf("%s has too few visible pixels (%d)", path, nonZero)
		}
	}

	allKinds := []IconKind{
		IconSidebar, IconBack, IconForward, IconReload,
		IconStop, IconClose, IconPlus, IconPin,
		IconPoison, IconMods, IconSpeed, IconHomeTab,
		IconGlobe, IconSearch,
	}

	// Concurrent tint/render safety under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			var ops op.Ops
			col := color.NRGBA{R: uint8(180 + id*15), G: 210, B: 245, A: 255}
			for _, kind := range allKinds {
				DrawIcon(&ops, kind, 16, col)
				DrawIcon(&ops, kind, 0, col)
				DrawIcon(&ops, kind, 16, color.NRGBA{})
			}
		}(g)
	}
	wg.Wait()
}

func TestImageCacheSVGAndDataURI(t *testing.T) {
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32" viewBox="0 0 32 32"><circle cx="16" cy="16" r="12" fill="#38bdf8"/></svg>`)
	n := newMockNet()
	n.pages["https://img.test/logo.svg"] = &types.FetchResponse{StatusCode: 200, Body: svgBytes}
	ready := make(chan struct{}, 4)
	c := NewImageCache(n, func() { ready <- struct{}{} })

	// 1. Direct DecodeBytes on SVG bytes.
	if _, sz, ok := c.DecodeBytes("inline-svg", svgBytes); !ok || sz.X != 32 || sz.Y != 32 {
		t.Fatalf("DecodeBytes SVG: ok=%v sz=%v, want 32x32", ok, sz)
	}

	// 2. Async GetOrFetch of remote .svg URL.
	if _, _, ok := c.GetOrFetch(context.Background(), "https://img.test/logo.svg"); ok {
		t.Fatal("expected initial async miss for remote SVG")
	}
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SVG fetch")
	}
	if _, sz, ok := c.GetOrFetch(context.Background(), "https://img.test/logo.svg"); !ok || sz.X != 32 || sz.Y != 32 {
		t.Fatalf("GetOrFetch SVG: ok=%v sz=%v, want 32x32", ok, sz)
	}

	// 3. Synchronous data:image/svg+xml URI support.
	dataURI := "data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' width='24' height='24' viewBox='0 0 24 24'><rect width='24' height='24' fill='#ff0000'/></svg>"
	if _, sz, ok := c.GetOrFetch(context.Background(), dataURI); !ok || sz.X != 24 || sz.Y != 24 {
		t.Fatalf("GetOrFetch data:image/svg+xml: ok=%v sz=%v, want 24x24", ok, sz)
	}
}

func TestViewportModernDrawOpsAndHitVideo(t *testing.T) {
	c := NewImageCache(nil, nil)
	v := NewViewportWidget(c)
	th := NewUITheme()
	pngBytes := testPNG(t)

	tab := &Tab{
		ID: 1,
		Page: types.PageState{
			URL:   "https://video.test/watch?v=dQw4w9WgXcQ",
			Title: "Demo Video",
			DisplayList: types.DisplayList{
				ContentWidth:  800,
				ContentHeight: 600,
				Background:    types.Color{R: 15, G: 23, B: 42, A: 255},
				Commands: []types.DrawCmd{
					{
						Op:            types.DrawBoxShadow,
						Rect:          types.Rect{X: 20, Y: 20, W: 200, H: 100},
						Radius:        12,
						Color:         types.Color{R: 0, G: 0, B: 0, A: 140},
						ShadowOffsetX: 0, ShadowOffsetY: 6, ShadowBlur: 16, ShadowSpread: 2,
					},
					{
						Op:            types.DrawLinearGradient,
						Rect:          types.Rect{X: 20, Y: 20, W: 200, H: 100},
						Radius:        9999, // Verify unclamped huge radii never panic or distort.
						GradientAngle: 135,
						GradientStops: []types.GradientStop{
							{Color: types.Color{R: 37, G: 99, B: 235, A: 255}, Pos: 0},
							{Color: types.Color{R: 219, G: 39, B: 119, A: 255}, Pos: 1},
						},
					},
					{
						Op:            types.DrawBoxShadow,
						Rect:          types.Rect{X: 20, Y: 20, W: 200, H: 100},
						Radius:        12,
						Color:         types.Color{R: 0, G: 0, B: 0, A: 120},
						ShadowOffsetX: 0, ShadowOffsetY: 2, ShadowBlur: 8, ShadowInset: true,
					},
					{
						Op: types.DrawImage, Rect: types.Rect{X: 240, Y: 20, W: 160, H: 90},
						Radius: 10, ImageBytes: pngBytes, ImageFit: "cover",
					},
					{
						Op: types.DrawImage, Rect: types.Rect{X: 240, Y: 120, W: 80, H: 40},
						ImageBytes: pngBytes, ImageFit: "none", ImageRepeat: "repeat",
					},
				},
				HitRegions: []types.HitRegion{
					{
						ID:       "video-1",
						Kind:     types.HitVideo,
						Rect:     types.Rect{X: 20, Y: 160, W: 320, H: 180},
						MediaURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
						Label:    "Play Demo Video",
					},
				},
			},
		},
	}

	var playedURL, playedTitle string
	cb := ViewportCallbacks{
		OnPlayMedia: func(mediaURL, title string) {
			playedURL, playedTitle = mediaURL, title
		},
	}

	// Render with router to simulate pointer hover + click on HitVideo.
	var r input.Router
	gtx := newGtx(800, 600, unitMetric)
	gtx.Source = r.Source()
	v.Layout(gtx, th, tab, cb)
	r.Frame(gtx.Ops)

	if len(v.gradCache) != 1 {
		t.Fatalf("expected 1 cached gradient texture, got %d", len(v.gradCache))
	}

	// Move over HitVideo -> populates HoverVideoURL preview pill.
	r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(100, 220)})
	gtx = newGtx(800, 600, unitMetric)
	gtx.Source = r.Source()
	v.Layout(gtx, th, tab, cb)
	r.Frame(gtx.Ops)
	if tab.HoverVideoURL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("HoverVideoURL = %q, want video URL", tab.HoverVideoURL)
	}

	// Click on HitVideo -> invokes OnPlayMedia.
	r.Queue(pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: f32.Pt(100, 220)})
	gtx = newGtx(800, 600, unitMetric)
	gtx.Source = r.Source()
	v.Layout(gtx, th, tab, cb)
	if playedURL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" || playedTitle != "Play Demo Video" {
		t.Fatalf("OnPlayMedia got (%q, %q), want watch URL + label", playedURL, playedTitle)
	}

	// Verify transient media status banner renders cleanly.
	tab.MediaStatus = "▶ Playing in mpv: Play Demo Video"
	tab.MediaStatusUntil = time.Now().Add(3 * time.Second)
	v.Layout(newGtx(800, 600, unitMetric), th, tab, cb)
}

func TestAboutPageIncludesJSTimings(t *testing.T) {
	p := NewPagesWidget()
	th := NewUITheme()
	dims := p.Layout(
		newGtx(900, 700, unitMetric), th, RouteAbout,
		config.Default().Firefox.ToIdentity(),
		types.PoisonStats{}, nil, nil,
		types.PageTimings{TotalMs: 12.5, ParseUs: 400, ScriptUs: 1250, ScriptsExecuted: 3, StyleUs: 300, LayoutUs: 500, PaintUs: 20},
		PagesCallbacks{},
	)
	if dims.Size.X == 0 || dims.Size.Y == 0 {
		t.Fatalf("cobalt://about failed to lay out with JS timings")
	}
}

func TestClampRadiusBounds(t *testing.T) {
	r := image.Rect(0, 0, 120, 24)
	if got := clampRadius(r, 9999); got != 12 {
		t.Fatalf("clampRadius(120x24, 9999) = %d, want 12", got)
	}
	if got := clampRadius(r, -5); got != 0 {
		t.Fatalf("clampRadius(120x24, -5) = %d, want 0", got)
	}
}
