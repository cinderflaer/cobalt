package mod_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/mod"
	"github.com/cinderflaer/cobalt/internal/types"
)

type itNet struct {
	types.NetClient
	on    bool
	calls []bool
}

func (f *itNet) SetPoisoningEnabled(e bool) { f.on = e; f.calls = append(f.calls, e) }
func (f *itNet) IsPoisoningEnabled() bool   { return f.on }

func itMgr(t testing.TB, dirs ...string) *mod.Manager {
	t.Helper()
	cfg := config.ModsConfig{Enabled: true, Dirs: dirs}
	m, err := mod.NewManager(cfg, mod.WithStatePath(filepath.Join(t.TempDir(), "state.json")))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func itInfo(t testing.TB, m *mod.Manager, id string) types.ModInfo {
	t.Helper()
	for _, mi := range m.ListMods() {
		if mi.ID == id {
			return mi
		}
	}
	t.Fatalf("mod %s not found", id)
	return types.ModInfo{}
}

func itReq(url, page, typ string) *types.ModHookContext {
	c := &types.ModHookContext{URL: url, Method: "GET", Headers: http.Header{}, Metadata: map[string]string{}}
	if page != "" {
		c.Headers.Set("Referer", page)
	}
	if typ != "" {
		c.Metadata["resource_type"] = typ
	}
	return c
}

func itHas(css []string, s string) bool { return strings.Contains(strings.Join(css, "\n"), s) }

func TestBuiltinInventory(t *testing.T) {
	m := itMgr(t)
	for _, mi := range m.ListMods() {
		if mi.LastError != "" {
			t.Errorf("%s LastError=%q", mi.ID, mi.LastError)
		}
	}
	dp := itInfo(t, m, "data-poisoning")
	if !dp.Enabled || !m.IsCore("data-poisoning") {
		t.Fatalf("dp %+v", dp)
	}
	core := false
	for _, h := range dp.Hooks {
		core = core || h == "core"
	}
	if !core {
		t.Errorf("no core hook: %v", dp.Hooks)
	}
	if err := m.SetEnabled("data-poisoning", false); !errors.Is(err, mod.ErrCoreModLocked) {
		t.Errorf("err=%v", err)
	}
	ub := itInfo(t, m, "ublock-origin")
	if !ub.Enabled || m.IsCore("ublock-origin") || !ub.HasJS || !ub.HasCSS {
		t.Errorf("ub %+v", ub)
	}
	rd := itInfo(t, m, "cobalt-reader")
	if rd.Enabled || m.IsCore("cobalt-reader") || !rd.HasJS || !rd.HasCSS {
		t.Errorf("rd %+v", rd)
	}
}

func TestUBlockEndToEnd(t *testing.T) {
	m := itMgr(t)
	for _, u := range []string{"https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js", "https://ad.doubleclick.net/pixel"} {
		c := itReq(u, "https://news.ycombinator.com/", "script")
		_ = m.RunRequestHooks(c)
		if !c.Cancel || c.Metadata["ublock_blocked"] != "true" || c.Metadata["blocked_by"] != "ublock-origin" {
			t.Errorf("%s not blocked: %+v", u, c.Metadata)
		}
	}
	c := itReq("https://doubleclick.net/instream/ad_status.js", "https://example.com/", "script")
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("instream exception ignored")
	}
	c = itReq("https://www.google-analytics.com/analytics.js", "https://example.com/", "script")
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("domain exception ignored")
	}
	c = itReq("https://www.google-analytics.com/analytics.js", "https://other.org/", "script")
	_ = m.RunRequestHooks(c)
	if !c.Cancel {
		t.Error("other.org should block")
	}
	// page_url metadata path
	c = itReq("https://www.google-analytics.com/analytics.js", "", "script")
	c.Metadata["page_url"] = "https://example.com/"
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("page_url exception ignored")
	}

	css := m.CollectInjectedCSS("https://news.ycombinator.com/")
	if !itHas(css, ".ad-banner") || !itHas(css, "#onetrust-banner-sdk") {
		t.Errorf("generic css missing: %v", css)
	}
	css = m.CollectInjectedCSS("https://example.com/article")
	if !itHas(css, ".sponsored-box") {
		t.Errorf("sponsored-box missing: %v", css)
	}
	if itHas(css, ".ad-banner") {
		t.Errorf(".ad-banner not excepted: %v", css)
	}

	if err := m.SetEnabled("ublock-origin", false); err != nil {
		t.Fatal(err)
	}
	c = itReq("https://ad.doubleclick.net/pixel", "https://other.org/", "script")
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("blocking after disable")
	}
	if itHas(m.CollectInjectedCSS("https://news.ycombinator.com/"), ".ad-banner") {
		t.Error("css after disable")
	}
	_ = m.SetEnabled("ublock-origin", true)
	c = itReq("https://ad.doubleclick.net/pixel", "https://other.org/", "script")
	_ = m.RunRequestHooks(c)
	if !c.Cancel || !itHas(m.CollectInjectedCSS("https://news.ycombinator.com/"), ".ad-banner") {
		t.Error("re-enable failed")
	}
}

func TestDataPoisoningEndToEnd(t *testing.T) {
	m := itMgr(t)
	u := "https://shop.example.org/item?id=42&utm_source=google&fbclid=real123"
	c := itReq(u, "", "document")
	if err := m.RunRequestHooks(c); err != nil {
		t.Fatal(err)
	}
	t.Logf("url=%s meta=%v hdr=%v", c.URL, c.Metadata, c.Headers)
	if c.Cancel {
		t.Fatal("cancelled")
	}
	if !strings.Contains(c.URL, "id=42") || strings.Contains(c.URL, "google") || strings.Contains(c.URL, "real123") {
		t.Errorf("url not rewritten: %s", c.URL)
	}
	if c.Metadata["poison_actions"] == "" {
		t.Error("no poison_actions")
	}
	if c.Headers.Get("X-Cobalt-Poison") != "active" {
		t.Errorf("BUG: decoy headers not set on param-rewritten request: %v", c.Headers)
	}
	n := itReq("https://shop.example.org/plain", "", "document")
	_ = m.RunRequestHooks(n)
	if n.Headers.Get("X-Cobalt-Poison") != "active" || n.Headers.Get("Sec-GPC") != "1" {
		t.Errorf("headers missing on normal request: %v", n.Headers)
	}

	r := &types.ModHookContext{URL: "https://shop.example.org/", Headers: http.Header{}, Metadata: map[string]string{}}
	r.Headers.Set("Set-Cookie", "_ga=GA1.2.real; Path=/")
	_ = m.RunResponseHooks(r)
	if sc := r.Headers.Get("Set-Cookie"); strings.Contains(sc, "real") || !strings.HasPrefix(sc, "_ga=") {
		t.Errorf("cookie not poisoned: %q", sc)
	}
}

func TestRegisterCoreDataPoisoningKeepsBuiltin(t *testing.T) {
	m := itMgr(t)
	fn := &itNet{}
	if err := m.RegisterCoreDataPoisoningMod(fn); err != nil {
		t.Fatal(err)
	}
	if !fn.on {
		t.Error("poisoning not synced on")
	}
	if !itInfo(t, m, "data-poisoning").HasJS {
		t.Error("builtin JS replaced")
	}
	c := itReq("https://shop.example.org/x", "", "")
	_ = m.RunRequestHooks(c)
	if c.Headers.Get("X-Cobalt-Poison") != "active" {
		t.Error("JS mod inactive")
	}
	if err := m.SetEnabled("data-poisoning", false); !errors.Is(err, mod.ErrCoreModLocked) {
		t.Errorf("err=%v", err)
	}
	if !fn.on {
		t.Error("poisoning turned off")
	}
}

func TestCobaltReaderEndToEnd(t *testing.T) {
	m := itMgr(t)
	html := "<aside>sidebar</aside><article>hello</article>"
	dom := func() *types.ModHookContext {
		return &types.ModHookContext{URL: "https://example.com/post", HTML: html, Headers: http.Header{}, Metadata: map[string]string{}}
	}
	if itHas(m.CollectInjectedCSS("https://example.com/post"), "68ch") {
		t.Error("reader CSS while disabled")
	}
	c := dom()
	_ = m.RunDOMHooks(c)
	if !strings.Contains(c.HTML, "<aside>") || c.Metadata["reader_mode"] != "" {
		t.Errorf("disabled reader touched DOM: %q", c.HTML)
	}
	if err := m.SetEnabled("cobalt-reader", true); err != nil {
		t.Fatal(err)
	}
	if !itHas(m.CollectInjectedCSS("https://example.com/post"), "68ch") {
		t.Error("reader CSS missing")
	}
	c = dom()
	_ = m.RunDOMHooks(c)
	if strings.Contains(c.HTML, "aside") || !strings.Contains(c.HTML, "<article>hello</article>") || c.Metadata["reader_mode"] != "active" {
		t.Errorf("reader DOM wrong: %q %v", c.HTML, c.Metadata)
	}
}

func TestDiskOverrideHotReload(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "ublock-origin")
	if err := os.MkdirAll(md, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("../../mods/ublock-origin/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(md, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", manifest)
	write("filters.txt", []byte("||custom-tracker.test^\n"))
	m := itMgr(t, dir)
	blocked := func(u string) bool {
		c := itReq(u, "https://other.org/", "script")
		_ = m.RunRequestHooks(c)
		return c.Cancel
	}
	if !blocked("https://custom-tracker.test/t.js") {
		t.Fatalf("override not applied: %+v", itInfo(t, m, "ublock-origin"))
	}
	if blocked("https://ad.doubleclick.net/pixel") {
		t.Error("builtin list leaked into override")
	}
	write("filters.txt", []byte("||other-tracker.test^\n"))
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	if blocked("https://custom-tracker.test/t.js") || !blocked("https://other-tracker.test/t.js") {
		t.Error("hot reload of filters.txt not applied")
	}
}

func TestMicrokernelFrame(t *testing.T) {
	m := itMgr(t)
	err := m.RegisterCoreModule(mod.NativeMod{
		ID: "it-core", Name: "IT Core", Version: "1",
		OnDisplayList: func(dl *types.DisplayList, _ string) error { dl.ContentHeight = 777; return nil },
		OnUIPage: func(route string) (string, bool) {
			if route == "cobalt://custom" {
				return "<h1>custom</h1>", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dl := &types.DisplayList{}
	if err := m.RunDisplayListHooks(dl, "https://example.com/"); err != nil || dl.ContentHeight != 777 {
		t.Errorf("dl=%+v err=%v", dl, err)
	}
	if h, ok := m.ResolveModPage("cobalt://custom"); !ok || !strings.Contains(h, "custom") {
		t.Errorf("page %q %v", h, ok)
	}
	if _, ok := m.ResolveModPage("cobalt://nope"); ok {
		t.Error("unhandled route resolved")
	}
	if err := m.SetEnabled("it-core", false); !errors.Is(err, mod.ErrCoreModLocked) {
		t.Errorf("err=%v", err)
	}
}

func BenchmarkRequestHooks(b *testing.B) {
	m := itMgr(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.RunRequestHooks(itReq("https://ad.doubleclick.net/pixel", "https://other.org/", "script"))
	}
}

func BenchmarkCollectInjectedCSS(b *testing.B) {
	m := itMgr(b)
	for i := 0; i < b.N; i++ {
		m.CollectInjectedCSS("https://example.com/article")
	}
}
