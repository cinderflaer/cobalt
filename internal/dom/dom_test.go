package dom

import (
	"testing"
)

func TestTagAtomLookup(t *testing.T) {
	cases := []struct {
		in   string
		want TagAtom
	}{
		{"div", TagDiv},
		{"DIV", TagDiv},
		{"Span", TagSpan},
		{"h1", TagH1},
		{"BLOCKQUOTE", TagBlockquote},
		{"a", TagA},
		{"img", TagImg},
		{"my-custom-el", TagUnknown},
		{"", TagUnknown},
	}
	for _, tc := range cases {
		if got := LookupTag(tc.in); got != tc.want {
			t.Errorf("LookupTag(%q) = %v, want %v", tc.in, got, tc.want)
		}
		if got := LookupTagBytes([]byte(tc.in)); got != tc.want {
			t.Errorf("LookupTagBytes(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	if !IsVoidTag(TagImg) || !IsVoidTag(TagBr) || IsVoidTag(TagDiv) {
		t.Fatalf("unexpected IsVoidTag results")
	}
	if !IsRawTextTag(TagStyle) || !IsRawTextTag(TagScript) || IsRawTextTag(TagP) {
		t.Fatalf("unexpected IsRawTextTag results")
	}
}

func TestArenaTreeAndMutations(t *testing.T) {
	doc := NewDocument(32)
	html := doc.NewElement(TagHTML, "")
	body := doc.NewElement(TagBody, "")
	div := doc.NewElement(TagDiv, "")
	p1 := doc.NewElement(TagP, "")
	p2 := doc.NewElement(TagP, "")
	script := doc.NewElement(TagScript, "")

	doc.AppendChild(doc.Root, html)
	doc.AppendChild(html, body)
	doc.AppendChild(body, div)
	doc.AppendChild(div, p1)
	doc.AppendChild(div, p2)
	doc.AppendChild(div, script)

	doc.AddAttrsBulk(div, []Attr{
		{Name: "id", Value: "main"},
		{Name: "class", Value: "container   hero  dark"},
		{Name: "data-role", Value: "content"},
	})
	doc.SetText(p1, "Hello ")
	doc.SetText(p2, "Cobalt")
	doc.SetText(script, "console.log('hidden')")

	if doc.GetElementByID("main") != div {
		t.Fatalf("GetElementByID failed")
	}
	if !doc.HasClass(div, "hero") || !doc.HasClass(div, "dark") || doc.HasClass(div, "missing") {
		t.Fatalf("HasClass failed: %v", doc.Nodes[div].Classes)
	}
	if got := doc.InnerText(div); got != "Hello Cobalt" {
		t.Fatalf("InnerText = %q, want %q", got, "Hello Cobalt")
	}
	if got := doc.TextContent(div); got != "Hello Cobaltconsole.log('hidden')" {
		t.Fatalf("TextContent = %q", got)
	}

	// Mutate attributes safely on arena-sliced node
	doc.SetAttribute(div, "data-extra", "42")
	if v, ok := doc.GetAttribute(div, "DATA-EXTRA"); !ok || v != "42" {
		t.Fatalf("SetAttribute/GetAttribute failed: %q %v", v, ok)
	}
	doc.SetAttribute(div, "id", "renamed")
	if doc.GetElementByID("main") != NoNode || doc.GetElementByID("renamed") != div {
		t.Fatalf("IDIndex did not update on SetAttribute")
	}

	// RemoveNode detaches and cleans up
	doc.RemoveNode(p1)
	if doc.Valid(p1) {
		t.Fatalf("removed node should not be valid")
	}
	if got := doc.InnerText(div); got != "Cobalt" {
		t.Fatalf("InnerText after RemoveNode = %q, want %q", got, "Cobalt")
	}
}

func TestQuerySelector(t *testing.T) {
	doc := NewDocument(32)
	html := doc.NewElement(TagHTML, "")
	body := doc.NewElement(TagBody, "")
	nav := doc.NewElement(TagNav, "")
	ul := doc.NewElement(TagUl, "")
	li1 := doc.NewElement(TagLi, "")
	li2 := doc.NewElement(TagLi, "")
	a1 := doc.NewElement(TagA, "")
	a2 := doc.NewElement(TagA, "")

	doc.AppendChild(doc.Root, html)
	doc.AppendChild(html, body)
	doc.AppendChild(body, nav)
	doc.AppendChild(nav, ul)
	doc.AppendChild(ul, li1)
	doc.AppendChild(ul, li2)
	doc.AppendChild(li1, a1)
	doc.AppendChild(li2, a2)

	doc.SetAttribute(nav, "id", "top-nav")
	doc.SetAttribute(ul, "class", "menu primary")
	doc.SetAttribute(li1, "class", "item active")
	doc.SetAttribute(li2, "class", "item")
	doc.SetAttribute(a1, "href", "https://example.com/home")
	doc.SetAttribute(a2, "href", "https://example.com/about")

	if got := doc.QuerySelector(doc.Root, "#top-nav"); got != nav {
		t.Fatalf("#top-nav got %v, want %v", got, nav)
	}
	if got := doc.QuerySelector(doc.Root, "nav#top-nav > ul.menu.primary > li.active a[href^='https://']"); got != a1 {
		t.Fatalf("complex selector got %v, want %v", got, a1)
	}
	if got := doc.QuerySelector(doc.Root, "li.active + li > a"); got != a2 {
		t.Fatalf("adjacent sibling selector got %v, want %v", got, a2)
	}
	if got := doc.QuerySelector(doc.Root, "li:nth-child(2) a[href$='/about']"); got != a2 {
		t.Fatalf("nth-child selector got %v, want %v", got, a2)
	}
	all := doc.QuerySelectorAll(doc.Root, "li.item, nav#top-nav")
	if len(all) != 3 {
		t.Fatalf("QuerySelectorAll len = %d, want 3", len(all))
	}
}

func BenchmarkLookupTagBytes(b *testing.B) {
	tags := [][]byte{[]byte("div"), []byte("span"), []byte("a"), []byte("section"), []byte("blockquote"), []byte("IMG")}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = LookupTagBytes(tags[i%len(tags)])
	}
}
