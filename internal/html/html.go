// Package html implements Cobalt's from-scratch HTML5 tokenizer and tree builder.
package html

import (
	"net/url"
	"strings"

	"github.com/cinderflaer/cobalt/internal/dom"
)

// Defensive parser limits preventing stack exhaustion and quadratic/OOM DoS.
const (
	MaxDOMDepth        = 512
	MaxDOMNodes        = 250000
	MaxAttrsPerElement = 512
)

// StyleSource is a stylesheet reference in document order.
type StyleSource struct {
	Inline string
	Href   string
	Media  string
}

type entry struct {
	id  dom.NodeID
	tag dom.TagAtom
}

type parser struct {
	s           string
	doc         *dom.Document
	stack       []entry
	attrs       []dom.Attr
	lastCreated dom.NodeID
}

// Parse parses src into a Document.
func Parse(src []byte) *dom.Document { return ParseString(string(src)) }

// ParseString parses s into a Document.
func ParseString(s string) *dom.Document {
	p := &parser{s: s, doc: dom.NewDocument(max(32, len(s)/28))}
	p.stack = make([]entry, 0, 32)
	p.attrs = make([]dom.Attr, 0, 16)
	p.run()
	p.finish()
	return p.doc
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

func isAlpha(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func (p *parser) top() dom.NodeID {
	if n := len(p.stack); n > 0 {
		return p.stack[n-1].id
	}
	return p.doc.Root
}

func (p *parser) push(id dom.NodeID, t dom.TagAtom) {
	if len(p.stack) < MaxDOMDepth {
		p.stack = append(p.stack, entry{id, t})
	}
}

func (p *parser) canAllocNode() bool {
	return len(p.doc.Nodes) < MaxDOMNodes
}

func (p *parser) popTo(i int) { p.stack = p.stack[:i] }

func (p *parser) ensureHTML() {
	if p.doc.HTML != dom.NoNode {
		return
	}
	id := p.doc.NewElement(dom.TagHTML, "")
	p.doc.AppendChild(p.doc.Root, id)
	p.doc.HTML = id
	p.stack = append(p.stack[:0], entry{id, dom.TagHTML})
}

func (p *parser) closeHead() {
	for i := len(p.stack) - 1; i >= 0; i-- {
		if p.stack[i].tag == dom.TagHead {
			p.popTo(i)
			return
		}
	}
}

func (p *parser) ensureBody() {
	if p.doc.Body != dom.NoNode {
		return
	}
	p.ensureHTML()
	p.closeHead()
	p.popTo(1)
	id := p.doc.NewElement(dom.TagBody, "")
	p.doc.AppendChild(p.doc.HTML, id)
	p.doc.Body = id
	p.push(id, dom.TagBody)
}

func (p *parser) headOpen() bool {
	for _, e := range p.stack {
		if e.tag == dom.TagHead {
			return true
		}
	}
	return false
}

func (p *parser) addText(t string) {
	if t == "" {
		return
	}
	if p.doc.Body == dom.NoNode {
		if strings.TrimLeft(t, " \t\n\r\f") == "" {
			if len(p.stack) > 0 && p.stack[len(p.stack)-1].tag == dom.TagHead {
				p.appendText(t)
			}
			return
		}
		p.ensureBody()
	}
	p.appendText(t)
}

func (p *parser) appendText(t string) {
	parent := p.top()
	if lc := p.doc.Nodes[parent].LastChild; lc != dom.NoNode && p.doc.Nodes[lc].Type == dom.TextNode {
		p.doc.Nodes[lc].Data += t
		return
	}
	if !p.canAllocNode() {
		return
	}
	p.doc.AppendChild(parent, p.doc.NewText(t))
}

func (p *parser) run() {
	s := p.s
	i := 0
	for i < len(s) {
		j := i
		// scan text up to a '<' that begins markup
		for {
			k := strings.IndexByte(s[j:], '<')
			if k < 0 {
				j = len(s)
				break
			}
			j += k
			if j+1 < len(s) && (isAlpha(s[j+1]) || s[j+1] == '/' || s[j+1] == '!' || s[j+1] == '?') {
				break
			}
			j++
		}
		if j > i {
			t := s[i:j]
			if strings.IndexByte(t, '&') >= 0 {
				t = decodeEntities(t, false)
			}
			p.addText(t)
		}
		if j >= len(s) {
			return
		}
		i = p.markup(j)
	}
}

// markup handles the construct starting at s[i]=='<'; returns next index.
func (p *parser) markup(i int) int {
	s := p.s
	switch s[i+1] {
	case '!':
		return p.bang(i)
	case '?':
		end := strings.IndexByte(s[i:], '>')
		if end < 0 {
			p.comment(s[i+1:])
			return len(s)
		}
		p.comment(s[i+1 : i+end])
		return i + end + 1
	case '/':
		return p.endTag(i)
	}
	return p.startTag(i)
}

func (p *parser) comment(data string) {
	if !p.canAllocNode() {
		return
	}
	p.doc.AppendChild(p.top(), p.doc.NewComment(data))
}

func (p *parser) bang(i int) int {
	s := p.s
	rest := s[i:]
	if strings.HasPrefix(rest, "<!--") {
		body := rest[4:]
		if strings.HasPrefix(body, ">") {
			p.comment("")
			return i + 5
		}
		if strings.HasPrefix(body, "->") {
			p.comment("")
			return i + 6
		}
		e := strings.Index(body, "-->")
		if e < 0 {
			p.comment(body)
			return len(s)
		}
		p.comment(body[:e])
		return i + 4 + e + 3
	}
	if strings.HasPrefix(rest, "<![CDATA[") {
		e := strings.Index(rest, "]]>")
		if e >= 0 {
			p.comment(rest[2 : e+2])
			return i + e + 3
		}
	}
	end := strings.IndexByte(rest, '>')
	inner := rest[2:]
	next := len(s)
	if end >= 0 {
		inner = rest[2:end]
		next = i + end + 1
	}
	if len(inner) >= 7 && strings.EqualFold(inner[:7], "doctype") {
		name := strings.TrimSpace(inner[7:])
		p.doc.AppendChild(p.doc.Root, p.doc.NewDoctype(name))
	} else {
		p.comment(inner)
	}
	return next
}

var attrNames = map[string]string{}

func init() {
	for _, n := range strings.Fields("class id href src style rel type content name alt title width height lang charset media value action method target for role colspan rowspan placeholder disabled checked selected hidden async defer") {
		attrNames[n] = n
	}
}

func lowerName(n string) string {
	for k := 0; k < len(n); k++ {
		if n[k] >= 'A' && n[k] <= 'Z' {
			return strings.ToLower(n)
		}
	}
	if v, ok := attrNames[n]; ok {
		return v
	}
	return n
}

func (p *parser) startTag(i int) int {
	s := p.s
	j := i + 1
	for j < len(s) && !isSpace(s[j]) && s[j] != '>' && s[j] != '/' {
		j++
	}
	if j >= len(s) {
		return len(s) // truncated tag
	}
	nameStr := s[i+1 : j]
	tag := dom.LookupTag(nameStr)
	p.attrs = p.attrs[:0]
	selfClose := false
	// attributes
	for {
		for j < len(s) && (isSpace(s[j]) || s[j] == '/') {
			selfClose = s[j] == '/'
			j++
		}
		if j >= len(s) {
			return len(s)
		}
		if s[j] == '>' {
			j++
			break
		}
		selfClose = false
		ns := j
		j++ // first char may be '=' (spec: part of name)
		for j < len(s) && !isSpace(s[j]) && s[j] != '=' && s[j] != '>' && s[j] != '/' {
			j++
		}
		name := lowerName(s[ns:j])
		for j < len(s) && isSpace(s[j]) {
			j++
		}
		val := ""
		if j < len(s) && s[j] == '=' {
			j++
			for j < len(s) && isSpace(s[j]) {
				j++
			}
			if j >= len(s) {
				return len(s)
			}
			if q := s[j]; q == '"' || q == '\'' {
				e := strings.IndexByte(s[j+1:], q)
				if e < 0 {
					return len(s)
				}
				val = s[j+1 : j+1+e]
				j += e + 2
			} else {
				vs := j
				for j < len(s) && !isSpace(s[j]) && s[j] != '>' {
					j++
				}
				val = s[vs:j]
			}
			if strings.IndexByte(val, '&') >= 0 {
				val = decodeEntities(val, true)
			}
		}
		if len(p.attrs) < MaxAttrsPerElement {
			dup := false
			for _, a := range p.attrs {
				if a.Name == name {
					dup = true
					break
				}
			}
			if !dup {
				p.attrs = append(p.attrs, dom.Attr{Name: name, Value: val})
			}
		}
	}
	custom := ""
	if tag == dom.TagUnknown {
		custom = nameStr
	}
	p.open(tag, custom, selfClose)
	id := p.lastCreated
	if id == dom.NoNode {
		return j
	}
	if dom.IsRawTextTag(tag) && !selfClose {
		return p.rawText(id, tag, j)
	}
	return j
}

func (p *parser) rawText(id dom.NodeID, tag dom.TagAtom, from int) int {
	s := p.s
	name := p.doc.TagName(id)
	end := len(s)
	next := len(s)
	for k := from; ; {
		x := strings.IndexByte(s[k:], '<')
		if x < 0 {
			break
		}
		k += x
		if k+2+len(name) <= len(s) && s[k+1] == '/' && strings.EqualFold(s[k+2:k+2+len(name)], name) {
			after := k + 2 + len(name)
			if after >= len(s) || isSpace(s[after]) || s[after] == '>' || s[after] == '/' {
				end = k
				e := strings.IndexByte(s[after:], '>')
				if e < 0 {
					next = len(s)
				} else {
					next = after + e + 1
				}
				break
			}
		}
		k++
	}
	txt := s[from:end]
	if txt != "" {
		if (tag == dom.TagTitle || tag == dom.TagTextarea) && strings.IndexByte(txt, '&') >= 0 {
			txt = decodeEntities(txt, false)
		}
		p.doc.AppendChild(id, p.doc.NewText(txt))
	}
	if tag == dom.TagTitle && p.doc.Title == "" {
		p.doc.Title = strings.Join(strings.Fields(txt), " ")
	}
	// pop the element
	if n := len(p.stack); n > 0 && p.stack[n-1].id == id {
		p.popTo(n - 1)
	}
	return next
}

func headTag(t dom.TagAtom) bool {
	switch t {
	case dom.TagTitle, dom.TagBase, dom.TagLink, dom.TagMeta, dom.TagStyle, dom.TagScript, dom.TagTemplate:
		return true
	}
	return false
}

func closesP(t dom.TagAtom) bool {
	if dom.IsHeadingTag(t) {
		return true
	}
	switch t {
	case dom.TagP, dom.TagDiv, dom.TagUl, dom.TagOl, dom.TagLi, dom.TagTable, dom.TagBlockquote,
		dom.TagPre, dom.TagForm, dom.TagHr, dom.TagSection, dom.TagArticle, dom.TagHeader,
		dom.TagFooter, dom.TagNav, dom.TagMain, dom.TagAside, dom.TagDl, dom.TagDt, dom.TagDd,
		dom.TagFigure, dom.TagFigcaption, dom.TagAddress, dom.TagMenu, dom.TagHgroup, dom.TagXmp:
		return true
	}
	return false
}

func isTableStop(t dom.TagAtom) bool {
	return t == dom.TagTable || t == dom.TagBody || t == dom.TagHTML || t == dom.TagHead
}

func isTableBoundary(t dom.TagAtom) bool {
	switch t {
	case dom.TagHTML, dom.TagBody, dom.TagHead, dom.TagTable, dom.TagTd, dom.TagTh, dom.TagCaption, dom.TagTemplate:
		return true
	}
	return false
}

// findIn returns the index of the nearest stack entry satisfying match, stopping
// (with -1) at an entry satisfying stop.
func (p *parser) findIn(match, stop func(dom.TagAtom) bool) int {
	for i := len(p.stack) - 1; i >= 0; i-- {
		t := p.stack[i].tag
		if match(t) {
			return i
		}
		if stop(t) {
			return -1
		}
	}
	return -1
}

func isT(a ...dom.TagAtom) func(dom.TagAtom) bool {
	return func(t dom.TagAtom) bool {
		for _, x := range a {
			if x == t {
				return true
			}
		}
		return false
	}
}

func (p *parser) implicitClose(tag dom.TagAtom) {
	if closesP(tag) {
		if i := p.findIn(isT(dom.TagP), isTableBoundary); i >= 0 {
			p.popTo(i)
		}
	}
	var i int
	switch tag {
	case dom.TagLi:
		i = p.findIn(isT(dom.TagLi), func(t dom.TagAtom) bool {
			return t == dom.TagUl || t == dom.TagOl || t == dom.TagMenu || isTableBoundary(t)
		})
	case dom.TagDt, dom.TagDd:
		i = p.findIn(isT(dom.TagDt, dom.TagDd), func(t dom.TagAtom) bool { return t == dom.TagDl || isTableBoundary(t) })
	case dom.TagTd, dom.TagTh:
		i = p.findIn(isT(dom.TagTd, dom.TagTh), func(t dom.TagAtom) bool { return t == dom.TagTr || isTableBoundary(t) })
	case dom.TagTr:
		i = p.findIn(isT(dom.TagTr), isTableStop)
	case dom.TagThead, dom.TagTbody, dom.TagTfoot:
		i = p.findIn(isT(dom.TagThead, dom.TagTbody, dom.TagTfoot), isTableStop)
	case dom.TagOption:
		i = p.findIn(isT(dom.TagOption), func(t dom.TagAtom) bool { return t == dom.TagSelect || t == dom.TagOptgroup })
	case dom.TagOptgroup:
		i = p.findIn(isT(dom.TagOptgroup), func(t dom.TagAtom) bool { return t == dom.TagSelect })
	default:
		return
	}
	if i >= 0 {
		p.popTo(i)
	}
}

// open creates an element for the current start tag (attrs in p.attrs).
func (p *parser) open(tag dom.TagAtom, custom string, selfClose bool) {
	d := p.doc
	p.lastCreated = dom.NoNode
	switch tag {
	case dom.TagHTML:
		p.ensureHTML()
		if len(d.Nodes[d.HTML].Attrs) == 0 && len(p.attrs) > 0 {
			d.AddAttrsBulk(d.HTML, p.attrs)
		}
		return
	case dom.TagHead:
		if d.Head != dom.NoNode || d.Body != dom.NoNode {
			return
		}
		p.ensureHTML()
		id := d.NewElement(tag, "")
		d.AppendChild(d.HTML, id)
		d.Head = id
		d.AddAttrsBulk(id, p.attrs)
		p.push(id, tag)
		return
	case dom.TagBody:
		if d.Body != dom.NoNode {
			return
		}
		p.ensureBody()
		d.AddAttrsBulk(d.Body, p.attrs)
		return
	}
	if d.Body == dom.NoNode {
		if headTag(tag) && (p.headOpen() || d.Head == dom.NoNode) {
			p.ensureHTML()
			if d.Head == dom.NoNode {
				h := d.NewElement(dom.TagHead, "")
				d.AppendChild(d.HTML, h)
				d.Head = h
				p.push(h, dom.TagHead)
			}
		} else {
			p.ensureBody()
		}
	}
	p.implicitClose(tag)
	if !p.canAllocNode() {
		return
	}
	id := d.NewElement(tag, custom)
	d.AppendChild(p.top(), id)
	d.AddAttrsBulk(id, p.attrs)
	p.lastCreated = id
	switch tag {
	case dom.TagBase:
		if d.BaseHref == "" {
			if href := strings.TrimSpace(d.Attr(id, "href")); isSafeBaseHref(href) {
				d.BaseHref = href
			}
		}
	case dom.TagLink:
		if d.FaviconURL == "" && hasToken(d.Attr(id, "rel"), "icon") {
			d.FaviconURL = d.Attr(id, "href")
		}
	}
	if dom.IsVoidTag(tag) || (selfClose && !dom.IsRawTextTag(tag)) {
		return
	}
	p.push(id, tag)
}

// isSafeBaseHref accepts relative URLs and http(s) absolute URLs, rejecting
// privileged or script schemes (cobalt:, file:, javascript:, data:, etc.).
func isSafeBaseHref(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "", "http", "https":
		return true
	default:
		return false
	}
}

func hasToken(v, tok string) bool {
	for _, f := range strings.Fields(v) {
		if strings.EqualFold(f, tok) {
			return true
		}
	}
	return false
}

func (p *parser) endTag(i int) int {
	s := p.s
	j := i + 2
	if j >= len(s) {
		return len(s)
	}
	end := strings.IndexByte(s[j:], '>')
	next := len(s)
	if end >= 0 {
		next = j + end + 1
	} else {
		end = len(s) - j
	}
	if !isAlpha(s[j]) {
		if s[j] != '>' {
			p.comment(s[j : j+end])
		}
		return next
	}
	k := j
	for k < j+end && !isSpace(s[k]) && s[k] != '/' {
		k++
	}
	nameStr := s[j:k]
	tag := dom.LookupTag(nameStr)
	switch tag {
	case dom.TagHTML, dom.TagBody, dom.TagBr, dom.TagP:
		if tag == dom.TagP {
			break
		}
		return next
	case dom.TagHead:
		p.closeHead()
		return next
	}
	stop := func(t dom.TagAtom) bool {
		switch tag {
		case dom.TagTd, dom.TagTh, dom.TagTr, dom.TagTbody, dom.TagThead, dom.TagTfoot, dom.TagCaption:
			return t == dom.TagTable || t == dom.TagBody || t == dom.TagHTML
		case dom.TagTable:
			return t == dom.TagBody || t == dom.TagHTML
		}
		return isTableBoundary(t)
	}
	for x := len(p.stack) - 1; x >= 0; x-- {
		e := p.stack[x]
		if e.tag == tag && (tag != dom.TagUnknown || strings.EqualFold(p.doc.Nodes[e.id].CustomTag, nameStr)) {
			p.popTo(x)
			return next
		}
		if stop(e.tag) {
			break
		}
	}
	return next
}

func (p *parser) finish() {
	d := p.doc
	p.ensureHTML()
	if d.Body == dom.NoNode {
		p.ensureBody()
	}
	if d.Head == dom.NoNode {
		h := d.NewElement(dom.TagHead, "")
		d.InsertBefore(d.HTML, h, d.Body)
		d.Head = h
	}
}

// ExtractStyleSources returns <style> blocks and stylesheet <link>s in document order.
func ExtractStyleSources(doc *dom.Document) []StyleSource {
	var out []StyleSource
	doc.Walk(doc.Root, func(id dom.NodeID) bool {
		n := &doc.Nodes[id]
		if n.Type != dom.ElementNode {
			return true
		}
		switch n.Tag {
		case dom.TagStyle:
			out = append(out, StyleSource{Inline: doc.TextContent(id), Media: doc.Attr(id, "media")})
		case dom.TagLink:
			rel := doc.Attr(id, "rel")
			href := doc.Attr(id, "href")
			if hasToken(rel, "stylesheet") && !hasToken(rel, "alternate") && href != "" {
				out = append(out, StyleSource{Href: href, Media: doc.Attr(id, "media")})
			}
		}
		return true
	})
	return out
}

// ExtractImageURLs returns unique <img src> values in document order.
func ExtractImageURLs(doc *dom.Document) []string {
	var out []string
	seen := map[string]bool{}
	for _, id := range doc.GetElementsByTag(dom.TagImg) {
		if v := doc.Attr(id, "src"); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
