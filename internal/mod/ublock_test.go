package mod

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/cinderflaer/cobalt/internal/types"
)

func eng(rules ...string) *FilterEngine {
	e := NewFilterEngine()
	e.Parse(strings.Join(rules, "\n"))
	return e
}

func blocked(e *FilterEngine, url, page, typ string) bool {
	return e.MatchRequest(FilterRequest{URL: url, PageURL: page, ResourceType: typ}).Blocked
}

func TestDomainAnchor(t *testing.T) {
	e := eng("[Adblock Plus 2.0]", "! comment", "", "||doubleclick.net^")
	for u, want := range map[string]bool{
		"https://doubleclick.net/x":           true,
		"https://ads.sub.doubleclick.net/x":   true,
		"http://doubleclick.net":              true,
		"https://doubleclick.net:8080/a":      true,
		"https://notdoubleclick.net/x":        false,
		"https://doubleclick.net.evil.com/x":  false,
		"https://example.com/doubleclick.net": false,
		"HTTPS://DoubleClick.NET/X":           true,
	} {
		if got := blocked(e, u, "", ""); got != want {
			t.Errorf("%s: got %v want %v", u, got, want)
		}
	}
	if !e.HasNetworkRules() || e.HasCosmeticRules() || e.RuleCount() != 1 {
		t.Error("counts wrong")
	}
}

func TestSeparatorAndPaths(t *testing.T) {
	e := eng("||example.com/ads/*", "/pixel.gif", "|http://bad.test/a", "swf|", "/banner^")
	cases := map[string]bool{
		"https://example.com/ads/foo.js": true,
		"https://example.com/adsx/foo":   false,
		"https://x.com/img/pixel.gif?a":  true,
		"http://bad.test/a/b":            true,
		"https://bad.test/a":             false,
		"https://x.com/movie.swf":        true,
		"https://x.com/movie.swf?x":      false,
		"https://x.com/banner":           true,
		"https://x.com/banner/1":         true,
		"https://x.com/banners":          false,
	}
	for u, want := range cases {
		if got := blocked(e, u, "", ""); got != want {
			t.Errorf("%s: got %v want %v", u, got, want)
		}
	}
}

func TestExceptionsImportant(t *testing.T) {
	e := eng("||ads.com^", "@@||ads.com/ok^")
	if !blocked(e, "https://ads.com/x", "", "") {
		t.Error("should block")
	}
	m := e.MatchRequest(FilterRequest{URL: "https://ads.com/ok/1"})
	if m.Blocked || !m.Exception || m.Rule != "@@||ads.com/ok^" {
		t.Errorf("exception: %+v", m)
	}
	e = eng("||ads.com^$important", "@@||ads.com^")
	if !blocked(e, "https://ads.com/x", "", "") {
		t.Error("important must override exception")
	}
}

func TestOptions(t *testing.T) {
	e := eng("||tracker.com^$third-party", "||a.com^$1p", "/x.js$script", "/y.png$image,~third-party",
		"||d.com^$domain=a.com|~b.a.com", "||nots.com^$~script")
	if !blocked(e, "https://tracker.com/x", "https://site.com/", "") {
		t.Error("3p should block")
	}
	if blocked(e, "https://tracker.com/x", "https://www.tracker.com/", "") {
		t.Error("1p must not block 3p rule")
	}
	if blocked(e, "https://tracker.com/x", "", "") {
		t.Error("empty page must not be third-party")
	}
	if !blocked(e, "https://a.com/x", "https://a.com/", "") || blocked(e, "https://a.com/x", "https://o.com/", "") {
		t.Error("1p rule")
	}
	if !blocked(e, "https://q.com/x.js", "", "script") || blocked(e, "https://q.com/x.js", "", "image") {
		t.Error("script type")
	}
	if !blocked(e, "https://q.com/y.png", "https://q.com", "image") || blocked(e, "https://q.com/y.png", "https://o.com", "image") {
		t.Error("image+1p")
	}
	if !blocked(e, "https://d.com/", "https://x.a.com/", "") || blocked(e, "https://d.com/", "https://b.a.com/", "") ||
		blocked(e, "https://d.com/", "https://other.com/", "") || blocked(e, "https://d.com/", "", "") {
		t.Error("domain option")
	}
	if blocked(e, "https://nots.com/a", "", "script") || !blocked(e, "https://nots.com/a", "", "image") {
		t.Error("~script")
	}
	if registrable("a.b.example.co.uk") != "example.co.uk" || registrable("x.example.com") != "example.com" {
		t.Error("registrable")
	}
}

func TestCosmetic(t *testing.T) {
	e := eng("##.ad-banner", "###cookie-notice", "example.com##.sponsored", "a.com,b.com##.ad",
		"~safe.com##.promo", "#@#.nope", "##.nope", "example.com#@#.ad-banner")
	if !e.HasCosmeticRules() || e.HasNetworkRules() {
		t.Error("flags")
	}
	if got := e.CosmeticCSS("https://other.org/"); got != ".ad-banner, #cookie-notice, .promo { display: none !important; }" {
		t.Errorf("other: %q", got)
	}
	if got := e.CosmeticCSS("https://www.example.com/p"); got != "#cookie-notice, .promo, .sponsored { display: none !important; }" {
		t.Errorf("example: %q", got)
	}
	if got := e.CosmeticCSS("https://b.com/"); !strings.Contains(got, ".ad,") && !strings.Contains(got, ".ad {") {
		t.Errorf("b.com: %q", got)
	}
	if got := e.CosmeticCSS("https://safe.com/"); strings.Contains(got, ".promo") {
		t.Errorf("safe: %q", got)
	}
	if eng("! x").CosmeticCSS("https://a.com") != "" {
		t.Error("empty")
	}
}

func TestFromContext(t *testing.T) {
	h := http.Header{}
	h.Set("Referer", "https://ref.com/")
	c := &types.ModHookContext{URL: "https://a.com/x/app.mjs?v=1", Headers: h, Metadata: map[string]string{}}
	r := FilterRequestFromContext(c)
	if r.URL != c.URL || r.PageURL != "https://ref.com/" || r.ResourceType != "script" {
		t.Errorf("%+v", r)
	}
	c.Metadata["initiator"] = "https://init.com/"
	c.Metadata["resource_type"] = "xhr"
	r = FilterRequestFromContext(c)
	if r.PageURL != "https://init.com/" || r.ResourceType != "xmlhttprequest" {
		t.Errorf("%+v", r)
	}
	c.Metadata["page_url"] = "https://pg.com/"
	h.Set("Sec-Fetch-Dest", "style")
	delete(c.Metadata, "resource_type")
	r = FilterRequestFromContext(c)
	if r.PageURL != "https://pg.com/" || r.ResourceType != "stylesheet" {
		t.Errorf("%+v", r)
	}
	h.Del("Sec-Fetch-Dest")
	h.Set("Accept", "image/webp,*/*")
	if FilterRequestFromContext(c).ResourceType != "image" {
		t.Error("accept")
	}
	h.Del("Accept")
	c.URL = "https://a.com/i.PNG"
	if FilterRequestFromContext(c).ResourceType != "image" {
		t.Error("ext")
	}
	_ = FilterRequestFromContext(nil)
}

func TestFilterEngineConcurrent(t *testing.T) {
	e := eng("||ads.com^", "/pagead/", "##.x")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				if !blocked(e, "https://ads.com/a", "https://p.com", "") || e.CosmeticCSS("https://p.com") == "" {
					t.Error("bad")
				}
			}
		}()
	}
	wg.Add(1)
	go func() { defer wg.Done(); e.Parse("||more.com^") }()
	wg.Wait()
}

func benchEngine() *FilterEngine {
	var sb strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&sb, "||tracker%d.example.net^$third-party\n", i)
	}
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&sb, "/adpath%d/banner*.gif\n", i)
	}
	sb.WriteString("/pagead/\n||doubleclick.net^\n@@||doubleclick.net/ok^\n")
	e := NewFilterEngine()
	e.Parse(sb.String())
	return e
}

func BenchmarkFilterEngineMatchRequest(b *testing.B) {
	e := benchEngine()
	miss := FilterRequest{URL: "https://www.example.org/static/js/app.min.js?v=123", PageURL: "https://www.example.org/", ResourceType: "script"}
	hit := FilterRequest{URL: "https://ads.sub.doubleclick.net/pagead/x.js", PageURL: "https://www.example.org/", ResourceType: "script"}
	b.Run("miss", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if e.MatchRequest(miss).Blocked {
				b.Fatal("unexpected")
			}
		}
	})
	b.Run("hit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if !e.MatchRequest(hit).Blocked {
				b.Fatal("unexpected")
			}
		}
	})
}
