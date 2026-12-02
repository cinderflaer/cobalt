package dom

import (
	"strconv"
	"strings"
)

type combinator uint8

const (
	combNone combinator = iota
	combDescendant
	combChild
	combAdjacentSibling
	combGeneralSibling
)

type attrOp uint8

const (
	attrExists attrOp = iota
	attrExact
	attrWord       // ~=
	attrPrefix     // ^=
	attrSuffix     // $=
	attrSubstring  // *=
	attrDashPrefix // |=
)

type attrMatcher struct {
	name string
	op   attrOp
	val  string
}

type pseudoMatcher struct {
	name string
	arg  string
}

type compoundSelector struct {
	universal bool
	tag       TagAtom
	customTag string
	id        string
	classes   []string
	attrs     []attrMatcher
	pseudos   []pseudoMatcher
}

type selectorPart struct {
	comb     combinator
	compound compoundSelector
}

// complexSelector is stored left-to-right; parts[0].comb == combNone.
type complexSelector []selectorPart

// QuerySelector returns the first descendant ElementNode of root matching the CSS selector,
// or NoNode if none matches. If root is NoNode, d.Root is used.
func (d *Document) QuerySelector(root NodeID, selector string) NodeID {
	if root == NoNode {
		root = d.Root
	}
	if !d.Valid(root) {
		return NoNode
	}
	selList := parseSelectorList(selector)
	if len(selList) == 0 {
		return NoNode
	}

	// Fast path for a single "#id" selector.
	if len(selList) == 1 && len(selList[0]) == 1 {
		c := &selList[0][0].compound
		if c.id != "" && c.tag == TagUnknown && c.customTag == "" && !c.universal &&
			len(c.classes) == 0 && len(c.attrs) == 0 && len(c.pseudos) == 0 {
			if candidate := d.GetElementByID(c.id); candidate != NoNode && d.isDescendant(root, candidate) {
				return candidate
			}
		}
	}

	found := NoNode
	d.Walk(root, func(id NodeID) bool {
		if id == root {
			return true
		}
		if d.Nodes[id].Type != ElementNode {
			return true
		}
		for _, sel := range selList {
			if d.matchComplex(id, sel) {
				found = id
				return false
			}
		}
		return true
	})
	return found
}

// QuerySelectorAll returns all descendant ElementNodes of root matching the CSS selector
// in document pre-order. If root is NoNode, d.Root is used.
func (d *Document) QuerySelectorAll(root NodeID, selector string) []NodeID {
	if root == NoNode {
		root = d.Root
	}
	if !d.Valid(root) {
		return nil
	}
	selList := parseSelectorList(selector)
	if len(selList) == 0 {
		return nil
	}
	var out []NodeID
	d.Walk(root, func(id NodeID) bool {
		if id == root || d.Nodes[id].Type != ElementNode {
			return true
		}
		for _, sel := range selList {
			if d.matchComplex(id, sel) {
				out = append(out, id)
				break
			}
		}
		return true
	})
	return out
}

// MatchesSelector reports whether the given element node matches the CSS selector list.
func (d *Document) MatchesSelector(id NodeID, selector string) bool {
	if !d.Valid(id) || d.Nodes[id].Type != ElementNode {
		return false
	}
	selList := parseSelectorList(selector)
	for _, sel := range selList {
		if d.matchComplex(id, sel) {
			return true
		}
	}
	return false
}

func (d *Document) isDescendant(ancestor, id NodeID) bool {
	for cur := d.Nodes[id].Parent; cur != NoNode; cur = d.Nodes[cur].Parent {
		if cur == ancestor {
			return true
		}
	}
	return false
}

func (d *Document) matchComplex(id NodeID, sel complexSelector) bool {
	if len(sel) == 0 {
		return false
	}
	return d.matchComplexAt(id, sel, len(sel)-1)
}

func (d *Document) matchComplexAt(id NodeID, sel complexSelector, idx int) bool {
	if !d.matchCompound(id, &sel[idx].compound) {
		return false
	}
	if idx == 0 {
		return true
	}
	comb := sel[idx].comb
	switch comb {
	case combChild:
		p := d.Nodes[id].Parent
		if p == NoNode || d.Nodes[p].Type != ElementNode {
			return false
		}
		return d.matchComplexAt(p, sel, idx-1)
	case combDescendant:
		for p := d.Nodes[id].Parent; p != NoNode; p = d.Nodes[p].Parent {
			if d.Nodes[p].Type == ElementNode && d.matchComplexAt(p, sel, idx-1) {
				return true
			}
		}
		return false
	case combAdjacentSibling:
		prev := d.prevElementSibling(id)
		if prev == NoNode {
			return false
		}
		return d.matchComplexAt(prev, sel, idx-1)
	case combGeneralSibling:
		for prev := d.prevElementSibling(id); prev != NoNode; prev = d.prevElementSibling(prev) {
			if d.matchComplexAt(prev, sel, idx-1) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (d *Document) prevElementSibling(id NodeID) NodeID {
	for s := d.Nodes[id].PrevSibling; s != NoNode; s = d.Nodes[s].PrevSibling {
		if !d.Nodes[s].Removed && d.Nodes[s].Type == ElementNode {
			return s
		}
	}
	return NoNode
}

func (d *Document) nextElementSibling(id NodeID) NodeID {
	for s := d.Nodes[id].NextSibling; s != NoNode; s = d.Nodes[s].NextSibling {
		if !d.Nodes[s].Removed && d.Nodes[s].Type == ElementNode {
			return s
		}
	}
	return NoNode
}

func (d *Document) matchCompound(id NodeID, c *compoundSelector) bool {
	n := &d.Nodes[id]
	if n.Type != ElementNode || n.Removed {
		return false
	}
	if c.tag != TagUnknown {
		if n.Tag != c.tag {
			return false
		}
	} else if c.customTag != "" {
		if n.Tag != TagUnknown || n.CustomTag != c.customTag {
			return false
		}
	}
	if c.id != "" && n.ElemID != c.id {
		return false
	}
	for _, cls := range c.classes {
		if !d.HasClass(id, cls) {
			return false
		}
	}
	for _, am := range c.attrs {
		val, ok := d.GetAttribute(id, am.name)
		if !ok {
			return false
		}
		switch am.op {
		case attrExists:
			// already exists
		case attrExact:
			if val != am.val {
				return false
			}
		case attrWord:
			if am.val == "" || !containsSpaceToken(val, am.val) {
				return false
			}
		case attrPrefix:
			if am.val == "" || !strings.HasPrefix(val, am.val) {
				return false
			}
		case attrSuffix:
			if am.val == "" || !strings.HasSuffix(val, am.val) {
				return false
			}
		case attrSubstring:
			if am.val == "" || !strings.Contains(val, am.val) {
				return false
			}
		case attrDashPrefix:
			if val != am.val && !strings.HasPrefix(val, am.val+"-") {
				return false
			}
		}
	}
	for _, pm := range c.pseudos {
		if !d.matchPseudo(id, pm) {
			return false
		}
	}
	return true
}

func (d *Document) matchPseudo(id NodeID, pm pseudoMatcher) bool {
	switch pm.name {
	case "first-child":
		return d.prevElementSibling(id) == NoNode
	case "last-child":
		return d.nextElementSibling(id) == NoNode
	case "only-child":
		return d.prevElementSibling(id) == NoNode && d.nextElementSibling(id) == NoNode
	case "empty":
		for c := d.Nodes[id].FirstChild; c != NoNode; c = d.Nodes[c].NextSibling {
			cn := &d.Nodes[c]
			if cn.Type == ElementNode || (cn.Type == TextNode && cn.Data != "") {
				return false
			}
		}
		return true
	case "root":
		p := d.Nodes[id].Parent
		return p == d.Root || (p != NoNode && d.Nodes[p].Type == DocumentNode)
	case "nth-child":
		idx := 1
		for s := d.prevElementSibling(id); s != NoNode; s = d.prevElementSibling(s) {
			idx++
		}
		return matchNth(pm.arg, idx)
	case "not":
		sub := parseSelectorList(pm.arg)
		for _, sel := range sub {
			if d.matchComplex(id, sel) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func matchNth(expr string, index int) bool {
	e := strings.TrimSpace(strings.ToLower(expr))
	switch e {
	case "odd":
		return index%2 == 1
	case "even":
		return index%2 == 0
	}
	if n, err := strconv.Atoi(e); err == nil {
		return index == n
	}
	// Basic an+b support
	nPos := strings.IndexByte(e, 'n')
	if nPos < 0 {
		return false
	}
	aStr := strings.TrimSpace(e[:nPos])
	bStr := strings.ReplaceAll(e[nPos+1:], " ", "")
	var a, b int
	switch aStr {
	case "", "+":
		a = 1
	case "-":
		a = -1
	default:
		v, err := strconv.Atoi(aStr)
		if err != nil {
			return false
		}
		a = v
	}
	if bStr != "" {
		v, err := strconv.Atoi(bStr)
		if err != nil {
			return false
		}
		b = v
	}
	if a == 0 {
		return index == b
	}
	diff := index - b
	if a > 0 {
		return diff >= 0 && diff%a == 0
	}
	return diff <= 0 && diff%a == 0
}

func containsSpaceToken(val, token string) bool {
	for _, part := range strings.Fields(val) {
		if part == token {
			return true
		}
	}
	return false
}

func parseSelectorList(input string) []complexSelector {
	var list []complexSelector
	parts := splitTopLevelCommas(input)
	for _, raw := range parts {
		if sel := parseComplexSelector(raw); len(sel) > 0 {
			list = append(list, sel)
		}
	}
	return list
}

func splitTopLevelCommas(s string) []string {
	var out []string
	depthParen := 0
	depthBracket := 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			depthParen++
		case ')':
			if depthParen > 0 {
				depthParen--
			}
		case '[':
			depthBracket++
		case ']':
			if depthBracket > 0 {
				depthBracket--
			}
		case ',':
			if depthParen == 0 && depthBracket == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

func parseComplexSelector(s string) complexSelector {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var res complexSelector
	i := 0
	n := len(s)
	nextComb := combNone

	for i < n {
		comp, nextI, ok := parseCompoundSelector(s, i)
		if !ok {
			return nil
		}
		res = append(res, selectorPart{comb: nextComb, compound: comp})
		i = nextI

		sawSpace := false
		for i < n && isASCIIWhitespace(s[i]) {
			sawSpace = true
			i++
		}
		if i >= n {
			break
		}
		switch s[i] {
		case '>':
			nextComb = combChild
			i++
		case '+':
			nextComb = combAdjacentSibling
			i++
		case '~':
			nextComb = combGeneralSibling
			i++
		default:
			if !sawSpace {
				return nil
			}
			nextComb = combDescendant
		}
		for i < n && isASCIIWhitespace(s[i]) {
			i++
		}
	}
	return res
}

func parseCompoundSelector(s string, i int) (compoundSelector, int, bool) {
	var c compoundSelector
	n := len(s)
	matchedAny := false

	// Optional tag or universal '*'
	if i < n {
		if s[i] == '*' {
			c.universal = true
			i++
			matchedAny = true
		} else if isIdentStart(s[i]) {
			start := i
			for i < n && isIdentChar(s[i]) {
				i++
			}
			tagStr := s[start:i]
			atom := LookupTag(tagStr)
			if atom != TagUnknown {
				c.tag = atom
			} else {
				c.customTag = lowerASCIIString(tagStr)
			}
			matchedAny = true
		}
	}

	for i < n {
		ch := s[i]
		if ch == '#' {
			i++
			start := i
			for i < n && isIdentChar(s[i]) {
				i++
			}
			if i == start {
				return c, i, false
			}
			c.id = s[start:i]
			matchedAny = true
		} else if ch == '.' {
			i++
			start := i
			for i < n && isIdentChar(s[i]) {
				i++
			}
			if i == start {
				return c, i, false
			}
			c.classes = append(c.classes, s[start:i])
			matchedAny = true
		} else if ch == '[' {
			am, nextI, ok := parseAttrMatcher(s, i)
			if !ok {
				return c, i, false
			}
			c.attrs = append(c.attrs, am)
			i = nextI
			matchedAny = true
		} else if ch == ':' {
			i++
			if i < n && s[i] == ':' {
				// pseudo-element like ::before doesn't match DOM elements directly
				i++
			}
			start := i
			for i < n && isIdentChar(s[i]) {
				i++
			}
			name := lowerASCIIString(s[start:i])
			arg := ""
			if i < n && s[i] == '(' {
				depth := 1
				i++
				argStart := i
				for i < n && depth > 0 {
					if s[i] == '(' {
						depth++
					} else if s[i] == ')' {
						depth--
					}
					if depth > 0 {
						i++
					}
				}
				arg = s[argStart:i]
				if i < n && s[i] == ')' {
					i++
				}
			}
			c.pseudos = append(c.pseudos, pseudoMatcher{name: name, arg: arg})
			matchedAny = true
		} else {
			break
		}
	}
	return c, i, matchedAny
}

func parseAttrMatcher(s string, i int) (attrMatcher, int, bool) {
	var am attrMatcher
	n := len(s)
	if i >= n || s[i] != '[' {
		return am, i, false
	}
	i++
	for i < n && isASCIIWhitespace(s[i]) {
		i++
	}
	nameStart := i
	for i < n && isIdentChar(s[i]) {
		i++
	}
	if i == nameStart {
		return am, i, false
	}
	am.name = lowerASCIIString(s[nameStart:i])
	for i < n && isASCIIWhitespace(s[i]) {
		i++
	}
	if i < n && s[i] == ']' {
		am.op = attrExists
		return am, i + 1, true
	}
	if i >= n {
		return am, i, false
	}
	switch s[i] {
	case '=':
		am.op = attrExact
		i++
	case '~':
		if i+1 < n && s[i+1] == '=' {
			am.op = attrWord
			i += 2
		} else {
			return am, i, false
		}
	case '^':
		if i+1 < n && s[i+1] == '=' {
			am.op = attrPrefix
			i += 2
		} else {
			return am, i, false
		}
	case '$':
		if i+1 < n && s[i+1] == '=' {
			am.op = attrSuffix
			i += 2
		} else {
			return am, i, false
		}
	case '*':
		if i+1 < n && s[i+1] == '=' {
			am.op = attrSubstring
			i += 2
		} else {
			return am, i, false
		}
	case '|':
		if i+1 < n && s[i+1] == '=' {
			am.op = attrDashPrefix
			i += 2
		} else {
			return am, i, false
		}
	default:
		return am, i, false
	}
	for i < n && isASCIIWhitespace(s[i]) {
		i++
	}
	if i < n && (s[i] == '"' || s[i] == '\'') {
		q := s[i]
		i++
		valStart := i
		for i < n && s[i] != q {
			i++
		}
		am.val = s[valStart:i]
		if i < n && s[i] == q {
			i++
		}
	} else {
		valStart := i
		for i < n && s[i] != ']' && !isASCIIWhitespace(s[i]) {
			i++
		}
		am.val = s[valStart:i]
	}
	for i < n && isASCIIWhitespace(s[i]) {
		i++
	}
	if i < n && s[i] == ']' {
		return am, i + 1, true
	}
	return am, i, false
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '-'
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
