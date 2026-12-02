package layout

import (
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

type tcell struct {
	id           dom.NodeID
	cs           *css.ComputedStyle
	col, cs0, rs int // column index, colspan, rowspan
	mn, mx       float32
	fixed, pct   float32
}

type trow struct {
	id    dom.NodeID
	cs    *css.ComputedStyle
	group int // index into groups or -1
	cells []tcell
}

type tgroup struct {
	id dom.NodeID
	cs *css.ComputedStyle
}

type tmodel struct {
	rows    []trow
	groups  []tgroup
	ncols   int
	colMin  []float32
	colMax  []float32
	colFix  []float32
	colPct  []float32
	caption dom.NodeID
	spacing float32
}

const maxTableCols = 1000

func atoiAttr(c *ctx, id dom.NodeID, name string, def int) int {
	v := strings.TrimSpace(c.attr(id, name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return def
	}
	return min(n, maxTableCols)
}

func (c *ctx) buildTable(id dom.NodeID) *tmodel {
	m := &tmodel{caption: dom.NoNode, spacing: 2}
	if v := strings.TrimSpace(c.attr(id, "cellspacing")); v != "" {
		if f, ok := css.ParseNumber(v); ok && f >= 0 {
			m.spacing = f
		}
	}
	var occ []int
	addRow := func(rid dom.NodeID, group int) {
		rcs := &c.st.Styles[rid]
		row := trow{id: rid, cs: rcs, group: group}
		for i := range occ {
			if occ[i] > 0 {
				occ[i]--
			}
		}
		col := 0
		for ch := c.doc.Nodes[rid].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
			cn := &c.doc.Nodes[ch]
			if cn.Type != dom.ElementNode || c.skipped(ch) {
				continue
			}
			ccs := &c.st.Styles[ch]
			if ccs.Display != css.DisplayTableCell {
				continue
			}
			for col < len(occ) && occ[col] > 0 {
				col++
			}
			if col >= maxTableCols {
				break
			}
			cs0 := atoiAttr(c, ch, "colspan", 1)
			if col+cs0 > maxTableCols {
				cs0 = maxTableCols - col
			}
			cell := tcell{id: ch, cs: ccs, col: col,
				cs0: cs0, rs: atoiAttr(c, ch, "rowspan", 1)}
			cell.mn, cell.mx = c.boxIntrinsic(ch)
			if !ccs.Width.IsAuto() {
				if ccs.Width.Unit == css.UnitPercent {
					cell.pct = ccs.Width.Value
				} else {
					g := c.geomOf(ccs, 0)
					v := c.res(ccs.Width, 0, ccs)
					if ccs.BoxSizing != css.BoxSizingBorderBox {
						v += g.pl + g.pr + g.bl + g.br
					}
					cell.fixed = v
				}
			}
			for len(occ) < col+cell.cs0 {
				occ = append(occ, 0)
			}
			for k := 0; k < cell.cs0; k++ {
				occ[col+k] = cell.rs
			}
			col += cell.cs0
			row.cells = append(row.cells, cell)
			if col > m.ncols {
				m.ncols = col
			}
		}
		m.rows = append(m.rows, row)
	}
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Type != dom.ElementNode || c.skipped(ch) {
			continue
		}
		cs := &c.st.Styles[ch]
		switch {
		case cn.Tag == dom.TagCaption:
			if m.caption == dom.NoNode {
				m.caption = ch
			}
		case cs.Display == css.DisplayTableRowGroup:
			gi := len(m.groups)
			m.groups = append(m.groups, tgroup{id: ch, cs: cs})
			for r := c.doc.Nodes[ch].FirstChild; r != dom.NoNode; r = c.doc.Nodes[r].NextSibling {
				rn := &c.doc.Nodes[r]
				if rn.Type == dom.ElementNode && !c.skipped(r) && c.st.Styles[r].Display == css.DisplayTableRow {
					addRow(r, gi)
				}
			}
		case cs.Display == css.DisplayTableRow:
			addRow(ch, -1)
		}
	}
	n := m.ncols
	m.colMin = make([]float32, n)
	m.colMax = make([]float32, n)
	m.colFix = make([]float32, n)
	m.colPct = make([]float32, n)
	for _, r := range m.rows {
		for _, ce := range r.cells {
			if ce.cs0 != 1 {
				continue
			}
			m.colMin[ce.col] = max(m.colMin[ce.col], ce.mn)
			m.colMax[ce.col] = max(m.colMax[ce.col], ce.mx)
			m.colFix[ce.col] = max(m.colFix[ce.col], ce.fixed)
			m.colPct[ce.col] = max(m.colPct[ce.col], ce.pct)
		}
	}
	for _, r := range m.rows {
		for _, ce := range r.cells {
			if ce.cs0 == 1 {
				continue
			}
			span := float32(ce.cs0)
			var sMin, sMax float32
			for k := 0; k < ce.cs0; k++ {
				sMin += m.colMin[ce.col+k]
				sMax += m.colMax[ce.col+k]
			}
			inner := m.spacing * (span - 1)
			if d := ce.mn - inner - sMin; d > 0 {
				for k := 0; k < ce.cs0; k++ {
					m.colMin[ce.col+k] += d / span
				}
			}
			if d := ce.mx - inner - sMax; d > 0 {
				for k := 0; k < ce.cs0; k++ {
					m.colMax[ce.col+k] += d / span
				}
			}
		}
	}
	for i := 0; i < n; i++ {
		m.colMax[i] = max(m.colMax[i], m.colMin[i])
	}
	return m
}

func (c *ctx) tableIntrinsic(id dom.NodeID) (float32, float32) {
	m := c.buildTable(id)
	var mn, mx float32
	for i := 0; i < m.ncols; i++ {
		mn += m.colMin[i]
		mx += max(m.colMax[i], m.colFix[i])
	}
	sp := m.spacing * float32(m.ncols+1)
	if m.caption != dom.NoNode {
		cmn, cmx := c.outerIntrinsic(m.caption)
		mn, mx = max(mn+sp, cmn), max(mx+sp, cmx)
		return mn, mx
	}
	return mn + sp, mx + sp
}

// columnWidths distributes avail (excluding spacing) among the columns.
func (m *tmodel) columnWidths(avail float32) []float32 {
	n := m.ncols
	w := make([]float32, n)
	rigid := make([]bool, n)
	var rigidSum float32
	for i := 0; i < n; i++ {
		var fw float32
		switch {
		case m.colPct[i] > 0:
			fw = m.colPct[i] / 100 * (avail + m.spacing*float32(n+1))
		case m.colFix[i] > 0:
			fw = m.colFix[i]
		default:
			continue
		}
		fw = max(fw, m.colMin[i])
		w[i], rigid[i] = fw, true
		rigidSum += fw
	}
	rem := avail - rigidSum
	var sMin, sMax float32
	nf := 0
	for i := 0; i < n; i++ {
		if !rigid[i] {
			sMin += m.colMin[i]
			sMax += m.colMax[i]
			nf++
		}
	}
	if nf == 0 {
		if rem > 0 && n > 0 {
			for i := range w {
				w[i] += rem / float32(n)
			}
		}
		return w
	}
	for i := 0; i < n; i++ {
		if rigid[i] {
			continue
		}
		switch {
		case rem >= sMax:
			if sMax > 0 {
				w[i] = m.colMax[i] + (rem-sMax)*m.colMax[i]/sMax
			} else {
				w[i] = rem / float32(nf)
			}
		case rem <= sMin:
			w[i] = m.colMin[i]
		default:
			t := (rem - sMin) / (sMax - sMin)
			w[i] = m.colMin[i] + (m.colMax[i]-m.colMin[i])*t
		}
	}
	return w
}

func (c *ctx) tableContent(id dom.NodeID, cx, cy, cw float32) float32 {
	m := c.buildTable(id)
	y := cy
	if m.caption != dom.NoNode {
		ccs := &c.st.Styles[m.caption]
		g := c.geomOf(ccs, cw)
		y += g.mt
		r := c.layoutBox(m.caption, cx, y, cw, defOpts)
		y += r.h + g.mb
	}
	if m.ncols == 0 {
		return y - cy
	}
	sp := m.spacing
	avail := max(cw-sp*float32(m.ncols+1), 0)
	widths := m.columnWidths(avail)
	xs := make([]float32, m.ncols)
	x := cx + sp
	var total float32
	for i := range widths {
		xs[i] = x
		x += widths[i] + sp
		total += widths[i]
	}
	tw := total + sp*float32(m.ncols+1)
	y += sp
	type grp struct {
		ref   boxRef
		y0    float32
		done  bool
		valid bool
	}
	groups := make([]grp, len(m.groups))
	for ri := range m.rows {
		row := &m.rows[ri]
		if row.group >= 0 {
			gp := &groups[row.group]
			if !gp.valid {
				gp.valid = true
				gp.y0 = y
				gp.ref = c.reserve(m.groups[row.group].cs)
			}
		}
		rref := c.reserve(row.cs)
		rowTop := y
		type placed struct {
			cell   *tcell
			res    boxRes
			c0, h0 int
			c1, h1 int
		}
		pl := make([]placed, 0, len(row.cells))
		var rowH float32
		for k := range row.cells {
			ce := &row.cells[k]
			w := sp * float32(ce.cs0-1)
			for q := 0; q < ce.cs0; q++ {
				w += widths[ce.col+q]
			}
			o := defOpts
			o.forceW = w
			o.bfc = true
			o.noMargins = true
			p := placed{cell: ce}
			p.c0, p.h0 = len(c.cmds), len(c.hits)
			p.res = c.layoutBox(ce.id, xs[ce.col], y, w, o)
			p.c1, p.h1 = len(c.cmds), len(c.hits)
			if ce.rs <= 1 {
				rowH = max(rowH, p.res.h)
			}
			pl = append(pl, p)
		}
		for _, p := range pl {
			ce := p.cell
			if p.res.h < rowH && ce.rs <= 1 {
				c.setBoxHeight(p.res.ref, ce.cs, rowH)
				va := strings.ToLower(c.attr(ce.id, "valign"))
				if va == "" {
					va = strings.ToLower(c.attr(row.id, "valign"))
				}
				if va == "middle" || va == "center" || va == "bottom" {
					d := rowH - p.res.h
					if va != "bottom" {
						d /= 2
					}
					start := p.c0
					if p.res.ref.base >= 0 {
						start = p.res.ref.base + 1 + p.res.ref.visCount
						if p.res.ref.clip {
							start++
						}
					}
					c.shiftRange(start, p.c1, p.h0, p.h1, 0, d)
				}
			}
		}
		c.fillBox(rref, types.Rect{X: cx + sp, Y: rowTop, W: total + sp*float32(m.ncols-1), H: rowH}, row.cs)
		y += rowH + sp
		if row.group >= 0 {
			groups[row.group].done = true
			// update group box after each row (final write wins)
			g := groups[row.group]
			c.fillBox(g.ref, types.Rect{X: cx + sp, Y: g.y0, W: total + sp*float32(m.ncols-1), H: y - sp - g.y0}, m.groups[row.group].cs)
		}
	}
	_ = tw
	return y - cy
}
