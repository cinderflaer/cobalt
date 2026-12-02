package css

import (
	"bytes"
	"strings"
)

func stripComments(src []byte) string {
	if bytes.Contains(src, []byte("<!--")) || bytes.Contains(src, []byte("-->")) {
		src = bytes.ReplaceAll(bytes.ReplaceAll(src, []byte("<!--"), nil), []byte("-->"), nil)
	}
	if !bytes.Contains(src, []byte("/*")) {
		return string(src)
	}
	out := make([]byte, 0, len(src))
	var q byte
	for i := 0; i < len(src); i++ {
		c := src[i]
		if q != 0 {
			out = append(out, c)
			if c == '\\' && i+1 < len(src) {
				i++
				out = append(out, src[i])
			} else if c == q {
				q = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			q = c
			out = append(out, c)
		} else if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			j := bytes.Index(src[i+2:], []byte("*/"))
			if j < 0 {
				break
			}
			i += j + 3
			out = append(out, ' ')
		} else {
			out = append(out, c)
		}
	}
	return string(out)
}

func isWS(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// skipString returns the index after the string starting at s[i] (a quote).
func skipString(s string, i int) int {
	q := s[i]
	i++
	for i < len(s) {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == q {
			return i + 1
		}
		i++
	}
	return len(s)
}

// matchBrace returns the index of the '}' matching the '{' at s[i], or len(s).
func matchBrace(s string, i int) int {
	depth := 0
	for ; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			i = skipString(s, i) - 1
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(s)
}

// scanPrelude scans from i to the first top-level '{', ';' or '}'.
func scanPrelude(s string, i int) (int, byte) {
	paren := 0
	for ; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			i = skipString(s, i) - 1
		case '\\':
			i++
		case '(', '[':
			paren++
		case ')', ']':
			if paren > 0 {
				paren--
			}
		case '{', ';', '}':
			if paren == 0 {
				return i, s[i]
			}
		}
	}
	return len(s), 0
}

const (
	maxRuleNestingDepth = 32
	maxStylesheetRules  = 100000
	maxDeclsPerRule     = 4096
)

type parseState struct{ order int }

// ParseStylesheet parses CSS source into a Stylesheet. It never fails; invalid
// constructs are skipped.
func ParseStylesheet(src []byte) *Stylesheet {
	s := stripComments(src)
	st := &parseState{order: 1}
	sh := &Stylesheet{}
	parseRuleList(s, st, &sh.Rules, &sh.Media, 0)
	sh.Count = st.order
	return sh
}

func parseRuleList(s string, st *parseState, rules *[]*Rule, media *[]*MediaBlock, depth int) {
	if depth > maxRuleNestingDepth {
		return
	}
	i := 0
	for i < len(s) && st.order <= maxStylesheetRules {
		for i < len(s) && isWS(s[i]) {
			i++
		}
		if i >= len(s) {
			return
		}
		if s[i] == '}' || s[i] == ';' {
			i++
			continue
		}
		if s[i] == '@' {
			j := i + 1
			for j < len(s) && (isIdentByte(s[j])) {
				j++
			}
			name := strings.ToLower(s[i+1 : j])
			end, term := scanPrelude(s, j)
			prelude := strings.TrimSpace(s[j:end])
			switch term {
			case 0:
				return
			case ';', '}':
				i = end + 1
				continue
			}
			cl := matchBrace(s, end)
			body := s[end+1 : min(cl, len(s))]
			i = cl + 1
			switch name {
			case "media":
				mb := &MediaBlock{Query: prelude, Queries: ParseMediaQueries(prelude), Order: st.order}
				st.order++
				parseRuleList(body, st, &mb.Rules, &mb.Children, depth+1)
				*media = append(*media, mb)
			case "supports":
				if !strings.HasPrefix(strings.ToLower(prelude), "not") {
					parseRuleList(body, st, rules, media, depth+1)
				}
			case "layer", "container", "document", "scope":
				parseRuleList(body, st, rules, media, depth+1)
			}
			continue
		}
		end, term := scanPrelude(s, i)
		if term != '{' {
			if term == 0 {
				return
			}
			i = end + 1
			continue
		}
		cl := matchBrace(s, end)
		body := s[end+1 : min(cl, len(s))]
		prelude := s[i:end]
		i = cl + 1
		sels := ParseSelectorList(prelude)
		if len(sels) == 0 {
			continue
		}
		*rules = append(*rules, &Rule{Selectors: sels, Decls: parseDeclarations(body), Order: st.order})
		st.order++
	}
}

func isIdentByte(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// ParseInlineStyle parses the contents of a style="" attribute.
func ParseInlineStyle(raw string) []Declaration {
	if strings.Contains(raw, "/*") {
		raw = stripComments([]byte(raw))
	}
	return parseDeclarations(raw)
}

func parseDeclarations(body string) []Declaration {
	var out []Declaration
	start := 0
	paren, brace := 0, 0
	hasBrace := false
	flush := func(end int) {
		chunk := body[start:end]
		if !hasBrace && len(out) < maxDeclsPerRule {
			if d, ok := parseDeclaration(chunk); ok {
				out = append(out, d)
			}
		}
		hasBrace = false
	}
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '"', '\'':
			i = skipString(body, i) - 1
		case '\\':
			i++
		case '(', '[':
			paren++
		case ')', ']':
			if paren > 0 {
				paren--
			}
		case '{':
			brace++
			hasBrace = true
		case '}':
			if brace > 0 {
				brace--
				if brace == 0 {
					flush(i + 1)
					start = i + 1
				}
			}
		case ';':
			if paren == 0 && brace == 0 {
				flush(i)
				start = i + 1
			}
		}
	}
	if start < len(body) {
		flush(len(body))
	}
	return out
}

func parseDeclaration(chunk string) (Declaration, bool) {
	c := strings.IndexByte(chunk, ':')
	if c <= 0 {
		return Declaration{}, false
	}
	prop := strings.TrimSpace(chunk[:c])
	val := strings.TrimSpace(chunk[c+1:])
	if prop == "" {
		return Declaration{}, false
	}
	if !strings.HasPrefix(prop, "--") {
		prop = strings.ToLower(prop)
	}
	imp := false
	if b := strings.LastIndexByte(val, '!'); b >= 0 && strings.EqualFold(strings.TrimSpace(val[b+1:]), "important") {
		imp = true
		val = strings.TrimSpace(val[:b])
	}
	if val == "" && !strings.HasPrefix(prop, "--") {
		return Declaration{}, false
	}
	return Declaration{Prop: prop, Value: val, Important: imp}, true
}

// splitTop splits s at sep outside parens/brackets/strings.
func splitTop(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			i = skipString(s, i) - 1
		case '\\':
			i++
		case '(', '[':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		default:
			if s[i] == sep && depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// splitTopWS splits on whitespace outside parens/strings.
func splitTopWS(s string) []string {
	var out []string
	depth, start := 0, -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if depth == 0 && isWS(c) {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
		switch c {
		case '"', '\'':
			i = skipString(s, i) - 1
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}

// ---- var() substitution ----

const maxVarDepth = 16

// ResolveVars substitutes var(--x[, fallback]) using lookup. It returns false if
// a variable is undefined without fallback or a cycle/depth limit is hit.
func ResolveVars(val string, lookup func(string) (string, bool)) (string, bool) {
	budget := maxVarExpansion
	return resolveVars(val, lookup, 0, &budget)
}

// maxVarExpansion caps the total bytes produced/scanned by one var() resolution so
// exponential fan-out ("billion laughs") chains cannot exhaust CPU or memory.
const maxVarExpansion = 1 << 16

func resolveVars(val string, lookup func(string) (string, bool), depth int, budget *int) (string, bool) {
	if depth > maxVarDepth {
		return "", false
	}
	*budget -= len(val) + 1
	if *budget < 0 {
		return "", false
	}
	if !strings.Contains(val, "var(") {
		return val, true
	}
	var sb strings.Builder
	for {
		i := strings.Index(val, "var(")
		if i < 0 {
			sb.WriteString(val)
			break
		}
		sb.WriteString(val[:i])
		j, d := i+4, 1
		for j < len(val) && d > 0 {
			switch val[j] {
			case '(':
				d++
			case ')':
				d--
			case '"', '\'':
				j = skipString(val, j) - 1
			}
			j++
		}
		if d != 0 {
			return "", false
		}
		inner := val[i+4 : j-1]
		name, fb := inner, ""
		hasFB := false
		if c := strings.IndexByte(inner, ','); c >= 0 {
			name, fb, hasFB = inner[:c], strings.TrimSpace(inner[c+1:]), true
		}
		name = strings.TrimSpace(name)
		if v, ok := lookup(name); ok {
			r, ok := resolveVars(v, lookup, depth+1, budget)
			if ok {
				sb.WriteString(strings.TrimSpace(r))
				val = val[j:]
				continue
			}
			if !hasFB {
				return "", false
			}
		} else if !hasFB {
			return "", false
		}
		r, ok := resolveVars(fb, lookup, depth+1, budget)
		if !ok {
			return "", false
		}
		sb.WriteString(r)
		val = val[j:]
	}
	return sb.String(), true
}
