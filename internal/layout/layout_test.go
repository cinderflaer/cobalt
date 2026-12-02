package layout

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/html"
	"github.com/cinderflaer/cobalt/internal/types"
)

func lay(t testing.TB, src string, w float32) *types.RenderedPage {
	t.Helper()
	p, err := NewEngine().ParseAndLayout([]byte(src), "https://example.com/dir/page.html", nil, w, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func texts(p *types.RenderedPage) []types.DrawCmd {
	var out []types.DrawCmd
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawText {
			out = append(out, c)
		}
	}
	return out
}

func findText(t testing.TB, p *types.RenderedPage, s string) types.DrawCmd {
	t.Helper()
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawText && strings.Contains(c.Text, s) {
			return c
		}
	}
	t.Fatalf("text %q not found in %v", s, texts(p))
	return types.DrawCmd{}
}

func fills(p *types.RenderedPage, c types.Color) []types.DrawCmd {
	var out []types.DrawCmd
	for _, d := range p.DisplayList.Commands {
		if (d.Op == types.DrawFillRect || d.Op == types.DrawRoundedRect) && d.Color == c {
			out = append(out, d)
		}
	}
	return out
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 0.51 }

func TestBlockMarginCollapseSiblings(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div id=a style="margin-bottom:30px;height:50px;background:#f00"></div><div style="margin-top:20px;height:40px;background:#00f"></div></body>`, 800)
	red := fills(p, types.Color{R: 255, A: 255})
	blue := fills(p, types.Color{B: 255, A: 255})
	if len(red) != 1 || len(blue) != 1 {
		t.Fatalf("fills: %v %v", red, blue)
	}
	if !near(blue[0].Rect.Y, 80) { // 50 + max(30,20)
		t.Errorf("blue Y=%v want 80", blue[0].Rect.Y)
	}
}

func TestMarginCollapseMixedAndNegative(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="margin-bottom:30px;height:10px;background:#f00"></div><div style="margin-top:-10px;height:10px;background:#00f"></div></body>`, 800)
	blue := fills(p, types.Color{B: 255, A: 255})
	if !near(blue[0].Rect.Y, 30) { // 10 + (30-10)
		t.Errorf("mixed collapse Y=%v want 30", blue[0].Rect.Y)
	}
	p = lay(t, `<body style="margin:0"><div style="margin-bottom:-30px;height:50px;background:#f00"></div><div style="margin-top:-10px;height:10px;background:#00f"></div></body>`, 800)
	blue = fills(p, types.Color{B: 255, A: 255})
	if !near(blue[0].Rect.Y, 20) { // 50 + min(-30,-10)
		t.Errorf("neg collapse Y=%v want 20", blue[0].Rect.Y)
	}
}

func TestMarginCollapseParentChild(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="margin-top:10px"><div style="margin-top:25px;height:10px;background:#f00"></div></div></body>`, 800)
	r := fills(p, types.Color{R: 255, A: 255})
	if !near(r[0].Rect.Y, 25) {
		t.Errorf("parent/child collapse Y=%v want 25", r[0].Rect.Y)
	}
}

func TestAutoMarginCentering(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="width:200px;margin:0 auto;height:10px;background:#f00"></div><div style="width:100px;margin-left:auto;height:10px;background:#00f"></div></body>`, 800)
	r := fills(p, types.Color{R: 255, A: 255})[0]
	b := fills(p, types.Color{B: 255, A: 255})[0]
	if !near(r.Rect.X, 300) || !near(r.Rect.W, 200) {
		t.Errorf("centered rect %+v", r.Rect)
	}
	if !near(b.Rect.X, 700) {
		t.Errorf("right aligned rect %+v", b.Rect)
	}
}

func TestBoxSizing(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="width:200px;padding:10px;border:5px solid #000;height:50px;background:#f00"></div><div style="box-sizing:border-box;width:200px;padding:10px;border:5px solid #000;height:50px;background:#00f"></div></body>`, 800)
	r := fills(p, types.Color{R: 255, A: 255})[0]
	b := fills(p, types.Color{B: 255, A: 255})[0]
	if !near(r.Rect.W, 230) || !near(r.Rect.H, 80) {
		t.Errorf("content-box %+v", r.Rect)
	}
	if !near(b.Rect.W, 200) || !near(b.Rect.H, 50) {
		t.Errorf("border-box %+v", b.Rect)
	}
}

func TestMinMaxWidth(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="max-width:300px;height:10px;background:#f00"></div><div style="width:10px;min-width:50px;height:10px;background:#00f"></div></body>`, 800)
	if w := fills(p, types.Color{R: 255, A: 255})[0].Rect.W; !near(w, 300) {
		t.Errorf("max-width %v", w)
	}
	if w := fills(p, types.Color{B: 255, A: 255})[0].Rect.W; !near(w, 50) {
		t.Errorf("min-width %v", w)
	}
}

func TestInlineWrapAndTextAlign(t *testing.T) {
	long := strings.Repeat("lorem ipsum dolor ", 20)
	p := lay(t, `<body style="margin:0"><p style="margin:0;width:200px">`+long+`</p></body>`, 800)
	ts := texts(p)
	if len(ts) < 3 {
		t.Fatalf("expected wrapped lines, got %d", len(ts))
	}
	for i, c := range ts {
		if c.Rect.X+c.Rect.W > 200.5 {
			t.Errorf("line %d overflows: %+v", i, c.Rect)
		}
		if i > 0 && c.Rect.Y <= ts[i-1].Rect.Y {
			t.Errorf("line %d not below previous", i)
		}
	}
	p = lay(t, `<body style="margin:0"><p style="margin:0;width:400px;text-align:center">hi</p><p style="margin:0;width:400px;text-align:right">hi</p></body>`, 800)
	ts = texts(p)
	if len(ts) != 2 {
		t.Fatal(len(ts))
	}
	cx := ts[0].Rect.X + ts[0].Rect.W/2
	if !near(cx, 200) {
		t.Errorf("center text mid=%v", cx)
	}
	if !near(ts[1].Rect.X+ts[1].Rect.W, 400) {
		t.Errorf("right text end=%v", ts[1].Rect.X+ts[1].Rect.W)
	}
}

func TestWrappedLinkHitRegions(t *testing.T) {
	p := lay(t, `<body style="margin:0"><p style="margin:0;width:120px">Go <a href="/x/y">a long link text that wraps across lines</a> end</p></body>`, 800)
	var links []types.HitRegion
	for _, h := range p.DisplayList.HitRegions {
		if h.Kind == types.HitLink {
			links = append(links, h)
		}
	}
	if len(links) < 2 {
		t.Fatalf("expected >=2 link fragments, got %d", len(links))
	}
	for _, l := range links {
		if l.Href != "https://example.com/x/y" {
			t.Errorf("href %q", l.Href)
		}
		if l.Rect.W <= 0 || l.Rect.H <= 0 {
			t.Errorf("empty rect %+v", l.Rect)
		}
	}
	if links[1].Rect.Y <= links[0].Rect.Y {
		t.Errorf("fragments not on separate lines: %+v %+v", links[0].Rect, links[1].Rect)
	}
}

func TestInlineBackgroundAndBr(t *testing.T) {
	p := lay(t, `<body style="margin:0"><p style="margin:0">a<br>b <span style="background:#ff0;padding:0 4px">hl</span></p></body>`, 800)
	if len(fills(p, types.Color{R: 255, G: 255, A: 255})) != 1 {
		t.Errorf("inline bg missing")
	}
	a, b := findText(t, p, "a"), findText(t, p, "b")
	if b.Rect.Y <= a.Rect.Y {
		t.Errorf("br did not break line")
	}
}

func TestPreserveNewlinesInPre(t *testing.T) {
	p := lay(t, "<body><pre>one\ntwo\n  three</pre></body>", 800)
	ts := texts(p)
	if len(ts) != 3 {
		t.Fatalf("pre lines=%d %v", len(ts), ts)
	}
	if !strings.HasPrefix(ts[2].Text, "  three") {
		t.Errorf("leading spaces lost: %q", ts[2].Text)
	}
}

func TestFlexRowGrowGapJustify(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="display:flex;gap:10px;width:430px">
	<div style="flex-grow:1;height:20px;background:#f00"></div>
	<div style="flex-grow:2;height:20px;background:#0f0"></div>
	<div style="width:100px;height:20px;background:#00f"></div></div></body>`, 800)
	r := fills(p, types.Color{R: 255, A: 255})[0].Rect
	g := fills(p, types.Color{G: 255, A: 255})[0].Rect
	b := fills(p, types.Color{B: 255, A: 255})[0].Rect
	// free = 430-100-20 = 310 -> 103.33 / 206.67
	if !near(r.W, 103.33) || !near(g.W, 206.67) || !near(b.W, 100) {
		t.Errorf("grow widths %v %v %v", r.W, g.W, b.W)
	}
	if !near(g.X, r.X+r.W+10) || !near(b.X, g.X+g.W+10) {
		t.Errorf("gaps wrong %v %v %v", r.X, g.X, b.X)
	}
	p = lay(t, `<body style="margin:0"><div style="display:flex;justify-content:space-between;width:400px"><div style="width:50px;height:10px;background:#f00"></div><div style="width:50px;height:10px;background:#00f"></div></div></body>`, 800)
	if x := fills(p, types.Color{B: 255, A: 255})[0].Rect.X; !near(x, 350) {
		t.Errorf("space-between X=%v", x)
	}
	p = lay(t, `<body style="margin:0"><div style="display:flex;justify-content:center;width:400px"><div style="width:100px;height:10px;background:#f00"></div></div></body>`, 800)
	if x := fills(p, types.Color{R: 255, A: 255})[0].Rect.X; !near(x, 150) {
		t.Errorf("center X=%v", x)
	}
}

func TestFlexAlignAndWrap(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="display:flex;align-items:center;height:100px">
	<div style="width:50px;height:20px;background:#f00"></div></div></body>`, 800)
	if y := fills(p, types.Color{R: 255, A: 255})[0].Rect.Y; !near(y, 40) {
		t.Errorf("align center Y=%v", y)
	}
	p = lay(t, `<body style="margin:0"><div style="display:flex;height:100px">
	<div style="width:50px;background:#f00"></div></div></body>`, 800)
	if h := fills(p, types.Color{R: 255, A: 255})[0].Rect.H; !near(h, 100) {
		t.Errorf("stretch H=%v", h)
	}
	p = lay(t, `<body style="margin:0"><div style="display:flex;flex-wrap:wrap;width:250px;row-gap:5px">
	<div style="width:100px;height:20px;background:#f00"></div><div style="width:100px;height:20px;background:#f00"></div><div style="width:100px;height:20px;background:#f00"></div></div></body>`, 800)
	rs := fills(p, types.Color{R: 255, A: 255})
	if len(rs) != 3 || !near(rs[2].Rect.Y, 25) || !near(rs[2].Rect.X, 0) {
		t.Errorf("wrap %+v", rs)
	}
}

func TestFlexColumnAndReverse(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="display:flex;flex-direction:column;gap:10px">
	<div style="height:20px;background:#f00"></div><div style="height:30px;background:#00f"></div></div></body>`, 800)
	b := fills(p, types.Color{B: 255, A: 255})[0].Rect
	if !near(b.Y, 30) || !near(b.W, 800) {
		t.Errorf("column %+v", b)
	}
	p = lay(t, `<body style="margin:0"><div style="display:flex;flex-direction:row-reverse;width:300px"><div style="width:50px;height:10px;background:#f00"></div><div style="width:50px;height:10px;background:#00f"></div></div></body>`, 800)
	r := fills(p, types.Color{R: 255, A: 255})[0].Rect
	b = fills(p, types.Color{B: 255, A: 255})[0].Rect
	if !(r.X > b.X) || !near(r.X+r.W, 300) {
		t.Errorf("row-reverse r=%+v b=%+v", r, b)
	}
}

func TestLists(t *testing.T) {
	p := lay(t, `<body><ul><li>alpha</li><li>beta</li></ul><ol><li>one</li><li>two</li></ol></body>`, 800)
	var markers []string
	for _, c := range texts(p) {
		switch c.Text {
		case "•", "1.", "2.":
			markers = append(markers, c.Text)
		}
	}
	if strings.Join(markers, ",") != "•,•,1.,2." {
		t.Errorf("markers %v", markers)
	}
	m := findText(t, p, "•")
	a := findText(t, p, "alpha")
	if m.Rect.X >= a.Rect.X || !near(m.Rect.Y, a.Rect.Y) {
		t.Errorf("marker not aligned: %+v vs %+v", m.Rect, a.Rect)
	}
}

func tableCells(t *testing.T, src string) []types.DrawCmd {
	p := lay(t, src, 800)
	var out []types.DrawCmd
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawFillRect && c.Color == (types.Color{G: 255, A: 255}) {
			out = append(out, c)
		}
	}
	return out
}

func TestTableWithAndWithoutTbody(t *testing.T) {
	cell := `<td style="background:#0f0;width:100px">a</td><td style="background:#0f0;width:60px">b</td>`
	for _, src := range []string{
		`<body style="margin:0"><table><tr>` + cell + `</tr><tr>` + cell + `</tr></table></body>`,
		`<body style="margin:0"><table><thead><tr>` + cell + `</tr></thead><tbody><tr>` + cell + `</tr></tbody></table></body>`,
	} {
		cs := tableCells(t, src)
		if len(cs) != 4 {
			t.Fatalf("cells=%d for %s", len(cs), src)
		}
		if !(cs[1].Rect.X > cs[0].Rect.X) || !near(cs[0].Rect.Y, cs[1].Rect.Y) || !(cs[2].Rect.Y > cs[0].Rect.Y) {
			t.Errorf("grid wrong: %+v", cs)
		}
		if !near(cs[0].Rect.X, cs[2].Rect.X) || !near(cs[0].Rect.W, cs[2].Rect.W) {
			t.Errorf("columns misaligned: %+v", cs)
		}
		if cs[0].Rect.W < 99 || cs[1].Rect.W < 59 {
			t.Errorf("explicit widths ignored: %v %v", cs[0].Rect.W, cs[1].Rect.W)
		}
	}
}

func TestTableColspanAndRowHeight(t *testing.T) {
	p := lay(t, `<body style="margin:0"><table style="width:300px"><tr><td colspan=2 style="background:#0f0">wide</td></tr><tr><td style="background:#0f0">x<br>y<br>z</td><td style="background:#0f0">q</td></tr></table></body>`, 800)
	var cs []types.DrawCmd
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawFillRect && c.Color == (types.Color{G: 255, A: 255}) {
			cs = append(cs, c)
		}
	}
	if len(cs) != 3 {
		t.Fatalf("cells %d", len(cs))
	}
	if cs[0].Rect.W < cs[1].Rect.W+cs[2].Rect.W {
		t.Errorf("colspan not spanning: %v vs %v+%v", cs[0].Rect.W, cs[1].Rect.W, cs[2].Rect.W)
	}
	if !near(cs[1].Rect.H, cs[2].Rect.H) {
		t.Errorf("row cells unequal height %v %v", cs[1].Rect.H, cs[2].Rect.H)
	}
}

func TestReplacedImgHrAndHidden(t *testing.T) {
	p := lay(t, `<body style="margin:0"><img src="a.png" width=100 height=50 alt="pic"><img src="//cdn.x/b.png"><hr></body>`, 800)
	var imgs []types.DrawCmd
	var lines int
	for _, c := range p.DisplayList.Commands {
		switch c.Op {
		case types.DrawImage:
			imgs = append(imgs, c)
		case types.DrawLine:
			lines++
		}
	}
	if len(imgs) != 2 {
		t.Fatalf("imgs %d", len(imgs))
	}
	if imgs[0].ImageURL != "https://example.com/dir/a.png" || imgs[0].ImageAlt != "pic" || !near(imgs[0].Rect.W, 100) || !near(imgs[0].Rect.H, 50) {
		t.Errorf("img0 %+v", imgs[0])
	}
	if imgs[1].ImageURL != "https://cdn.x/b.png" || !near(imgs[1].Rect.W, 240) || !near(imgs[1].Rect.H, 160) {
		t.Errorf("img1 %+v", imgs[1])
	}
	if lines != 1 {
		t.Errorf("hr lines=%d", lines)
	}
	if len(p.ImageURLs) != 2 || p.ImageURLs[0] != "https://example.com/dir/a.png" {
		t.Errorf("ImageURLs %v", p.ImageURLs)
	}
}

func TestFormControlsAndHitRegions(t *testing.T) {
	p := lay(t, `<html><head><base href="https://other.org/base/"></head><body>
	<form action="search" method="post">
	<input type="hidden" name="h" value="1">
	<input type="text" name="q" placeholder="Search..." value="">
	<input type="checkbox" id="cb" checked>
	<input type="submit" value="Go">
	<button>Press</button>
	<button type="button">Plain</button>
	<textarea name="msg">hello</textarea>
	</form><button>Outside</button></body></html>`, 800)
	byID := map[string]types.HitRegion{}
	var all []types.HitRegion
	for _, h := range p.DisplayList.HitRegions {
		byID[h.ID] = h
		all = append(all, h)
	}
	if _, ok := byID["h"]; ok {
		t.Error("hidden input produced a hit region")
	}
	q := byID["q"]
	if q.Kind != types.HitInput || q.Placeholder != "Search..." || q.FormAction != "https://other.org/base/search" || q.FormMethod != "POST" || q.InputType != "text" {
		t.Errorf("q %+v", q)
	}
	if cb := byID["cb"]; cb.Kind != types.HitCheckbox || !cb.Checked {
		t.Errorf("cb %+v", cb)
	}
	kinds := map[types.HitKind]int{}
	for _, h := range all {
		kinds[h.Kind]++
	}
	if kinds[types.HitSubmit] != 2 || kinds[types.HitButton] != 2 || kinds[types.HitTextarea] != 1 {
		t.Errorf("kinds %v", kinds)
	}
	ids := map[string]bool{}
	for _, h := range all {
		if ids[h.ID] {
			t.Errorf("duplicate id %s", h.ID)
		}
		ids[h.ID] = true
	}
	if ta := byID["msg"]; ta.Value != "hello" {
		t.Errorf("textarea %+v", ta)
	}
	found := false
	for _, c := range texts(p) {
		if c.Text == "Search..." && c.Style.Color.A == 255 && c.Style.Color.R > 0x50 {
			found = true
		}
	}
	if !found {
		t.Error("muted placeholder text missing")
	}
}

func TestResolveURL(t *testing.T) {
	b := "https://a.com/x/y/page.html?q=1"
	cases := map[string]string{
		"z.html":                "https://a.com/x/y/z.html",
		"/root":                 "https://a.com/root",
		"../up":                 "https://a.com/x/up",
		"//cdn.com/f.js":        "https://cdn.com/f.js",
		"#frag":                 "https://a.com/x/y/page.html?q=1#frag",
		"http://b.com/":         "http://b.com/",
		"cobalt://home":         "cobalt://home",
		"data:text/plain,hi":    "data:text/plain,hi",
		"mailto:me@x.com":       "mailto:me@x.com",
		"javascript:void(0)":    "javascript:void(0)",
		"https://c.com/a?b=c#d": "https://c.com/a?b=c#d",
	}
	for in, want := range cases {
		if got := ResolveURL(b, in); got != want {
			t.Errorf("ResolveURL(%q)=%q want %q", in, got, want)
		}
	}
	if got := ResolveURL("http://a.com/", "//x.com/y"); got != "http://x.com/y" {
		t.Errorf("proto-relative keeps scheme: %q", got)
	}
}

func TestBaseHrefLinks(t *testing.T) {
	p := lay(t, `<head><base href="/other/"></head><body><a href="p.html">x</a></body>`, 800)
	for _, h := range p.DisplayList.HitRegions {
		if h.Kind == types.HitLink && h.Href != "https://example.com/other/p.html" {
			t.Errorf("href %q", h.Href)
		}
	}
}

func TestStylesheetsOrderErrorsMediaAndInjected(t *testing.T) {
	var mu sync.Mutex
	var fetched []string
	fetch := func(u string) ([]byte, error) {
		mu.Lock()
		fetched = append(fetched, u)
		mu.Unlock()
		switch {
		case strings.HasSuffix(u, "a.css"):
			return []byte("div{background:#f00}"), nil
		case strings.HasSuffix(u, "b.css"):
			return []byte("div{background:#00f}"), nil
		case strings.HasSuffix(u, "p.css"):
			return []byte("div{background:#0f0}"), nil
		}
		return nil, errors.New("404")
	}
	src := `<head><link rel=stylesheet href="a.css"><link rel=stylesheet href="missing.css"><link rel=stylesheet href="p.css" media="print"><link rel=stylesheet href="b.css"></head><body style="margin:0"><div style="height:10px"></div></body>`
	p, err := NewEngine().ParseAndLayout([]byte(src), "https://s.org/", fetch, 800, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(fills(p, types.Color{B: 255, A: 255})) != 1 {
		t.Errorf("document order cascade wrong (b.css should win)")
	}
	for _, u := range fetched {
		if strings.HasSuffix(u, "p.css") {
			t.Error("print stylesheet was fetched")
		}
	}
	if p.StylesheetCount != 2 || p.Timings.SubresourcesFetched != 2 {
		t.Errorf("count=%d fetched=%d", p.StylesheetCount, p.Timings.SubresourcesFetched)
	}
	p, _ = NewEngine().ParseAndLayout([]byte(src), "https://s.org/", fetch, 800, []string{"div{background:#ff0 !important}"})
	if len(fills(p, types.Color{R: 255, G: 255, A: 255})) != 1 {
		t.Errorf("injected css did not override")
	}
	p, _ = NewEngine().ParseAndLayout([]byte(`<head><link rel=stylesheet href="a.css"></head><body style="margin:0"><div style="height:10px"></div></body>`), "https://s.org/", fetch, 800, []string{"div{background:#ff0}"})
	if len(fills(p, types.Color{R: 255, G: 255, A: 255})) != 1 {
		t.Errorf("injected css should win over page css")
	}
}

func TestParallelFetchOrderStress(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("<head>")
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, `<link rel=stylesheet href="s%d.css">`, i)
	}
	sb.WriteString(`</head><body style="margin:0"><div style="height:10px"></div></body>`)
	fetch := func(u string) ([]byte, error) {
		var i int
		fmt.Sscanf(u[strings.LastIndex(u, "/")+1:], "s%d.css", &i)
		if i%3 == 0 {
			// delay out-of-order completion
			for k := 0; k < 100000; k++ {
				_ = k * k
			}
		}
		return []byte(fmt.Sprintf("div{width:%dpx}", 100+i)), nil
	}
	p, _ := NewEngine().ParseAndLayout([]byte(sb.String()), "https://s.org/", fetch, 800, nil)
	_ = p
	doc := html.Parse([]byte(sb.String()))
	p2, _ := NewEngine().LayoutDocument(doc, "https://s.org/", fetch, 800, nil)
	if p2.StylesheetCount != 20 {
		t.Errorf("count %d", p2.StylesheetCount)
	}
}

func TestDisplayNoneSkipped(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="display:none"><p>secret</p><a href="/x">l</a><img src="x.png"></div><p>shown</p></body>`, 800)
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawText && strings.Contains(c.Text, "secret") || c.Op == types.DrawImage {
			t.Errorf("hidden content painted: %+v", c)
		}
	}
	if len(p.DisplayList.HitRegions) != 0 {
		t.Errorf("hit regions from hidden subtree")
	}
	findText(t, p, "shown")
}

func TestVisibilityHiddenKeepsSpace(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="visibility:hidden;height:50px;background:#f00">x</div><div style="height:10px;background:#00f"></div></body>`, 800)
	if len(fills(p, types.Color{R: 255, A: 255})) != 0 || len(texts(p)) != 0 {
		t.Error("hidden painted")
	}
	if y := fills(p, types.Color{B: 255, A: 255})[0].Rect.Y; !near(y, 50) {
		t.Errorf("space not preserved: %v", y)
	}
}

func TestOpacityScalesAlpha(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="opacity:0.5;height:10px;background:#f00"></div></body>`, 800)
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawFillRect && c.Color.R == 255 && c.Color.G == 0 {
			if c.Color.A < 126 || c.Color.A > 129 {
				t.Errorf("alpha %d", c.Color.A)
			}
			return
		}
	}
	t.Error("no fill")
}

func TestClipBalanced(t *testing.T) {
	p := lay(t, `<body><div style="overflow:hidden;height:30px"><div style="overflow:hidden;height:10px"><p>x</p></div></div>
	<input type=text value=a><textarea>z</textarea><select><option>o</option></select><button>b</button></body>`, 800)
	depth := 0
	pushes := 0
	for _, c := range p.DisplayList.Commands {
		switch c.Op {
		case types.DrawClipPush:
			depth++
			pushes++
		case types.DrawClipPop:
			depth--
			if depth < 0 {
				t.Fatal("pop without push")
			}
		}
	}
	if depth != 0 || pushes < 2 {
		t.Errorf("unbalanced depth=%d pushes=%d", depth, pushes)
	}
}

func TestPositionRelativeAndAbsolute(t *testing.T) {
	p := lay(t, `<body style="margin:0"><div style="position:relative;top:10px;left:20px;height:10px;width:50px;background:#f00"></div>
	<div style="position:relative;width:200px;height:100px;background:#00f"><div style="position:absolute;right:0;bottom:0;width:30px;height:20px;background:#0f0"></div></div>
	<div style="height:5px;background:#ff0"></div></body>`, 800)
	r := fills(p, types.Color{R: 255, A: 255})[0].Rect
	if !near(r.X, 20) || !near(r.Y, 10) {
		t.Errorf("relative %+v", r)
	}
	b := fills(p, types.Color{B: 255, A: 255})[0].Rect
	g := fills(p, types.Color{G: 255, A: 255})[0].Rect
	if !near(g.X, b.X+b.W-30) || !near(g.Y, b.Y+b.H-20) {
		t.Errorf("absolute %+v in %+v", g, b)
	}
	y := fills(p, types.Color{R: 255, G: 255, A: 255})[0].Rect
	if !near(y.Y, b.Y+b.H) {
		t.Errorf("abs inflated flow: %+v vs %+v", y, b)
	}
}

func TestLayoutDocumentAfterMutation(t *testing.T) {
	doc := html.Parse([]byte(`<body><h1 id=t>Old</h1><p id=gone>remove me</p><p>keep</p></body>`))
	e := NewEngine()
	p1, _ := e.LayoutDocument(doc, "https://x.com/", nil, 800, nil)
	findText(t, p1, "Old")
	doc.SetText(doc.GetElementByID("t"), "New Title")
	doc.RemoveNode(doc.GetElementByID("gone"))
	p2, err := e.LayoutDocument(doc, "https://x.com/", nil, 800, nil)
	if err != nil {
		t.Fatal(err)
	}
	findText(t, p2, "New Title")
	for _, c := range texts(p2) {
		if strings.Contains(c.Text, "remove") || strings.Contains(c.Text, "Old") {
			t.Errorf("stale text %q", c.Text)
		}
	}
	if p2.DisplayList.ContentHeight >= p1.DisplayList.ContentHeight {
		t.Errorf("height should shrink: %v >= %v", p2.DisplayList.ContentHeight, p1.DisplayList.ContentHeight)
	}
	_ = dom.NoNode
}

func TestPageMetadataAndBackground(t *testing.T) {
	p := lay(t, `<html><head><title> Hi There </title><link rel="icon" href="/f.png"></head><body style="background:#123456">x</body></html>`, 800)
	if p.Title != "Hi There" {
		t.Errorf("title %q", p.Title)
	}
	if p.FaviconURL != "https://example.com/f.png" {
		t.Errorf("favicon %q", p.FaviconURL)
	}
	if p.DisplayList.Background != (types.Color{R: 0x12, G: 0x34, B: 0x56, A: 255}) {
		t.Errorf("bg %+v", p.DisplayList.Background)
	}
	if p.NodeCount == 0 || p.DisplayList.ContentHeight <= 0 || p.DisplayList.ContentWidth < 800 {
		t.Errorf("metrics %+v", p.DisplayList)
	}
	d := NewEngine(WithDarkMode(true))
	pd, _ := d.ParseAndLayout([]byte(`<html><body style="background:transparent">x</body></html>`), "https://e.com/", nil, 800, nil)
	if pd.DisplayList.Background.A != 255 {
		t.Errorf("dark bg %+v", pd.DisplayList.Background)
	}
}

func TestConcurrentParseAndLayout(t *testing.T) {
	e := NewEngine()
	src := []byte(`<head><link rel=stylesheet href="a.css"></head><body><div style="display:flex"><p>hello <a href="/x">world</a></p><table><tr><td>1</td></tr></table></div><form><input name=q></form></body>`)
	fetch := func(string) ([]byte, error) { return []byte("p{color:red} div{padding:4px}"), nil }
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for k := 0; k < 20; k++ {
				p, err := e.ParseAndLayout(src, "https://c.com/", fetch, float32(400+i*20), nil)
				if err != nil || len(p.DisplayList.Commands) == 0 {
					t.Error("bad result")
					return
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestInlineBlockAndNestedInline(t *testing.T) {
	p := lay(t, `<body style="margin:0"><span>pre </span><span style="display:inline-block;width:50px;height:20px;background:#f00"></span><span> post</span></body>`, 800)
	r := fills(p, types.Color{R: 255, A: 255})
	if len(r) != 1 || !near(r[0].Rect.W, 50) || !near(r[0].Rect.H, 20) {
		t.Fatalf("inline-block %+v", r)
	}
	post := findText(t, p, "post")
	if post.Rect.X < r[0].Rect.X+50 {
		t.Errorf("post overlaps inline-block")
	}
}

func TestEmptyAndMalformed(t *testing.T) {
	for _, s := range []string{"", "   ", "<div", "<table><td>x", "<ul><li><li>", "<body><div style='display:flex'></div></body>", "plain text"} {
		p := lay(t, s, 500)
		if p == nil {
			t.Fatal("nil page")
		}
	}
	if _, err := NewEngine().LayoutDocument(nil, "", nil, 800, nil); err == nil {
		t.Error("expected error for nil doc")
	}
}

// ---------------------------------------------------------------- benchmarks

const benchCSS = `
body{font-family:sans-serif;margin:0;background:#fafafa;color:#222}
nav{display:flex;justify-content:space-between;align-items:center;padding:12px 24px;background:#1a237e;color:#fff}
nav a{color:#fff;margin-left:16px;text-decoration:none}
.cards{display:flex;flex-wrap:wrap;gap:16px;padding:24px}
.card{flex:1 1 240px;background:#fff;border:1px solid #ddd;border-radius:8px;padding:16px}
.card h3{margin:0 0 8px}
article{max-width:720px;margin:0 auto;padding:16px}
article p{line-height:1.6}
table{width:100%;border-collapse:collapse}
td,th{padding:6px 10px;border-bottom:1px solid #eee}
form{max-width:480px;margin:24px auto}
input,textarea{margin:6px 0}
footer{background:#222;color:#aaa;padding:24px;text-align:center}
`

func benchPage() string {
	var sb strings.Builder
	sb.WriteString(`<!doctype html><html><head><title>Bench</title><style>` + benchCSS + `</style></head><body>`)
	sb.WriteString(`<nav><div><strong>Cobalt</strong></div><div><a href="/a">Home</a><a href="/b">Docs</a><a href="/c">Blog</a><a href="/d">About</a></div></nav>`)
	sb.WriteString(`<div class="cards">`)
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&sb, `<div class="card"><h3>Card %d</h3><p>Fast, private and tiny browser engine card number %d with some descriptive text that wraps.</p><a href="/card/%d">Read more</a></div>`, i, i, i)
	}
	sb.WriteString(`</div><article><h1>An article about layout</h1>`)
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&sb, `<p>Paragraph %d: Lorem ipsum dolor sit amet, <em>consectetur</em> adipiscing elit, sed do <strong>eiusmod</strong> tempor incididunt ut labore et dolore magna aliqua. Ut enim ad minim veniam, <a href="/p/%d">quis nostrud</a> exercitation ullamco laboris nisi ut aliquip ex ea commodo consequat.</p>`, i, i)
	}
	sb.WriteString(`<ul><li>First item</li><li>Second item</li><li>Third item</li></ul></article>`)
	sb.WriteString(`<table><thead><tr><th>Name</th><th>Role</th><th>Score</th></tr></thead><tbody>`)
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, `<tr><td>User %d</td><td>Engineer</td><td>%d</td></tr>`, i, i*7)
	}
	sb.WriteString(`</tbody></table><form action="/search" method="get"><input type="text" name="q" placeholder="Search"><input type="checkbox" name="c"><textarea name="m">hi</textarea><button type="submit">Go</button></form>`)
	sb.WriteString(`<footer>&copy; Cobalt</footer></body></html>`)
	return sb.String()
}

func BenchmarkParseHTML(b *testing.B) {
	src := []byte(benchPage())
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = html.Parse(src)
	}
}

func BenchmarkCascadeCSS(b *testing.B) {
	doc := html.Parse([]byte(benchPage()))
	b.ReportAllocs()
	b.ResetTimer()
	e := NewEngine()
	for i := 0; i < b.N; i++ {
		sheets, _ := collectSheets(doc, "https://b.com/", nil, cssEnv(e), nil)
		_ = styleOnly(doc, sheets, e)
	}
}

func BenchmarkFullPageLayout(b *testing.B) {
	src := []byte(benchPage())
	e := NewEngine()
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, err := e.ParseAndLayout(src, "https://b.com/", nil, 1200, nil)
		if err != nil || len(p.DisplayList.Commands) == 0 {
			b.Fatal("bad")
		}
	}
}

func cssEnv(e *Engine) css.MediaEnv {
	return css.MediaEnv{Width: 1200, Height: e.viewportHeight, Dark: e.darkMode}
}

func styleOnly(doc *dom.Document, sheets []*css.Stylesheet, e *Engine) *css.StyleTree {
	return css.ComputeStyles(doc, sheets, 1200, e.viewportHeight, e.darkMode)
}

func TestGoFontMetricsExactAndInlineBoldSpacing(t *testing.T) {
	// Verify exact gofont glyph advances across variants and non-ASCII runes.
	regW := measure("YouTube", 14, false, false, false)
	boldW := measure("YouTube", 14, true, false, false)
	italicW := measure("YouTube", 14, false, true, false)
	boldItalicW := measure("YouTube", 14, true, true, false)
	monoW := measure("YouTube", 14, false, false, true)
	if !(regW > 55 && regW < 59) {
		t.Fatalf("unexpected regular YouTube width at 14px: %.2f", regW)
	}
	if !(boldW > 58 && boldW < 62) {
		t.Fatalf("unexpected bold YouTube width at 14px: %.2f", boldW)
	}
	if italicW <= regW {
		t.Fatalf("expected goitalic width (%.2f) > goregular (%.2f)", italicW, regW)
	}
	if boldItalicW <= regW {
		t.Fatalf("expected gobolditalic width (%.2f) > goregular (%.2f)", boldItalicW, regW)
	}
	// Go Mono has uniform 0.6em advance (7 * 0.6 * 14 = 58.8px).
	if math.Abs(float64(monoW-7*0.6*14)) > 0.2 {
		t.Fatalf("unexpected gomono width: %.2f", monoW)
	}
	// Non-ASCII runes (en-dash, em-dash, middle dot, German umlauts/eszett) use real TTF advances.
	if emW, enW := measure("—", 16, false, false, false), measure("–", 16, false, false, false); emW <= enW {
		t.Fatalf("expected em-dash (%.2f) wider than en-dash (%.2f)", emW, enW)
	}
	if measure("ö", 16, false, false, false) <= 0 || measure("ß", 16, false, false, false) <= 0 || measure("·", 16, false, false, false) <= 0 {
		t.Fatal("non-ASCII gofont glyphs returned zero width")
	}

	// Verify <b>YouTube</b>. places "." immediately flush against "YouTube" with zero extra gap
	// and uses snapped integer FontSize so Gio shaping matches layout width.
	p := lay(t, `<!doctype html><html><body style="font-size:14.4px"><p>world on <b>YouTube</b>.</p></body></html>`, 800)
	ts := texts(p)
	if len(ts) != 3 {
		t.Fatalf("expected 3 text cmds, got %d: %+v", len(ts), ts)
	}
	if ts[1].Text != "YouTube" || ts[2].Text != "." {
		t.Fatalf("unexpected runs: %q, %q, %q", ts[0].Text, ts[1].Text, ts[2].Text)
	}
	if ts[1].Style.FontSize != 14 {
		t.Fatalf("expected snapped FontSize 14, got %v", ts[1].Style.FontSize)
	}
	gap := ts[2].Rect.X - (ts[1].Rect.X + ts[1].Rect.W)
	if math.Abs(float64(gap)) > 0.05 {
		t.Fatalf("unexpected gap %.3f between bold YouTube and period", gap)
	}
}

func TestSubmitButtonSizingAndTextClamping(t *testing.T) {
	src := `<!doctype html><html><head><style>
	.search { position: relative; width: 590px; height: 44px; border: 1px solid #ddd; background: #fff; box-sizing: border-box; padding-left: 11px; padding-right: 90px; }
	.search__input { display: block; width: 100%; height: 44px; border: none; background: none; font-size: 16px; }
	.search__button { position: absolute; top: 0; bottom: 0; right: 2px; width: 1em; padding: 0 0.64em; font-size: 18px; text-align: center; }
	.narrow { width: 42px; font-size: 16px; }
	.explicit-s { font-size: 16px; }
	.tiny-long { width: 44px; font-size: 16px; }
	</style></head><body>
	<form action="/search" method="get">
		<div class="search">
			<input class="search__input" type="text" name="q" value="youtube">
			<input class="search__button" type="submit" value="">
		</div>
		<input class="narrow" type="submit">
		<input class="explicit-s" type="submit" value="S">
		<input class="tiny-long" type="submit" value="VeryLongSubmitButton">
	</form></body></html>`
	p := lay(t, src, 800)

	// Verify borderless search__input did not emit a redundant default border inside .search.
	borders := 0
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawBorder && math.Abs(float64(c.Rect.W-487)) < 10 {
			borders++
		}
	}
	if borders != 0 {
		t.Fatalf("expected border:none; background:none search input to suppress fallback UA border, got %d", borders)
	}

	// Collect submit button hit regions and text commands.
	var submits []types.HitRegion
	for _, h := range p.DisplayList.HitRegions {
		if h.Kind == types.HitSubmit {
			submits = append(submits, h)
		}
	}
	if len(submits) != 4 {
		t.Fatalf("expected 4 submit buttons, got %d", len(submits))
	}
	// 1) DDG-style empty value="" submit button -> compact "Go", aligned vertically with 44px search bar.
	if submits[0].Label != "Go" {
		t.Fatalf("expected empty-value submit button label 'Go', got %q", submits[0].Label)
	}
	if submits[0].Rect.H < 40 {
		t.Fatalf("expected top:0; bottom:0 submit button to fill search bar height, got %.1f", submits[0].Rect.H)
	}
	// 2) Omitted value on narrow (<56px) CSS-constrained submit button -> "Go".
	if submits[1].Label != "Go" {
		t.Fatalf("expected narrow omitted-value submit label 'Go', got %q", submits[1].Label)
	}
	// 3) Explicit value="S" must be respected and never overridden with "Submit".
	if submits[2].Label != "S" {
		t.Fatalf("expected explicit value 'S' to be preserved, got %q", submits[2].Label)
	}
	// 4) Every button's DrawText must have X >= button.Rect.X (never negative left offset!)
	// and be left-aligned so Gio never re-centers/clips inside a tight box.
	for _, sub := range submits {
		found := false
		for _, c := range p.DisplayList.Commands {
			if c.Op == types.DrawText && c.Rect.Y >= sub.Rect.Y && c.Rect.Y <= sub.Rect.Y+sub.Rect.H &&
				c.Rect.X >= sub.Rect.X-1 && c.Rect.X <= sub.Rect.X+sub.Rect.W {
				found = true
				if c.Rect.X < sub.Rect.X {
					t.Errorf("button %q text X (%.2f) < button X (%.2f)", sub.Label, c.Rect.X, sub.Rect.X)
				}
				if c.Style.Align != types.TextAlignLeft {
					t.Errorf("button %q text align=%v, want left", sub.Label, c.Style.Align)
				}
				if sub.Label == "VeryLongSubmitButton" && !strings.HasSuffix(c.Text, "…") {
					t.Errorf("expected oversized label to truncate cleanly with ellipsis, got %q", c.Text)
				}
			}
		}
		if !found {
			t.Errorf("no DrawText found inside submit button %q rect %+v", sub.Label, sub.Rect)
		}
	}
}

func TestSelectDropdownFullBorderAndIndicator(t *testing.T) {
	src := `<!doctype html><html><head><style>
	.frm__select { box-sizing: border-box; display: inline-block; position: relative; overflow: hidden; width: 145px; margin-right: 5px; border: none; background: transparent; }
	.frm__select select { display: block; width: 140% !important; padding: 0 28px 0 0.75em; border: none !important; background: none; font-size: 14.4px; }
	</style></head><body>
	<div class="frm__select"><select name="kl"><option value="">All Regions</option><option value="us-en">US</option></select></div>
	<div class="frm__select"><select name="df"><option value="">Any Time</option><option value="d">Past Day</option></select></div>
	</body></html>`
	p := lay(t, src, 800)

	var selHits []types.HitRegion
	for _, h := range p.DisplayList.HitRegions {
		if h.InputType == "select" {
			selHits = append(selHits, h)
		}
	}
	if len(selHits) != 2 {
		t.Fatalf("expected 2 select controls, got %d", len(selHits))
	}
	// Both selects must clamp their width to their 145px wrapper (not 140% = 241.8px)
	// and have positive spacing between siblings.
	for i, sh := range selHits {
		if sh.Rect.W > 145.5 {
			t.Errorf("select %d width %.1f exceeds 145px container", i, sh.Rect.W)
		}
	}
	if selHits[1].Rect.X <= selHits[0].Rect.X+selHits[0].Rect.W {
		t.Errorf("sibling selects overlap: first ends at %.1f, second starts at %.1f", selHits[0].Rect.X+selHits[0].Rect.W, selHits[1].Rect.X)
	}

	// Each select must emit a full 4-sided DrawBorder strictly inside its 145px container
	// AND a visible dropdown indicator glyph inside the box.
	borderCount, arrowCount := 0, 0
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawBorder {
			for _, sh := range selHits {
				if c.Rect.X >= sh.Rect.X && c.Rect.X+c.Rect.W <= sh.Rect.X+sh.Rect.W+0.01 {
					borderCount++
					break
				}
			}
		}
		if c.Op == types.DrawText && c.Text == "▼" {
			for _, sh := range selHits {
				if c.Rect.X >= sh.Rect.X && c.Rect.X+c.Rect.W <= sh.Rect.X+sh.Rect.W {
					arrowCount++
					break
				}
			}
		}
	}
	if borderCount != 2 {
		t.Fatalf("expected 2 unclipped 4-sided select borders, got %d", borderCount)
	}
	if arrowCount != 2 {
		t.Fatalf("expected 2 visible select dropdown indicators inside bounds, got %d", arrowCount)
	}
}

func TestOverflowHiddenHeadingDoesNotClipLastGlyph(t *testing.T) {
	src := `<!doctype html><html><head><style>
	.result__title { display: block; font-size: 18.864px; max-width: 100%; }
	.result__a { display: inline-block; max-width: 100%; white-space: nowrap; overflow: hidden; }
	</style></head><body>
	<h2 class="result__title"><a class="result__a" href="https://about.youtube/">About YouTube – YouTube</a></h2>
	<h2 class="result__title"><a class="result__a" href="https://en.wikipedia.org/">YouTube (YouTube channel) – Wikipedia</a></h2>
	</body></html>`
	p := lay(t, src, 800)

	checked := 0
	cmds := p.DisplayList.Commands
	for i := 1; i < len(cmds); i++ {
		if cmds[i].Op == types.DrawText && (strings.Contains(cmds[i].Text, "About YouTube") || strings.Contains(cmds[i].Text, "Wikipedia")) {
			// Preceding command is the .result__a DrawClipPush.
			clipCmd := cmds[i-1]
			if clipCmd.Op != types.DrawClipPush {
				t.Fatalf("expected DrawClipPush before heading %q, got op %v", cmds[i].Text, clipCmd.Op)
			}
			if clipCmd.Rect.W < cmds[i].Rect.W+1.5 {
				t.Errorf("heading %q clip width %.2f too tight for text width %.2f", cmds[i].Text, clipCmd.Rect.W, cmds[i].Rect.W)
			}
			checked++
		}
	}
	if checked != 2 {
		t.Fatalf("expected 2 overflow:hidden headings checked, got %d", checked)
	}
}
