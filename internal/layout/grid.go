package layout

import (
	"math"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
)

const maxAutoRepeat = 64

type gitem struct {
	id       dom.NodeID
	cs       *css.ComputedStyle
	g        geom
	col, row int // zero-based start
	cspan    int
	rspan    int
	colDef   bool
	rowDef   bool
	c0, c1   int
	h0, h1   int
	res      boxRes
	outerH   float32
}

// gtrack is a resolved column/row sizing function.
type gtrack struct {
	min, max float32 // base size and growth limit (px)
	fr       float32 // >0 for flexible tracks
	auto     bool    // growth limit is content-based
	floor    bool    // flexible track whose minimum is content-based (min: auto)
	size     float32
}

func (c *ctx) trackLen(t *css.GridTrack, basis float32, cs *css.ComputedStyle) float32 {
	if t == nil {
		return 0
	}
	switch t.Kind {
	case css.GridTrackLength:
		return max(c.res(t.Length, basis, cs), 0)
	}
	return 0
}

// resolveLine resolves a grid line pair to a zero-based start and span within
// n tracks. def reports whether the position is definite.
func resolveLine(sp css.GridSpan, n int) (start, span int, def bool) {
	span = 1
	if sp.Span > 0 {
		span = sp.Span
	}
	line := func(v int) int { // 1-based / negative line number -> zero-based line index
		if v < 0 {
			return n + 1 + v
		}
		return v - 1
	}
	switch {
	case sp.Start != 0:
		start, def = line(sp.Start), true
		if sp.End != 0 {
			if e := line(sp.End); e > start {
				span = e - start
			} else if e < start {
				start, span = e, start-e
			}
		}
	case sp.End != 0:
		e := line(sp.End)
		start, def = max(e-span, 0), true
	}
	if span > n {
		span = max(n, 1)
	}
	if start < 0 {
		start = 0
	}
	if def && start+span > n {
		start = max(n-span, 0)
	}
	return
}

// buildColumns expands the column template to a concrete track list.
func (c *ctx) buildColumns(cs *css.ComputedStyle, contentW, gap float32, nItems int) []gtrack {
	tpl := &cs.GridTemplateColumns
	var out []gtrack
	mk := func(t *css.GridTrack) gtrack {
		switch t.Kind {
		case css.GridTrackFr:
			return gtrack{fr: max(t.Fr, 0.0001), floor: true}
		case css.GridTrackAuto:
			return gtrack{auto: true, max: float32(math.MaxFloat32)}
		case css.GridTrackMinMax:
			tr := gtrack{}
			if t.Min != nil {
				switch t.Min.Kind {
				case css.GridTrackLength:
					tr.min = c.trackLen(t.Min, contentW, cs)
				}
			}
			tr.floor = t.Min == nil || t.Min.Kind != css.GridTrackLength
			if t.Max != nil {
				switch t.Max.Kind {
				case css.GridTrackFr:
					tr.fr = max(t.Max.Fr, 0.0001)
				case css.GridTrackLength:
					tr.max = max(c.trackLen(t.Max, contentW, cs), tr.min)
				default:
					tr.auto, tr.max = true, float32(math.MaxFloat32)
				}
			} else {
				tr.max = tr.min
			}
			return tr
		}
		v := c.trackLen(t, contentW, cs)
		return gtrack{min: v, max: v}
	}
	for i := range tpl.Tracks {
		out = append(out, mk(&tpl.Tracks[i]))
	}
	if tpl.AutoRepeat != css.GridRepeatNone && tpl.AutoTrack != nil {
		at := tpl.AutoTrack
		trackMin := float32(100)
		switch at.Kind {
		case css.GridTrackMinMax:
			if at.Min != nil && at.Min.Kind == css.GridTrackLength {
				trackMin = c.trackLen(at.Min, contentW, cs)
			} else if at.Max != nil && at.Max.Kind == css.GridTrackLength {
				trackMin = c.trackLen(at.Max, contentW, cs)
			}
		case css.GridTrackLength:
			trackMin = c.trackLen(at, contentW, cs)
		}
		if trackMin <= 0 {
			trackMin = 100
		}
		var used float32
		for i := range out {
			used += max(out[i].min, 0) + gap
		}
		count := int(math.Floor(float64(contentW-used+gap) / float64(trackMin+gap)))
		count = min(max(count, 1), maxAutoRepeat)
		if tpl.AutoRepeat == css.GridRepeatAutoFit && nItems > 0 {
			count = min(count, max(nItems, 1))
		}
		for i := 0; i < count; i++ {
			out = append(out, mk(at))
		}
	}
	if len(out) == 0 {
		out = append(out, gtrack{fr: 1})
	}
	return out
}

func (c *ctx) gridItems(id dom.NodeID, cx, cy, cw float32) []gitem {
	var items []gitem
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Removed || cn.Type != dom.ElementNode || c.skipped(ch) {
			continue
		}
		cs := &c.st.Styles[ch]
		if outOfFlow(cs) {
			c.abs = append(c.abs, absEntry{id: ch, cont: c.cont, sx: cx, sy: cy})
			continue
		}
		items = append(items, gitem{id: ch, cs: cs, g: c.geomOf(cs, cw)})
	}
	return items
}

// placeGrid assigns each item a cell (auto-placement is row-major and sparse).
func placeGrid(items []gitem, ncols, explicitRows int) (nrows int) {
	var occ [][]bool
	grow := func(r int) {
		for len(occ) <= r {
			occ = append(occ, make([]bool, ncols))
		}
	}
	free := func(r, c, cs, rs int) bool {
		grow(r + rs - 1)
		for i := r; i < r+rs; i++ {
			for j := c; j < c+cs; j++ {
				if occ[i][j] {
					return false
				}
			}
		}
		return true
	}
	mark := func(it *gitem) {
		grow(it.row + it.rspan - 1)
		for i := it.row; i < it.row+it.rspan; i++ {
			for j := it.col; j < it.col+it.cspan; j++ {
				occ[i][j] = true
			}
		}
	}
	nExp := max(explicitRows, 1)
	for i := range items {
		it := &items[i]
		it.col, it.cspan, it.colDef = resolveLine(it.cs.GridColumn, ncols)
		it.row, it.rspan, it.rowDef = resolveLine(it.cs.GridRow, nExp)
		if it.rspan > 64 {
			it.rspan = 64
		}
	}
	// pass 1: fully definite items
	for i := range items {
		if it := &items[i]; it.colDef && it.rowDef {
			mark(it)
		}
	}
	curR, curC := 0, 0
	for i := range items {
		it := &items[i]
		if it.colDef && it.rowDef {
			continue
		}
		switch {
		case it.rowDef: // definite row, auto column
			for cc := 0; ; cc++ {
				if cc+it.cspan > ncols {
					it.row++
					cc = -1
					continue
				}
				if free(it.row, cc, it.cspan, it.rspan) {
					it.col = cc
					break
				}
			}
		case it.colDef: // definite column, auto row
			r := curR
			if it.col < curC {
				r++
			}
			for !free(r, it.col, it.cspan, it.rspan) {
				r++
			}
			it.row = r
			curR, curC = r, it.col+it.cspan
		default:
			r, cc := curR, curC
			for {
				if cc+it.cspan > ncols {
					r++
					cc = 0
					continue
				}
				if free(r, cc, it.cspan, it.rspan) {
					break
				}
				cc++
			}
			it.row, it.col = r, cc
			curR, curC = r, cc+it.cspan
		}
		if curC >= ncols {
			curR, curC = curR+1, 0
		}
		mark(it)
	}
	nrows = max(len(occ), explicitRows)
	for i := range items {
		nrows = max(nrows, items[i].row+items[i].rspan)
	}
	return nrows
}

// sizeColumns resolves final column widths.
func (c *ctx) sizeColumns(cols []gtrack, items []gitem, contentW, gap float32) {
	n := len(cols)
	// content contributions of single-column items
	for i := range items {
		it := &items[i]
		if it.cspan != 1 {
			continue
		}
		t := &cols[it.col]
		if t.fr == 0 && !t.auto && t.min == t.max {
			continue
		}
		mn, mx := c.boxIntrinsic(it.id)
		mn += it.g.ml + it.g.mr
		mx += it.g.ml + it.g.mr
		if t.auto {
			if t.size < mx {
				t.size = mx // temporarily holds max-content contribution
			}
			t.min = max(t.min, min(mn, mx))
		} else if t.fr > 0 && t.floor {
			t.min = max(t.min, mn)
		}
	}
	var gaps = gap * float32(n-1)
	sum := float32(0)
	for i := range cols {
		t := &cols[i]
		switch {
		case t.fr > 0:
			t.size = t.min
		case t.auto:
			t.max = max(t.size, t.min)
			t.size = t.min
		default:
			t.size = max(t.min, t.max)
		}
		sum += t.size
	}
	// grow content-sized tracks toward their max-content
	if free := contentW - gaps - sum; free > 0 {
		var want float32
		for i := range cols {
			if cols[i].auto {
				want += cols[i].max - cols[i].size
			}
		}
		if want > 0 {
			k := min(free/want, 1)
			for i := range cols {
				if cols[i].auto {
					d := (cols[i].max - cols[i].size) * k
					cols[i].size += d
					sum += d
				}
			}
		}
	}
	// distribute flexible space
	var fixed float32
	frozen := make([]bool, n)
	for i := range cols {
		if cols[i].fr == 0 {
			fixed += cols[i].size
			frozen[i] = true
		}
	}
	for iter := 0; iter < n+1; iter++ {
		var frSum, used float32
		for i := range cols {
			if frozen[i] {
				if cols[i].fr > 0 {
					used += cols[i].size
				}
				continue
			}
			frSum += cols[i].fr
		}
		if frSum == 0 {
			break
		}
		space := contentW - gaps - fixed - used
		unit := max(space, 0) / max(frSum, 1)
		changed := false
		for i := range cols {
			if frozen[i] {
				continue
			}
			if v := cols[i].fr * unit; v < cols[i].min {
				cols[i].size = cols[i].min
				frozen[i] = true
				changed = true
			} else {
				cols[i].size = v
			}
		}
		if !changed {
			break
		}
	}
	// stretch auto tracks when nothing flexible absorbs the remaining space
	hasFr := false
	var total float32
	autos := 0
	for i := range cols {
		total += cols[i].size
		hasFr = hasFr || cols[i].fr > 0
		if cols[i].auto {
			autos++
		}
	}
	if free := contentW - gaps - total; !hasFr && autos > 0 && free > 0 {
		for i := range cols {
			if cols[i].auto {
				cols[i].size += free / float32(autos)
			}
		}
	}
}

func (c *ctx) gridContent(id dom.NodeID, cs *css.ComputedStyle, cx, cy, cw, fixedH float32) float32 {
	items := c.gridItems(id, cx, cy, cw)
	if len(items) == 0 && len(cs.GridTemplateRows.Tracks) == 0 {
		if fixedH >= 0 {
			return fixedH
		}
		return 0
	}
	colGap, rowGap := cs.ColumnGap, cs.RowGap
	cols := c.buildColumns(cs, cw, colGap, len(items))
	ncols := len(cols)
	nrows := placeGrid(items, ncols, len(cs.GridTemplateRows.Tracks))
	c.sizeColumns(cols, items, cw, colGap)

	xs := make([]float32, ncols+1)
	var x float32
	for i := range cols {
		xs[i] = x
		x += cols[i].size + colGap
	}
	span := func(it *gitem) (float32, float32) {
		w := float32(0)
		for k := it.col; k < it.col+it.cspan && k < ncols; k++ {
			w += cols[k].size
		}
		w += colGap * float32(it.cspan-1)
		return xs[it.col], w
	}

	// ---- lay out items at provisional y (= cy), measure natural heights
	for i := range items {
		it := &items[i]
		it.c0, it.h0 = len(c.cmds), len(c.hits)
		px, sw := span(it)
		o := boxOpts{forceW: max(sw-it.g.ml-it.g.mr, 0), forceH: -1, bfc: true, noMargins: true}
		it.res = c.layoutBox(it.id, cx+px+it.g.ml, cy, sw, o)
		it.c1, it.h1 = len(c.cmds), len(c.hits)
		it.outerH = it.res.h + it.g.mt + it.g.mb
	}

	// ---- row sizes
	rows := make([]gtrack, nrows)
	tr := cs.GridTemplateRows.Tracks
	for r := range rows {
		if r < len(tr) {
			t := &tr[r]
			switch t.Kind {
			case css.GridTrackLength:
				v := c.trackLen(t, max(fixedH, 0), cs)
				rows[r] = gtrack{min: v, max: v}
			case css.GridTrackFr:
				rows[r] = gtrack{fr: max(t.Fr, 0.0001)}
			case css.GridTrackMinMax:
				mn := float32(0)
				if t.Min != nil && t.Min.Kind == css.GridTrackLength {
					mn = c.trackLen(t.Min, max(fixedH, 0), cs)
				}
				rows[r] = gtrack{min: mn, auto: true}
				if t.Max != nil && t.Max.Kind == css.GridTrackFr {
					rows[r].fr, rows[r].auto = max(t.Max.Fr, 0.0001), false
				} else if t.Max != nil && t.Max.Kind == css.GridTrackLength {
					rows[r].max = max(c.trackLen(t.Max, max(fixedH, 0), cs), mn)
				}
			default:
				rows[r] = gtrack{auto: true}
			}
		} else {
			rows[r] = gtrack{auto: true}
		}
	}
	contentRow := func(r *gtrack) bool { return r.auto || r.fr > 0 || r.min != r.max }
	for i := range items {
		it := &items[i]
		if it.rspan != 1 {
			continue
		}
		r := &rows[it.row]
		if contentRow(r) {
			r.size = max(r.size, it.outerH)
		}
	}
	for r := range rows {
		t := &rows[r]
		switch {
		case t.fr == 0 && !t.auto && t.min == t.max:
			t.size = t.min
		case t.fr == 0 && t.max > 0 && t.size > t.max:
			t.size = max(t.max, t.min)
		default:
			t.size = max(t.size, t.min)
		}
	}
	for i := range items { // spanning items grow the last spanned row
		it := &items[i]
		if it.rspan <= 1 {
			continue
		}
		var have float32
		for k := it.row; k < it.row+it.rspan && k < nrows; k++ {
			have += rows[k].size
		}
		have += rowGap * float32(it.rspan-1)
		if d := it.outerH - have; d > 0 {
			last := min(it.row+it.rspan, nrows) - 1
			if contentRow(&rows[last]) {
				rows[last].size += d
			}
		}
	}
	// fr rows share leftover definite height
	if fixedH >= 0 {
		var frSum, used float32
		for r := range rows {
			if rows[r].fr > 0 {
				frSum += rows[r].fr
			} else {
				used += rows[r].size
			}
		}
		if frSum > 0 {
			unit := max(fixedH-used-rowGap*float32(nrows-1), 0) / max(frSum, 1)
			for r := range rows {
				if rows[r].fr > 0 {
					rows[r].size = max(rows[r].fr*unit, rows[r].size)
				}
			}
		}
	}
	ys := make([]float32, nrows+1)
	var y float32
	for r := range rows {
		ys[r] = y
		y += rows[r].size + rowGap
	}
	total := y - rowGap
	if nrows == 0 {
		total = 0
	}

	// ---- position, align and stretch items
	for i := range items {
		it := &items[i]
		last := min(it.row+it.rspan, nrows) - 1
		cellH := ys[last] + rows[last].size - ys[it.row]
		dy := ys[it.row] + it.g.mt
		al := cs.AlignItems
		if it.cs.AlignSelf != css.AlignAuto {
			al = it.cs.AlignSelf
		}
		switch al {
		case css.AlignCenter:
			dy += max(cellH-it.outerH, 0) / 2
		case css.AlignEnd:
			dy += max(cellH-it.outerH, 0)
		}
		if dy != 0 {
			c.shiftRange(it.c0, it.c1, it.h0, it.h1, 0, dy)
		}
		if al == css.AlignStretch && it.cs.Height.IsAuto() && cellH-it.g.mt-it.g.mb > it.res.h {
			c.setBoxHeight(it.res.ref, it.cs, cellH-it.g.mt-it.g.mb)
		}
	}
	return total
}

// gridIntrinsic estimates min/max-content widths of a grid container.
func (c *ctx) gridIntrinsic(id dom.NodeID, cs *css.ComputedStyle) (float32, float32) {
	tpl := &cs.GridTemplateColumns
	ncols := len(tpl.Tracks)
	if tpl.AutoRepeat != css.GridRepeatNone {
		ncols = max(ncols, 1) + 1
	}
	ncols = max(ncols, 1)
	allFixed := ncols == len(tpl.Tracks) && tpl.AutoRepeat == css.GridRepeatNone
	var fixedSum float32
	if allFixed {
		for i := range tpl.Tracks {
			if tpl.Tracks[i].Kind != css.GridTrackLength {
				allFixed = false
				break
			}
			fixedSum += c.trackLen(&tpl.Tracks[i], 0, cs)
		}
	}
	gap := cs.ColumnGap
	var minAll, rowSum, maxAll float32
	k := 0
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Removed || cn.Type != dom.ElementNode || c.skipped(ch) || outOfFlow(&c.st.Styles[ch]) {
			continue
		}
		mn, mx := c.outerIntrinsic(ch)
		minAll = max(minAll, mn)
		if k > 0 {
			rowSum += gap
		}
		rowSum += mx
		k++
		if k == ncols {
			maxAll = max(maxAll, rowSum)
			rowSum, k = 0, 0
		}
	}
	maxAll = max(maxAll, rowSum)
	if allFixed {
		w := fixedSum + gap*float32(ncols-1)
		return w, w
	}
	return minAll, max(maxAll, minAll)
}
