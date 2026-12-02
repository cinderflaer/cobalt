package mod

import "strings"

// GlobPattern is a pre-compiled URL glob. '*' matches any sequence of
// characters (including '/'), '?' matches any single character.
type GlobPattern struct {
	raw      string
	matchAll bool
	hasQ     bool
	parts    []string // literal segments split on '*' (no '?' mode)
	anchorL  bool     // pattern does not start with '*'
	anchorR  bool     // pattern does not end with '*'
	runes    []rune   // used in '?' mode
}

// CompileGlob pre-compiles a glob pattern.
func CompileGlob(pattern string) *GlobPattern {
	g := &GlobPattern{raw: pattern}
	if pattern == "*" || pattern == "<all_urls>" {
		g.matchAll = true
		return g
	}
	if strings.ContainsRune(pattern, '?') {
		g.hasQ = true
		g.runes = []rune(pattern)
		return g
	}
	g.parts = strings.Split(pattern, "*")
	g.anchorL = !strings.HasPrefix(pattern, "*")
	g.anchorR = !strings.HasSuffix(pattern, "*")
	return g
}

// Pattern returns the original pattern text.
func (g *GlobPattern) Pattern() string { return g.raw }

// Match reports whether url matches the pattern.
func (g *GlobPattern) Match(url string) bool {
	if g == nil {
		return false
	}
	if g.matchAll {
		return true
	}
	if g.hasQ {
		return matchRunes(g.runes, []rune(url))
	}
	parts := g.parts
	if len(parts) == 1 { // no wildcard
		return url == parts[0]
	}
	s := url
	first, last := parts[0], parts[len(parts)-1]
	if g.anchorL {
		if !strings.HasPrefix(s, first) {
			return false
		}
		s = s[len(first):]
	}
	if g.anchorR {
		if len(s) < len(last) || !strings.HasSuffix(s, last) {
			return false
		}
		s = s[:len(s)-len(last)]
	}
	for i := 1; i < len(parts)-1; i++ {
		p := parts[i]
		if p == "" {
			continue
		}
		idx := strings.Index(s, p)
		if idx < 0 {
			return false
		}
		s = s[idx+len(p):]
	}
	return true
}

// matchRunes is a linear-backtracking-free (single star pointer) wildcard matcher.
func matchRunes(p, s []rune) bool {
	pi, si := 0, 0
	star, mark := -1, 0
	for si < len(s) {
		switch {
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, si
			pi++
		case pi < len(p) && (p[pi] == '?' || p[pi] == s[si]):
			pi++
			si++
		case star >= 0:
			pi = star + 1
			mark++
			si = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// MatchGlob compiles and matches in one call.
func MatchGlob(pattern, url string) bool { return CompileGlob(pattern).Match(url) }
