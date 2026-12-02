package html

import (
	"strings"
	"testing"

	"github.com/cinderflaer/cobalt/internal/dom"
)

func byTag(d *dom.Document, t dom.TagAtom) []dom.NodeID { return d.GetElementsByTag(t) }

func parentTag(d *dom.Document, id dom.NodeID) dom.TagAtom { return d.Nodes[d.Nodes[id].Parent].Tag }

func TestFullDocument(t *testing.T) {
	d := ParseString(`<!DOCTYPE html><html lang="en"><head><meta charset=utf-8><title> Hi &amp; bye </title>
<base href="https://x.test/"><link rel="shortcut icon" href="/f.ico"></head><body class="a b"><h1 id=top>Hello</h1></body></html>`)
	if d.Title != "Hi & bye" || d.BaseHref != "https://x.test/" || d.FaviconURL != "/f.ico" {
		t.Fatalf("meta: %q %q %q", d.Title, d.BaseHref, d.FaviconURL)
	}
	if d.HTML == dom.NoNode || d.Head == dom.NoNode || d.Body == dom.NoNode {
		t.Fatal("missing roots")
	}
	if d.GetElementByID("top") == dom.NoNode || !d.HasClass(d.Body, "b") {
		t.Fatal("attrs")
	}
	if d.Nodes[d.Nodes[d.Root].FirstChild].Type != dom.DoctypeNode {
		t.Fatal("doctype")
	}
}

func TestFragmentSynthesis(t *testing.T) {
	for _, in := range []string{"", "hello", "<p>x", "<div>a</div>", "\x00\x00", "<"} {
		d := ParseString(in)
		if d.HTML == dom.NoNode || d.Head == dom.NoNode || d.Body == dom.NoNode {
			t.Fatalf("%q: roots", in)
		}
	}
	d := ParseString("hello <b>w")
	if d.TextContent(d.Body) != "hello w" {
		t.Fatal(d.TextContent(d.Body))
	}
}

func TestImplicitClosing(t *testing.T) {
	d := ParseString("<p>a<p>b<div>c</div><ul><li>1<li>2<ul><li>n</ul><li>3</ul>")
	if n := len(byTag(d, dom.TagP)); n != 2 {
		t.Fatalf("p=%d", n)
	}
	for _, p := range byTag(d, dom.TagP) {
		if parentTag(d, p) != dom.TagBody {
			t.Fatal("p nested")
		}
	}
	lis := byTag(d, dom.TagLi)
	if len(lis) != 4 {
		t.Fatalf("li=%d", len(lis))
	}
	if parentTag(d, lis[1]) != dom.TagUl || parentTag(d, lis[0]) != dom.TagUl {
		t.Fatal("li nesting")
	}
	d = ParseString("<dl><dt>a<dd>b<dt>c</dl><select><option>1<option>2</select>")
	if len(byTag(d, dom.TagDt)) != 2 || parentTag(d, byTag(d, dom.TagDd)[0]) != dom.TagDl {
		t.Fatal("dl")
	}
	if parentTag(d, byTag(d, dom.TagOption)[1]) != dom.TagSelect {
		t.Fatal("option")
	}
}

func TestTable(t *testing.T) {
	d := ParseString("<table><thead><tr><th>h<th>i<tbody><tr><td>1<td>2<tr><td>3</table><p>after")
	if len(byTag(d, dom.TagTd)) != 3 || len(byTag(d, dom.TagTr)) != 3 {
		t.Fatal("counts")
	}
	for _, td := range byTag(d, dom.TagTd) {
		if parentTag(d, td) != dom.TagTr {
			t.Fatal("td parent")
		}
	}
	for _, tr := range byTag(d, dom.TagTr) {
		if p := parentTag(d, tr); p != dom.TagTbody && p != dom.TagThead && p != dom.TagTable {
			t.Fatal("tr parent")
		}
	}
	if parentTag(d, byTag(d, dom.TagP)[0]) != dom.TagBody {
		t.Fatal("p after table")
	}
	// td p boundary
	d = ParseString("<div><table><tr><td><p>x</div>y</table>")
	if len(byTag(d, dom.TagTd)) != 1 {
		t.Fatal("td")
	}
}

func TestStrayClosers(t *testing.T) {
	d := ParseString("<div><span>a</b></span></i>b</div>c</p></br>")
	if d.TextContent(d.Body) != "abc" {
		t.Fatal(d.TextContent(d.Body))
	}
	d = ParseString("<div><b><i>x</div>y")
	if parentTag(d, d.Nodes[d.Body].LastChild) == dom.TagDiv || d.Nodes[d.Nodes[d.Body].LastChild].Data != "y" {
		t.Fatal("unwind")
	}
}

func TestRawText(t *testing.T) {
	d := ParseString(`<script>if (a < b) { x = "<div>"; }</script><style>p>a{color:red}</style><p>x`)
	sc := byTag(d, dom.TagScript)[0]
	if d.TextContent(sc) != `if (a < b) { x = "<div>"; }` || len(byTag(d, dom.TagDiv)) != 0 {
		t.Fatal(d.TextContent(sc))
	}
	if d.TextContent(byTag(d, dom.TagStyle)[0]) != "p>a{color:red}" || len(byTag(d, dom.TagP)) != 1 {
		t.Fatal("style")
	}
	d = ParseString(`<textarea><b>&lt;x&gt;</b></TEXTAREA ><script>&amp;</SCRIPT>`)
	if d.TextContent(byTag(d, dom.TagTextarea)[0]) != "<b><x></b>" || d.TextContent(byTag(d, dom.TagScript)[0]) != "&amp;" {
		t.Fatal("rcdata")
	}
	d = ParseString("<script>unterminated <b>")
	if d.TextContent(byTag(d, dom.TagScript)[0]) != "unterminated <b>" {
		t.Fatal("unterminated")
	}
}

func TestEntities(t *testing.T) {
	cases := map[string]string{
		"&amp;&lt;&gt;&quot;&apos;&nbsp;":                                    "&<>\"'\u00a0",
		"&mdash;&ndash;&copy;&reg;&trade;&hellip;":                           "—–©®™…",
		"&laquo;&raquo;&lsquo;&rsquo;&ldquo;&rdquo;":                         "«»‘’“”",
		"&bull;&middot;&times;&divide;&euro;&pound;&yen;&cent;&deg;&plusmn;": "•·×÷€£¥¢°±",
		"&larr;&rarr;&uarr;&darr;":                                           "←→↑↓",
		"&#65;&#x42;&#X1F600;&#128;":                                         "AB😀€",
		"a & b &unknown; &amp":                                               "a & b &unknown; &",
		"&#0;&#xD800;&#99999999;":                                            "\uFFFD\uFFFD\uFFFD",
		"&copy2 &":                                                           "©2 &",
	}
	for in, want := range cases {
		d := ParseString("<p>" + in)
		if got := d.TextContent(byTag(d, dom.TagP)[0]); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	d := ParseString(`<a href="/x?a=1&amp;b=2&copy=3" title='&quot;q&quot;'>`)
	a := byTag(d, dom.TagA)[0]
	if d.Attr(a, "href") != "/x?a=1&b=2&copy=3" || d.Attr(a, "title") != `"q"` {
		t.Fatal(d.Attr(a, "href"), d.Attr(a, "title"))
	}
}

func TestCommentsAndOdd(t *testing.T) {
	d := ParseString("<!-- a --><p>x<!--b--><!-- unclosed")
	var cs []string
	d.Walk(d.Root, func(id dom.NodeID) bool {
		if d.Nodes[id].Type == dom.CommentNode {
			cs = append(cs, d.Nodes[id].Data)
		}
		return true
	})
	if strings.Join(cs, "|") != " a |b| unclosed" {
		t.Fatalf("%q", cs)
	}
	d = ParseString(`<?xml version="1.0"?><![CDATA[x > y]]><p>ok</p><!-->z`)
	if d.TextContent(byTag(d, dom.TagP)[0]) != "ok" {
		t.Fatal("xml")
	}
}

func TestVoidAndAttrs(t *testing.T) {
	d := ParseString(`<p>a<br>b<img src=x.png alt='A B' hidden DATA-X="1" class=c1 class=c2><input disabled/>c<my-el/>d</p>`)
	p := byTag(d, dom.TagP)[0]
	if d.TextContent(p) != "abcd" {
		t.Fatal(d.TextContent(p))
	}
	img := byTag(d, dom.TagImg)[0]
	if d.Attr(img, "src") != "x.png" || d.Attr(img, "alt") != "A B" || !d.HasAttribute(img, "hidden") ||
		d.Attr(img, "data-x") != "1" || d.Attr(img, "class") != "c1" {
		t.Fatalf("%+v", d.Nodes[img].Attrs)
	}
	if d.Nodes[img].FirstChild != dom.NoNode || d.Nodes[byTag(d, dom.TagInput)[0]].FirstChild != dom.NoNode {
		t.Fatal("void children")
	}
	if got := ExtractImageURLs(ParseString(`<img src=a><img src=b><img src=a>`)); len(got) != 2 {
		t.Fatal(got)
	}
}

func TestExtractStyleSources(t *testing.T) {
	d := ParseString(`<head><link rel=stylesheet href=a.css><style>b{}</style><link rel="icon" href=i.ico>
<link rel="Stylesheet" href=c.css media=print></head><body><style media=screen>d{}</style>`)
	got := ExtractStyleSources(d)
	want := []StyleSource{{Href: "a.css"}, {Inline: "b{}"}, {Href: "c.css", Media: "print"}, {Inline: "d{}", Media: "screen"}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%d: %+v", i, got[i])
		}
	}
}

func TestAdversarial(t *testing.T) {
	inputs := []string{
		"<div", "<div class", "<div class=", `<div class="x`, "</", "</div", "<!", "<!--", "<!DOCTYPE", "<a href='x",
		"<script", "<script>", "<title>", "&", "&#", "&#x", "<<<>>>", "<p/ / >", "<=>", "</ >", "<\x00>", "a\x00b<\x00div>",
		strings.Repeat("<div>", 500) + "x" + strings.Repeat("</div>", 500),
		strings.Repeat("<table><tr><td>", 200), strings.Repeat("&amp", 1000), strings.Repeat("<", 1000),
	}
	for _, in := range inputs {
		d := Parse([]byte(in))
		if d.Body == dom.NoNode {
			t.Fatalf("%q", in)
		}
	}
	d := ParseString(strings.Repeat("<div>", 500) + "x")
	depth := 0
	for id := d.Body; d.Nodes[id].LastChild != dom.NoNode; id = d.Nodes[id].LastChild {
		depth++
	}
	if depth != 501 {
		t.Fatalf("depth %d", depth)
	}
}

func FuzzParse(f *testing.F) {
	f.Add("<p>a<!--b--><script>x</script>&amp;")
	f.Fuzz(func(t *testing.T, s string) {
		d := ParseString(s)
		if d.Body == dom.NoNode {
			t.Fatal("no body")
		}
	})
}

func realisticDoc() string {
	var sb strings.Builder
	sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Bench</title><link rel="stylesheet" href="/a.css"><style>body{margin:0}</style></head><body>`)
	for sb.Len() < 50000 {
		sb.WriteString(`<div class="card item" id="c"><h2>Title &amp; more</h2><p>Some <a href="/x?a=1&amp;b=2">link</a> text &mdash; here<br><img src="/i.png" alt="i"></p><ul><li>one<li>two<li>three</ul><table><tr><td>1<td>2</table></div>` + "\n")
	}
	sb.WriteString(`<script>var a = 1 < 2;</script></body></html>`)
	return sb.String()
}

func BenchmarkParseHTML(b *testing.B) {
	src := []byte(realisticDoc())
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Parse(src)
	}
}
