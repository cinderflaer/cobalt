package mod

import (
	"errors"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func TestDeepPermissions(t *testing.T) {
	js := `function onRequest(r){ r.metadata.x="1" } function onDOM(d){ d.injectCSS("z{}") }`
	m := newMgr(t, modFS("e", `,"enabled_by_default":true,"permissions":["engine.net","engine.layout"]`, js, ""), config.ModsConfig{})
	if h := find(t, m, "e").Hooks; len(h) != 2 {
		t.Fatalf("hooks %v", h)
	}
	doc := &types.ModHookContext{URL: "u"}
	_ = m.RunDOMHooks(doc)
	if len(doc.InjectedCSS) != 1 {
		t.Fatal("engine.layout should allow css")
	}
	m2 := newMgr(t, modFS("e", `,"enabled_by_default":true,"permissions":["engine.displaylist"]`, js, ""), config.ModsConfig{})
	if h := find(t, m2, "e").Hooks; len(h) != 0 {
		t.Fatalf("hooks %v", h)
	}
}

func TestManifestFilters(t *testing.T) {
	if (&Manifest{ID: "a", Name: "n", Version: "1", Filters: []string{"../x"}}).Validate() == nil {
		t.Fatal("expected invalid filter path")
	}
	if (&Manifest{ID: "a", Name: "n", Version: "1", Filters: []string{"f/a.txt"}}).Validate() != nil {
		t.Fatal("valid filter rejected")
	}
}

func TestRespondSynthetic(t *testing.T) {
	js := `function onRequest(r){ if (r.url.indexOf("hello")>=0) r.respond(200,"text/html","<b>hi</b>") }`
	m := newMgr(t, modFS("s", `,"enabled_by_default":true`, js, ""), config.ModsConfig{})
	c := &types.ModHookContext{URL: "https://hello/", Metadata: map[string]string{}}
	_ = m.RunRequestHooks(c)
	r, ok := GetSyntheticResponse(c)
	if !ok || !c.Cancel || r.StatusCode != 200 || r.ContentType != "text/html" || r.Body != "<b>hi</b>" || r.Headers.Get("Content-Type") != "text/html" {
		t.Fatalf("%+v %+v", r, c)
	}
	c2 := &types.ModHookContext{URL: "https://other/"}
	_ = m.RunRequestHooks(c2)
	if _, ok := GetSyntheticResponse(c2); ok {
		t.Fatal("unexpected synthetic")
	}
	var c3 types.ModHookContext
	SetSyntheticResponse(&c3, 404, "text/plain", "x")
	if r, ok := GetSyntheticResponse(&c3); !ok || r.StatusCode != 404 || c3.Headers == nil {
		t.Fatal("native set/get")
	}
}

func TestDisplayListAndUIPage(t *testing.T) {
	m := newMgr(t, fstest.MapFS{}, config.ModsConfig{})
	_ = m.RegisterNativeMod(NativeMod{ID: "dl", EnabledByDefault: true, Permissions: []string{"engine.displaylist", "engine.ui"},
		Matches:       []string{"https://a/*"},
		OnDisplayList: func(dl *types.DisplayList, u string) error { dl.ContentHeight = 99; return nil },
		OnUIPage: func(route string) (string, bool) {
			if route == "cobalt://mine" {
				return "<p>mine</p>", true
			}
			return "", false
		}})
	_ = m.RegisterNativeMod(NativeMod{ID: "boom", EnabledByDefault: true,
		OnDisplayList: func(dl *types.DisplayList, u string) error { panic("x") },
		OnUIPage:      func(route string) (string, bool) { panic("y") }})
	_ = m.RegisterNativeMod(NativeMod{ID: "noui", EnabledByDefault: true, Permissions: []string{"network"},
		OnUIPage: func(route string) (string, bool) { return "bad", true }})
	dl := &types.DisplayList{}
	if err := m.RunDisplayListHooks(dl, "https://a/x"); err != nil || dl.ContentHeight != 99 {
		t.Fatalf("%v %+v", err, dl)
	}
	dl2 := &types.DisplayList{}
	_ = m.RunDisplayListHooks(dl2, "https://b/x")
	if dl2.ContentHeight != 0 {
		t.Fatal("url filter ignored")
	}
	if find(t, m, "boom").LastError == "" {
		t.Fatal("panic not isolated/recorded")
	}
	if h, ok := m.ResolveModPage("cobalt://mine"); !ok || h != "<p>mine</p>" {
		t.Fatalf("%q %v", h, ok)
	}
	if _, ok := m.ResolveModPage("cobalt://none"); ok {
		t.Fatal("unexpected")
	}
	_ = m.SetEnabled("dl", false)
	if _, ok := m.ResolveModPage("cobalt://mine"); ok {
		t.Fatal("disabled mod served page")
	}
}

func TestOnToggleAndCore(t *testing.T) {
	m := newMgr(t, fstest.MapFS{}, config.ModsConfig{})
	var calls []bool
	_ = m.RegisterNativeMod(NativeMod{ID: "t", EnabledByDefault: true, OnToggle: func(e bool) { calls = append(calls, e) }})
	if len(calls) != 1 || !calls[0] {
		t.Fatalf("reload sync: %v", calls)
	}
	_ = m.SetEnabled("t", false)
	if len(calls) != 2 || calls[1] {
		t.Fatalf("%v", calls)
	}
	var extra []bool
	m.OnToggle("t", func(e bool) { extra = append(extra, e) })
	_ = m.SetEnabled("t", true)
	if len(extra) != 1 || !extra[0] {
		t.Fatalf("%v", extra)
	}

	if err := m.RegisterCoreModule(NativeMod{ID: "core1", Permissions: []string{"engine.net"},
		OnRequest: func(c *types.ModHookContext) error { c.Method = "C"; return nil },
		OnDOM:     func(c *types.ModHookContext) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	if !m.IsCore("core1") || m.IsCore("t") || m.IsCore("zzz") {
		t.Fatal("IsCore")
	}
	if err := m.SetEnabled("core1", false); !errors.Is(err, ErrCoreModLocked) {
		t.Fatalf("err %v", err)
	}
	if !find(t, m, "core1").Enabled {
		t.Fatal("core disabled")
	}
	mf, _ := m.ManifestOf("core1")
	if !mf.Core || mf.Permissions[len(mf.Permissions)-1] != "core" {
		t.Fatalf("%+v", mf)
	}
	c := &types.ModHookContext{URL: "u"}
	_ = m.RunRequestHooks(c)
	if c.Method != "C" {
		t.Fatal("core hook")
	}
	// core grants all capabilities even with narrow perms, and tags ModInfo.Hooks with "core"
	if h := find(t, m, "core1").Hooks; len(h) != 3 || h[0] != PermCore {
		t.Fatalf("%v", h)
	}
}

func TestCoreFromManifest(t *testing.T) {
	m := newMgr(t, modFS("k", `,"core":true,"enabled_by_default":false`, "", ""), config.ModsConfig{DisabledMods: []string{"k"}})
	if !find(t, m, "k").Enabled || !m.IsCore("k") {
		t.Fatal("core manifest must be enabled")
	}
	if !errors.Is(m.SetEnabled("k", false), ErrCoreModLocked) {
		t.Fatal("expected lock")
	}
}

type fakeNet struct {
	types.NetClient
	on    bool
	calls []bool
}

func (f *fakeNet) SetPoisoningEnabled(e bool) { f.on = e; f.calls = append(f.calls, e) }
func (f *fakeNet) IsPoisoningEnabled() bool   { return f.on }

func TestRegisterCoreDataPoisoning(t *testing.T) {
	// No disk/builtin mod: native registered.
	fn := &fakeNet{on: false}
	m := newMgr(t, fstest.MapFS{}, config.ModsConfig{})
	if err := m.RegisterCoreDataPoisoningMod(fn); err != nil {
		t.Fatal(err)
	}
	mi := find(t, m, "data-poisoning")
	if !mi.Enabled || !m.IsCore("data-poisoning") || !fn.on {
		t.Fatalf("%+v on=%v", mi, fn.on)
	}
	mf, _ := m.ManifestOf("data-poisoning")
	if !hasPerm(mf.Permissions, "engine.net") {
		t.Fatal("perms")
	}
	if m.RegisterCoreDataPoisoningMod(nil) == nil {
		t.Fatal("nil client")
	}

	// Disk/builtin mod present: not overwritten, toggle bound.
	fsys := modFS("data-poisoning", `,"enabled_by_default":true`, `function onRequest(r){ r.metadata.js="1" }`, "")
	m2 := newMgr(t, fsys, config.ModsConfig{})
	fn2 := &fakeNet{}
	if err := m2.RegisterCoreDataPoisoningMod(fn2); err != nil {
		t.Fatal(err)
	}
	if !find(t, m2, "data-poisoning").HasJS || len(fn2.calls) != 1 || !fn2.calls[0] {
		t.Fatalf("calls %v", fn2.calls)
	}
	_ = m2.SetEnabled("data-poisoning", false)
	if fn2.on {
		t.Fatal("toggle not propagated")
	}
	c := &types.ModHookContext{URL: "u", Metadata: map[string]string{}, Headers: http.Header{}}
	_ = m2.RunRequestHooks(c)
	if c.Metadata["js"] != "" {
		t.Fatal("disabled")
	}
	_ = m2.SetEnabled("data-poisoning", true)
	_ = m2.RunRequestHooks(c)
	if c.Metadata["js"] != "1" || !fn2.on {
		t.Fatal("re-enable")
	}
}
