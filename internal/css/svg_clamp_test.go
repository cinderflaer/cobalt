package css

import (
	"testing"

	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/html"
	"github.com/cinderflaer/cobalt/internal/types"
)

func TestFillAndStrokeCascadeAndInheritance(t *testing.T) {
	doc := html.ParseString(`<!doctype html><html><head><style>
		:root { --icon-col: #909093; --stroke-col: rgb(16, 185, 129); }
		.wrap { color: #e4e4e5; }
		.icon { fill: currentColor; stroke: var(--stroke-col); }
		.secondary { color: var(--icon-col); }
		.explicit { fill: #ff950b; }
		.none-fill { fill: none; stroke: currentColor; }
		.reset { fill: initial; stroke: none; }
	</style></head><body>
		<div class="wrap">
			<svg id="s1" class="icon"><path id="p1"/></svg>
			<svg id="s2" class="icon secondary"><path id="p2"/><path id="p3" class="explicit"/></svg>
			<svg id="s3" class="none-fill"><path id="p4"/></svg>
			<svg id="s4" class="icon"><path id="p5" class="reset"/></svg>
		</div>
	</body></html>`)
	sheets := []*Stylesheet{ParseStylesheet([]byte(doc.TextContent(findFirstTag(doc, dom.TagStyle))))}
	tree := ComputeStyles(doc, sheets, 1024, 900, true)

	check := func(id string) *ComputedStyle {
		n := doc.GetElementByID(id)
		if n == dom.NoNode {
			t.Fatalf("missing #%s", id)
		}
		return tree.Style(n)
	}

	// #s1 inherits color #e4e4e5 -> fill: currentColor resolves to #e4e4e5, stroke resolves var(--stroke-col).
	s1 := check("s1")
	if !s1.FillSet || s1.FillNone || s1.Fill != (types.Color{R: 0xe4, G: 0xe4, B: 0xe5, A: 255}) {
		t.Fatalf("s1 fill = set:%v none:%v col:%+v, want #e4e4e5", s1.FillSet, s1.FillNone, s1.Fill)
	}
	if !s1.StrokeSet || s1.StrokeNone || s1.Stroke != (types.Color{R: 16, G: 185, B: 129, A: 255}) {
		t.Fatalf("s1 stroke = set:%v none:%v col:%+v, want rgb(16,185,129)", s1.StrokeSet, s1.StrokeNone, s1.Stroke)
	}
	// #p1 inherits fill & stroke from #s1.
	p1 := check("p1")
	if !p1.FillSet || p1.Fill != s1.Fill || !p1.StrokeSet || p1.Stroke != s1.Stroke {
		t.Fatalf("p1 did not inherit fill/stroke: fill=%+v stroke=%+v", p1.Fill, p1.Stroke)
	}

	// #s2 overrides color via var(--icon-col) -> fill: currentColor tracks #909093.
	s2 := check("s2")
	wantSec := types.Color{R: 0x90, G: 0x90, B: 0x93, A: 255}
	if !s2.FillSet || s2.Fill != wantSec {
		t.Fatalf("s2 fill = %+v, want %+v", s2.Fill, wantSec)
	}
	if p2 := check("p2"); !p2.FillSet || p2.Fill != wantSec {
		t.Fatalf("p2 inherited fill = %+v, want %+v", p2.Fill, wantSec)
	}
	if p3 := check("p3"); !p3.FillSet || p3.Fill != (types.Color{R: 0xff, G: 0x95, B: 0x0b, A: 255}) {
		t.Fatalf("p3 explicit fill = %+v, want #ff950b", p3.Fill)
	}

	// #s3 has fill: none and stroke: currentColor.
	s3 := check("s3")
	if !s3.FillNone || s3.FillSet {
		t.Fatalf("s3 fill = set:%v none:%v, want none", s3.FillSet, s3.FillNone)
	}
	if !s3.StrokeSet || s3.Stroke != (types.Color{R: 0xe4, G: 0xe4, B: 0xe5, A: 255}) {
		t.Fatalf("s3 stroke = %+v, want #e4e4e5", s3.Stroke)
	}
	if p4 := check("p4"); !p4.FillNone || !p4.StrokeSet {
		t.Fatalf("p4 did not inherit fill:none / stroke:currentColor")
	}

	// #p5 resets fill: initial and stroke: none.
	p5 := check("p5")
	if p5.FillSet || p5.FillNone || !p5.StrokeNone || p5.StrokeSet {
		t.Fatalf("p5 reset = fill(%v,%v) stroke(%v,%v)", p5.FillSet, p5.FillNone, p5.StrokeSet, p5.StrokeNone)
	}
}

func TestLineClampAndWebkitBoxDisplay(t *testing.T) {
	doc := html.ParseString(`<!doctype html><html><head><style>
		.clamp2 { display: -webkit-box; -webkit-line-clamp: 2; overflow: hidden; }
		.clamp3 { line-clamp: 3; }
		.unclamp { -webkit-line-clamp: none; line-clamp: none; }
	</style></head><body>
		<span id="c2" class="clamp2">hello</span>
		<div id="c3" class="clamp3">world</div>
		<div id="u" class="clamp2 unclamp">reset</div>
	</body></html>`)
	sheets := []*Stylesheet{ParseStylesheet([]byte(doc.TextContent(findFirstTag(doc, dom.TagStyle))))}
	tree := ComputeStyles(doc, sheets, 1024, 900, false)

	c2 := tree.Style(doc.GetElementByID("c2"))
	if c2.Display != DisplayBlock || c2.LineClamp != 2 {
		t.Fatalf("c2 display=%v clamp=%d, want DisplayBlock, 2", c2.Display, c2.LineClamp)
	}
	c3 := tree.Style(doc.GetElementByID("c3"))
	if c3.LineClamp != 3 {
		t.Fatalf("c3 clamp=%d, want 3", c3.LineClamp)
	}
	u := tree.Style(doc.GetElementByID("u"))
	if u.LineClamp != 0 {
		t.Fatalf("u clamp=%d, want 0", u.LineClamp)
	}
}

func findFirstTag(doc *dom.Document, tag dom.TagAtom) dom.NodeID {
	for i := range doc.Nodes {
		if doc.Nodes[i].Type == dom.ElementNode && doc.Nodes[i].Tag == tag {
			return doc.Nodes[i].ID
		}
	}
	return dom.NoNode
}
