package css

import (
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/dom"
)

type attrSel struct {
	name string
	op   byte // 0 exists, '=', '~', '^', '$', '*', '|'
	val  string
	ci   bool
}

type pseudoKind uint8

const (
	pFirstChild pseudoKind = iota
	pLastChild
	pOnlyChild
	pNth // nth-child / nth-last-child / nth-of-type / nth-last-of-type
	pNot
	pIs
	pRoot
	pEmpty
	pLink
	pAttrFlag // :checked/:disabled/:enabled etc. -> attribute presence
	pNever
)

type pseudo struct {
	kind   pseudoKind
	a, b   int
	last   bool
	ofType bool
	only   bool
	sels   []Selector
	attr   string
	negate bool
}

type compound struct {
	hasTag    bool
	tag       dom.TagAtom
	customTag string
	id        string
	classes   []string
	attrs     []attrSel
	pseudos   []pseudo
	never     bool
}

// ParseSelectorList parses a comma-separated selector list, dropping invalid entries.
func ParseSelectorList(s string) []Selector {
	var out []Selector
	for _, p := range splitTop(s, ',') {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if sel, ok := parseSelector(p); ok {
			out = append(out, sel)
		}
	}
	return out
}

func parseSelector(s string) (Selector, bool) {
	sel := Selector{Text: s}
	i := 0
	var comb byte
	for {
		for i < len(s) && isWS(s[i]) {
			i++
		}
		if i >= len(s) {
			break
		}
		if len(sel.comps) > 0 && comb == 0 {
			if s[i] == '>' || s[i] == '+' || s[i] == '~' {
				comb = s[i]
				i++
				continue
			}
		}
		c, ni, ok := parseCompound(s, i, &sel.Spec)
		if !ok || ni == i {
			return sel, false
		}
		if len(sel.comps) > 0 {
			if comb == 0 {
				comb = ' '
			}
			sel.combs = append(sel.combs, comb)
		}
		comb = 0
		sel.comps = append(sel.comps, c)
		i = ni
		// peek for explicit combinator
		j := i
		for j < len(s) && isWS(s[j]) {
			j++
		}
		if j < len(s) && (s[j] == '>' || s[j] == '+' || s[j] == '~') {
			comb = s[j]
			i = j + 1
		}
	}
	if len(sel.comps) == 0 || comb != 0 {
		return sel, false
	}
	return sel, true
}

func readIdent(s string, i int) (string, int) {
	var sb []byte
	start := i
	simple := true
	for i < len(s) {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			if simple {
				sb = append(sb, s[start:i]...)
				simple = false
			}
			sb = append(sb, s[i+1])
			i += 2
			continue
		}
		if !isIdentByte(c) {
			break
		}
		if !simple {
			sb = append(sb, c)
		}
		i++
	}
	if simple {
		return s[start:i], i
	}
	return string(sb), i
}

func parseCompound(s string, i int, spec *Specificity) (compound, int, bool) {
	var c compound
	for i < len(s) {
		ch := s[i]
		switch {
		case ch == '*':
			i++
		case ch == '#':
			id, ni := readIdent(s, i+1)
			if id == "" {
				return c, i, false
			}
			c.id = id
			spec.A++
			i = ni
		case ch == '.':
			cl, ni := readIdent(s, i+1)
			if cl == "" {
				return c, i, false
			}
			c.classes = append(c.classes, cl)
			spec.B++
			i = ni
		case ch == '[':
			end := i + 1
			for end < len(s) && s[end] != ']' {
				if s[end] == '"' || s[end] == '\'' {
					end = skipString(s, end) - 1
				}
				end++
			}
			if end >= len(s) {
				return c, i, false
			}
			a, ok := parseAttrSel(s[i+1 : end])
			if !ok {
				return c, i, false
			}
			c.attrs = append(c.attrs, a)
			spec.B++
			i = end + 1
		case ch == ':':
			ni, ok := parsePseudo(s, i, &c, spec)
			if !ok {
				return c, i, false
			}
			i = ni
		case ch == '&':
			c.never = true
			i++
		case isIdentByte(ch) || ch == '\\':
			if i != 0 && (c.hasTag || c.id != "" || len(c.classes) > 0 || len(c.attrs) > 0 || len(c.pseudos) > 0) {
				return c, i, false
			}
			name, ni := readIdent(s, i)
			name = strings.ToLower(name)
			if t := dom.LookupTag(name); t != dom.TagUnknown {
				c.tag = t
			} else {
				c.customTag = name
			}
			c.hasTag = true
			spec.C++
			i = ni
		default:
			return c, i, true
		}
		if ch == '*' && i < len(s) && s[i] == '|' {
			return c, i, false
		}
		if i < len(s) && isWS(s[i]) {
			return c, i, true
		}
	}
	return c, i, true
}

func parseAttrSel(in string) (attrSel, bool) {
	in = strings.TrimSpace(in)
	i := 0
	for i < len(in) && !strings.ContainsRune("~|^$*=", rune(in[i])) && !isWS(in[i]) {
		i++
	}
	a := attrSel{name: strings.ToLower(in[:i])}
	if a.name == "" {
		return a, false
	}
	rest := strings.TrimSpace(in[i:])
	if rest == "" {
		return a, true
	}
	if rest[0] != '=' {
		a.op = rest[0]
		rest = rest[1:]
		if len(rest) == 0 || rest[0] != '=' {
			return a, false
		}
	} else {
		a.op = '='
	}
	rest = strings.TrimSpace(rest[1:])
	if len(rest) > 0 && (rest[0] == '"' || rest[0] == '\'') {
		e := skipString(rest, 0)
		a.val = rest[1:max(1, e-1)]
		rest = strings.TrimSpace(rest[e:])
	} else {
		k := strings.IndexFunc(rest, func(r rune) bool { return r == ' ' })
		if k < 0 {
			a.val, rest = rest, ""
		} else {
			a.val, rest = rest[:k], strings.TrimSpace(rest[k:])
		}
	}
	if strings.EqualFold(rest, "i") {
		a.ci = true
	}
	return a, true
}

func parsePseudo(s string, i int, c *compound, spec *Specificity) (int, bool) {
	i++
	if i < len(s) && s[i] == ':' { // pseudo-element
		_, ni := readIdent(s, i+1)
		if ni < len(s) && s[ni] == '(' {
			ni = closeParen(s, ni)
		}
		c.never = true
		spec.C++
		return ni, true
	}
	name, ni := readIdent(s, i)
	if name == "" {
		return i, false
	}
	name = strings.ToLower(name)
	arg := ""
	if ni < len(s) && s[ni] == '(' {
		e := closeParen(s, ni)
		if e > len(s) || s[e-1] != ')' {
			return ni, false
		}
		arg = strings.TrimSpace(s[ni+1 : e-1])
		ni = e
	}
	p := pseudo{}
	spec.B++
	switch name {
	case "first-child":
		p.kind = pFirstChild
	case "last-child":
		p.kind = pLastChild
	case "only-child":
		p.kind = pOnlyChild
	case "first-of-type":
		p.kind, p.a, p.b, p.ofType = pNth, 0, 1, true
	case "last-of-type":
		p.kind, p.a, p.b, p.ofType, p.last = pNth, 0, 1, true, true
	case "only-of-type":
		p.kind, p.ofType, p.only = pNth, true, true
	case "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type":
		a, b, ok := parseNth(arg)
		if !ok {
			return ni, false
		}
		p.kind, p.a, p.b = pNth, a, b
		p.last = strings.Contains(name, "last")
		p.ofType = strings.HasSuffix(name, "of-type")
	case "not", "is", "where", "matches", "any":
		p.kind = pIs
		if name == "not" {
			p.kind = pNot
		}
		p.sels = ParseSelectorList(arg)
		if len(p.sels) == 0 {
			return ni, false
		}
		var m Specificity
		for _, sl := range p.sels {
			m = m.max(sl.Spec)
		}
		spec.B-- // undo default
		if name != "where" {
			*spec = spec.add(m)
		}
	case "root":
		p.kind = pRoot
	case "empty":
		p.kind = pEmpty
	case "link", "any-link":
		p.kind = pLink
	case "checked", "disabled", "required", "readonly", "selected":
		p.kind, p.attr = pAttrFlag, name
	case "enabled", "optional":
		p.kind, p.attr, p.negate = pAttrFlag, map[string]string{"enabled": "disabled", "optional": "required"}[name], true
	case "scope":
		p.kind = pRoot
	default: // :hover :focus :active :visited :before etc. and anything unknown
		p.kind = pNever
		c.never = true
	}
	c.pseudos = append(c.pseudos, p)
	return ni, true
}

func closeParen(s string, i int) int {
	d := 0
	for ; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			i = skipString(s, i) - 1
		case '(':
			d++
		case ')':
			d--
			if d == 0 {
				return i + 1
			}
		}
	}
	return len(s) + 1
}

func parseNth(arg string) (int, int, bool) {
	a := strings.ReplaceAll(strings.ToLower(arg), " ", "")
	switch a {
	case "odd":
		return 2, 1, true
	case "even":
		return 2, 0, true
	case "":
		return 0, 0, false
	}
	if k := strings.IndexByte(a, 'n'); k >= 0 {
		as := a[:k]
		var av int
		switch as {
		case "", "+":
			av = 1
		case "-":
			av = -1
		default:
			v, err := strconv.Atoi(as)
			if err != nil {
				return 0, 0, false
			}
			av = v
		}
		bs := a[k+1:]
		bv := 0
		if bs != "" {
			v, err := strconv.Atoi(bs)
			if err != nil {
				return 0, 0, false
			}
			bv = v
		}
		return av, bv, true
	}
	v, err := strconv.Atoi(a)
	if err != nil {
		return 0, 0, false
	}
	return 0, v, true
}

func nthMatch(a, b, idx int) bool {
	if a == 0 {
		return idx == b
	}
	d := idx - b
	return d%a == 0 && d/a >= 0
}

// ---- matching ----

// Matches reports whether the selector matches element id.
func (s *Selector) Matches(doc *dom.Document, id dom.NodeID) bool {
	return matchFrom(doc, id, s, len(s.comps)-1)
}

func isElem(doc *dom.Document, id dom.NodeID) bool {
	return id >= 0 && int(id) < len(doc.Nodes) && doc.Nodes[id].Type == dom.ElementNode
}

func prevElem(doc *dom.Document, id dom.NodeID) dom.NodeID {
	for p := doc.Nodes[id].PrevSibling; p != dom.NoNode; p = doc.Nodes[p].PrevSibling {
		if doc.Nodes[p].Type == dom.ElementNode {
			return p
		}
	}
	return dom.NoNode
}

func nextElem(doc *dom.Document, id dom.NodeID) dom.NodeID {
	for p := doc.Nodes[id].NextSibling; p != dom.NoNode; p = doc.Nodes[p].NextSibling {
		if doc.Nodes[p].Type == dom.ElementNode {
			return p
		}
	}
	return dom.NoNode
}

func matchFrom(doc *dom.Document, id dom.NodeID, s *Selector, ci int) bool {
	if !s.comps[ci].matches(doc, id) {
		return false
	}
	if ci == 0 {
		return true
	}
	n := &doc.Nodes[id]
	switch s.combs[ci-1] {
	case '>':
		return isElem(doc, n.Parent) && matchFrom(doc, n.Parent, s, ci-1)
	case ' ':
		for p := n.Parent; isElem(doc, p); p = doc.Nodes[p].Parent {
			if matchFrom(doc, p, s, ci-1) {
				return true
			}
		}
	case '+':
		p := prevElem(doc, id)
		return p != dom.NoNode && matchFrom(doc, p, s, ci-1)
	case '~':
		for p := prevElem(doc, id); p != dom.NoNode; p = prevElem(doc, p) {
			if matchFrom(doc, p, s, ci-1) {
				return true
			}
		}
	}
	return false
}

func (c *compound) matches(doc *dom.Document, id dom.NodeID) bool {
	if c.never {
		return false
	}
	n := &doc.Nodes[id]
	if n.Type != dom.ElementNode {
		return false
	}
	if c.hasTag {
		if c.tag != dom.TagUnknown {
			if n.Tag != c.tag {
				return false
			}
		} else if n.Tag != dom.TagUnknown || n.CustomTag != c.customTag {
			return false
		}
	}
	if c.id != "" && n.ElemID != c.id {
		return false
	}
	for _, cl := range c.classes {
		found := false
		for _, nc := range n.Classes {
			if nc == cl {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	for i := range c.attrs {
		if !c.attrs[i].matches(n) {
			return false
		}
	}
	for i := range c.pseudos {
		if !c.pseudos[i].matches(doc, id) {
			return false
		}
	}
	return true
}

func (a *attrSel) matches(n *dom.Node) bool {
	var val string
	found := false
	for i := range n.Attrs {
		if n.Attrs[i].Name == a.name {
			val, found = n.Attrs[i].Value, true
			break
		}
	}
	if !found {
		return false
	}
	if a.op == 0 {
		return true
	}
	want := a.val
	if a.ci {
		val, want = strings.ToLower(val), strings.ToLower(want)
	}
	switch a.op {
	case '=':
		return val == want
	case '~':
		if want == "" || strings.ContainsAny(want, " \t\n") {
			return false
		}
		for _, f := range strings.Fields(val) {
			if f == want {
				return true
			}
		}
		return false
	case '^':
		return want != "" && strings.HasPrefix(val, want)
	case '$':
		return want != "" && strings.HasSuffix(val, want)
	case '*':
		return want != "" && strings.Contains(val, want)
	case '|':
		return val == want || strings.HasPrefix(val, want+"-")
	}
	return false
}

func (p *pseudo) matches(doc *dom.Document, id dom.NodeID) bool {
	n := &doc.Nodes[id]
	switch p.kind {
	case pFirstChild:
		return prevElem(doc, id) == dom.NoNode
	case pLastChild:
		return nextElem(doc, id) == dom.NoNode
	case pOnlyChild:
		return prevElem(doc, id) == dom.NoNode && nextElem(doc, id) == dom.NoNode
	case pNth:
		pos, total := 1, 1
		count := func(from func(dom.NodeID) dom.NodeID) int {
			k := 0
			for s := from(id); s != dom.NoNode; s = from(s) {
				if !p.ofType || sameType(&doc.Nodes[s], n) {
					k++
				}
			}
			return k
		}
		before := count(func(x dom.NodeID) dom.NodeID { return prevElem(doc, x) })
		if p.only {
			return before == 0 && count(func(x dom.NodeID) dom.NodeID { return nextElem(doc, x) }) == 0
		}
		if p.last {
			pos = count(func(x dom.NodeID) dom.NodeID { return nextElem(doc, x) }) + 1
		} else {
			pos = before + 1
		}
		_ = total
		return nthMatch(p.a, p.b, pos)
	case pNot:
		for i := range p.sels {
			if p.sels[i].Matches(doc, id) {
				return false
			}
		}
		return true
	case pIs:
		for i := range p.sels {
			if p.sels[i].Matches(doc, id) {
				return true
			}
		}
		return false
	case pRoot:
		return n.Parent != dom.NoNode && doc.Nodes[n.Parent].Type == dom.DocumentNode && n.Tag == dom.TagHTML
	case pEmpty:
		for c := n.FirstChild; c != dom.NoNode; c = doc.Nodes[c].NextSibling {
			cn := &doc.Nodes[c]
			if cn.Type == dom.ElementNode || cn.Type == dom.TextNode && cn.Data != "" {
				return false
			}
		}
		return true
	case pLink:
		if n.Tag == dom.TagA || n.Tag == dom.TagArea || n.Tag == dom.TagLink {
			for i := range n.Attrs {
				if n.Attrs[i].Name == "href" {
					return true
				}
			}
		}
		return false
	case pAttrFlag:
		has := false
		for i := range n.Attrs {
			if n.Attrs[i].Name == p.attr || (p.attr == "selected" && n.Attrs[i].Name == "selected") {
				has = true
			}
		}
		return has != p.negate
	}
	return false
}

func sameType(a, b *dom.Node) bool {
	return a.Tag == b.Tag && a.CustomTag == b.CustomTag
}

// ---- hash-indexed rule index ----

type indexedRule struct {
	sel   *Selector
	decls []Declaration
	order int
	ua    bool
}

// RuleIndex indexes active rules by the rightmost compound selector so a node
// only examines rules that could plausibly match it.
type RuleIndex struct {
	byID        map[string][]*indexedRule
	byClass     map[string][]*indexedRule
	byTag       map[dom.TagAtom][]*indexedRule
	byCustomTag map[string][]*indexedRule
	universal   []*indexedRule
	env         MediaEnv
	next        int
	Count       int
}

// NewRuleIndex creates an empty index evaluating @media against the viewport.
func NewRuleIndex(viewportW, viewportH float32, dark bool) *RuleIndex {
	return &RuleIndex{
		byID:        map[string][]*indexedRule{},
		byClass:     map[string][]*indexedRule{},
		byTag:       map[dom.TagAtom][]*indexedRule{},
		byCustomTag: map[string][]*indexedRule{},
		env:         MediaEnv{viewportW, viewportH, dark},
		next:        1,
	}
}

// AddSheet indexes all active rules of sh. ua marks user-agent origin.
func (ri *RuleIndex) AddSheet(sh *Stylesheet, ua bool) {
	if sh == nil {
		return
	}
	base := ri.next
	ri.addRules(sh.Rules, base, ua)
	ri.addMedia(sh.Media, base, ua)
	ri.next = base + sh.Count + 1
}

func (ri *RuleIndex) addMedia(ms []*MediaBlock, base int, ua bool) {
	for _, m := range ms {
		if !m.Matches(ri.env) {
			continue
		}
		ri.addRules(m.Rules, base, ua)
		ri.addMedia(m.Children, base, ua)
	}
}

func (ri *RuleIndex) addRules(rules []*Rule, base int, ua bool) {
	for _, r := range rules {
		for i := range r.Selectors {
			sel := &r.Selectors[i]
			last := &sel.comps[len(sel.comps)-1]
			if last.never {
				continue
			}
			ir := &indexedRule{sel: sel, decls: r.Decls, order: base + r.Order, ua: ua}
			ri.Count++
			switch {
			case last.id != "":
				ri.byID[last.id] = append(ri.byID[last.id], ir)
			case len(last.classes) > 0:
				ri.byClass[last.classes[0]] = append(ri.byClass[last.classes[0]], ir)
			case last.hasTag && last.tag != dom.TagUnknown:
				ri.byTag[last.tag] = append(ri.byTag[last.tag], ir)
			case last.hasTag:
				ri.byCustomTag[last.customTag] = append(ri.byCustomTag[last.customTag], ir)
			default:
				ri.universal = append(ri.universal, ir)
			}
		}
	}
}

// collect appends all rules matching element id to out.
func (ri *RuleIndex) collect(doc *dom.Document, id dom.NodeID, out []*indexedRule) []*indexedRule {
	n := &doc.Nodes[id]
	try := func(list []*indexedRule) {
		for _, ir := range list {
			if matchFrom(doc, id, ir.sel, len(ir.sel.comps)-1) {
				out = append(out, ir)
			}
		}
	}
	if n.ElemID != "" {
		try(ri.byID[n.ElemID])
	}
	for _, c := range n.Classes {
		try(ri.byClass[c])
	}
	if n.Tag != dom.TagUnknown {
		try(ri.byTag[n.Tag])
	} else if n.CustomTag != "" {
		try(ri.byCustomTag[n.CustomTag])
	}
	try(ri.universal)
	return out
}
