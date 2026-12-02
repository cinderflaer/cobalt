package html

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/dom"
)

func TestSecurity_DeepNestingBounded(t *testing.T) {
	input := strings.Repeat("<div>", 50000) + "leaf" + strings.Repeat("</div>", 50000)
	start := time.Now()
	doc := ParseString(input)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("deeply nested HTML took too long: %v", time.Since(start))
	}
	maxDepth := 0
	for i := range doc.Nodes {
		d := 0
		for cur := dom.NodeID(i); cur != dom.NoNode; cur = doc.Nodes[cur].Parent {
			d++
			if d > MaxDOMDepth+10 {
				t.Fatalf("DOM depth %d exceeded bound %d", d, MaxDOMDepth)
			}
		}
		if d > maxDepth {
			maxDepth = d
		}
	}
	if maxDepth > MaxDOMDepth+4 {
		t.Fatalf("expected bounded depth <= %d, got %d", MaxDOMDepth+4, maxDepth)
	}
}

func TestSecurity_AttributeCountBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("<div ")
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, "a%d=1 ", i)
	}
	b.WriteString(">x</div>")

	start := time.Now()
	doc := ParseString(b.String())
	if time.Since(start) > 2*time.Second {
		t.Fatalf("many-attribute tag took too long: %v", time.Since(start))
	}
	divs := doc.GetElementsByTag(dom.TagDiv)
	if len(divs) != 1 {
		t.Fatalf("expected 1 div, got %d", len(divs))
	}
	if got := len(doc.Nodes[divs[0]].Attrs); got > MaxAttrsPerElement {
		t.Fatalf("attribute count %d exceeded cap %d", got, MaxAttrsPerElement)
	}
}

func TestSecurity_NodeCountBounded(t *testing.T) {
	input := strings.Repeat("<i></i>", MaxDOMNodes+5000)
	doc := ParseString(input)
	if got := doc.NodeCount(); got > MaxDOMNodes+10 {
		t.Fatalf("node count %d exceeded cap %d", got, MaxDOMNodes)
	}
}

func TestSecurity_BaseHrefRejectsPrivilegedSchemes(t *testing.T) {
	for _, bad := range []string{
		"cobalt://poison",
		"cobalt://mods",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"data:text/html,hi",
	} {
		doc := ParseString(`<head><base href="` + bad + `"></head><body><a href="x">x</a></body>`)
		if doc.BaseHref != "" {
			t.Fatalf("disallowed base href %q was accepted as %q", bad, doc.BaseHref)
		}
	}
	for _, good := range []string{"https://cdn.example.com/assets/", "/sub/dir/"} {
		doc := ParseString(`<head><base href="` + good + `"></head><body></body>`)
		if doc.BaseHref != good {
			t.Fatalf("expected safe base href %q, got %q", good, doc.BaseHref)
		}
	}
}
