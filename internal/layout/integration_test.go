package layout_test

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/html"
	"github.com/cinderflaer/cobalt/internal/layout"
	"github.com/cinderflaer/cobalt/internal/types"
)

const base = "https://example.com/dir/page.html"

func fin(f float32) bool { return !math.IsNaN(float64(f)) && !math.IsInf(float64(f), 0) }

func checkDL(t *testing.T, p *types.RenderedPage) {
	t.Helper()
	depth := 0
	for i, c := range p.DisplayList.Commands {
		if !fin(c.Rect.X) || !fin(c.Rect.Y) || !fin(c.Rect.W) || !fin(c.Rect.H) || !fin(c.Radius) || !fin(c.BorderWidth) {
			t.Fatalf("cmd %d non-finite: %+v", i, c.Rect)
		}
		switch c.Op {
		case types.DrawClipPush:
			depth++
		case types.DrawClipPop:
			depth--
			if depth < 0 {
				t.Fatalf("clip pop underflow at %d", i)
			}
		}
	}
	if depth != 0 {
		t.Fatalf("unbalanced clip: %d", depth)
	}
	for _, h := range p.DisplayList.HitRegions {
		r := h.Rect
		if !fin(r.X) || !fin(r.Y) || !fin(r.W) || !fin(r.H) {
			t.Fatalf("hit non-finite %+v", h)
		}
	}
	if !fin(p.DisplayList.ContentWidth) || !fin(p.DisplayList.ContentHeight) {
		t.Fatal("content size non-finite")
	}
}

func run(t *testing.T, src string, w float32, dark bool, f types.CSSFetcher, inj []string) *types.RenderedPage {
	t.Helper()
	p, err := layout.NewEngine(layout.WithDarkMode(dark)).ParseAndLayout([]byte(src), base, f, w, inj)
	if err != nil {
		t.Fatal(err)
	}
	checkDL(t, p)
	return p
}

func allText(p *types.RenderedPage) string {
	var sb strings.Builder
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawText {
			sb.WriteString(c.Text)
			sb.WriteByte(' ')
		}
	}
	return sb.String()
}

func TestNoXNetHTMLImport(t *testing.T) {
	for _, d := range []string{"dom", "html", "css", "layout"} {
		filepath.Walk(filepath.Join("..", d), func(path string, fi os.FileInfo, err error) error {
			if err == nil && strings.HasSuffix(path, ".go") {
				b, _ := os.ReadFile(path)
				if strings.Contains(string(b), "golang.org/x/net/html") && !strings.HasSuffix(path, "integration_test.go") {
					t.Errorf("%s imports golang.org/x/net/html", path)
				}
			}
			return nil
		})
	}
}

const hn = `<html><head><title>HN</title></head><body><center>
<table id="hnmain" width="85%" cellpadding="0" cellspacing="0"><tr><td bgcolor="#ff6600">
<table width="100%"><tr><td><a href="https://news.ycombinator.com"><b>Hacker News</b></a></td>
<td><a href="newest">new</a> | <a href="/front">past</a></td></tr></table></td></tr>
<tr><td><table>
<tr><td align="right">1.</td><td><a href="vote?id=1"><div class="votearrow">^</div></a></td><td><a href="https://example.org/a">Story one</a></td></tr>
<tr><td colspan="2"></td><td>100 points by bob | <a href="item?id=1">20 comments</a></td></tr>
</table></td></tr>
<tr><td><form method="get" action="//hn.algolia.com/"><input type="text" name="q" placeholder="search"><input type="submit" value="Search"></form></td></tr>
</table></center></body></html>`

func TestHackerNewsTable(t *testing.T) {
	p := run(t, hn, 1024, false, nil, nil)
	if len(p.DisplayList.Commands) == 0 {
		t.Fatal("empty display list")
	}
	links, input, submit := 0, 0, 0
	for _, h := range p.DisplayList.HitRegions {
		switch h.Kind {
		case types.HitLink:
			links++
			if !strings.HasPrefix(h.Href, "https://") {
				t.Errorf("unresolved href %q", h.Href)
			}
			if h.Rect.W <= 0 || h.Rect.H <= 0 {
				t.Errorf("link non-positive bounds %+v", h.Rect)
			}
		case types.HitInput:
			input++
			if !strings.HasPrefix(h.FormAction, "https://hn.algolia.com") || !strings.EqualFold(h.FormMethod, "get") {
				t.Errorf("input form %q %q", h.FormAction, h.FormMethod)
			}
		case types.HitSubmit:
			submit++
			if !strings.HasPrefix(h.FormAction, "https://hn.algolia.com") || !strings.EqualFold(h.FormMethod, "get") {
				t.Errorf("submit form %q %q", h.FormAction, h.FormMethod)
			}
		}
	}
	if links < 5 || input != 1 || submit != 1 {
		t.Errorf("links=%d input=%d submit=%d", links, input, submit)
	}
	if !strings.Contains(allText(p), "Story one") {
		t.Error("missing story text")
	}
}

const modern = `<html><head><title>m</title><style>
:root{--accent:#ff0000;--bg:#ffffff;--fg:#111111}
@media (prefers-color-scheme: dark){:root{--bg:#000000;--fg:#eeeeee}}
@media (max-width:600px){.grid{flex-direction:column}}
body{margin:0;background:var(--bg);color:var(--fg)}
.container{max-width:800px;margin:0 auto;padding:8px}
.grid{display:flex;flex-wrap:wrap;gap:10px}
.card{flex:1 1 200px;overflow:hidden;border-radius:8px;border:1px solid var(--accent);background:var(--missing,#123456)}
.ad-banner{padding:20px;background:red}
</style></head><body><div class="container"><div class="ad-banner">BUY NOW</div>
<div class="grid"><div class="card"><h2>One</h2><p>Some card text that goes on and on for a while.</p></div>
<div class="card"><h2>Two</h2><p>More card text.</p></div><div class="card"><h2>Three</h2></div></div></div></body></html>`

func TestModernResponsive(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, w := range []float32{375, 1280} {
			p := run(t, modern, w, dark, nil, nil)
			if p.NodeCount <= 0 || p.Timings.TotalMs < 0 || len(p.DisplayList.Commands) == 0 {
				t.Fatalf("bad page dark=%v w=%v", dark, w)
			}
			if !strings.Contains(allText(p), "BUY NOW") {
				t.Error("ad should show without injection")
			}
		}
	}
	l := run(t, modern, 1280, false, nil, nil)
	d := run(t, modern, 1280, true, nil, nil)
	if l.DisplayList.Background == d.DisplayList.Background && fmt.Sprint(l.DisplayList.Commands[0]) == fmt.Sprint(d.DisplayList.Commands[0]) {
		t.Error("dark and light look identical")
	}
	n := run(t, modern, 375, false, nil, nil)
	if n.DisplayList.ContentHeight <= l.DisplayList.ContentHeight {
		t.Logf("narrow height %v wide %v", n.DisplayList.ContentHeight, l.DisplayList.ContentHeight)
	}
	h := run(t, modern, 1280, false, nil, []string{".ad-banner{display:none !important}"})
	if strings.Contains(allText(h), "BUY NOW") {
		t.Error("ad-banner text still drawn")
	}
	if len(h.DisplayList.Commands) >= len(l.DisplayList.Commands) {
		t.Error("hiding ad did not reduce cmds")
	}
}

func TestMutationPipeline(t *testing.T) {
	doc := html.Parse([]byte(`<html><body><h1 id="t">Old</h1><div class="ad">AD TEXT</div><p class="x">plain</p></body></html>`))
	if id := doc.QuerySelector(doc.Root, ".ad"); doc.Valid(id) {
		doc.RemoveNode(id)
	} else {
		t.Fatal("no .ad")
	}
	h := doc.QuerySelector(doc.Root, "#t")
	doc.SetText(h, "Brand New")
	x := doc.QuerySelector(doc.Root, "p.x")
	doc.SetAttribute(x, "style", "color:#ff0000;font-size:30px")
	p, err := layout.NewEngine().LayoutDocument(doc, base, nil, 800, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkDL(t, p)
	s := allText(p)
	if !strings.Contains(s, "Brand New") || strings.Contains(s, "Old") || strings.Contains(s, "AD TEXT") {
		t.Errorf("text: %q", s)
	}
	for _, c := range p.DisplayList.Commands {
		if c.Op == types.DrawText && strings.Contains(c.Text, "plain") {
			if c.Style.FontSize != 30 || c.Style.Color.R != 255 {
				t.Errorf("style not applied: %+v", c.Style)
			}
			return
		}
	}
	t.Error("plain text missing")
}

func withTimeout(t *testing.T, name string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: hang", name)
	}
}

func TestAdversarial(t *testing.T) {
	nested := strings.Repeat("<div>", 400) + "deep" + strings.Repeat("</div>", 400)
	cases := map[string]struct {
		src string
		w   float32
		f   types.CSSFetcher
	}{
		"cyclic":    {`<style>div{--a:var(--b);--b:var(--a);color:var(--a)}</style><div>cyc</div>`, 500, nil},
		"nested":    {nested, 500, nil},
		"unclosed":  {`<div><p>a<span>b<table><tr><td>c<b><i>d`, 500, nil},
		"badcss":    {`<style>div { color: "unterminated</style><div>x</div>`, 500, nil},
		"braces":    {`<style>{{{}}}</style><div>x</div>`, 500, nil},
		"zero":      {`<p>hello world</p>`, 0, nil},
		"tiny":      {`<p>hello world</p><table><tr><td>a<td>b</table>`, 10, nil},
		"bigtoken":  {`<p>` + strings.Repeat("x", 500) + `</p>`, 100, nil},
		"nilfetch":  {`<link rel=stylesheet href=a.css><p>x</p>`, 300, nil},
		"failfetch": {`<link rel=stylesheet href=a.css><p>x</p>`, 300, func(string) ([]byte, error) { return nil, errors.New("boom") }},
		"allnone":   {`<style>*{display:none}</style><p>x</p>`, 300, nil},
		"empty":     {``, 300, nil},
	}
	for name, c := range cases {
		c := c
		t.Run(name, func(t *testing.T) {
			withTimeout(t, name, func() {
				p, err := layout.NewEngine().ParseAndLayout([]byte(c.src), base, c.f, c.w, nil)
				if err != nil {
					t.Error(err)
					return
				}
				checkDL(t, p)
				if name == "allnone" {
					for _, cmd := range p.DisplayList.Commands {
						if cmd.Op == types.DrawText {
							t.Error("text drawn in all-none page")
						}
					}
				}
			})
		})
	}
}

func TestConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e := layout.NewEngine(layout.WithDarkMode(i%2 == 0))
			for j := 0; j < 20; j++ {
				src := hn
				if j%2 == 0 {
					src = modern
				}
				p, err := e.ParseAndLayout([]byte(src), base, nil, float32(300+i*150), nil)
				if err != nil || len(p.DisplayList.Commands) == 0 {
					t.Errorf("g%d: %v", i, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}
