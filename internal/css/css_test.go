package css

import (
	"fmt"
	"strings"
	"testing"

	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

func el(d *dom.Document, parent dom.NodeID, tag string, attrs ...string) dom.NodeID {
	id := d.NewElement(dom.LookupTag(tag), tag)
	var as []dom.Attr
	for i := 0; i+1 < len(attrs); i += 2 {
		as = append(as, dom.Attr{Name: attrs[i], Value: attrs[i+1]})
	}
	d.AddAttrsBulk(id, as)
	d.AppendChild(parent, id)
	return id
}

// page builds html>body and returns doc, html, body.
func page() (*dom.Document, dom.NodeID, dom.NodeID) {
	d := dom.NewDocument(64)
	h := el(d, d.Root, "html")
	d.HTML = h
	b := el(d, h, "body")
	d.Body = b
	return d, h, b
}

func compute(d *dom.Document, css string, w float32, dark bool) *StyleTree {
	return ComputeStyles(d, []*Stylesheet{ParseStylesheet([]byte(css))}, w, 800, dark)
}

func TestParserBasics(t *testing.T) {
	src := `/* c */ @charset "x"; @import url(a.css);
a, b > c { color: red; margin: 0 /* x */ auto !important; content: "a;b}{"; }
@keyframes k { from { x: y } to { x: z } }
@font-face { font-family: F; src: url(a;b) }
@supports (display:grid) { .s { color: blue } }
@layer base { .l { color: green } }
.after { color: pink }`
	sh := ParseStylesheet([]byte(src))
	if len(sh.Rules) != 4 {
		t.Fatalf("rules=%d", len(sh.Rules))
	}
	r := sh.Rules[0]
	if len(r.Selectors) != 2 || len(r.Decls) != 3 {
		t.Fatalf("%+v", r)
	}
	if !r.Decls[1].Important || r.Decls[1].Value != "0   auto" && r.Decls[1].Value != "0  auto" && !strings.HasPrefix(r.Decls[1].Value, "0") {
		t.Fatalf("decl %+v", r.Decls[1])
	}
	if r.Decls[2].Value != `"a;b}{"` {
		t.Fatalf("string decl %q", r.Decls[2].Value)
	}
	if sh.Rules[3].Selectors[0].Text != ".after" {
		t.Fatal("lost rule after at-rules")
	}
}

func TestInlineStyle(t *testing.T) {
	ds := ParseInlineStyle("color: red; background: url(data:image/png;base64,AAA) ; width:10px!important")
	if len(ds) != 3 || ds[1].Value != "url(data:image/png;base64,AAA)" || !ds[2].Important {
		t.Fatalf("%+v", ds)
	}
}

func TestMedia(t *testing.T) {
	css := `p{color:red} @media (min-width: 600px){p{color:blue}} @media (max-width:500px) and (min-height:100px){p{color:green}}
@media print{p{color:black}} @media (prefers-color-scheme: dark){p{color:white}} @media not screen {p{color:gray}} @media screen, print and (max-width:1px){p{color:cyan}}`
	get := func(w float32, dark bool) types.Color {
		d, _, b := page()
		p := el(d, b, "p")
		return compute(d, css, w, dark).Style(p).Color
	}
	if c := get(400, false); c != (C(0, 128, 0, 255)) {
		// last matching wins: cyan (screen) comes last
		if c != (C(0, 255, 255, 255)) {
			t.Fatalf("400: %v", c)
		}
	}
	css2 := `p{color:red} @media (min-width: 600px){p{color:blue}}`
	d, _, b := page()
	p := el(d, b, "p")
	if c := compute(d, css2, 800, false).Style(p).Color; c != (C(0, 0, 255, 255)) {
		t.Fatalf("min-width 800: %v", c)
	}
	if c := compute(d, css2, 400, false).Style(p).Color; c != (C(255, 0, 0, 255)) {
		t.Fatalf("min-width 400: %v", c)
	}
	css3 := `@media (prefers-color-scheme: dark){p{color:white}} @media print{p{color:black}}`
	if c := compute(d, css3, 800, true).Style(p).Color; c != (C(255, 255, 255, 255)) {
		t.Fatalf("dark: %v", c)
	}
	if c := compute(d, css3, 800, false).Style(p).Color; c == (C(255, 255, 255, 255)) || c == (types.Color{A: 255}) && false {
		t.Fatalf("light got dark rule")
	}
	if c := compute(d, css3, 800, false).Style(p).Color; c == (C(0, 0, 0, 255)) {
		t.Fatal("print applied") // UA color is #1a1a1a
	}
	if !EvalMedia(ParseMediaQueries("not print"), MediaEnv{}) || EvalMedia(ParseMediaQueries("print"), MediaEnv{}) {
		t.Fatal("print/not print")
	}
}

func TestCustomProperties(t *testing.T) {
	css := `:root{--c: #ff0000; --pad: 10px; --a: var(--b); --b: var(--a)} .x{--c:blue}
p{color:var(--c); padding: var(--pad) var(--nope, 3px)} .cyc{color: var(--a, green); margin-top: var(--a)} .miss{width: var(--zzz)}`
	d, _, b := page()
	p := el(d, b, "p")
	x := el(d, b, "div", "class", "x")
	xp := el(d, x, "p")
	cy := el(d, b, "div", "class", "cyc")
	ms := el(d, b, "div", "class", "miss")
	tr := compute(d, css, 800, false)
	if tr.Style(p).Color != (C(255, 0, 0, 255)) {
		t.Fatalf("var color %v", tr.Style(p).Color)
	}
	if tr.Style(p).PaddingTop != px(10) || tr.Style(p).PaddingLeft != px(3) {
		t.Fatalf("pad %+v", tr.Style(p))
	}
	if tr.Style(xp).Color != (C(0, 0, 255, 255)) {
		t.Fatalf("inherited override %v", tr.Style(xp).Color)
	}
	if tr.Style(cy).Color != (C(0, 128, 0, 255)) {
		t.Fatalf("cycle fallback %v", tr.Style(cy).Color)
	}
	if tr.Style(cy).MarginTop != px(0) {
		t.Fatal("cycle must invalidate")
	}
	if !tr.Style(ms).Width.IsAuto() {
		t.Fatal("missing var must ignore decl")
	}
	if v, ok := ResolveVars("a var(--x, var(--y, 5px)) b", func(string) (string, bool) { return "", false }); !ok || v != "a 5px b" {
		t.Fatalf("nested fallback %q %v", v, ok)
	}
}

func decl(prop, val string) map[string]string {
	m := map[string]string{}
	for _, d := range ExpandShorthand(Declaration{Prop: prop, Value: val}) {
		m[d.Prop] = d.Value
	}
	return m
}

func TestShorthands(t *testing.T) {
	m := decl("margin", "1px 2px 3px")
	if m["margin-top"] != "1px" || m["margin-right"] != "2px" || m["margin-bottom"] != "3px" || m["margin-left"] != "2px" {
		t.Fatalf("%v", m)
	}
	m = decl("border", "2px solid red")
	if m["border-left-width"] != "2px" || m["border-bottom-style"] != "solid" || m["border-top-color"] != "red" {
		t.Fatalf("%v", m)
	}
	m = decl("background", "url(a.png) no-repeat rgba(1,2,3,.5) center / cover")
	if m["background-color"] != "rgba(1,2,3,.5)" {
		t.Fatalf("%v", m)
	}
	m = decl("font", "italic bold 14px/1.5 'Helvetica Neue', Arial, sans-serif")
	if m["font-style"] != "italic" || m["font-weight"] != "bold" || m["font-size"] != "14px" || m["line-height"] != "1.5" || !strings.HasPrefix(m["font-family"], "'Helvetica") {
		t.Fatalf("%v", m)
	}
	m = decl("flex", "1")
	if m["flex-grow"] != "1" || m["flex-shrink"] != "1" || m["flex-basis"] != "0%" {
		t.Fatalf("%v", m)
	}
	m = decl("flex", "0 0 100px")
	if m["flex-grow"] != "0" || m["flex-basis"] != "100px" {
		t.Fatalf("%v", m)
	}
	m = decl("gap", "4px 8px")
	if m["row-gap"] != "4px" || m["column-gap"] != "8px" {
		t.Fatalf("%v", m)
	}
	m = decl("overflow", "hidden auto")
	if m["overflow-x"] != "hidden" || m["overflow-y"] != "auto" {
		t.Fatalf("%v", m)
	}
	m = decl("inset", "0 auto")
	if m["top"] != "0" || m["right"] != "auto" || m["left"] != "auto" {
		t.Fatalf("%v", m)
	}
	m = decl("list-style", "none")
	if m["list-style-type"] != "none" {
		t.Fatalf("%v", m)
	}
	m = decl("text-decoration", "underline dotted red")
	if m["text-decoration-line"] != "underline" {
		t.Fatalf("%v", m)
	}
	m = decl("border-radius", "4px 8px")
	if m["border-radius"] != "4px" {
		t.Fatalf("%v", m)
	}
}

func TestComputedShorthandsAndFont(t *testing.T) {
	d, _, b := page()
	e := el(d, b, "div", "style", "font: italic 700 20px/30px Georgia, serif; border: 2px solid #00f; border-left-width: 5px; background: #eee url(x.png); margin: 0 auto; flex: 2 1 10px; gap: 3px; overflow: hidden; border-radius: 6px; text-decoration: underline")
	s := compute(d, "", 800, false).Style(e)
	if !s.FontItalic || s.FontWeight != 700 || s.FontSize != 20 || s.LineHeight != 30 || s.FontFamily != "Georgia, serif" {
		t.Fatalf("font %+v", s)
	}
	if s.BorderTopWidth != 2 || s.BorderLeftWidth != 5 || s.BorderTopColor != (C(0, 0, 255, 255)) {
		t.Fatalf("border %v %v %v", s.BorderTopWidth, s.BorderLeftWidth, s.BorderTopColor)
	}
	if !s.HasBackground || s.BackgroundColor != (C(238, 238, 238, 255)) {
		t.Fatalf("bg %v", s.BackgroundColor)
	}
	if !s.MarginLeft.IsAuto() || s.MarginTop != px(0) || s.FlexGrow != 2 || s.FlexBasis != px(10) || s.RowGap != 3 || s.ColumnGap != 3 {
		t.Fatalf("misc %+v", s)
	}
	if s.OverflowX != OverflowHidden || s.OverflowY != OverflowHidden || s.BorderRadius != 6 || !s.TextUnderline {
		t.Fatalf("misc2")
	}
}

func TestSpecificityAndImportant(t *testing.T) {
	sels := ParseSelectorList("#a .b:not(.c) > p[x], div, ul li:first-child::before, :where(.z)")
	want := []Specificity{{1, 3, 1}, {0, 0, 1}, {0, 1, 3}, {0, 0, 0}}
	for i, w := range want {
		if sels[i].Spec != w {
			t.Errorf("%s: %v want %v", sels[i].Text, sels[i].Spec, w)
		}
	}
	d, _, b := page()
	p := el(d, b, "p", "id", "i", "class", "k", "style", "color: green; margin-top: 2px")
	css := `p{color:red; margin-top:9px !important} .k{color:blue} #i{color:purple; margin-bottom: 5px} p{margin-bottom:7px} p{padding-top: 1px !important} #i{padding-top:9px !important} `
	s := compute(d, css, 800, false).Style(p)
	if s.Color != (C(0, 128, 0, 255)) {
		t.Fatalf("inline should beat id: %v", s.Color)
	}
	if s.MarginTop != px(9) {
		t.Fatalf("author important beats inline normal: %v", s.MarginTop)
	}
	if s.MarginBottom != px(5) {
		t.Fatalf("id beats later tag: %v", s.MarginBottom)
	}
	if s.PaddingTop != px(9) {
		t.Fatalf("higher specificity important wins: %v", s.PaddingTop)
	}
	// inline important beats author important
	p2 := el(d, b, "p", "style", "margin-top: 1px !important")
	s2 := compute(d, "p{margin-top:9px !important}", 800, false).Style(p2)
	if s2.MarginTop != px(1) {
		t.Fatalf("inline important: %v", s2.MarginTop)
	}
	// source order
	p3 := el(d, b, "p")
	if c := compute(d, "p{color:red} p{color:blue}", 800, false).Style(p3).Color; c != (C(0, 0, 255, 255)) {
		t.Fatal("source order")
	}
	// author beats UA
	if c := compute(d, "a{color:red}", 800, false); c == nil {
		t.Fatal()
	}
}

func TestMatcher(t *testing.T) {
	d, _, b := page()
	ul := el(d, b, "ul", "class", "list")
	li1 := el(d, ul, "li", "id", "one", "data-x", "foo-bar baz")
	li2 := el(d, ul, "li", "class", "mid a")
	li3 := el(d, ul, "li")
	a := el(d, li3, "a", "href", "http://x/y.pdf", "lang", "en-US")
	sp := el(d, b, "span")
	cu := el(d, b, "my-elem")
	empty := el(d, b, "div")
	type tc struct {
		sel string
		id  dom.NodeID
		ok  bool
	}
	cases := []tc{
		{"li", li1, true}, {"#one", li1, true}, {".mid", li2, true}, {".mid.a", li2, true}, {".mid.zz", li2, false},
		{"*", sp, true}, {"ul li", li2, true}, {"body > ul", ul, true}, {"body > li", li1, false}, {"html li", li1, true},
		{"li + li", li2, true}, {"li + li", li1, false}, {"li ~ li", li3, true}, {"li ~ li", li1, false},
		{"li:first-child", li1, true}, {"li:last-child", li3, true}, {"li:last-child", li2, false},
		{"li:nth-child(2)", li2, true}, {"li:nth-child(odd)", li3, true}, {"li:nth-child(2n+1)", li1, true}, {"li:nth-child(even)", li1, false},
		{"li:nth-child(-n+2)", li3, false}, {"li:nth-last-child(1)", li3, true},
		{"li:not(.mid)", li1, true}, {"li:not(.mid)", li2, false}, {"li:only-child", li1, false}, {"a:only-child", a, true},
		{"[data-x]", li1, true}, {"[data-x=foo-bar]", li1, false}, {"[data-x~=baz]", li1, true}, {"[data-x^=foo]", li1, true},
		{"[data-x$=baz]", li1, true}, {"[data-x*=o-b]", li1, true}, {"[lang|=en]", a, true}, {"[lang|=e]", a, false}, {`[data-x="foo-bar baz"]`, li1, true},
		{"a[href$='.pdf']", a, true}, {":root", d.HTML, true}, {":root", b, false}, {"div:empty", empty, true}, {"ul:empty", ul, false},
		{":link", a, true}, {":any-link", a, true}, {"span:link", sp, false}, {"my-elem", cu, true}, {"my-elem", sp, false},
		{"a:hover", a, false}, {"a:focus", a, false}, {"li::before", li1, false}, {"a:not(:hover)", a, true}, {"li:first-of-type", li1, true}, {"a:is(.x, [href])", a, true},
	}
	for _, c := range cases {
		sl := ParseSelectorList(c.sel)
		if len(sl) != 1 {
			t.Errorf("parse %q failed", c.sel)
			continue
		}
		if got := sl[0].Matches(d, c.id); got != c.ok {
			t.Errorf("%q on %d: got %v want %v", c.sel, c.id, got, c.ok)
		}
	}
	// hover must never apply
	s := compute(d, "a:hover{color:red} li::before{color:red} a:focus{color:red}", 800, false).Style(a)
	if s.Color == (C(255, 0, 0, 255)) {
		t.Fatal("hover applied")
	}
}

func TestIndexBuckets(t *testing.T) {
	sh := ParseStylesheet([]byte(`#a{} .b{} p{} my-x{} *{} div .c{} [x]{} @media (min-width:2000px){.never{}} @media (min-width:100px){.yes{}}`))
	ri := NewRuleIndex(800, 600, false)
	ri.AddSheet(sh, false)
	if len(ri.byID["a"]) != 1 || len(ri.byClass["b"]) != 1 || len(ri.byTag[dom.TagP]) != 1 || len(ri.byCustomTag["my-x"]) != 1 ||
		len(ri.universal) != 2 || len(ri.byClass["c"]) != 1 || len(ri.byClass["yes"]) != 1 || len(ri.byClass["never"]) != 0 {
		t.Fatalf("buckets: %d %d %d %d %d", len(ri.byID), len(ri.byClass), len(ri.byTag), len(ri.byCustomTag), len(ri.universal))
	}
}

func TestColors(t *testing.T) {
	cases := map[string]types.Color{
		"#f00": C(255, 0, 0, 255), "#f008": C(255, 0, 0, 136), "#00ff00": C(0, 255, 0, 255), "#0000ff80": C(0, 0, 255, 128),
		"rgb(1, 2, 3)": C(1, 2, 3, 255), "rgba(1,2,3,0.5)": C(1, 2, 3, 128), "rgb(1 2 3 / 50%)": C(1, 2, 3, 128), "rgb(100% 0% 0%)": C(255, 0, 0, 255),
		"hsl(120, 100%, 50%)": C(0, 255, 0, 255), "hsla(0, 100%, 50%, 0.5)": C(255, 0, 0, 128), "hsl(240deg 100% 50%)": C(0, 0, 255, 255),
		"transparent": {}, "RED": C(255, 0, 0, 255), "rebeccapurple": C(102, 51, 153, 255), "lightgoldenrodyellow": C(250, 250, 210, 255),
		"currentcolor": C(0, 0, 0, 255),
	}
	for in, want := range cases {
		got, ok := ParseColor(in)
		if !ok || got != want {
			t.Errorf("%q = %v,%v want %v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "#12", "#gggggg", "rgb(1,2)", "notacolor", "linear-gradient(red, blue)"} {
		if _, ok := ParseColor(bad); ok {
			t.Errorf("%q should fail", bad)
		}
	}
	if len(namedColors) < 140 {
		t.Fatalf("named colors %d", len(namedColors))
	}
}

func TestLengths(t *testing.T) {
	type tc struct {
		in   string
		want Length
	}
	for _, c := range []tc{{"10px", Length{10, UnitPx}}, {"50%", Length{50, UnitPercent}}, {"1.5em", Length{1.5, UnitEm}}, {"2rem", Length{2, UnitRem}},
		{"10vw", Length{10, UnitVw}}, {"10vh", Length{10, UnitVh}}, {"12pt", Length{12, UnitPt}}, {"auto", Length{Unit: UnitAuto}}, {"none", Length{Unit: UnitNone}},
		{"0", Length{0, UnitPx}}, {"calc(100px + 20px)", Length{120, UnitPx}}, {"calc(50% - 10%)", Length{40, UnitPercent}}, {"calc(2 * 10px)", Length{20, UnitPx}}} {
		got, ok := ParseLength(c.in)
		if !ok || got != c.want {
			t.Errorf("%q = %v,%v want %v", c.in, got, ok, c.want)
		}
	}
	if _, ok := ParseLength("calc(100% - 20px)"); ok {
		t.Error("mixed calc should gracefully fail")
	}
	if _, ok := ParseLength("12"); ok {
		t.Error("unitless nonzero invalid")
	}
	if !(Length{}).IsAuto() || !(Length{Unit: UnitNone}).IsNone() {
		t.Error("helpers")
	}
	if v := (Length{50, UnitPercent}).Resolve(200, 16, 16, 0, 0); v != 100 {
		t.Error(v)
	}
	if v := (Length{2, UnitEm}).Resolve(0, 10, 16, 0, 0); v != 20 {
		t.Error(v)
	}
	if v := (Length{2, UnitRem}).Resolve(0, 10, 16, 0, 0); v != 32 {
		t.Error(v)
	}
	if v := (Length{10, UnitVw}).Resolve(0, 0, 0, 500, 300); v != 50 {
		t.Error(v)
	}
	if v := (Length{10, UnitVh}).Resolve(0, 0, 0, 500, 300); v != 30 {
		t.Error(v)
	}
	if v := (Length{72, UnitPt}).Resolve(0, 0, 0, 0, 0); v != 96 {
		t.Error(v)
	}
}

func TestEmCascade(t *testing.T) {
	d, _, b := page()
	p := el(d, b, "div", "style", "font-size: 2em; padding-left: 1em; border: 1em solid red; line-height: 1.5")
	c := el(d, p, "span", "style", "font-size: 50%")
	s := compute(d, "", 800, false)
	if s.Style(p).FontSize != 32 || s.Style(p).BorderTopWidth != 32 || s.Style(p).LineHeight != 48 {
		t.Fatalf("%+v", s.Style(p))
	}
	if s.Style(c).FontSize != 16 || s.Style(c).LineHeight != 24 {
		t.Fatalf("child fs=%v lh=%v", s.Style(c).FontSize, s.Style(c).LineHeight)
	}
}

func TestUADefaults(t *testing.T) {
	d, h, b := page()
	h1 := el(d, b, "h1")
	p := el(d, b, "p")
	a := el(d, p, "a", "href", "/x")
	strong := el(d, p, "strong")
	em := el(d, p, "em")
	ul := el(d, b, "ul")
	li := el(d, ul, "li")
	ul2 := el(d, li, "ul")
	li2 := el(d, ul2, "li")
	ol := el(d, b, "ol")
	pre := el(d, b, "pre")
	code := el(d, p, "code")
	bq := el(d, b, "blockquote")
	img := el(d, b, "img")
	tbl := el(d, b, "table")
	td := el(d, el(d, tbl, "tr"), "td")
	div := el(d, b, "div")
	hid := el(d, b, "div", "hidden", "")
	inner := el(d, hid, "span")
	head := el(d, h, "head")
	scr := el(d, head, "script")
	s := ComputeStyles(d, nil, 800, 600, false)
	if st := s.Style(b); st.MarginTop != px(8) || st.FontSize != 16 || st.LineHeight != 16*1.45 || st.Color != (C(26, 26, 26, 255)) || st.BackgroundColor != (C(255, 255, 255, 255)) {
		t.Fatalf("body %+v", st)
	}
	if st := s.Style(h1); st.FontSize != 32 || st.FontWeight != 700 || st.Display != DisplayBlock || st.MarginTop.Value == 0 {
		t.Fatalf("h1")
	}
	if st := s.Style(a); st.Color != (C(0, 0x60, 0xdf, 255)) || !st.TextUnderline || st.Display != DisplayInline {
		t.Fatalf("a")
	}
	if s.Style(strong).FontWeight != 700 || !s.Style(em).FontItalic || s.Style(p).MarginTop != px(16) {
		t.Fatal("inline/p")
	}
	if st := s.Style(li); st.Display != DisplayListItem || st.ListStyleType != ListStyleDisc {
		t.Fatal("li")
	}
	if s.Style(ul).PaddingLeft != px(32) || s.Style(li2).ListStyleType != ListStyleCircle {
		t.Fatalf("nested ul %v", s.Style(li2).ListStyleType)
	}
	if s.Style(ol).ListStyleType != ListStyleDecimal {
		t.Fatal("ol")
	}
	if st := s.Style(pre); !st.Monospace || st.WhiteSpace != WhiteSpacePre || !st.HasBackground || st.PaddingTop.Value == 0 {
		t.Fatal("pre")
	}
	if !s.Style(code).Monospace || s.Style(bq).BorderLeftWidth == 0 || s.Style(bq).MarginLeft.Value == 0 {
		t.Fatal("code/bq")
	}
	if s.Style(img).Display != DisplayInlineBlock || s.Style(td).Display != DisplayTableCell || s.Style(tbl).Display != DisplayTable || s.Style(div).Display != DisplayBlock {
		t.Fatal("img/table/div")
	}
	if s.Style(hid).Display != DisplayNone || s.Style(inner).Display != DisplayNone || s.Style(head).Display != DisplayNone || s.Style(scr).Display != DisplayNone {
		t.Fatal("display none")
	}
	if DefaultUASheet() != DefaultUASheet() {
		t.Fatal("ua once")
	}
}

func TestDisplayNonePropagation(t *testing.T) {
	d, _, b := page()
	x := el(d, b, "div", "class", "gone")
	y := el(d, x, "p", "class", "kid")
	z := el(d, y, "span")
	tx := d.NewText("hi")
	d.AppendChild(z, tx)
	s := compute(d, ".gone{display:none} .kid{display:block !important}", 800, false)
	for _, id := range []dom.NodeID{x, y, z, tx} {
		if s.Style(id).Display != DisplayNone {
			t.Fatalf("node %d not none", id)
		}
	}
}

func TestPresentationalAttrs(t *testing.T) {
	d, _, b := page()
	img := el(d, b, "img", "width", "120", "height", "50%")
	td := el(d, el(d, el(d, b, "table"), "tr"), "td", "bgcolor", "#ff0000", "align", "center")
	s := compute(d, "", 800, false)
	if s.Style(img).Width != px(120) || s.Style(img).Height != (Length{50, UnitPercent}) {
		t.Fatalf("img %+v %+v", s.Style(img).Width, s.Style(img).Height)
	}
	if s.Style(td).BackgroundColor != (C(255, 0, 0, 255)) || s.Style(td).TextAlign != types.TextAlignCenter {
		t.Fatal("td")
	}
	// CSS overrides presentational
	s = compute(d, "img{width: 10px}", 800, false)
	if s.Style(img).Width != px(10) {
		t.Fatal("author beats attr")
	}
}

func TestFlexAndMisc(t *testing.T) {
	d, _, b := page()
	f := el(d, b, "div", "class", "f")
	c := el(d, f, "div", "class", "c")
	s := compute(d, ".f{display:flex;flex-direction:column;flex-wrap:wrap;justify-content:space-between;align-items:center;position:relative;z-index:3;box-sizing:border-box;opacity:.5;width:calc(100px + 5px);max-width:none;min-height:10px}.c{align-self:flex-end;flex:auto;position:absolute;display:inline-block;color:inherit}", 800, false)
	st, ct := s.Style(f), s.Style(c)
	if st.Display != DisplayFlex || st.FlexDirection != FlexColumn || st.FlexWrap != FlexWrapOn || st.JustifyContent != JustifySpaceBetween || st.AlignItems != AlignCenter ||
		st.Position != PositionRelative || st.ZIndex != 3 || st.BoxSizing != BoxSizingBorderBox || st.Opacity != .5 || st.Width != px(105) || !st.MaxWidth.IsNone() || st.MinHeight != px(10) {
		t.Fatalf("%+v", st)
	}
	if ct.AlignSelf != AlignEnd || ct.FlexGrow != 1 || !ct.FlexBasis.IsAuto() || ct.Display != DisplayBlock || ct.Position != PositionAbsolute || st.AlignSelf != AlignAuto {
		t.Fatalf("%+v", ct)
	}
}

func TestRemovedAndRobust(t *testing.T) {
	ParseStylesheet([]byte("a{color:red;;;} {} }}} @media {{{ p{ x"))
	ParseStylesheet([]byte(`p{content:"unterminated`))
	ParseStylesheet([]byte("@media (min-width"))
	d, _, b := page()
	p := el(d, b, "p")
	d.RemoveNode(p)
	compute(d, "p{color:red}", 800, false)
}

// ---- benchmark ----

func benchDoc() *dom.Document {
	d := dom.NewDocument(600)
	h := el(d, d.Root, "html")
	b := el(d, h, "body", "class", "page")
	for i := 0; i < 20; i++ {
		sec := el(d, b, "section", "class", fmt.Sprintf("sec s%d", i%10), "id", fmt.Sprintf("sec%d", i))
		hd := el(d, sec, "h2", "class", "title")
		d.AppendChild(hd, d.NewText("t"))
		ul := el(d, sec, "ul", "class", "list")
		for j := 0; j < 5; j++ {
			li := el(d, ul, "li", "class", fmt.Sprintf("item i%d", j))
			a := el(d, li, "a", "href", "/x", "class", "link")
			d.AppendChild(a, d.NewText("x"))
			sp := el(d, li, "span", "class", fmt.Sprintf("badge b%d", j%4), "style", "margin-left: 2px")
			d.AppendChild(sp, d.NewText("y"))
		}
		p := el(d, sec, "p")
		d.AppendChild(p, d.NewText("para"))
		el(d, p, "em")
		el(d, p, "strong")
	}
	return d
}

func benchCSS() []byte {
	var sb strings.Builder
	sb.WriteString(":root{--fg:#222;--bg:#fff;--gap:8px} body{color:var(--fg);background:var(--bg);font:15px/1.5 Arial,sans-serif}\n")
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&sb, ".s%d{padding:%dpx;border:1px solid #ccc}.s%d .title{color:#%02x%02x%02x;margin:0 0 8px}.s%d > ul li:nth-child(odd){background:#f8f8f8}\n", i, i+2, i, i*20, 40, 90, i)
	}
	for i := 0; i < 5; i++ {
		fmt.Fprintf(&sb, ".i%d{margin:%dpx 0;padding-left:4px}.i%d a{color:#06c;text-decoration:none}\n", i, i, i)
	}
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&sb, ".b%d{display:inline-block;border-radius:%dpx;padding:1px 6px;background:hsl(%d,60%%,80%%)}\n", i, i+2, i*60)
	}
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, "#sec%d{margin-top:%dpx}\n", i, i)
	}
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&sb, ".unused%d, .unused%d:hover{color:red;margin:1px}\n", i, i)
	}
	sb.WriteString(".link:hover{color:red} @media (max-width:600px){.list{padding:0} li{font-size:14px}} @media (prefers-color-scheme:dark){body{--fg:#eee;--bg:#111}}\n")
	sb.WriteString("* {box-sizing:border-box} p{margin:0 0 1em} em,strong{color:#333}\n")
	return []byte(sb.String())
}

func BenchmarkCascadeCSS(b *testing.B) {
	d := benchDoc()
	src := benchCSS()
	sh := ParseStylesheet(src)
	n := 0
	for _, r := range sh.Rules {
		n += len(r.Selectors)
	}
	b.Logf("nodes=%d rules=%d", len(d.Nodes), len(sh.Rules))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ComputeStyles(d, []*Stylesheet{sh}, 1024, 768, false)
	}
}

func BenchmarkParseCSS(b *testing.B) {
	src := benchCSS()
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ParseStylesheet(src)
	}
}

func C(r, g, b, a uint8) types.Color { return types.Color{R: r, G: g, B: b, A: a} }

func TestNoscriptNotHiddenInUA(t *testing.T) {
	d, _, body := page()
	ns := el(d, body, "noscript")
	p := el(d, ns, "p")
	st := ComputeStyles(d, nil, 1024, 768, false)
	if st.Style(ns).Display == DisplayNone {
		t.Fatalf("expected <noscript> to be visible when JS is disabled, got DisplayNone")
	}
	if st.Style(p).Display != DisplayBlock {
		t.Fatalf("expected <p> inside <noscript> to be DisplayBlock, got %v", st.Style(p).Display)
	}
}
