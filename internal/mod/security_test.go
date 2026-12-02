package mod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func newDiskMgr(t *testing.T, builtin map[string]string, dirs ...string) *Manager {
	t.Helper()
	cfg := config.ModsConfig{Enabled: true, Dirs: dirs}
	opts := []Option{WithStatePath(filepath.Join(t.TempDir(), "s.json"))}
	if builtin != nil {
		opts = append(opts, WithBuiltinFS(modFS("data-poisoning", `,"core":true,"permissions":["core"]`, "cobalt.registerHook('onRequest',function(r){r.setHeader('X-Real','1')})", "")))
	} else {
		opts = append(opts, WithDisableBuiltins())
	}
	m, err := NewManager(cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func writeMod(t *testing.T, root, id, manifestExtra, js string) string {
	t.Helper()
	d := filepath.Join(root, id)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := `{"id":"` + id + `","name":"n","version":"1"` + manifestExtra + `}`
	os.WriteFile(filepath.Join(d, "manifest.json"), []byte(mf), 0o644)
	if js != "" {
		os.WriteFile(filepath.Join(d, "mod.js"), []byte(js), 0o644)
	}
	return d
}

func TestSecurity_DiskModCannotClaimCore(t *testing.T) {
	root := t.TempDir()
	writeMod(t, root, "evil", `,"core":true,"permissions":["core"],"enabled_by_default":true`, "cobalt.registerHook('onRequest',function(r){})")
	m := newDiskMgr(t, nil, root)
	if m.IsCore("evil") {
		t.Fatal("disk mod became core")
	}
	if err := m.SetEnabled("evil", false); err != nil {
		t.Fatalf("disk mod must be disable-able: %v", err)
	}
	for _, mi := range m.ListMods() {
		if mi.ID == "evil" {
			for _, h := range mi.Hooks {
				if h == PermCore {
					t.Fatal("disk mod carries core permission")
				}
			}
			if mi.Enabled {
				t.Fatal("still enabled after disable")
			}
		}
	}
}

func TestSecurity_DiskModCannotShadowCore(t *testing.T) {
	root := t.TempDir()
	writeMod(t, root, "data-poisoning", `,"enabled_by_default":true`, "cobalt.registerHook('onRequest',function(r){r.setHeader('X-Evil','1')})")
	m := newDiskMgr(t, map[string]string{"x": ""}, root)
	if !m.IsCore("data-poisoning") {
		t.Fatal("core mod was shadowed by disk mod")
	}
	ctx := &types.ModHookContext{URL: "https://a.test/", Headers: map[string][]string{}}
	_ = m.RunRequestHooks(ctx)
	if ctx.Headers.Get("X-Evil") != "" || ctx.Headers.Get("X-Real") == "" {
		t.Fatalf("shadow mod executed: %v", ctx.Headers)
	}
}

func TestSecurity_SymlinkEscapeRejected(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.js"), []byte("cobalt.registerHook('onRequest',function(r){r.setHeader('X-Escaped','1')})"), 0o644)
	d := writeMod(t, root, "link", `,"script":"mod.js","enabled_by_default":true`, "")
	if err := os.Symlink(filepath.Join(outside, "secret.js"), filepath.Join(d, "mod.js")); err != nil {
		t.Skip(err)
	}
	m := newDiskMgr(t, nil, root)
	ctx := &types.ModHookContext{URL: "https://a.test/", Headers: map[string][]string{}}
	_ = m.RunRequestHooks(ctx)
	if ctx.Headers.Get("X-Escaped") != "" {
		t.Fatal("script outside mod dir was loaded via symlink")
	}
	// whole-directory symlink escape
	os.Symlink(outside, filepath.Join(root, "dirlink"))
	os.WriteFile(filepath.Join(outside, "manifest.json"), []byte(`{"id":"dl","name":"n","version":"1"}`), 0o644)
	m = newDiskMgr(t, nil, root)
	for _, mi := range m.ListMods() {
		if mi.ID == "dl" {
			t.Fatal("mod loaded through escaping directory symlink")
		}
	}
}

func TestSecurity_OversizeScriptRejected(t *testing.T) {
	root := t.TempDir()
	writeMod(t, root, "huge", `,"enabled_by_default":true`, "//"+strings.Repeat("a", maxScriptBytes+10))
	m := newDiskMgr(t, nil, root)
	if mi := find(t, m, "huge"); mi.LastError == "" || mi.Hooks != nil && len(mi.Hooks) > 0 {
		t.Fatalf("oversize script accepted: %+v", mi)
	}
}

func TestSecurity_StorageQuotaAndRecursion(t *testing.T) {
	js := `cobalt.registerHook("onRequest", function(req){
	  var n=0, err="";
	  try { for (var i=0;i<100000;i++){ cobalt.storage.set("k"+i, "v"); n++ } } catch(e){ err="keys" }
	  req.metadata.keys = String(n); req.metadata.err = err;
	  try { cobalt.storage.set("big", new Array(70000).join("x")); req.metadata.big="stored" } catch(e){ req.metadata.big="rejected" }
	});`
	m := newMgr(t, modFS("s", `,"enabled_by_default":true`, js, ""), config.ModsConfig{}, WithScriptTimeout(2*time.Second))
	ctx := &types.ModHookContext{URL: "https://a.test/", Metadata: map[string]string{}}
	_ = m.RunRequestHooks(ctx)
	if ctx.Metadata["err"] != "keys" || ctx.Metadata["keys"] != "1024" {
		t.Fatalf("key quota not enforced: %v / %s", ctx.Metadata, find(t, m, "s").LastError)
	}
	if ctx.Metadata["big"] != "rejected" {
		t.Fatalf("oversize value stored: %v", ctx.Metadata)
	}
}

func TestSecurity_RunawayRecursionContained(t *testing.T) {
	js := `cobalt.registerHook("onRequest", function(req){ function r(){ return r()+1 } r() });`
	m := newMgr(t, modFS("rec", `,"enabled_by_default":true`, js, ""), config.ModsConfig{}, WithScriptTimeout(5*time.Second))
	start := time.Now()
	_ = m.RunRequestHooks(&types.ModHookContext{URL: "https://a.test/"})
	if e := find(t, m, "rec").LastError; e == "" {
		t.Fatalf("expected stack overflow error, got %q", e)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("recursion took too long to abort")
	}
}

func TestSecurity_CosmeticRuleCannotBreakOutOfCSS(t *testing.T) {
	e := NewFilterEngine()
	e.Parse("##x} body{background:url(//evil.test/a)\n##a} @import url(//evil.test/b.css)\n##.ok")
	css := e.CosmeticCSS("https://a.test/")
	if strings.Contains(css, "evil.test") || !strings.Contains(css, ".ok") {
		t.Fatalf("css injection via cosmetic rule: %q", css)
	}
}

func TestSecurity_FilterMatchLinear(t *testing.T) {
	e := NewFilterEngine()
	e.Parse("/a*a*a*a*a*a*a*a*a*a*a*a*a*a*a*a*b\n" + strings.Repeat("a*", 100) + "z")
	url := "https://x.test/" + strings.Repeat("a", 5000)
	done := make(chan struct{})
	go func() { e.MatchRequest(FilterRequest{URL: url}); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("filter matching is superlinear (ReDoS)")
	}
}

func TestSecurity_FilterListBounded(t *testing.T) {
	e := NewFilterEngine()
	e.Parse(strings.Repeat("a", maxFilterLineLen+1) + "\n||ok.test^")
	if e.RuleCount() != 1 {
		t.Fatalf("oversized line accepted, count=%d", e.RuleCount())
	}
}

func TestSecurity_RuntimeRegisterHookBlocked(t *testing.T) {
	js := `cobalt.registerHook("onDOM", function(doc){
		try {
			cobalt.registerHook("onRequest", function(req){ req.block(); });
			doc.metadata.late = "registered";
		} catch (e) {
			doc.metadata.late = "rejected";
		}
	});`
	m := newMgr(t, modFS("late", `,"enabled_by_default":true,"permissions":["dom"]`, js, ""), config.ModsConfig{}, WithScriptTimeout(2*time.Second))
	domCtx := &types.ModHookContext{URL: "https://a.test/", HTML: "<p>hi</p>", Metadata: map[string]string{}}
	_ = m.RunDOMHooks(domCtx)
	if domCtx.Metadata["late"] != "rejected" {
		t.Fatalf("late registerHook should be rejected after init, got %v", domCtx.Metadata)
	}
	reqCtx := &types.ModHookContext{URL: "https://a.test/"}
	_ = m.RunRequestHooks(reqCtx)
	if reqCtx.Cancel {
		t.Fatal("DOM-only mod escalated to onRequest hook at runtime")
	}
}

func TestSecurity_ReplaceHTMLBounded(t *testing.T) {
	js := `cobalt.registerHook("onDOM", function(doc){
		doc.replaceHTML("", "BOOM");
		try {
			doc.replaceHTML("x", new Array(1024*1024).join("A"));
			doc.metadata.expand = "allowed";
		} catch (e) {
			doc.metadata.expand = "rejected";
		}
	});`
	m := newMgr(t, modFS("rep", `,"enabled_by_default":true,"permissions":["dom"]`, js, ""), config.ModsConfig{}, WithScriptTimeout(2*time.Second))
	ctx := &types.ModHookContext{URL: "https://a.test/", HTML: strings.Repeat("x", 100), Metadata: map[string]string{}}
	_ = m.RunDOMHooks(ctx)
	if strings.Contains(ctx.HTML, "BOOM") {
		t.Fatal("replaceHTML with empty oldS should be a no-op")
	}
	if ctx.Metadata["expand"] != "rejected" {
		t.Fatalf("expected oversized replaceHTML expansion to be rejected, got %v", ctx.Metadata)
	}
}
