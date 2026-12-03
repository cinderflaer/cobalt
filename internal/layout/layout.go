package layout

import (
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

const opNoop types.DrawOp = 255

// margins tracks a pending collapsible margin (largest positive, most negative).
type margins struct{ pos, neg float32 }

func (m *margins) add(v float32) {
	if v >= 0 {
		if v > m.pos {
			m.pos = v
		}
	} else if v < m.neg {
		m.neg = v
	}
}
func (m *margins) merge(o margins) { m.add(o.pos); m.add(o.neg) }
func (m margins) sum() float32     { return m.pos + m.neg }

type geom struct {
	ml, mr, mt, mb         float32
	pl, pr, pt, pb         float32
	bl, br, bt, bb         float32
	mlAuto, mrAuto         bool
	mtAuto, mbAuto         bool
}

type boxRef struct {
	base     int // first reserved slot or -1
	clip     bool
	clipPad  float32 // extra horizontal clip allowance for auto-width text-only boxes
	visCount int     // number of reserved visual slots after the marker slot
}

type boxOpts struct {
	forceW, forceH float32 // border-box outer sizes; <0 means unset
	shrink         bool
	bfc            bool
	noMargins      bool
}

var defOpts = boxOpts{forceW: -1, forceH: -1}

type boxRes struct {
	h, w, x, y float32 // border-box height/width/left/top
	ml, mr, mt float32
	mb         margins
	ref        boxRef
	bo         float32 // baseline offset from border-box top
}

type container struct{}

type absEntry struct {
	id     dom.NodeID
	cont   *container
	sx, sy float32
}

type ctx struct {
	doc    *dom.Document
	st     *css.StyleTree
	base   string
	vw, vh float32

	cmds  []types.DrawCmd
	hits  []types.HitRegion
	alpha float32

	abs  []absEntry
	cont *container

	liNum int
	lineN int
	baseY float32

	minC, maxC []float32
	hb         []uint8

	fl        floatState // floats of the current block formatting context
	clipDepth int        // number of enclosing clipping boxes
	eng       *Engine    // owning engine (image cache); may be nil
}

func newCtx(doc *dom.Document, st *css.StyleTree, base string, vw, vh float32) *ctx {
	n := len(doc.Nodes)
	c := &ctx{doc: doc, st: st, base: base, vw: vw, vh: vh, alpha: 1}
	c.cmds = make([]types.DrawCmd, 0, 64+n*2)
	c.hits = make([]types.HitRegion, 0, 16)
	c.minC = make([]float32, n)
	c.maxC = make([]float32, n)
	for i := range c.minC {
		c.minC[i] = -1
		c.maxC[i] = -1
	}
	c.hb = make([]uint8, n)
	return c
}

func (c *ctx) res(l css.Length, cont float32, cs *css.ComputedStyle) float32 {
	return l.Resolve(cont, cs.FontSize, 16, c.vw, c.vh)
}

func (c *ctx) geomOf(cs *css.ComputedStyle, cont float32) geom {
	r := func(l css.Length) float32 { return l.Resolve(cont, cs.FontSize, 16, c.vw, c.vh) }
	g := geom{
		ml: r(cs.MarginLeft), mr: r(cs.MarginRight), mt: r(cs.MarginTop), mb: r(cs.MarginBottom),
		pl: max(r(cs.PaddingLeft), 0), pr: max(r(cs.PaddingRight), 0), pt: max(r(cs.PaddingTop), 0), pb: max(r(cs.PaddingBottom), 0),
		bl: cs.BorderLeftWidth, br: cs.BorderRightWidth, bt: cs.BorderTopWidth, bb: cs.BorderBottomWidth,
		mlAuto: cs.MarginLeft.IsAuto(), mrAuto: cs.MarginRight.IsAuto(),
		mtAuto: cs.MarginTop.IsAuto(), mbAuto: cs.MarginBottom.IsAuto(),
	}
	return g
}

// ---------------------------------------------------------------- node classes

func isReplaced(t dom.TagAtom) bool {
	switch t {
	case dom.TagImg, dom.TagInput, dom.TagButton, dom.TagTextarea, dom.TagSelect,
		dom.TagIframe, dom.TagVideo, dom.TagAudio, dom.TagCanvas, dom.TagSvg, dom.TagEmbed, dom.TagObject:
		return true
	}
	return false
}

func (c *ctx) attr(id dom.NodeID, name string) string { return c.doc.Attr(id, name) }

// skipped reports whether the node generates no box at all.
func (c *ctx) skipped(id dom.NodeID) bool {
	n := &c.doc.Nodes[id]
	if n.Removed {
		return true
	}
	if n.Type == dom.ElementNode {
		cs := &c.st.Styles[id]
		if cs.Display == css.DisplayNone {
			return true
		}
		if n.Tag == dom.TagInput && strings.EqualFold(c.attr(id, "type"), "hidden") {
			return true
		}
	}
	return false
}

func outOfFlow(cs *css.ComputedStyle) bool {
	return cs.Position == css.PositionAbsolute || cs.Position == css.PositionFixed
}

func (c *ctx) isBlock(id dom.NodeID) bool {
	cs := &c.st.Styles[id]
	switch cs.Display {
	case css.DisplayBlock, css.DisplayListItem, css.DisplayFlex, css.DisplayGrid, css.DisplayTable,
		css.DisplayTableRow, css.DisplayTableRowGroup, css.DisplayTableCell:
		return true
	case css.DisplayInline:
		return c.inlineHasBlock(id)
	}
	return false
}

func (c *ctx) inlineHasBlock(id dom.NodeID) bool {
	if v := c.hb[id]; v != 0 {
		return v == 2
	}
	res := false
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Type != dom.ElementNode || c.skipped(ch) || outOfFlow(&c.st.Styles[ch]) {
			continue
		}
		if isReplaced(cn.Tag) {
			continue
		}
		if c.isBlock(ch) {
			res = true
			break
		}
	}
	if res {
		c.hb[id] = 2
	} else {
		c.hb[id] = 1
	}
	return res
}

func isBFC(cs *css.ComputedStyle) bool {
	return cs.OverflowX != css.OverflowVisible || cs.OverflowY != css.OverflowVisible || outOfFlow(cs) || cs.Float != css.FloatNone
}

func (c *ctx) canCollapse(cs *css.ComputedStyle, n *dom.Node) bool {
	if cs.Display != css.DisplayBlock && cs.Display != css.DisplayListItem {
		return false
	}
	return !isBFC(cs) && !isReplaced(n.Tag)
}

func (c *ctx) firstBlockChild(id dom.NodeID) dom.NodeID {
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Removed {
			continue
		}
		if cn.Type == dom.TextNode {
			if isBlank(cn.Data) {
				continue
			}
			return dom.NoNode
		}
		if cn.Type != dom.ElementNode || c.skipped(ch) || outOfFlow(&c.st.Styles[ch]) {
			continue
		}
		if c.isBlock(ch) {
			return ch
		}
		return dom.NoNode
	}
	return dom.NoNode
}

func (c *ctx) hasFlowContent(id dom.NodeID) bool {
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Removed {
			continue
		}
		if cn.Type == dom.TextNode {
			if !isBlank(cn.Data) {
				return true
			}
			continue
		}
		if cn.Type != dom.ElementNode || c.skipped(ch) || outOfFlow(&c.st.Styles[ch]) {
			continue
		}
		return true
	}
	return false
}

func (c *ctx) isEmptyBox(id dom.NodeID, cs *css.ComputedStyle, g geom) bool {
	n := &c.doc.Nodes[id]
	if cs.Display != css.DisplayBlock || isReplaced(n.Tag) || isBFC(cs) || cs.Clear != css.ClearNone {
		return false
	}
	if !cs.Height.IsAuto() && cs.Height.Value != 0 {
		return false
	}
	if cs.MinHeight.Value > 0 && !cs.MinHeight.IsAuto() {
		return false
	}
	if g.pt+g.pb+g.bt+g.bb != 0 {
		return false
	}
	return !c.hasFlowContent(id)
}

// effTop returns the collapsed top margin of a block, merged through first children.
func (c *ctx) effTop(id dom.NodeID, availW float32) margins {
	cs := &c.st.Styles[id]
	g := c.geomOf(cs, availW)
	var m margins
	m.add(g.mt)
	n := &c.doc.Nodes[id]
	if g.pt == 0 && g.bt == 0 && c.canCollapse(cs, n) {
		if fc := c.firstBlockChild(id); fc != dom.NoNode {
			fcs := &c.st.Styles[fc]
			if !c.isEmptyBox(fc, fcs, c.geomOf(fcs, availW)) {
				m.merge(c.effTop(fc, availW))
			}
		}
	}
	return m
}

// ---------------------------------------------------------------- root

func (c *ctx) layoutRoot() float32 {
	h, pend := c.layoutFlow(c.doc.Root, 0, 0, c.vw, false)
	h += pend.sum()
	if c.fl.any() {
		h = max(h, c.fl.maxBottom())
	}
	c.flushAbs(nil, types.Rect{X: 0, Y: 0, W: c.vw, H: max(c.vh, h)})
	return h
}

// ---------------------------------------------------------------- flow

// layoutFlow lays out the children of id as a block formatting flow. It returns
// the height up to the last child's border edge and the pending bottom margin.
func (c *ctx) layoutFlow(id dom.NodeID, x, y0, w float32, skipTop bool) (float32, margins) {
	y := y0
	var pend margins
	var run []dom.NodeID
	seen := false
	pcs := &c.st.Styles[id]

	liCount := 0
	if c.doc.Nodes[id].Tag == dom.TagOl {
		if s, err := strconv.Atoi(strings.TrimSpace(c.attr(id, "start"))); err == nil {
			liCount = s - 1
		}
	}

	flush := func() {
		if len(run) == 0 {
			return
		}
		ty := y + pend.sum()
		ih := c.layoutInline(run, x, ty, w, pcs)
		if ih > 0 {
			y = ty + ih
			pend = margins{}
			seen = true
		}
		run = run[:0]
	}

	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Removed {
			continue
		}
		switch cn.Type {
		case dom.TextNode:
			if len(run) == 0 && isBlank(cn.Data) && pcs.WhiteSpace != css.WhiteSpacePre && pcs.WhiteSpace != css.WhiteSpacePreWrap {
				continue
			}
			run = append(run, ch)
			continue
		case dom.ElementNode:
		default:
			continue
		}
		if c.skipped(ch) {
			continue
		}
		cs := &c.st.Styles[ch]
		if outOfFlow(cs) {
			c.abs = append(c.abs, absEntry{id: ch, cont: c.cont, sx: x, sy: y + pend.sum()})
			continue
		}
		if !c.isBlock(ch) {
			run = append(run, ch)
			continue
		}
		flush()
		if cs.Float != css.FloatNone {
			c.layoutFloat(ch, cs, x, y+pend.sum(), w)
			continue
		}
		g := c.geomOf(cs, w)
		if c.isEmptyBox(ch, cs, g) {
			pend.add(g.mt)
			pend.add(g.mb)
			continue
		}
		if cs.Display == css.DisplayListItem {
			liCount++
			if v := c.attr(ch, "value"); v != "" {
				if s, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					liCount = s
				}
			}
			c.liNum = liCount
		}
		if skipTop && !seen {
			// margin already merged into the parent's top margin
		} else {
			pend.merge(c.effTop(ch, w))
		}
		seen = true
		y += pend.sum()
		pend = margins{}
		bx, bw := x, w
		if c.fl.any() {
			if cs.Clear != css.ClearNone {
				y = max(y, c.fl.clearY(clearBits(cs.Clear), y))
			}
			if c.besideFloats(ch, cs) {
				y, bx, bw = c.fitBeside(ch, x, y, w)
			}
		}
		r := c.layoutBox(ch, bx, y, bw, defOpts)
		y += r.h
		pend = r.mb
	}
	flush()
	return y - y0, pend
}

// ---------------------------------------------------------------- boxes

func (c *ctx) clampW(cs *css.ComputedStyle, cw, availW, extras float32) float32 {
	if !cs.MaxWidth.IsNone() && !cs.MaxWidth.IsAuto() {
		m := c.res(cs.MaxWidth, availW, cs)
		if cs.BoxSizing == css.BoxSizingBorderBox {
			m -= extras
		}
		cw = min(cw, m)
	}
	if !cs.MinWidth.IsAuto() && !cs.MinWidth.IsNone() {
		m := c.res(cs.MinWidth, availW, cs)
		if cs.BoxSizing == css.BoxSizingBorderBox {
			m -= extras
		}
		cw = max(cw, m)
	}
	return max(cw, 0)
}

func (c *ctx) layoutBox(id dom.NodeID, x, y, availW float32, o boxOpts) boxRes {
	n := &c.doc.Nodes[id]
	cs := &c.st.Styles[id]
	if isReplaced(n.Tag) {
		return c.layoutReplaced(id, n, cs, x, y, availW, o)
	}
	g := c.geomOf(cs, availW)
	if o.noMargins {
		g.ml, g.mr, g.mt, g.mb = 0, 0, 0, 0
		g.mlAuto, g.mrAuto = false, false
	}
	disp := cs.Display
	isTable := disp == css.DisplayTable
	isFlex := disp == css.DisplayFlex || disp == css.DisplayInlineFlex
	isGrid := disp == css.DisplayGrid || disp == css.DisplayInlineGrid
	if disp == css.DisplayInlineBlock || disp == css.DisplayInlineFlex || disp == css.DisplayInlineGrid || cs.Float != css.FloatNone {
		o.shrink = true
	}
	newBFC := o.bfc || o.shrink || o.forceW >= 0 || isBFC(cs) || isFlex || isGrid || isTable || disp == css.DisplayTableCell
	if outOfFlow(cs) {
		o.bfc = true
	}
	extW := g.pl + g.pr + g.bl + g.br
	extH := g.pt + g.pb + g.bt + g.bb
	borderBox := cs.BoxSizing == css.BoxSizingBorderBox

	// ---- width
	var outerW float32
	shrinkFits := false
	if o.forceW >= 0 {
		outerW = o.forceW
		g.mlAuto, g.mrAuto = false, false
		if !o.noMargins {
			// forced width already is the border box; margins are the caller's concern
		}
	} else {
		var cw float32
		if !cs.Width.IsAuto() {
			cw = c.res(cs.Width, availW, cs)
			if borderBox {
				cw -= extW
			}
		} else if o.shrink || isTable {
			cmin, cmax := c.contentIntrinsic(id)
			avail := availW - g.ml - g.mr - extW
			cw = min(cmax, max(cmin, avail))
			if !isTable && cmax <= avail {
				shrinkFits = true
			}
		} else {
			cw = availW - g.ml - g.mr - extW
		}
		preClamp := cw
		cw = c.clampW(cs, cw, availW, extW)
		if cw < preClamp {
			shrinkFits = false
		}
		outerW = cw + extW
		if !o.shrink || isTable {
			if free := availW - outerW - g.ml - g.mr; free > 0 {
				switch {
				case g.mlAuto && g.mrAuto:
					g.ml, g.mr = free/2, free/2
				case g.mlAuto:
					g.ml = free
				case g.mrAuto:
					g.mr = free
				}
			}
		}
	}
	contentW := max(outerW-extW, 0)
	bx := x + g.ml
	cx := bx + g.bl + g.pl
	cy := y + g.bt + g.pt

	// ---- fixed height
	fixedH := float32(-1)
	if o.forceH >= 0 {
		fixedH = max(o.forceH-extH, 0)
	} else if !cs.Height.IsAuto() && cs.Height.Unit != css.UnitPercent {
		hv := c.res(cs.Height, 0, cs)
		if borderBox {
			hv -= extH
		}
		fixedH = max(hv, 0)
	}

	savedAlpha := c.alpha
	if cs.Opacity < 1 {
		c.alpha *= cs.Opacity
	}
	positioned := cs.Position != css.PositionStatic && cs.Position != css.PositionSticky
	var cont *container
	var savedCont *container
	if positioned {
		cont = &container{}
		savedCont = c.cont
		c.cont = cont
	}
	cmdStart, hitStart := len(c.cmds), len(c.hits)
	visible := cs.Visibility == css.VisibilityVisible
	ref := c.reserve(cs)
	if ref.clip && !cs.HasBackground && !hasBorder(cs) &&
		(shrinkFits || (cs.WhiteSpace != css.WhiteSpaceNowrap && cs.TextOverflow != css.TextOverflowEllipsis)) {
		ref.clipPad = 2
	}
	playURL := c.playURL(id, n)
	linkHit := -1
	if n.Tag == dom.TagA && visible && playURL == "" {
		if href := c.attr(id, "href"); href != "" {
			linkHit = len(c.hits)
			c.hits = append(c.hits, types.HitRegion{
				ID: "link-" + strconv.Itoa(int(id)), Kind: types.HitLink,
				Href: ResolveURL(c.base, href), Label: c.label(id),
			})
		}
	}
	if disp == css.DisplayListItem && cs.ListStyleType != css.ListStyleNone && visible {
		c.emitMarker(cs, cx, cy, c.liNum)
	}

	collapsible := !o.bfc && o.forceW < 0 && c.canCollapse(cs, n)
	skipTop := false
	if collapsible && g.pt == 0 && g.bt == 0 {
		if fc := c.firstBlockChild(id); fc != dom.NoNode {
			fcs := &c.st.Styles[fc]
			skipTop = !c.isEmptyBox(fc, fcs, c.geomOf(fcs, contentW))
		}
	}

	startLines := c.lineN
	var contentH float32
	var pend margins
	var savedFl floatState
	if newBFC {
		savedFl = c.fl
		c.fl = floatState{}
	}
	if ref.clip {
		c.clipDepth++
	}
	switch {
	case isTable:
		contentH = c.tableContent(id, cx, cy, contentW)
	case isFlex:
		contentH = c.flexContent(id, cs, cx, cy, contentW, fixedH)
	case isGrid:
		contentH = c.gridContent(id, cs, cx, cy, contentW, fixedH)
	default:
		contentH, pend = c.layoutFlow(id, cx, cy, contentW, skipTop)
	}
	if ref.clip {
		c.clipDepth--
	}
	if newBFC {
		if c.fl.any() {
			contentH = max(contentH, c.fl.maxBottom()-cy)
		}
		c.fl = savedFl
	}

	mbOut := margins{}
	mbOut.add(g.mb)
	minH := float32(0)
	if !cs.MinHeight.IsAuto() && !cs.MinHeight.IsNone() {
		minH = c.res(cs.MinHeight, 0, cs)
		if borderBox {
			minH -= extH
		}
	}
	final := contentH
	if fixedH >= 0 {
		final = fixedH
	} else {
		if collapsible && g.pb == 0 && g.bb == 0 && minH <= 0 && cs.MaxHeight.IsNone() {
			mbOut.merge(pend)
		} else {
			final += pend.sum()
		}
	}
	if o.forceH < 0 {
		if !cs.MaxHeight.IsNone() && !cs.MaxHeight.IsAuto() && cs.MaxHeight.Unit != css.UnitPercent {
			mh := c.res(cs.MaxHeight, 0, cs)
			if borderBox {
				mh -= extH
			}
			final = min(final, mh)
		}
		final = max(final, minH)
	}
	h := final + extH

	bo := h
	if c.lineN > startLines {
		bo = c.baseY - y
	}

	rect := types.Rect{X: bx, Y: y, W: outerW, H: h}
	c.fillBox(ref, rect, cs)
	if n.Tag == dom.TagHr && visible && g.bt > 0 && !cs.HasBackground {
		if ref.base >= 0 {
			for i := 1; i <= ref.visCount; i++ {
				c.cmds[ref.base+i] = types.DrawCmd{Op: opNoop, Rect: rect}
			}
		}
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawLine,
			Rect:        types.Rect{X: bx, Y: y + g.bt/2, W: outerW, H: 0},
			Color:       c.col(cs.BorderTopColor),
			BorderWidth: g.bt})
	}
	if linkHit >= 0 {
		c.hits[linkHit].Rect = rect
	}
	if playURL != "" && visible {
		c.hits = append(c.hits, types.HitRegion{ID: "play-" + strconv.Itoa(int(id)), Kind: types.HitVideo,
			Rect: rect, MediaURL: playURL, Label: c.label(id)})
	}
	if positioned {
		c.flushAbs(cont, types.Rect{X: bx + g.bl, Y: y + g.bt, W: max(outerW-g.bl-g.br, 0), H: max(h-g.bt-g.bb, 0)})
		c.cont = savedCont
	}
	if ref.clip {
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPop})
	}
	if cs.Position == css.PositionRelative {
		dx, dy := c.relOffset(cs, availW)
		if dx != 0 || dy != 0 {
			c.shift(cmdStart, hitStart, dx, dy)
		}
	}
	c.alpha = savedAlpha
	return boxRes{h: h, w: outerW, x: bx, y: y, ml: g.ml, mr: g.mr, mt: g.mt, mb: mbOut, ref: ref, bo: bo}
}

func (c *ctx) relOffset(cs *css.ComputedStyle, availW float32) (dx, dy float32) {
	switch {
	case !cs.Left.IsAuto():
		dx = c.res(cs.Left, availW, cs)
	case !cs.Right.IsAuto():
		dx = -c.res(cs.Right, availW, cs)
	}
	switch {
	case !cs.Top.IsAuto():
		dy = c.res(cs.Top, 0, cs)
	case !cs.Bottom.IsAuto():
		dy = -c.res(cs.Bottom, 0, cs)
	}
	return
}

func (c *ctx) label(id dom.NodeID) string {
	s := strings.Join(strings.Fields(c.doc.TextContent(id)), " ")
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func (c *ctx) emitMarker(cs *css.ComputedStyle, cx, cy float32, num int) {
	var t string
	switch cs.ListStyleType {
	case css.ListStyleDisc:
		t = "•"
	case css.ListStyleCircle:
		t = "◦"
	case css.ListStyleSquare:
		t = "▪"
	case css.ListStyleDecimal:
		t = strconv.Itoa(num) + "."
	default:
		return
	}
	w := measure(t, cs.FontSize, cs.FontWeight >= 600, cs.FontItalic, cs.Monospace)
	if cs.ListStyleType != css.ListStyleDecimal {
		w = cs.FontSize * 0.6
	}
	c.emitText(types.Rect{X: cx - w - 6, Y: cy, W: w, H: cs.LineHeight}, t, cs, false)
}

// ---------------------------------------------------------------- positioning

func (c *ctx) shift(cmd0, hit0 int, dx, dy float32) {
	for i := cmd0; i < len(c.cmds); i++ {
		c.cmds[i].Rect.X += dx
		c.cmds[i].Rect.Y += dy
	}
	for i := hit0; i < len(c.hits); i++ {
		c.hits[i].Rect.X += dx
		c.hits[i].Rect.Y += dy
	}
}

func (c *ctx) flushAbs(cont *container, r types.Rect) {
	if len(c.abs) == 0 {
		return
	}
	var mine, rest []absEntry
	for _, e := range c.abs {
		if e.cont == cont {
			mine = append(mine, e)
		} else {
			rest = append(rest, e)
		}
	}
	if len(mine) == 0 {
		return
	}
	c.abs = rest
	for _, e := range mine {
		c.layoutAbs(e, r)
	}
}

func (c *ctx) layoutAbs(e absEntry, r types.Rect) {
	id := e.id
	n := &c.doc.Nodes[id]
	cs := &c.st.Styles[id]
	g := c.geomOf(cs, r.W)
	extW := g.pl + g.pr + g.bl + g.br
	extH := g.pt + g.pb + g.bt + g.bb
	borderBox := cs.BoxSizing == css.BoxSizingBorderBox
	var L, R, T, B float32
	hasL, hasR, hasT, hasB := !cs.Left.IsAuto(), !cs.Right.IsAuto(), !cs.Top.IsAuto(), !cs.Bottom.IsAuto()
	if hasL {
		L = c.res(cs.Left, r.W, cs)
	}
	if hasR {
		R = c.res(cs.Right, r.W, cs)
	}
	if hasT {
		T = c.res(cs.Top, r.H, cs)
	}
	if hasB {
		B = c.res(cs.Bottom, r.H, cs)
	}
	opts := defOpts
	opts.bfc = true
	replaced := isReplaced(n.Tag)
	var outerW float32
	switch {
	case !cs.Width.IsAuto():
		cw := c.res(cs.Width, r.W, cs)
		if borderBox {
			cw -= extW
		}
		outerW = c.clampW(cs, cw, r.W, extW) + extW
		if !replaced {
			opts.forceW = outerW
		}
	case hasL && hasR && !replaced:
		cw := r.W - L - R - g.ml - g.mr - extW
		outerW = c.clampW(cs, cw, r.W, extW) + extW
		opts.forceW = outerW
	case !replaced:
		cmin, cmax := c.contentIntrinsic(id)
		avail := r.W - g.ml - g.mr - extW
		if hasL {
			avail -= L
		}
		if hasR {
			avail -= R
		}
		outerW = c.clampW(cs, min(cmax, max(cmin, avail)), r.W, extW) + extW
		opts.forceW = outerW
	}
	formControl := n.Tag == dom.TagInput || n.Tag == dom.TagButton || n.Tag == dom.TagSelect || n.Tag == dom.TagTextarea
	if hasT && hasB && cs.Height.IsAuto() && (!replaced || formControl) {
		opts.forceH = max(r.H-T-B-g.mt-g.mb, 0)
	}
	_ = extH
	var bx float32
	switch {
	case hasL:
		bx = r.X + L + g.ml
	case hasR && outerW > 0:
		bx = r.X + r.W - R - g.mr - outerW
	default:
		bx = e.sx + g.ml
	}
	y0 := e.sy
	cmd0, hit0 := len(c.cmds), len(c.hits)
	saveML := g.ml
	res := c.layoutBox(id, bx-saveML, y0, r.W, opts)
	if replaced && !hasL && hasR {
		c.shift(cmd0, hit0, r.X+r.W-R-g.mr-res.w-res.x, 0)
	}
	var by float32
	switch {
	case hasT:
		by = r.Y + T + g.mt
	case hasB:
		by = r.Y + r.H - B - g.mb - res.h
	default:
		by = e.sy + g.mt
	}
	if dy := by - y0; dy != 0 {
		c.shift(cmd0, hit0, 0, dy)
	}
}
