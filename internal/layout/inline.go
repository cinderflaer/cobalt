package layout

import (
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

const (
	ascentEm  = 0.85
	contentEm = 1.1
)

type frag struct {
	atomic bool
	owner  dom.NodeID
	tid    dom.NodeID
	text   string
	lo, hi int
	x, w   float32
	A, B   float32
	bo     float32
	cs     *css.ComputedStyle
	subC   []types.DrawCmd
	subH   []types.HitRegion
}

type seg struct {
	id          dom.NodeID
	x0, x1      float32
	first, last bool
	seq         int
	link, label string
	play        string
}

type openSpan struct {
	id           dom.NodeID
	startX       float32
	first        bool
	pendingStart bool
	seq          int
	ml, bl, pl   float32
	link, label  string
	play         string
	rtail        float32 // right padding/border/margin that must still fit after content
}

type lineBuilder struct {
	c       *ctx
	x0, y   float32
	avail   float32
	pcs     *css.ComputedStyle
	frags   []frag
	segs    []seg
	open    []openSpan
	lineW   float32
	pend    bool
	pendW   float32
	pendX   float32 // extra width of spans whose start is still pending
	barrier bool
	seq     int

	baseX, baseW float32 // full line box before float avoidance
	openR        float32 // trailing extent of currently open inline spans
	lineCount    int     // lines emitted in this inline formatting context
	clamped      bool    // true once -webkit-line-clamp / line-clamp limit is reached
}

func (c *ctx) layoutInline(run []dom.NodeID, x, y, w float32, pcs *css.ComputedStyle) float32 {
	b := lineBuilder{c: c, x0: x, y: y, avail: w, pcs: pcs, barrier: true, baseX: x, baseW: w}
	b.band()
	for _, id := range run {
		if b.clamped {
			break
		}
		b.walk(id)
	}
	if !b.clamped {
		b.endLine(false)
	}
	return b.y - y
}

// band narrows the current line to the space left of / right of active floats.
func (b *lineBuilder) band() {
	if !b.c.fl.any() {
		return
	}
	lx, rx := b.c.fl.availBand(b.y, b.pcs.LineHeight, b.baseX, b.baseW)
	b.x0, b.avail = lx, max(rx-lx, 0)
}

// dropBelow moves an empty line below floats until need fits (or none remain).
func (b *lineBuilder) dropBelow(need float32) {
	for i := 0; i < 4096 && b.avail < b.baseW && need > b.avail+0.01; i++ {
		ny := b.c.fl.nextYAfter(b.y)
		if ny <= b.y {
			return
		}
		b.y = ny
		b.band()
	}
}

// wrapSafety is a right-edge margin applied inside self-clipping boxes so text
// does not wrap flush against the clip edge, where glyph rounding can slice letters.
func (b *lineBuilder) wrapSafety() float32 {
	if b.avail <= 40 || b.pcs.OverflowX == css.OverflowVisible || b.pcs.LineClamp > 0 {
		return 0
	}
	return min(max(float32(4), b.avail*0.015), b.avail*0.1)
}

func (b *lineBuilder) wraps(cs *css.ComputedStyle) bool {
	return cs.WhiteSpace == css.WhiteSpaceNormal || cs.WhiteSpace == css.WhiteSpacePreWrap
}

func (b *lineBuilder) walk(id dom.NodeID) {
	if b.clamped {
		return
	}
	c := b.c
	n := &c.doc.Nodes[id]
	switch n.Type {
	case dom.TextNode:
		b.text(id, n)
	case dom.ElementNode:
		if c.skipped(id) {
			return
		}
		cs := &c.st.Styles[id]
		if outOfFlow(cs) {
			c.abs = append(c.abs, absEntry{id: id, cont: c.cont, sx: b.x0 + b.lineW, sy: b.y})
			return
		}
		switch n.Tag {
		case dom.TagBr:
			if b.pcs.LineClamp > 0 && b.lineCount+1 >= b.pcs.LineClamp {
				b.clampFinalLine()
				return
			}
			b.endLine(true)
			if cs.Clear != css.ClearNone && b.c.fl.any() {
				if ny := b.c.fl.clearY(clearBits(cs.Clear), b.y); ny > b.y {
					b.y = ny
					b.band()
				}
			}
			return
		case dom.TagWbr:
			return
		}
		if cs.Display != css.DisplayInline || isReplaced(n.Tag) {
			b.atomic(id)
			return
		}
		real := b.openInline(id, n, cs)
		for ch := n.FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
			b.walk(ch)
		}
		b.closeInline(real, cs)
	}
}

func (b *lineBuilder) openInline(id dom.NodeID, n *dom.Node, cs *css.ComputedStyle) bool {
	c := b.c
	g := c.geomOf(cs, b.avail)
	href := ""
	if n.Tag == dom.TagA {
		href = c.attr(id, "href")
	}
	play := c.playURL(id, n)
	if play != "" {
		href = ""
	}
	if !(cs.HasBackground || hasBorder(cs) || len(cs.BoxShadows) > 0 || g.pl != 0 || g.pr != 0 || g.pt != 0 || g.pb != 0 || g.ml != 0 || g.mr != 0 || href != "" || play != "") {
		return false
	}
	b.seq++
	sp := openSpan{id: id, first: true, pendingStart: true, seq: b.seq, ml: g.ml, bl: g.bl, pl: g.pl, rtail: g.pr + g.br + g.mr}
	if href != "" {
		sp.link = ResolveURL(c.base, href)
		sp.label = c.label(id)
	}
	if play != "" {
		sp.play = play
		sp.label = c.label(id)
	}
	b.open = append(b.open, sp)
	b.openR += sp.rtail
	b.pendX += g.ml + g.bl + g.pl
	return true
}

func (b *lineBuilder) closeInline(real bool, cs *css.ComputedStyle) {
	if !real {
		return
	}
	c := b.c
	sp := b.open[len(b.open)-1]
	b.open = b.open[:len(b.open)-1]
	b.openR -= sp.rtail
	if sp.pendingStart {
		b.pendX -= sp.ml + sp.bl + sp.pl
		return
	}
	g := c.geomOf(cs, b.avail)
	b.segs = append(b.segs, seg{id: sp.id, x0: sp.startX, x1: b.lineW + g.pr + g.br, first: sp.first, last: true, seq: sp.seq, link: sp.link, label: sp.label, play: sp.play})
	b.lineW += g.pr + g.br + g.mr
}

// applyOpens positions pending inline-box starts at the current x.
func (b *lineBuilder) applyOpens() {
	for i := range b.open {
		sp := &b.open[i]
		if sp.pendingStart {
			sp.startX = b.lineW + sp.ml
			b.lineW += sp.ml + sp.bl + sp.pl
			sp.pendingStart = false
		}
	}
	b.pendX = 0
}

func (b *lineBuilder) space(cs *css.ComputedStyle) {
	if len(b.frags) == 0 || b.pend {
		return
	}
	b.pend = true
	b.pendW = spaceWidth(cs.FontSize, cs.FontWeight >= 600, cs.FontItalic, cs.Monospace)
}

func (b *lineBuilder) text(id dom.NodeID, n *dom.Node) {
	cs := &b.c.st.Styles[id]
	data := n.Data
	owner := n.Parent
	bold, italic, mono := cs.FontWeight >= 600, cs.FontItalic, cs.Monospace
	switch cs.WhiteSpace {
	case css.WhiteSpacePre, css.WhiteSpacePreWrap:
		i := 0
		for i < len(data) {
			switch data[i] {
			case '\n':
				b.endLine(true)
				i++
				continue
			case '\r':
				i++
				continue
			}
			j := i
			if cs.WhiteSpace == css.WhiteSpacePreWrap {
				if data[i] == ' ' {
					for j < len(data) && data[j] == ' ' {
						j++
					}
				} else {
					for j < len(data) && data[j] != ' ' && data[j] != '\n' && data[j] != '\r' {
						j++
					}
				}
			} else {
				for j < len(data) && data[j] != '\n' && data[j] != '\r' {
					j++
				}
			}
			b.word(owner, id, cs, data, i, j, measure(data[i:j], cs.FontSize, bold, italic, mono), data[i] != ' ')
			i = j
		}
	default:
		i := 0
		sp := false
		for i < len(data) {
			if b.clamped {
				return
			}
			if isWS(data[i]) {
				sp = true
				i++
				continue
			}
			j := i
			for j < len(data) && !isWS(data[j]) {
				j++
			}
			if isZeroWidthOnly(data[i:j]) {
				i = j
				continue
			}
			if sp {
				b.space(cs)
				sp = false
			}
			b.word(owner, id, cs, data, i, j, measure(data[i:j], cs.FontSize, bold, italic, mono), true)
			i = j
		}
		if sp && !b.clamped {
			b.space(cs)
		}
	}
}

func (b *lineBuilder) clampFinalLine() {
	const ell = "…"
	for len(b.frags) > 0 {
		f := &b.frags[len(b.frags)-1]
		if f.atomic {
			if f.x+f.w <= b.avail {
				break
			}
			b.lineW = f.x
			b.frags = b.frags[:len(b.frags)-1]
			continue
		}
		fs, bold, italic, mono := f.cs.FontSize, f.cs.FontWeight >= 600, f.cs.FontItalic, f.cs.Monospace
		ellW := measure(ell, fs, bold, italic, mono)
		availForFrag := max(b.avail-f.x, 0)
		trimmed := strings.TrimRight(f.text, " \t")
		if measure(trimmed, fs, bold, italic, mono)+ellW <= availForFrag+0.01 {
			f.text = trimmed + ell
			f.w = measure(f.text, fs, bold, italic, mono)
			b.lineW = f.x + f.w
			break
		}
		if availForFrag >= ellW || len(b.frags) == 1 {
			f.text = truncateText(trimmed+ell, availForFrag, fs, bold, italic, mono)
			f.w = measure(f.text, fs, bold, italic, mono)
			b.lineW = f.x + f.w
			break
		}
		b.lineW = f.x
		b.frags = b.frags[:len(b.frags)-1]
	}
	b.endLine(false)
	b.clamped = true
}

func (b *lineBuilder) word(owner, tid dom.NodeID, cs *css.ComputedStyle, data string, lo, hi int, w float32, canBreak bool) {
	if b.clamped {
		return
	}
	need := w + b.pendX + b.openR
	if b.pend {
		need += b.pendW
	}
	if canBreak && b.wraps(cs) {
		if len(b.frags) > 0 && b.lineW+need > b.avail+0.01-b.wrapSafety() {
			if b.pcs.LineClamp > 0 && b.lineCount+1 >= b.pcs.LineClamp {
				b.clampFinalLine()
				return
			}
			b.endLine(false)
		}
		if len(b.frags) == 0 {
			b.dropBelow(w + b.pendX + b.openR)
		}
	}
	hadSpace := b.pend && len(b.frags) > 0
	if hadSpace {
		b.lineW += b.pendW
	}
	b.pend = false
	b.applyOpens()
	x := b.lineW
	b.lineW = x + w
	if k := len(b.frags); k > 0 && !b.barrier && !b.frags[k-1].atomic && b.frags[k-1].owner == owner {
		f := &b.frags[k-1]
		if hadSpace {
			if f.tid == tid && f.lo >= 0 && f.hi < len(data) && data[f.hi] == ' ' && lo == f.hi+1 {
				f.text = data[f.lo:hi]
			} else {
				f.text = f.text + " " + data[lo:hi]
				f.lo = -1
			}
		} else {
			if f.tid == tid && f.lo >= 0 && lo == f.hi {
				f.text = data[f.lo:hi]
			} else {
				f.text += data[lo:hi]
				f.lo = -1
			}
		}
		f.hi = hi
		f.w = x + w - f.x
	} else {
		lh, fs := cs.LineHeight, cs.FontSize
		A := (lh-contentEm*fs)/2 + ascentEm*fs
		b.frags = append(b.frags, frag{owner: owner, tid: tid, text: data[lo:hi], lo: lo, hi: hi,
			x: x, w: w, A: A, B: lh - A, cs: cs})
	}
	b.barrier = false
}

func (b *lineBuilder) atomic(id dom.NodeID) {
	c := b.c
	cmd0, hit0 := len(c.cmds), len(c.hits)
	o := defOpts
	o.shrink = true
	res := c.layoutBox(id, 0, 0, b.avail, o)
	var subC []types.DrawCmd
	var subH []types.HitRegion
	if len(c.cmds) > cmd0 {
		subC = append(subC, c.cmds[cmd0:]...)
		c.cmds = c.cmds[:cmd0]
	}
	if len(c.hits) > hit0 {
		subH = append(subH, c.hits[hit0:]...)
		c.hits = c.hits[:hit0]
	}
	mw := res.ml + res.w + res.mr
	need := mw + b.pendX
	if b.pend {
		need += b.pendW
	}
	if b.wraps(b.pcs) && len(b.frags) > 0 && b.lineW+need > b.avail+0.01 {
		if b.pcs.LineClamp > 0 && b.lineCount+1 >= b.pcs.LineClamp {
			b.clampFinalLine()
			return
		}
		b.endLine(false)
	}
	if b.wraps(b.pcs) && len(b.frags) == 0 {
		b.dropBelow(mw + b.pendX)
	}
	if b.pend && len(b.frags) > 0 {
		b.lineW += b.pendW
	}
	b.pend = false
	b.applyOpens()
	x := b.lineW
	b.lineW += mw
	mbv := res.mb.sum()
	b.frags = append(b.frags, frag{atomic: true, owner: id, x: x, w: mw,
		A: res.mt + res.bo, B: res.h - res.bo + mbv, bo: res.bo, subC: subC, subH: subH, cs: &c.st.Styles[id]})
	b.barrier = true
}

func (b *lineBuilder) endLine(force bool) {
	c := b.c
	if len(b.frags) == 0 && !force {
		b.resetLine()
		return
	}
	pcs := b.pcs
	lh, fs := pcs.LineHeight, pcs.FontSize
	maxA := (lh-contentEm*fs)/2 + ascentEm*fs
	maxB := lh - maxA
	for i := range b.frags {
		maxA = max(maxA, b.frags[i].A)
		maxB = max(maxB, b.frags[i].B)
	}
	// finalize open spans for this line
	for i := range b.open {
		sp := &b.open[i]
		if sp.pendingStart {
			continue
		}
		if b.lineW > sp.startX {
			b.segs = append(b.segs, seg{id: sp.id, x0: sp.startX, x1: b.lineW, first: sp.first, seq: sp.seq, link: sp.link, label: sp.label, play: sp.play})
		}
		sp.startX = 0
		sp.first = false
	}
	var off float32
	if free := b.avail - b.lineW; free > 0 {
		switch pcs.TextAlign {
		case types.TextAlignCenter:
			off = free / 2
		case types.TextAlignRight:
			off = free
		}
	}
	lineH := maxA + maxB
	baseline := b.y + maxA
	// order segments by open sequence
	for i := 1; i < len(b.segs); i++ {
		s := b.segs[i]
		j := i - 1
		for j >= 0 && b.segs[j].seq > s.seq {
			b.segs[j+1] = b.segs[j]
			j--
		}
		b.segs[j+1] = s
	}
	var buf [5]types.DrawCmd
	for _, s := range b.segs {
		scs := &c.st.Styles[s.id]
		if !scs.HasBackground && !hasBorder(scs) && len(scs.BoxShadows) == 0 {
			continue
		}
		g := c.geomOf(scs, b.avail)
		r := types.Rect{X: b.x0 + off + s.x0, Y: baseline - ascentEm*scs.FontSize - g.pt - g.bt,
			W: s.x1 - s.x0, H: contentEm*scs.FontSize + g.pt + g.pb + g.bt + g.bb}
		c.cmds = append(c.cmds, c.visual(buf[:0], r, scs, s.first, s.last)...)
	}
	if b.pcs.TextOverflow == css.TextOverflowEllipsis && b.pcs.OverflowX != css.OverflowVisible &&
		b.pcs.WhiteSpace == css.WhiteSpaceNowrap && b.lineW > b.avail {
		for i := range b.frags {
			f := &b.frags[i]
			if f.atomic || f.x+f.w <= b.avail {
				continue
			}
			fs, bold, italic, mono := f.cs.FontSize, f.cs.FontWeight >= 600, f.cs.FontItalic, f.cs.Monospace
			f.text = truncateText(f.text, max(b.avail-f.x, 0), fs, bold, italic, mono)
			f.w = measure(f.text, fs, bold, italic, mono)
		}
	}
	for i := range b.frags {
		f := &b.frags[i]
		if !f.atomic {
			c.emitText(types.Rect{X: b.x0 + off + f.x, Y: baseline - f.A, W: f.w, H: f.cs.LineHeight}, f.text, f.cs, true)
			continue
		}
		dx, dy := b.x0+off+f.x, baseline-f.bo
		for _, cm := range f.subC {
			cm.Rect.X += dx
			cm.Rect.Y += dy
			c.cmds = append(c.cmds, cm)
		}
		for _, h := range f.subH {
			h.Rect.X += dx
			h.Rect.Y += dy
			c.hits = append(c.hits, h)
		}
	}
	for _, s := range b.segs {
		if (s.link == "" && s.play == "") || s.x1 <= s.x0 || c.st.Styles[s.id].Visibility != css.VisibilityVisible {
			continue
		}
		hr := types.HitRegion{ID: "link-" + strconv.Itoa(int(s.id)), Kind: types.HitLink,
			Rect: types.Rect{X: b.x0 + off + s.x0, Y: b.y, W: s.x1 - s.x0, H: lineH},
			Href: s.link, Label: s.label}
		if s.play != "" {
			hr.ID, hr.Kind, hr.Href, hr.MediaURL = "play-"+strconv.Itoa(int(s.id)), types.HitVideo, "", s.play
		}
		c.hits = append(c.hits, hr)
	}
	c.lineN++
	b.lineCount++
	c.baseY = baseline
	b.y += lineH
	b.resetLine()
}

func (b *lineBuilder) resetLine() {
	for i := range b.frags {
		b.frags[i] = frag{}
	}
	b.frags = b.frags[:0]
	b.segs = b.segs[:0]
	b.lineW = 0
	b.pend = false
	b.barrier = true
	b.band()
}
