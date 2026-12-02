package layout

import (
	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
)

// floatRect is the margin box of a placed float in absolute layout coordinates.
type floatRect struct {
	x0, x1, y0, y1 float32
	left           bool
}

// floatState tracks the floats of one block formatting context. The zero
// value (no floats) costs nothing: every query returns immediately.
type floatState struct {
	items   []floatRect
	lastTop float32
}

func (f *floatState) any() bool { return len(f.items) > 0 }

func (f *floatState) add(r floatRect) {
	f.items = append(f.items, r)
	if r.y0 > f.lastTop {
		f.lastTop = r.y0
	}
}

// availBand returns the horizontal interval within [baseX, baseX+baseW] that
// is free of floats over the vertical band [y, y+h).
func (f *floatState) availBand(y, h, baseX, baseW float32) (leftX, rightX float32) {
	leftX, rightX = baseX, baseX+baseW
	if len(f.items) == 0 {
		return
	}
	if h < 0.01 {
		h = 0.01
	}
	for i := range f.items {
		it := &f.items[i]
		if it.y0 >= y+h || it.y1 <= y {
			continue
		}
		if it.left {
			if it.x1 > leftX {
				leftX = it.x1
			}
		} else if it.x0 < rightX {
			rightX = it.x0
		}
	}
	return
}

// nextYAfter returns the smallest float bottom edge strictly below y, or y if
// no float ends below it.
func (f *floatState) nextYAfter(y float32) float32 {
	best := y
	found := false
	for i := range f.items {
		b := f.items[i].y1
		if b > y && (!found || b < best) {
			best, found = b, true
		}
	}
	return best
}

// clearY returns the y coordinate at or below y that clears the requested floats.
func (f *floatState) clearY(clear clearSide, y float32) float32 {
	for i := range f.items {
		it := &f.items[i]
		if (it.left && clear&clearLeftBit != 0) || (!it.left && clear&clearRightBit != 0) {
			if it.y1 > y {
				y = it.y1
			}
		}
	}
	return y
}

// maxBottom returns the lowest float bottom edge (0 when there are none).
func (f *floatState) maxBottom() float32 {
	var m float32
	for i := range f.items {
		if f.items[i].y1 > m {
			m = f.items[i].y1
		}
	}
	return m
}

type clearSide uint8

const (
	clearLeftBit  clearSide = 1
	clearRightBit clearSide = 2
)

func clearBits(cl css.Clear) clearSide {
	switch cl {
	case css.ClearLeft:
		return clearLeftBit
	case css.ClearRight:
		return clearRightBit
	case css.ClearBoth:
		return clearLeftBit | clearRightBit
	}
	return 0
}

// layoutFloat lays out a floated child of a flow occupying [x, x+w] and
// records its margin box in the current block formatting context. It does not
// advance the caller's flow position.
func (c *ctx) layoutFloat(ch dom.NodeID, cs *css.ComputedStyle, x, y, w float32) {
	g := c.geomOf(cs, w)
	cmd0, hit0 := len(c.cmds), len(c.hits)
	o := defOpts
	o.shrink, o.bfc, o.noMargins = true, true, true
	res := c.layoutBox(ch, x, y, max(w-g.ml-g.mr, 0), o)
	mw := res.w + g.ml + g.mr
	mh := res.h + g.mt + g.mb
	left := cs.Float == css.FloatLeft

	fy := y
	if cs.Clear != css.ClearNone {
		fy = c.fl.clearY(clearBits(cs.Clear), fy)
	}
	if c.fl.lastTop > fy {
		fy = c.fl.lastTop
	}
	var lx, rx float32
	for i := 0; i < 4096; i++ {
		lx, rx = c.fl.availBand(fy, mh, x, w)
		if mw <= rx-lx+0.01 {
			break
		}
		ny := c.fl.nextYAfter(fy)
		if ny <= fy {
			break
		}
		fy = ny
	}
	fx := lx
	if !left {
		fx = max(rx-mw, lx)
	}
	if dx, dy := fx+g.ml-res.x, fy+g.mt-res.y; dx != 0 || dy != 0 {
		c.shift(cmd0, hit0, dx, dy)
	}
	c.fl.add(floatRect{x0: fx, x1: fx + mw, y0: fy, y1: fy + mh, left: left})
}

// besideFloats reports whether a normal-flow block establishes a formatting
// context and therefore must avoid the margin boxes of preceding floats.
func (c *ctx) besideFloats(ch dom.NodeID, cs *css.ComputedStyle) bool {
	if isReplaced(c.doc.Nodes[ch].Tag) {
		return false
	}
	switch cs.Display {
	case css.DisplayFlex, css.DisplayGrid, css.DisplayTable:
		return true
	}
	return cs.OverflowX != css.OverflowVisible || cs.OverflowY != css.OverflowVisible
}

// fitBeside positions a block-formatting-context box next to active floats,
// dropping below them when its minimum width does not fit.
func (c *ctx) fitBeside(ch dom.NodeID, x, y, w float32) (float32, float32, float32) {
	for i := 0; i < 4096; i++ {
		lx, rx := c.fl.availBand(y, 1, x, w)
		if lx == x && rx == x+w {
			return y, x, w
		}
		mn, _ := c.outerIntrinsic(ch)
		if mn <= rx-lx+0.01 {
			return y, lx, rx - lx
		}
		ny := c.fl.nextYAfter(y)
		if ny <= y {
			return y, lx, rx - lx
		}
		y = ny
	}
	return y, x, w
}
