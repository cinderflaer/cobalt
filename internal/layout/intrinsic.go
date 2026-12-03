package layout

import (
	"strings"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
)

// textMinMax returns the min-content (longest word) and max-content widths of s.
func textMinMax(s string, cs *css.ComputedStyle) (mn, mx float32) {
	fs, bold, italic, mono := cs.FontSize, cs.FontWeight >= 600, cs.FontItalic, cs.Monospace
	switch cs.WhiteSpace {
	case css.WhiteSpacePre, css.WhiteSpacePreWrap:
		for _, line := range strings.Split(s, "\n") {
			w := measure(line, fs, bold, italic, mono)
			mx = max(mx, w)
			if cs.WhiteSpace == css.WhiteSpacePre {
				mn = max(mn, w)
			} else {
				for _, wd := range strings.Fields(line) {
					mn = max(mn, measure(wd, fs, bold, italic, mono))
				}
			}
		}
		return
	}
	sp := spaceWidth(fs, bold, italic, mono)
	first := true
	i := 0
	for i < len(s) {
		if isWS(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && !isWS(s[j]) {
			j++
		}
		if isZeroWidthOnly(s[i:j]) {
			i = j
			continue
		}
		w := measure(s[i:j], fs, bold, italic, mono)
		mn = max(mn, w)
		if !first {
			mx += sp
		}
		mx += w
		first = false
		i = j
	}
	if cs.WhiteSpace == css.WhiteSpaceNowrap {
		mn = mx
	}
	return
}

// textRunMinMax returns the min-content and max-content widths of a contiguous
// run of sibling text nodes (e.g., separated only by HTML comments inside a flex container).
func (c *ctx) textRunMinMax(ids []dom.NodeID) (mn, mx float32) {
	if len(ids) == 1 {
		id := ids[0]
		return textMinMax(c.doc.Nodes[id].Data, &c.st.Styles[id])
	}
	first := true
	pendSpace := false
	var lastSP float32
	for _, id := range ids {
		s := c.doc.Nodes[id].Data
		cs := &c.st.Styles[id]
		fs, bold, italic, mono := cs.FontSize, cs.FontWeight >= 600, cs.FontItalic, cs.Monospace
		if cs.WhiteSpace == css.WhiteSpacePre || cs.WhiteSpace == css.WhiteSpacePreWrap {
			tmn, tmx := textMinMax(s, cs)
			mn = max(mn, tmn)
			mx += tmx
			first = false
			pendSpace = false
			continue
		}
		sp := spaceWidth(fs, bold, italic, mono)
		i := 0
		for i < len(s) {
			if isWS(s[i]) {
				if !first {
					pendSpace = true
					lastSP = sp
				}
				i++
				continue
			}
			j := i
			for j < len(s) && !isWS(s[j]) {
				j++
			}
			if isZeroWidthOnly(s[i:j]) {
				i = j
				continue
			}
			w := measure(s[i:j], fs, bold, italic, mono)
			mn = max(mn, w)
			if !first && pendSpace {
				mx += lastSP
			}
			mx += w
			first = false
			pendSpace = false
			i = j
		}
	}
	if len(ids) > 0 && c.st.Styles[ids[0]].WhiteSpace == css.WhiteSpaceNowrap {
		mn = mx
	}
	return
}

// contentIntrinsic returns the content-box min/max-content widths of an element.
func (c *ctx) contentIntrinsic(id dom.NodeID) (float32, float32) {
	if c.minC[id] >= 0 {
		return c.minC[id], c.maxC[id]
	}
	cs := &c.st.Styles[id]
	var mn, mx float32
	switch cs.Display {
	case css.DisplayTable:
		mn, mx = c.tableIntrinsic(id)
	case css.DisplayFlex, css.DisplayInlineFlex:
		mn, mx = c.flexIntrinsic(id, cs)
	case css.DisplayGrid, css.DisplayInlineGrid:
		mn, mx = c.gridIntrinsic(id, cs)
	default:
		mn, mx = c.flowIntrinsic(id)
	}
	c.minC[id], c.maxC[id] = mn, mx
	return mn, mx
}

// boxIntrinsic returns border-box intrinsic widths (excluding margins).
func (c *ctx) boxIntrinsic(id dom.NodeID) (float32, float32) {
	n := &c.doc.Nodes[id]
	cs := &c.st.Styles[id]
	g := c.geomOf(cs, 0)
	ext := g.pl + g.pr + g.bl + g.br
	if isReplaced(n.Tag) {
		w, _ := c.replacedDims(id, n, cs, -1)
		return w, w
	}
	if !cs.Width.IsAuto() && cs.Width.Unit != css.UnitPercent {
		cw := c.res(cs.Width, 0, cs)
		if cs.BoxSizing == css.BoxSizingBorderBox {
			cw -= ext
		}
		w := max(cw, 0) + ext
		return w, w
	}
	cmin, cmax := c.contentIntrinsic(id)
	if !cs.MaxWidth.IsNone() && !cs.MaxWidth.IsAuto() && cs.MaxWidth.Unit != css.UnitPercent {
		m := c.res(cs.MaxWidth, 0, cs)
		if cs.BoxSizing == css.BoxSizingBorderBox {
			m -= ext
		}
		cmax = min(cmax, m)
		cmin = min(cmin, m)
	}
	if !cs.MinWidth.IsAuto() && !cs.MinWidth.IsNone() && cs.MinWidth.Unit != css.UnitPercent {
		m := c.res(cs.MinWidth, 0, cs)
		if cs.BoxSizing == css.BoxSizingBorderBox {
			m -= ext
		}
		cmax = max(cmax, m)
		cmin = max(cmin, m)
	}
	return max(cmin, 0) + ext, max(cmax, 0) + ext
}

// outerIntrinsic is boxIntrinsic plus horizontal margins.
func (c *ctx) outerIntrinsic(id dom.NodeID) (float32, float32) {
	if c.skipped(id) {
		return 0, 0
	}
	cs := &c.st.Styles[id]
	g := c.geomOf(cs, 0)
	mn, mx := c.boxIntrinsic(id)
	return mn + g.ml + g.mr, mx + g.ml + g.mr
}

func (c *ctx) flowIntrinsic(id dom.NodeID) (float32, float32) {
	var runMax, minAll, maxAll float32
	flush := func() {
		maxAll = max(maxAll, runMax)
		runMax = 0
	}
	var walk func(id dom.NodeID)
	walk = func(id dom.NodeID) {
		for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
			cn := &c.doc.Nodes[ch]
			if cn.Removed {
				continue
			}
			if cn.Type == dom.TextNode {
				cs := &c.st.Styles[ch]
				mn, mx := textMinMax(cn.Data, cs)
				minAll = max(minAll, mn)
				runMax += mx
				continue
			}
			if cn.Type != dom.ElementNode || c.skipped(ch) {
				continue
			}
			cs := &c.st.Styles[ch]
			if outOfFlow(cs) {
				continue
			}
			if cn.Tag == dom.TagBr {
				flush()
				continue
			}
			if cs.Float != css.FloatNone {
				mn, mx := c.outerIntrinsic(ch)
				minAll = max(minAll, mn)
				runMax += mx
				continue
			}
			if c.isBlock(ch) {
				flush()
				mn, mx := c.outerIntrinsic(ch)
				minAll = max(minAll, mn)
				maxAll = max(maxAll, mx)
				continue
			}
			if cs.Display != css.DisplayInline || isReplaced(cn.Tag) {
				mn, mx := c.outerIntrinsic(ch)
				minAll = max(minAll, mn)
				runMax += mx
				continue
			}
			g := c.geomOf(cs, 0)
			runMax += g.ml + g.bl + g.pl
			walk(ch)
			runMax += g.mr + g.br + g.pr
		}
	}
	walk(id)
	flush()
	return minAll, maxAll
}

func (c *ctx) flexIntrinsic(id dom.NodeID, cs *css.ComputedStyle) (float32, float32) {
	col := cs.FlexDirection == css.FlexColumn || cs.FlexDirection == css.FlexColumnReverse
	var mnT, mxT, mnM, mxM float32
	n := 0
	var textRun []dom.NodeID
	hasNonBlank := false
	flushText := func() {
		if len(textRun) == 0 {
			return
		}
		if hasNonBlank {
			mn, mx := c.textRunMinMax(textRun)
			if mx > 0 {
				n++
				mnT += mn
				mxT += mx
				mnM = max(mnM, mn)
				mxM = max(mxM, mx)
			}
		}
		textRun = textRun[:0]
		hasNonBlank = false
	}
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if cn.Removed {
			continue
		}
		if cn.Type == dom.TextNode {
			textRun = append(textRun, ch)
			if !isBlank(cn.Data) {
				hasNonBlank = true
			}
			continue
		}
		if cn.Type == dom.ElementNode {
			if c.skipped(ch) || outOfFlow(&c.st.Styles[ch]) {
				continue
			}
			flushText()
			mn, mx := c.outerIntrinsic(ch)
			n++
			mnT += mn
			mxT += mx
			mnM = max(mnM, mn)
			mxM = max(mxM, mx)
		}
	}
	flushText()
	if col {
		return mnM, mxM
	}
	gap := cs.ColumnGap * float32(max(n-1, 0))
	if cs.FlexWrap == css.FlexWrapOn {
		return mnM, mxT + gap
	}
	return mnT + gap, mxT + gap
}
