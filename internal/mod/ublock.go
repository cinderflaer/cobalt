package mod

import (
	"strings"
	"sync"

	"github.com/cinderflaer/cobalt/internal/types"
)

// FilterRequest describes a network request to be checked against filter rules.
type FilterRequest struct {
	URL          string
	PageURL      string
	ResourceType string
}

// FilterMatch is the result of matching a request.
type FilterMatch struct {
	Blocked   bool
	Exception bool // an @@ rule matched and prevented blocking
	Rule      string
}

// Resource type bits.
const (
	rtScript uint32 = 1 << iota
	rtImage
	rtStylesheet
	rtXHR
	rtSubdocument
	rtPing
	rtFont
	rtMedia
	rtOther
	rtDocument
	rtObject
	rtWebsocket
)

var typeNames = map[string]uint32{
	"script": rtScript, "image": rtImage, "stylesheet": rtStylesheet, "css": rtStylesheet,
	"xmlhttprequest": rtXHR, "xhr": rtXHR, "subdocument": rtSubdocument, "frame": rtSubdocument,
	"ping": rtPing, "beacon": rtPing, "font": rtFont, "media": rtMedia, "other": rtOther,
	"object": rtObject, "websocket": rtWebsocket, "document": rtDocument, "doc": rtDocument,
}

func normalizeType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "script":
		return "script"
	case "image", "img":
		return "image"
	case "style", "stylesheet", "css":
		return "stylesheet"
	case "xhr", "xmlhttprequest", "fetch", "empty":
		return "xmlhttprequest"
	case "iframe", "frame", "subdocument", "sub_frame":
		return "subdocument"
	case "ping", "beacon":
		return "ping"
	case "font":
		return "font"
	case "audio", "video", "track", "media":
		return "media"
	case "document", "main_frame":
		return "document"
	case "object", "embed":
		return "object"
	case "websocket":
		return "websocket"
	case "other":
		return "other"
	}
	return ""
}

// FilterRequestFromContext builds a FilterRequest from a mod hook context.
func FilterRequestFromContext(ctx *types.ModHookContext) FilterRequest {
	var r FilterRequest
	if ctx == nil {
		return r
	}
	r.URL = ctx.URL
	if v := ctx.Metadata["page_url"]; v != "" {
		r.PageURL = v
	} else if v := ctx.Metadata["initiator"]; v != "" {
		r.PageURL = v
	} else if ctx.Headers != nil {
		r.PageURL = ctx.Headers.Get("Referer")
	}
	if t := normalizeType(ctx.Metadata["resource_type"]); t != "" {
		r.ResourceType = t
	} else if ctx.Headers != nil {
		if t := normalizeType(ctx.Headers.Get("Sec-Fetch-Dest")); t != "" {
			r.ResourceType = t
		} else if a := strings.ToLower(ctx.Headers.Get("Accept")); a != "" {
			switch {
			case strings.Contains(a, "text/css"):
				r.ResourceType = "stylesheet"
			case strings.HasPrefix(a, "image/"):
				r.ResourceType = "image"
			case strings.Contains(a, "javascript"):
				r.ResourceType = "script"
			}
		}
	}
	if r.ResourceType == "" {
		r.ResourceType = typeFromExt(r.URL)
	}
	return r
}

func typeFromExt(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	slash := strings.LastIndexByte(u, '/')
	dot := strings.LastIndexByte(u, '.')
	if dot < 0 || dot < slash {
		return ""
	}
	switch strings.ToLower(u[dot+1:]) {
	case "js", "mjs":
		return "script"
	case "css":
		return "stylesheet"
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "avif", "bmp":
		return "image"
	case "woff", "woff2", "ttf", "otf", "eot":
		return "font"
	case "mp4", "webm", "mp3", "ogg", "wav", "m4a":
		return "media"
	case "html", "htm":
		return "document"
	}
	return ""
}

type netRule struct {
	raw         string
	segs        []string
	hostAnchor  bool
	leftAnchor  bool
	rightAnchor bool
	exception   bool
	important   bool
	typeInc     uint32
	typeExc     uint32
	party       int8 // 0 any, 1 third-party only, 2 first-party only
	domInc      []string
	domExc      []string
}

type ruleIndex struct {
	domains  map[string][]*netRule
	tokens   map[string][]*netRule
	fallback []*netRule
	n        int
}

func newRuleIndex() ruleIndex {
	return ruleIndex{domains: map[string][]*netRule{}, tokens: map[string][]*netRule{}}
}

type cosRule struct {
	sel string
	inc []string
	exc []string
}

// FilterEngine holds parsed filter rules. Parse takes a write lock; matching
// takes a read lock, so a FilterEngine is safe for concurrent use.
type FilterEngine struct {
	mu sync.RWMutex

	block, imp, exc ruleIndex

	cosGeneric    []string              // unrestricted generic selectors
	cosRestricted []*cosRule            // generic with only ~domain exclusions
	cosByDomain   map[string][]*cosRule // keyed by included domain
	cosExcGlobal  map[string]struct{}
	cosExcDomain  map[string][]string
	genericCSS    string
	cosCount      int
	count         int
}

// NewFilterEngine returns an empty engine.
func NewFilterEngine() *FilterEngine {
	return &FilterEngine{
		block: newRuleIndex(), imp: newRuleIndex(), exc: newRuleIndex(),
		cosByDomain:  map[string][]*cosRule{},
		cosExcGlobal: map[string]struct{}{},
		cosExcDomain: map[string][]string{},
	}
}

func (e *FilterEngine) HasNetworkRules() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.block.n+e.imp.n+e.exc.n > 0
}

func (e *FilterEngine) HasCosmeticRules() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cosCount > 0
}

func (e *FilterEngine) RuleCount() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.count
}

// Parse adds the rules in text (EasyList / uBlock Origin syntax) to the engine.
func (e *FilterEngine) Parse(text string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, line := range strings.Split(text, "\n") {
		if e.count >= maxFilterRules {
			break
		}
		if len(line) > maxFilterLineLen {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '!' || (line[0] == '[' && strings.HasSuffix(line, "]")) {
			continue
		}
		if e.parseCosmetic(line) {
			continue
		}
		e.parseNetwork(line)
	}
	e.rebuildGenericCSS()
}

// Filter list limits (hostile lists must not exhaust memory or CPU).
const (
	maxFilterRules   = 500000
	maxFilterLineLen = 4096
	maxPatternSegs   = 32
)

func splitDomains(s, sep string) (inc, exc []string) {
	for _, d := range strings.Split(s, sep) {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		if d[0] == '~' {
			if len(d) > 1 {
				exc = append(exc, d[1:])
			}
		} else {
			inc = append(inc, d)
		}
	}
	return
}

func (e *FilterEngine) parseCosmetic(line string) bool {
	idx := strings.Index(line, "#")
	if idx < 0 {
		return false
	}
	var exception bool
	var sel string
	rest := line[idx:]
	switch {
	case strings.HasPrefix(rest, "##"):
		sel = rest[2:]
	case strings.HasPrefix(rest, "#@#"):
		exception = true
		sel = rest[3:]
	case strings.HasPrefix(rest, "#?#"), strings.HasPrefix(rest, "#$#"), strings.HasPrefix(rest, "#@?#"), strings.HasPrefix(rest, "#@$#"):
		return true // unsupported cosmetic flavours: swallow
	default:
		return false
	}
	domPart := line[:idx]
	if strings.ContainsAny(domPart, "/ $*") {
		return false
	}
	sel = strings.TrimSpace(sel)
	if sel == "" {
		return true
	}
	if strings.HasPrefix(sel, "+js(") || strings.Contains(sel, ":xpath(") || strings.Contains(sel, ":matches-") ||
		strings.Contains(sel, ":has-text(") || strings.Contains(sel, ":style(") || strings.Contains(sel, ":remove(") ||
		strings.ContainsAny(sel, "{}<\\") || strings.Contains(sel, "/*") || strings.Contains(sel, "@") {
		return true // could break out of the generated CSS rule
	}
	inc, exc := splitDomains(domPart, ",")
	e.count++
	if exception {
		if len(inc) == 0 {
			e.cosExcGlobal[sel] = struct{}{}
		}
		for _, d := range inc {
			e.cosExcDomain[d] = append(e.cosExcDomain[d], sel)
		}
		e.cosCount++
		return true
	}
	e.cosCount++
	switch {
	case len(inc) == 0 && len(exc) == 0:
		e.cosGeneric = append(e.cosGeneric, sel)
	case len(inc) == 0:
		e.cosRestricted = append(e.cosRestricted, &cosRule{sel: sel, exc: exc})
	default:
		r := &cosRule{sel: sel, inc: inc, exc: exc}
		for _, d := range inc {
			e.cosByDomain[d] = append(e.cosByDomain[d], r)
		}
	}
	return true
}

func (e *FilterEngine) rebuildGenericCSS() {
	var sels []string
	seen := map[string]struct{}{}
	for _, s := range e.cosGeneric {
		if _, bad := e.cosExcGlobal[s]; bad {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		sels = append(sels, s)
	}
	e.genericCSS = cssFor(sels)
}

func cssFor(sels []string) string {
	if len(sels) == 0 {
		return ""
	}
	return strings.Join(sels, ", ") + " { display: none !important; }"
}

// hostOf returns the lowercase host of a URL (without port/userinfo).
func hostOf(u string) string {
	hs, he := hostRange(u)
	return strings.ToLower(u[hs:he])
}

func hostRange(u string) (int, int) {
	hs := 0
	if i := strings.Index(u, "://"); i >= 0 && i < 10 {
		hs = i + 3
	} else if strings.HasPrefix(u, "//") {
		hs = 2
	}
	end := len(u)
	for i := hs; i < len(u); i++ {
		if c := u[i]; c == '/' || c == '?' || c == '#' {
			end = i
			break
		}
	}
	if at := strings.LastIndexByte(u[hs:end], '@'); at >= 0 {
		hs += at + 1
	}
	he := end
	if u[hs:end] != "" && u[hs] == '[' { // IPv6
		if c := strings.IndexByte(u[hs:end], ']'); c >= 0 {
			return hs, hs + c + 1
		}
	}
	if c := strings.LastIndexByte(u[hs:end], ':'); c >= 0 {
		he = hs + c
	}
	return hs, he
}

func hostMatches(host, dom string) bool {
	if len(host) < len(dom) || host[len(host)-len(dom):] != dom {
		return false
	}
	return len(host) == len(dom) || host[len(host)-len(dom)-1] == '.'
}

var secondLevel = map[string]struct{}{"co": {}, "com": {}, "org": {}, "net": {}, "gov": {}, "edu": {}, "ac": {}}

// registrable returns an approximation of the registrable domain of host.
func registrable(host string) string {
	last := strings.LastIndexByte(host, '.')
	if last < 0 {
		return host
	}
	prev := strings.LastIndexByte(host[:last], '.')
	if prev < 0 {
		return host
	}
	if last-prev-1 <= 3 && len(host)-last-1 == 2 {
		if _, ok := secondLevel[host[prev+1:last]]; ok {
			if p2 := strings.LastIndexByte(host[:prev], '.'); p2 >= 0 {
				return host[p2+1:]
			}
			return host
		}
	}
	return host[prev+1:]
}

func isHostChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.'
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

func isSep(c byte) bool {
	return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' || c == '%')
}

func (e *FilterEngine) parseNetwork(line string) {
	r := &netRule{raw: line}
	body := line
	if strings.HasPrefix(body, "@@") {
		r.exception = true
		body = body[2:]
	}
	var opts string
	if i := strings.LastIndexByte(body, '$'); i >= 0 {
		opts = body[i+1:]
		body = body[:i]
	}
	if strings.HasPrefix(body, "/") && strings.HasSuffix(body, "/") && len(body) > 1 {
		return // regex rules unsupported
	}
	if opts != "" && !r.parseOptions(opts) {
		return
	}
	body = strings.ToLower(body)
	switch {
	case strings.HasPrefix(body, "||"):
		r.hostAnchor = true
		body = body[2:]
	case strings.HasPrefix(body, "|"):
		r.leftAnchor = true
		body = body[1:]
	}
	if strings.HasSuffix(body, "|") {
		r.rightAnchor = true
		body = body[:len(body)-1]
	}
	if !r.rightAnchor {
		body = strings.TrimRight(body, "*")
	}
	if !r.hostAnchor && !r.leftAnchor {
		body = strings.TrimLeft(body, "*")
	}
	if body == "" && opts == "" {
		return
	}
	r.segs = strings.Split(body, "*")
	if len(r.segs) > maxPatternSegs {
		return
	}

	idx := &e.block
	switch {
	case r.exception:
		idx = &e.exc
	case r.important:
		idx = &e.imp
	}
	idx.n++
	e.count++

	if r.hostAnchor {
		if key := domainKey(body); key != "" {
			idx.domains[key] = append(idx.domains[key], r)
			return
		}
	}
	if tok := bestToken(body, r.leftAnchor || r.hostAnchor, r.rightAnchor); tok != "" {
		idx.tokens[tok] = append(idx.tokens[tok], r)
		return
	}
	idx.fallback = append(idx.fallback, r)
}

// domainKey returns the leading domain of a ||-anchored body when it is
// terminated by a separator-ish character, else "".
func domainKey(body string) string {
	i := 0
	for i < len(body) && isHostChar(body[i]) {
		i++
	}
	if i == 0 || i == len(body) {
		return ""
	}
	switch body[i] {
	case '^', '/', ':', '?':
		return strings.Trim(body[:i], ".")
	}
	return ""
}

func bestToken(body string, leftEdge, rightEdge bool) string {
	best := ""
	for i := 0; i < len(body); {
		if !isAlnum(body[i]) {
			i++
			continue
		}
		j := i
		for j < len(body) && isAlnum(body[j]) {
			j++
		}
		leftOK := (i == 0 && leftEdge) || (i > 0 && body[i-1] != '*')
		rightOK := (j == len(body) && rightEdge) || (j < len(body) && body[j] != '*')
		if leftOK && rightOK && j-i >= 3 && j-i > len(best) {
			best = body[i:j]
		}
		i = j
	}
	return best
}

func (r *netRule) parseOptions(opts string) bool {
	for _, o := range strings.Split(opts, ",") {
		o = strings.ToLower(strings.TrimSpace(o))
		if o == "" {
			continue
		}
		neg := false
		name := o
		if name[0] == '~' {
			neg = true
			name = name[1:]
		}
		switch {
		case name == "third-party" || name == "3p":
			r.party = 1
			if neg {
				r.party = 2
			}
		case name == "first-party" || name == "1p":
			r.party = 2
			if neg {
				r.party = 1
			}
		case name == "important":
			r.important = true
		case name == "all":
		case strings.HasPrefix(name, "domain="):
			r.domInc, r.domExc = splitDomains(name[7:], "|")
		default:
			bit, ok := typeNames[name]
			if !ok {
				return false // unsupported option: drop rule
			}
			if neg {
				r.typeExc |= bit
			} else {
				r.typeInc |= bit
			}
		}
	}
	return true
}

type reqCtx struct {
	s        string // lowercased URL
	hs, he   int
	typ      uint32
	pageHost string
	third    bool
}

func lowerFast(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			return strings.ToLower(s)
		}
	}
	return s
}

func (r *netRule) optionsOK(c *reqCtx) bool {
	if r.typeInc != 0 && c.typ&r.typeInc == 0 {
		return false
	}
	if c.typ&r.typeExc != 0 {
		return false
	}
	if r.party == 1 && !c.third || r.party == 2 && c.third {
		return false
	}
	if len(r.domInc) > 0 || len(r.domExc) > 0 {
		for _, d := range r.domExc {
			if c.pageHost != "" && hostMatches(c.pageHost, d) {
				return false
			}
		}
		if len(r.domInc) > 0 {
			ok := false
			for _, d := range r.domInc {
				if c.pageHost != "" && hostMatches(c.pageHost, d) {
					ok = true
					break
				}
			}
			if !ok {
				return false
			}
		}
	}
	return true
}

func matchSeg(seg, s string, p int) (int, bool) {
	for i := 0; i < len(seg); i++ {
		ch := seg[i]
		if ch == '^' {
			if p == len(s) {
				continue
			}
			if !isSep(s[p]) {
				return 0, false
			}
			p++
		} else {
			if p >= len(s) || s[p] != ch {
				return 0, false
			}
			p++
		}
	}
	return p, true
}

// matchFrom matches wildcard-separated segments greedily (leftmost match per
// segment is always optimal), so cost is O(len(segs) * len(s)) rather than
// the exponential/polynomial blowup of full backtracking.
func matchFrom(segs []string, i int, s string, pos int, anchored, right bool) bool {
	for ; i < len(segs); i++ {
		last := i == len(segs)-1
		found := false
		for p := pos; p <= len(s); p++ {
			if end, ok := matchSeg(segs[i], s, p); ok && (!last || !right || end == len(s)) {
				pos, found = end, true
				break
			}
			if anchored {
				break
			}
		}
		if !found {
			return false
		}
		anchored = false
	}
	return true
}

func (r *netRule) matchPattern(c *reqCtx, start int) bool {
	s := c.s
	switch {
	case start >= 0:
		return matchFrom(r.segs, 0, s, start, true, r.rightAnchor)
	case r.hostAnchor:
		if matchFrom(r.segs, 0, s, c.hs, true, r.rightAnchor) {
			return true
		}
		for p := c.hs; p < c.he; p++ {
			if s[p] == '.' && matchFrom(r.segs, 0, s, p+1, true, r.rightAnchor) {
				return true
			}
		}
		return false
	case r.leftAnchor:
		return matchFrom(r.segs, 0, s, 0, true, r.rightAnchor)
	}
	return matchFrom(r.segs, 0, s, 0, false, r.rightAnchor)
}

func (r *netRule) matches(c *reqCtx, start int) bool {
	return r.optionsOK(c) && r.matchPattern(c, start)
}

func (idx *ruleIndex) find(c *reqCtx) *netRule {
	if idx.n == 0 {
		return nil
	}
	s := c.s
	if len(idx.domains) > 0 {
		p := c.hs
		for p <= c.he {
			if rules, ok := idx.domains[s[p:c.he]]; ok {
				for _, r := range rules {
					if r.matches(c, p) {
						return r
					}
				}
			}
			q := strings.IndexByte(s[p:c.he], '.')
			if q < 0 {
				break
			}
			p += q + 1
		}
	}
	if len(idx.tokens) > 0 {
		for i := 0; i < len(s); {
			if !isAlnum(s[i]) {
				i++
				continue
			}
			j := i
			for j < len(s) && isAlnum(s[j]) {
				j++
			}
			if j-i >= 3 {
				if rules, ok := idx.tokens[s[i:j]]; ok {
					for _, r := range rules {
						if r.matches(c, -1) {
							return r
						}
					}
				}
			}
			i = j
		}
	}
	for _, r := range idx.fallback {
		if r.matches(c, -1) {
			return r
		}
	}
	return nil
}

// MatchRequest checks req against the rules. Precedence: $important block >
// @@ exception > normal block.
func (e *FilterEngine) MatchRequest(req FilterRequest) FilterMatch {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.block.n+e.imp.n+e.exc.n == 0 || req.URL == "" {
		return FilterMatch{}
	}
	var c reqCtx
	c.s = lowerFast(req.URL)
	c.hs, c.he = hostRange(c.s)
	switch normalizeType(req.ResourceType) {
	case "script":
		c.typ = rtScript
	case "image":
		c.typ = rtImage
	case "stylesheet":
		c.typ = rtStylesheet
	case "xmlhttprequest":
		c.typ = rtXHR
	case "subdocument":
		c.typ = rtSubdocument
	case "ping":
		c.typ = rtPing
	case "font":
		c.typ = rtFont
	case "media":
		c.typ = rtMedia
	case "other":
		c.typ = rtOther
	case "document":
		c.typ = rtDocument
	case "object":
		c.typ = rtObject
	case "websocket":
		c.typ = rtWebsocket
	}
	if req.PageURL != "" {
		c.pageHost = hostOf(req.PageURL)
		if c.pageHost != "" {
			c.third = registrable(c.pageHost) != registrable(c.s[c.hs:c.he])
		}
	}
	blk := e.block.find(&c)
	imp := e.imp.find(&c)
	if imp != nil {
		return FilterMatch{Blocked: true, Rule: imp.raw}
	}
	if blk == nil {
		return FilterMatch{}
	}
	if ex := e.exc.find(&c); ex != nil {
		return FilterMatch{Exception: true, Rule: ex.raw}
	}
	return FilterMatch{Blocked: true, Rule: blk.raw}
}

// CosmeticCSS returns one CSS rule hiding all selectors that apply to pageURL.
func (e *FilterEngine) CosmeticCSS(pageURL string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.cosCount == 0 {
		return ""
	}
	host := ""
	if pageURL != "" {
		host = hostOf(pageURL)
	}
	// Collect domain exceptions and domain-specific rules by walking labels.
	var excl map[string]struct{}
	var sels []string
	seen := map[string]struct{}{}
	add := func(sel string) {
		if _, ok := seen[sel]; ok {
			return
		}
		seen[sel] = struct{}{}
		sels = append(sels, sel)
	}
	if host != "" {
		for p := 0; p <= len(host); {
			key := host[p:]
			for _, s := range e.cosExcDomain[key] {
				if excl == nil {
					excl = map[string]struct{}{}
				}
				excl[s] = struct{}{}
			}
			q := strings.IndexByte(host[p:], '.')
			if q < 0 {
				break
			}
			p += q + 1
		}
	}
	if excl == nil && len(e.cosRestricted) == 0 && (host == "" || len(e.cosByDomain) == 0) {
		return e.genericCSS
	}
	for _, s := range e.cosGeneric {
		if _, bad := e.cosExcGlobal[s]; bad {
			continue
		}
		if _, bad := excl[s]; bad {
			continue
		}
		add(s)
	}
	applies := func(r *cosRule) bool {
		for _, d := range r.exc {
			if host != "" && hostMatches(host, d) {
				return false
			}
		}
		if len(r.inc) == 0 {
			return true
		}
		for _, d := range r.inc {
			if host != "" && hostMatches(host, d) {
				return true
			}
		}
		return false
	}
	ok := func(r *cosRule) bool {
		if _, bad := e.cosExcGlobal[r.sel]; bad {
			return false
		}
		if _, bad := excl[r.sel]; bad {
			return false
		}
		return applies(r)
	}
	for _, r := range e.cosRestricted {
		if ok(r) {
			add(r.sel)
		}
	}
	if host != "" {
		for p := 0; p <= len(host); {
			for _, r := range e.cosByDomain[host[p:]] {
				if ok(r) {
					add(r.sel)
				}
			}
			q := strings.IndexByte(host[p:], '.')
			if q < 0 {
				break
			}
			p += q + 1
		}
	}
	return cssFor(sels)
}
