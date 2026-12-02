package mod

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func TestGlob(t *testing.T) {
	cases := []struct {
		p, u string
		want bool
	}{
		{"*", "anything", true},
		{"*://*/*", "https://example.com/a", true},
		{"*://*/*", "nothing", false},
		{"https://example.com/*", "https://example.com/x/y", true},
		{"https://example.com/*", "http://example.com/x", false},
		{"*.png", "https://a/b.png", true},
		{"*.png", "https://a/b.jpg", false},
		{"*ads*", "https://x/ads/1", true},
		{"*ads*", "https://x/1", false},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "aXXcYYb", false},
		{"a*a", "a", false},
		{"exact", "exact", true},
		{"exact", "exactx", false},
		{"https://?.com/*", "https://a.com/z", true},
		{"https://?.com/*", "https://ab.com/z", false},
		{"*/p?th/*x", "h/path/zzx", true},
	}
	for _, c := range cases {
		if got := MatchGlob(c.p, c.u); got != c.want {
			t.Errorf("MatchGlob(%q,%q)=%v want %v", c.p, c.u, got, c.want)
		}
	}
}

func TestManifestValidate(t *testing.T) {
	if (&Manifest{ID: "a", Name: "n", Version: "1"}).Validate() != nil {
		t.Fatal("valid failed")
	}
	for _, m := range []Manifest{{Name: "n", Version: "1"}, {ID: "a", Version: "1"}, {ID: "a", Name: "n"}} {
		if m.Validate() == nil {
			t.Errorf("expected error for %+v", m)
		}
	}
	m := Manifest{}
	m.DetectFiles(fstest.MapFS{"mod.js": {Data: []byte("1")}, "mod.css": {Data: []byte("a{}")}})
	if m.Script != "mod.js" || m.Style != "mod.css" {
		t.Fatalf("detect: %+v", m)
	}
}

func modFS(id, extra, js, css string) fstest.MapFS {
	fsys := fstest.MapFS{
		id + "/manifest.json": {Data: []byte(`{"id":"` + id + `","name":"` + id + `","version":"1.0"` + extra + `}`)},
	}
	if js != "" {
		fsys[id+"/mod.js"] = &fstest.MapFile{Data: []byte(js)}
	}
	if css != "" {
		fsys[id+"/mod.css"] = &fstest.MapFile{Data: []byte(css)}
	}
	return fsys
}

func newMgr(t *testing.T, fsys fstest.MapFS, cfg config.ModsConfig, opts ...Option) *Manager {
	t.Helper()
	cfg.Enabled = true
	opts = append([]Option{WithStatePath(filepath.Join(t.TempDir(), "state.json")), WithBuiltinFS(fsys)}, opts...)
	m, err := NewManager(cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func find(t *testing.T, m *Manager, id string) types.ModInfo {
	t.Helper()
	for _, mi := range m.ListMods() {
		if mi.ID == id {
			return mi
		}
	}
	t.Fatalf("mod %s not found", id)
	return types.ModInfo{}
}

func TestRequestHook(t *testing.T) {
	js := `cobalt.registerHook("onRequest", function(req){
  req.setHeader("X-Test","1"); req.deleteHeader("Cookie");
  if (req.getHeader("user-agent") !== "ua") throw new Error("bad ua");
  req.addPoisonAction("a"); req.addPoisonAction("b");
  req.metadata.seen = "yes";
  if (req.url.indexOf("blocked") >= 0) req.block();
  if (req.url.indexOf("old") >= 0) req.redirect("https://new/");
});`
	m := newMgr(t, modFS("r", `,"enabled_by_default":true`, js, ""), config.ModsConfig{})
	ctx := &types.ModHookContext{URL: "https://old/", Method: "GET",
		Headers: http.Header{"User-Agent": {"ua"}, "Cookie": {"c=1"}}, Metadata: map[string]string{}}
	if err := m.RunRequestHooks(ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.URL != "https://new/" || ctx.Headers.Get("X-Test") != "1" || ctx.Headers.Get("Cookie") != "" {
		t.Fatalf("ctx: %+v", ctx)
	}
	if ctx.Metadata["poison_actions"] != "a; b" || ctx.Metadata["poison_count"] != "2" || ctx.Metadata["seen"] != "yes" {
		t.Fatalf("meta: %v", ctx.Metadata)
	}
	ctx2 := &types.ModHookContext{URL: "https://blocked/", Headers: http.Header{"User-Agent": {"ua"}}}
	_ = m.RunRequestHooks(ctx2)
	if !ctx2.Cancel {
		t.Fatal("expected cancel")
	}
	if got := find(t, m, "r").Hooks; len(got) != 1 || got[0] != "onRequest" {
		t.Fatalf("hooks %v", got)
	}
}

func TestResponseAndDOM(t *testing.T) {
	js := `function onResponse(res){ res.statusCode = 201; res.setHeader("X-R","y"); res.html = res.html + "!"; res.injectCSS("p{}"); }
function onDOM(doc){ doc.title = "New"; doc.replaceHTML("foo","bar"); doc.injectCSS("b{}"); doc.css += "x"; }
cobalt.injectCSS("dyn{}");`
	m := newMgr(t, modFS("d", `,"enabled_by_default":true`, js, "static{}"), config.ModsConfig{})
	res := &types.ModHookContext{URL: "u", StatusCode: 200, HTML: "hi"}
	_ = m.RunResponseHooks(res)
	if res.StatusCode != 201 || res.HTML != "hi!" || res.Headers.Get("X-R") != "y" || len(res.InjectedCSS) != 1 {
		t.Fatalf("%+v", res)
	}
	doc := &types.ModHookContext{URL: "u", HTML: "<head><title>Old</title></head>foo", CSS: "c"}
	_ = m.RunDOMHooks(doc)
	if doc.HTML != "<head><title>New</title></head>bar" || doc.CSS != "cx" || len(doc.InjectedCSS) != 1 {
		t.Fatalf("%+v", doc)
	}
	doc2 := &types.ModHookContext{URL: "u", HTML: "<head></head>"}
	_ = m.RunDOMHooks(doc2)
	if !strings.Contains(doc2.HTML, "<title>New</title>") {
		t.Fatal(doc2.HTML)
	}
	css := m.CollectInjectedCSS("u")
	if len(css) != 2 || css[0] != "static{}" || css[1] != "dyn{}" {
		t.Fatalf("css %v", css)
	}
}

func TestCobaltAPI(t *testing.T) {
	var logs []string
	var mu sync.Mutex
	js := `cobalt.log("a", 1);
if (cobalt.storage.get("k") !== null) throw new Error("expected null");
cobalt.storage.set("k","v");
var ok = cobalt.urlMatch("*.com/*", "x.com/y");
function onRequest(req){
  req.metadata.v = cobalt.storage.get("k"); req.metadata.m = String(ok);
  cobalt.storage.delete("k"); req.metadata.after = String(cobalt.storage.get("k"));
}`
	m := newMgr(t, modFS("api", `,"enabled_by_default":true`, js, ""), config.ModsConfig{},
		WithLogger(func(id, msg string) { mu.Lock(); logs = append(logs, id+":"+msg); mu.Unlock() }))
	ctx := &types.ModHookContext{URL: "x", Metadata: map[string]string{}}
	_ = m.RunRequestHooks(ctx)
	if ctx.Metadata["v"] != "v" || ctx.Metadata["m"] != "true" || ctx.Metadata["after"] != "null" {
		t.Fatalf("%v (err=%q)", ctx.Metadata, find(t, m, "api").LastError)
	}
	if len(logs) != 1 || logs[0] != "api:a 1" {
		t.Fatalf("logs %v", logs)
	}
}

func TestTimeoutAndFaultIsolation(t *testing.T) {
	fsys := modFS("a-loop", `,"enabled_by_default":true`, `function onRequest(r){ while(true){} }`, "")
	for k, v := range modFS("b-throw", `,"enabled_by_default":true`, `function onRequest(r){ throw new Error("boom") }`, "") {
		fsys[k] = v
	}
	for k, v := range modFS("c-ok", `,"enabled_by_default":true`, `function onRequest(r){ r.metadata.ok="1" }`, "") {
		fsys[k] = v
	}
	for k, v := range modFS("d-bad", `,"enabled_by_default":true`, `function (`, "") {
		fsys[k] = v
	}
	m := newMgr(t, fsys, config.ModsConfig{})
	ctx := &types.ModHookContext{URL: "x", Metadata: map[string]string{}}
	start := time.Now()
	if err := m.RunRequestHooks(ctx); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	if ctx.Metadata["ok"] != "1" {
		t.Fatal("healthy mod did not run")
	}
	if !strings.Contains(find(t, m, "a-loop").LastError, "timeout") {
		t.Fatalf("loop err %q", find(t, m, "a-loop").LastError)
	}
	if !strings.Contains(find(t, m, "b-throw").LastError, "boom") || find(t, m, "d-bad").LastError == "" {
		t.Fatal("errors not recorded")
	}
	// VM stays usable after timeout.
	ctx = &types.ModHookContext{URL: "x", Metadata: map[string]string{}}
	_ = m.RunRequestHooks(ctx)
	if ctx.Metadata["ok"] != "1" {
		t.Fatal("second run failed")
	}
}

func TestPermissions(t *testing.T) {
	js := `function onRequest(r){ r.metadata.x="1" } function onDOM(d){ d.injectCSS("z{}") } cobalt.injectCSS("dyn{}")`
	m := newMgr(t, modFS("p", `,"enabled_by_default":true,"permissions":["dom"]`, js, ""), config.ModsConfig{})
	if h := find(t, m, "p").Hooks; len(h) != 1 || h[0] != "onDOM" {
		t.Fatalf("hooks %v", h)
	}
	doc := &types.ModHookContext{URL: "u"}
	_ = m.RunDOMHooks(doc)
	if len(doc.InjectedCSS) != 0 || len(m.CollectInjectedCSS("u")) != 0 {
		t.Fatal("css should be denied without css permission")
	}
}

func TestPrecedenceAndReload(t *testing.T) {
	user, ws := t.TempDir(), t.TempDir()
	write := func(dir, id, name string) {
		d := filepath.Join(dir, id)
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "manifest.json"), []byte(`{"id":"`+id+`","name":"`+name+`","version":"1"}`), 0o644)
	}
	write(ws, "x", "workspace")
	write(user, "x", "user")
	builtin := modFS("x", "", "", "")
	builtin["x/manifest.json"] = &fstest.MapFile{Data: []byte(`{"id":"x","name":"builtin","version":"1"}`)}
	for k, v := range modFS("only-builtin", "", "", "") {
		builtin[k] = v
	}
	m := newMgr(t, builtin, config.ModsConfig{Dirs: []string{user, ws}})
	if find(t, m, "x").Name != "user" {
		t.Fatalf("got %s", find(t, m, "x").Name)
	}
	find(t, m, "only-builtin")
	_ = os.RemoveAll(filepath.Join(user, "x"))
	write(ws, "new", "new")
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	if find(t, m, "x").Name != "workspace" {
		t.Fatal("reload did not pick up change")
	}
	find(t, m, "new")
	nb, _ := NewManager(config.ModsConfig{Enabled: true, Dirs: []string{ws}}, WithBuiltinFS(builtin), WithDisableBuiltins(), WithStatePath(""))
	for _, mi := range nb.ListMods() {
		if mi.ID == "only-builtin" {
			t.Fatal("builtins not disabled")
		}
	}
}

func TestToggleAndState(t *testing.T) {
	sp := filepath.Join(t.TempDir(), "sub", "state.json")
	fsys := modFS("t", `,"enabled_by_default":true`, `function onRequest(r){ r.metadata.t="1" }`, "")
	mk := func(cfg config.ModsConfig) *Manager {
		cfg.Enabled = true
		m, err := NewManager(cfg, WithStatePath(sp), WithBuiltinFS(fsys))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := mk(config.ModsConfig{})
	ctx := func() *types.ModHookContext {
		return &types.ModHookContext{URL: "u", Metadata: map[string]string{}}
	}
	c := ctx()
	_ = m.RunRequestHooks(c)
	if c.Metadata["t"] != "1" {
		t.Fatal("not run")
	}
	if err := m.SetEnabled("t", false); err != nil {
		t.Fatal(err)
	}
	c = ctx()
	_ = m.RunRequestHooks(c)
	if c.Metadata["t"] != "" {
		t.Fatal("ran while disabled")
	}
	if m.SetEnabled("nope", true) == nil {
		t.Fatal("expected error")
	}
	m2 := mk(config.ModsConfig{})
	if find(t, m2, "t").Enabled {
		t.Fatal("state not persisted")
	}
	_ = m2.SetEnabled("t", true)
	if !find(t, mk(config.ModsConfig{DisabledMods: []string{"t"}}), "t").Enabled {
		t.Fatal("explicit state should win")
	}
	os.Remove(sp)
	if find(t, mk(config.ModsConfig{DisabledMods: []string{"t"}}), "t").Enabled {
		t.Fatal("DisabledMods ignored")
	}
}

func TestStateReadOnlyFallback(t *testing.T) {
	ro := filepath.Join(t.TempDir(), "ro")
	_ = os.MkdirAll(ro, 0o500)
	_ = os.Chmod(ro, 0o500)
	defer os.Chmod(ro, 0o700)
	bad := filepath.Join(ro, "deep", "state.json")
	m, err := NewManager(config.ModsConfig{Enabled: true}, WithStatePath(bad), WithBuiltinFS(modFS("t", `,"enabled_by_default":true`, "", "")))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("t", false); err != nil {
		t.Fatal(err)
	}
	if find(t, m, "t").Enabled {
		t.Fatal("in-memory state not updated")
	}
	// A directory as state path also must not panic.
	s := newStateStore(t.TempDir())
	_ = s.set("a", true)
	if v, _ := s.get("a"); !v {
		t.Fatal("memory state lost")
	}
}

func TestNativeMods(t *testing.T) {
	m := newMgr(t, fstest.MapFS{}, config.ModsConfig{DisabledMods: []string{"off"}})
	err := m.RegisterNativeMod(NativeMod{ID: "n", Name: "N", EnabledByDefault: true, CSS: "n{}", Matches: []string{"https://a.com/*"},
		OnRequest: func(c *types.ModHookContext) error { c.Cancel = true; return nil },
		OnDOM:     func(c *types.ModHookContext) error { panic("x") },
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = m.RegisterNativeMod(NativeMod{ID: "off", EnabledByDefault: true, OnRequest: func(c *types.ModHookContext) error { c.Method = "X"; return nil }})
	c := &types.ModHookContext{URL: "https://a.com/x"}
	_ = m.RunRequestHooks(c)
	if !c.Cancel || c.Method != "" {
		t.Fatalf("%+v", c)
	}
	c2 := &types.ModHookContext{URL: "https://b.com/x"}
	_ = m.RunRequestHooks(c2)
	if c2.Cancel {
		t.Fatal("matched wrong url")
	}
	_ = m.RunDOMHooks(c) // panics inside, recorded
	if find(t, m, "n").LastError == "" {
		t.Fatal("panic not recorded")
	}
	_ = m.Reload()
	find(t, m, "n")
	if got := m.CollectInjectedCSS("https://a.com/"); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if _, ok := m.ManifestOf("n"); !ok {
		t.Fatal("manifest")
	}
	m.UnregisterNativeMod("n")
	if _, ok := m.ManifestOf("n"); ok {
		t.Fatal("still registered")
	}
}

func TestGlobalDisable(t *testing.T) {
	m, _ := NewManager(config.ModsConfig{Enabled: false}, WithStatePath(""),
		WithBuiltinFS(modFS("g", `,"enabled_by_default":true`, `function onRequest(r){ r.cancel = true }`, "c{}")))
	c := &types.ModHookContext{URL: "u"}
	_ = m.RunRequestHooks(c)
	if c.Cancel || m.CollectInjectedCSS("u") != nil {
		t.Fatal("disabled manager acted")
	}
}

func TestConcurrent(t *testing.T) {
	m := newMgr(t, modFS("c", `,"enabled_by_default":true`, `function onRequest(r){ r.metadata.n = String(cobalt.storage.get("x")); cobalt.storage.set("x","1") }`, "a{}"), config.ModsConfig{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				c := &types.ModHookContext{URL: "u", Metadata: map[string]string{}}
				_ = m.RunRequestHooks(c)
				_ = m.CollectInjectedCSS("u")
				_ = m.ListMods()
				if i == 0 && j%10 == 0 {
					_ = m.SetEnabled("c", j%20 == 0)
					_ = m.Reload()
				}
			}
		}(i)
	}
	wg.Wait()
}

func BenchmarkFastPathSkip(b *testing.B) {
	m, _ := NewManager(config.ModsConfig{Enabled: true}, WithStatePath(""),
		WithBuiltinFS(modFS("s", `,"enabled_by_default":true,"matches":["https://only.example/*"]`, `function onRequest(r){ r.cancel = true }`, "")))
	c := &types.ModHookContext{URL: "https://other.example/"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = m.RunRequestHooks(c)
	}
}
