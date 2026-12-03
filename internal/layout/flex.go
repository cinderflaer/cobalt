package layout

import (
	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

type fitem struct {
	id      dom.NodeID
	text    bool
	textIDs []dom.NodeID
	cs      *css.ComputedStyle
	g       geom
	base    float32 // hypothetical border-box main size (clamped)
	floor   float32
	maxM    float32
	main    float32
	frozen  bool
	mAuto   int // number of auto margins on the main axis
	mMain   float32
	cross   float32 // outer cross size
	hCross  float32 // border-box cross size
	bo      float32
	c0, c1  int
	h0, h1  int
	res     boxRes
	align   css.AlignItems
	pos     float32
	grown   bool
}

func (c *ctx) shiftRange(c0, c1, h0, h1 int, dx, dy float32) {
	for i := c0; i < c1; i++ {
		c.cmds[i].Rect.X += dx
		c.cmds[i].Rect.Y += dy
	}
	for i := h0; i < h1; i++ {
		c.hits[i].Rect.X += dx
		c.hits[i].Rect.Y += dy
	}
}

func (c *ctx) collectFlexItems(id dom.NodeID, cx, cy, cw float32, parent *css.ComputedStyle) []fitem {
	var items []fitem
	var textRun []dom.NodeID
	firstText := dom.NoNode
	flushText := func() {
		if len(textRun) == 0 {
			return
		}
		if firstText != dom.NoNode {
			ids := make([]dom.NodeID, len(textRun))
			copy(ids, textRun)
			items = append(items, fitem{id: firstText, text: true, textIDs: ids, cs: &c.st.Styles[firstText], align: parent.AlignItems})
		}
		textRun = textRun[:0]
		firstText = dom.NoNode
	}
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Removed {
			continue
		}
		switch cn.Type {
		case dom.TextNode:
			textRun = append(textRun, ch)
			if firstText == dom.NoNode && !isBlank(cn.Data) && !isZeroWidthOnly(cn.Data) {
				firstText = ch
			}
		case dom.ElementNode:
			if c.skipped(ch) {
				continue
			}
			cs := &c.st.Styles[ch]
			if outOfFlow(cs) {
				c.abs = append(c.abs, absEntry{id: ch, cont: c.cont, sx: cx, sy: cy})
				continue
			}
			flushText()
			al := parent.AlignItems
			if cs.AlignSelf != css.AlignAuto {
				al = cs.AlignSelf
			}
			items = append(items, fitem{id: ch, cs: cs, g: c.geomOf(cs, cw), align: al})
		}
	}
	flushText()
	return items
}

func (c *ctx) itemIntrinsic(it *fitem) (float32, float32) {
	if it.text {
		return c.textRunMinMax(it.textIDs)
	}
	return c.boxIntrinsic(it.id)
}

func (c *ctx) flexContent(id dom.NodeID, cs *css.ComputedStyle, cx, cy, cw, fixedH float32) float32 {
	items := c.collectFlexItems(id, cx, cy, cw, cs)
	if len(items) == 0 {
		if fixedH >= 0 {
			return fixedH
		}
		return 0
	}
	if cs.FlexDirection == css.FlexColumn || cs.FlexDirection == css.FlexColumnReverse {
		return c.flexColumn(cs, items, cx, cy, cw, fixedH)
	}
	return c.flexRow(cs, items, cx, cy, cw, fixedH)
}

func justifyOffsets(j css.JustifyContent, free float32, n int) (start, between float32) {
	if free < 0 {
		free = 0
	}
	switch j {
	case css.JustifyCenter:
		return free / 2, 0
	case css.JustifyEnd:
		return free, 0
	case css.JustifySpaceBetween:
		if n > 1 {
			return 0, free / float32(n-1)
		}
	case css.JustifySpaceAround:
		if n > 0 {
			s := free / float32(n)
			return s / 2, s
		}
	case css.JustifySpaceEvenly:
		s := free / float32(n+1)
		return s, s
	}
	return 0, 0
}

func (c *ctx) flexRow(cs *css.ComputedStyle, items []fitem, cx, cy, cw, fixedH float32) float32 {
	reverse := cs.FlexDirection == css.FlexRowReverse
	gapX, gapY := cs.ColumnGap, cs.RowGap
	wrap := cs.FlexWrap == css.FlexWrapOn

	// basis & constraints
	for i := range items {
		it := &items[i]
		g := it.g
		ext := g.pl + g.pr + g.bl + g.br
		borderBox := it.cs.BoxSizing == css.BoxSizingBorderBox
		mn, mx := c.itemIntrinsic(it)
		var base float32
		explicit := false
		switch {
		case !it.cs.FlexBasis.IsAuto() && !it.text:
			v := c.res(it.cs.FlexBasis, cw, it.cs)
			if !borderBox {
				v += ext
			}
			base = max(v, ext)
		case !it.cs.Width.IsAuto() && !it.text:
			v := c.res(it.cs.Width, cw, it.cs)
			if !borderBox {
				v += ext
			}
			base, explicit = max(v, ext), true
		default:
			base = mx
			if mx > 0 {
				base += 0.5
			}
		}
		it.maxM = 1e9
		if !it.text {
			if !it.cs.MaxWidth.IsNone() && !it.cs.MaxWidth.IsAuto() {
				v := c.res(it.cs.MaxWidth, cw, it.cs)
				if !borderBox {
					v += ext
				}
				it.maxM = v
			}
		}
		it.floor = mn
		if explicit {
			it.floor = min(mn, base)
		}
		if it.cs.OverflowX != css.OverflowVisible {
			it.floor = 0
		}
		if !it.text && !it.cs.MinWidth.IsAuto() && !it.cs.MinWidth.IsNone() && it.cs.MinWidth.Value != 0 {
			v := c.res(it.cs.MinWidth, cw, it.cs)
			if !borderBox {
				v += ext
			}
			it.floor = v
		}
		base = min(base, it.maxM)
		it.base = base
		it.main = base
		it.mMain = g.ml + g.mr
		if g.mlAuto {
			it.mAuto++
			it.mMain -= g.ml
		}
		if g.mrAuto {
			it.mAuto++
			it.mMain -= g.mr
		}
	}

	// split into lines
	type line struct{ lo, hi int }
	var lines []line
	start := 0
	var acc float32
	for i := range items {
		outer := items[i].base + items[i].mMain
		if wrap && i > start && acc+gapX+outer > cw+0.01 {
			lines = append(lines, line{start, i})
			start, acc = i, 0
		}
		if i > start {
			acc += gapX
		}
		acc += outer
	}
	lines = append(lines, line{start, len(items)})

	y := cy
	for li, ln := range lines {
		its := items[ln.lo:ln.hi]
		n := len(its)
		c.resolveFlex(its, cw, gapX)
		// main positions
		var used float32
		autos := 0
		for i := range its {
			used += its[i].main + its[i].mMain
			autos += its[i].mAuto
		}
		used += gapX * float32(n-1)
		free := cw - used
		var autoShare float32
		jStart, jBetween := float32(0), float32(0)
		if autos > 0 && free > 0 {
			autoShare = free / float32(autos)
		} else {
			j := cs.JustifyContent
			if reverse {
				switch j {
				case css.JustifyStart:
					j = css.JustifyEnd
				case css.JustifyEnd:
					j = css.JustifyStart
				}
			}
			jStart, jBetween = justifyOffsets(j, free, n)
		}
		// layout items (DOM order) at provisional y, computing final x positions
		order := make([]int, n)
		for i := range order {
			if reverse {
				order[i] = n - 1 - i
			} else {
				order[i] = i
			}
		}
		xpos := make([]float32, n)
		x := cx + jStart
		for _, oi := range order {
			it := &its[oi]
			ml := it.g.ml
			mr := it.g.mr
			if it.g.mlAuto {
				ml = autoShare
			}
			if it.g.mrAuto {
				mr = autoShare
			}
			xpos[oi] = x + ml - it.g.ml
			x += ml + it.main + mr + gapX + jBetween
		}
		var lineCross, maxBo float32
		for i := range its {
			it := &its[i]
			it.c0, it.h0 = len(c.cmds), len(c.hits)
			it.layoutAt(c, xpos[i], y+it.g.mt, it.main, -1)
			it.c1, it.h1 = len(c.cmds), len(c.hits)
			it.cross = it.hCross + it.g.mt + it.g.mb
			lineCross = max(lineCross, it.cross)
			if it.align == css.AlignBaseline {
				maxBo = max(maxBo, it.g.mt+it.bo)
			}
		}
		if !wrap && fixedH >= 0 {
			lineCross = fixedH
		}
		for i := range its {
			it := &its[i]
			var dy float32
			switch it.align {
			case css.AlignCenter:
				dy = (lineCross - it.cross) / 2
			case css.AlignEnd:
				dy = lineCross - it.cross
			case css.AlignBaseline:
				dy = maxBo - (it.g.mt + it.bo)
			case css.AlignStretch:
				if !it.text && it.cs.Height.IsAuto() && lineCross > it.cross {
					oldH := it.hCross
					nh := lineCross - it.g.mt - it.g.mb
					c.setBoxHeight(it.res.ref, it.cs, nh)
					it.hCross = nh
					if tag := c.doc.Nodes[it.id].Tag; tag == dom.TagInput || tag == dom.TagButton || tag == dom.TagSelect {
						if shiftY := (nh - oldH) / 2; shiftY != 0 {
							ref := it.res.ref
							boxEnd := -1
							if ref.base >= 0 {
								boxEnd = ref.base + 1 + ref.visCount
								if ref.clip {
									boxEnd++
								}
							}
							for k := it.c0; k < it.c1; k++ {
								if ref.base >= 0 && k >= ref.base && k < boxEnd {
									continue
								}
								cm := &c.cmds[k]
								if cm.Op == types.DrawClipPush {
									cm.Rect.H = nh
									continue
								}
								if cm.Op == types.DrawClipPop {
									continue
								}
								cm.Rect.Y += shiftY
							}
							for k := it.h0; k < it.h1; k++ {
								c.hits[k].Rect.H = nh
							}
						}
					}
				}
			}
			if dy != 0 {
				c.shiftRange(it.c0, it.c1, it.h0, it.h1, 0, dy)
			}
		}
		y += lineCross
		if li < len(lines)-1 {
			y += gapY
		}
	}
	total := y - cy
	if fixedH >= 0 {
		return fixedH
	}
	return total
}

// layoutAt lays the item out with border-box main width w (row) at (x,y).
func (it *fitem) layoutAt(c *ctx, x, y, w, forceH float32) {
	if it.text {
		h := c.layoutInline(it.textIDs, x, y, w, it.cs)
		it.hCross = h
		it.res = boxRes{h: h, w: w, x: x}
		it.bo = h
		return
	}
	o := defOpts
	o.forceW = w
	o.forceH = forceH
	o.bfc = true
	it.res = c.layoutBox(it.id, x, y, w, o)
	it.hCross = it.res.h
	it.bo = it.res.bo
}

// resolveFlex distributes free main-axis space among the items of one line.
func (c *ctx) resolveFlex(its []fitem, cw, gap float32) {
	n := len(its)
	var fixed float32
	for i := range its {
		its[i].frozen = false
		its[i].main = its[i].base
		fixed += its[i].mMain
	}
	fixed += gap * float32(max(n-1, 0))
	for iter := 0; iter <= n; iter++ {
		var used float32
		for i := range its {
			if its[i].frozen {
				used += its[i].main
			} else {
				used += its[i].base
			}
		}
		free := cw - fixed - used
		var tot float32
		for i := range its {
			if its[i].frozen {
				continue
			}
			if free > 0 {
				tot += its[i].cs.FlexGrow
			} else if free < 0 {
				tot += its[i].cs.FlexShrink * its[i].base
			}
		}
		if tot <= 0 || free == 0 {
			for i := range its {
				if !its[i].frozen {
					its[i].main = its[i].base
				}
			}
			return
		}
		violation := false
		for i := range its {
			it := &its[i]
			if it.frozen {
				continue
			}
			var t float32
			if free > 0 {
				t = it.base + free*it.cs.FlexGrow/tot
			} else {
				t = it.base + free*it.cs.FlexShrink*it.base/tot
			}
			cl := min(max(t, it.floor), it.maxM)
			if cl != t {
				it.main, it.frozen, violation = cl, true, true
			} else {
				it.main = t
			}
		}
		if !violation {
			return
		}
	}
}

func (c *ctx) flexColumn(cs *css.ComputedStyle, items []fitem, cx, cy, cw, fixedH float32) float32 {
	reverse := cs.FlexDirection == css.FlexColumnReverse
	gapY := cs.RowGap
	n := len(items)
	growCount := 0
	for i := range items {
		if !items[i].text && items[i].cs.FlexGrow > 0 {
			growCount++
		}
	}
	var y float32 = cy
	for i := range items {
		it := &items[i]
		g := it.g
		var w float32 = -1
		avail := cw - g.ml - g.mr
		o := defOpts
		o.bfc = true
		if it.text {
			it.layoutAt(c, cx, y, avail, -1)
			it.main = it.hCross
			it.cross = avail
			y += it.hCross + gapY
			continue
		}
		ext := g.pl + g.pr + g.bl + g.br
		if it.cs.Width.IsAuto() && it.align == css.AlignStretch && !g.mlAuto && !g.mrAuto {
			w = avail
			if !it.cs.MaxWidth.IsNone() && !it.cs.MaxWidth.IsAuto() {
				m := c.res(it.cs.MaxWidth, cw, it.cs)
				if it.cs.BoxSizing != css.BoxSizingBorderBox {
					m += ext
				}
				w = min(w, m)
			}
			o.forceW = w
		} else {
			o.shrink = true
		}
		if fixedH >= 0 && i == n-1 && growCount == 1 && it.cs.FlexGrow > 0 && it.cs.Height.IsAuto() {
			if remH := fixedH - (y - cy) - g.mt - g.mb; remH > 0 {
				o.forceH = remH
				it.grown = true
			}
		}
		it.c0, it.h0 = len(c.cmds), len(c.hits)
		y += g.mt
		it.res = c.layoutBox(it.id, cx, y, cw-0, o)
		it.c1, it.h1 = len(c.cmds), len(c.hits)
		it.hCross = it.res.h
		it.main = it.res.h
		it.cross = it.res.w
		y += it.res.h + g.mb + gapY
	}
	for i := range items {
		if items[i].text {
			items[i].c0, items[i].c1 = 0, 0
		}
	}
	y -= gapY
	total := y - cy
	// vertical distribution
	if fixedH >= 0 {
		var used, grow float32
		autoM := 0
		for i := range items {
			used += items[i].main + items[i].g.mt + items[i].g.mb
			if !items[i].text && !items[i].grown {
				grow += items[i].cs.FlexGrow
			}
			if !items[i].text {
				if items[i].g.mtAuto {
					autoM++
				}
				if items[i].g.mbAuto {
					autoM++
				}
			}
		}
		used += gapY * float32(n-1)
		free := fixedH - used
		var jStart, jBetween, autoShare float32
		if free > 0 && grow > 0 {
			// stretch growing items
			for i := range items {
				it := &items[i]
				if it.text || it.grown || it.cs.FlexGrow <= 0 {
					continue
				}
				add := free * it.cs.FlexGrow / grow
				c.setBoxHeight(it.res.ref, it.cs, it.res.h+add)
				it.main += add
			}
			free = 0
		} else if free > 0 && autoM > 0 {
			autoShare = free / float32(autoM)
			free = 0
		} else {
			j := cs.JustifyContent
			if reverse {
				switch j {
				case css.JustifyStart:
					j = css.JustifyEnd
				case css.JustifyEnd:
					j = css.JustifyStart
				}
			}
			jStart, jBetween = justifyOffsets(j, free, n)
		}
		// final positions
		order := make([]int, n)
		for i := range order {
			if reverse {
				order[i] = n - 1 - i
			} else {
				order[i] = i
			}
		}
		fy := cy + jStart
		for _, oi := range order {
			it := &items[oi]
			mt := it.g.mt
			mb := it.g.mb
			if !it.text && it.g.mtAuto {
				mt = autoShare
			}
			if !it.text && it.g.mbAuto {
				mb = autoShare
			}
			fy += mt
			c.placeColumnItem(it, cx, cw, fy, true)
			fy += it.main + mb + gapY + jBetween
		}
		return fixedH
	}
	if reverse {
		fy := cy
		for oi := n - 1; oi >= 0; oi-- {
			it := &items[oi]
			fy += it.g.mt
			c.placeColumnItem(it, cx, cw, fy, true)
			fy += it.main + it.g.mb + gapY
		}
		return total
	}
	for i := range items {
		it := &items[i]
		if it.text {
			continue
		}
		c.placeColumnItem(it, cx, cw, 0, false)
	}
	return total
}

// placeColumnItem moves a laid-out column item to its final main position
// (fy<=0 keeps the provisional y) and applies cross-axis alignment.
func (c *ctx) placeColumnItem(it *fitem, cx, cw, fy float32, move bool) {
	if it.text || it.c1 <= it.c0 && it.h1 <= it.h0 {
		return
	}
	var dx, dy float32
	if move {
		dy = fy - it.res.y
	}
	free := cw - it.cross - it.g.ml - it.g.mr
	switch {
	case it.g.mlAuto && it.g.mrAuto:
		dx = free / 2
	case it.g.mlAuto:
		dx = free
	case it.g.mrAuto:
	case it.align == css.AlignCenter:
		dx = free / 2
	case it.align == css.AlignEnd:
		dx = free
	}
	if free < 0 {
		dx = 0
	}
	if dx != 0 || dy != 0 {
		c.shiftRange(it.c0, it.c1, it.h0, it.h1, dx, dy)
	}
}
