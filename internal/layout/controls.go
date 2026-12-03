package layout

import (
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

var (
	ctlBorder   = types.Color{R: 0x76, G: 0x76, B: 0x76, A: 255}
	ctlFill     = types.Color{R: 255, G: 255, B: 255, A: 255}
	ctlButton   = types.Color{R: 0xef, G: 0xef, B: 0xef, A: 255}
	ctlText     = types.Color{R: 0x1a, G: 0x1a, B: 0x1a, A: 255}
	ctlMuted    = types.Color{R: 0x75, G: 0x75, B: 0x75, A: 255}
	ctlAccent   = types.Color{R: 0x00, G: 0x60, B: 0xdf, A: 255}
	ctlInsetX   = float32(6)
	defaultImgW = float32(240)
	defaultImgH = float32(160)
)

func (c *ctx) inputType(id dom.NodeID) string {
	t := strings.ToLower(strings.TrimSpace(c.attr(id, "type")))
	if t == "" {
		t = "text"
	}
	return t
}

func numAttr(c *ctx, id dom.NodeID, name string) (float32, bool) {
	v := strings.TrimSpace(c.attr(id, name))
	v = strings.TrimSuffix(v, "px")
	f, ok := css.ParseNumber(v)
	return f, ok && f >= 0
}

func (c *ctx) collapsedText(id dom.NodeID) string {
	return strings.Join(strings.Fields(c.doc.TextContent(id)), " ")
}

func (c *ctx) buttonLabel(id dom.NodeID, n *dom.Node) string {
	if n.Tag == dom.TagInput {
		if c.doc.HasAttribute(id, "value") {
			v := strings.TrimSpace(c.attr(id, "value"))
			if v != "" {
				return v
			}
			// Explicit empty value="" on a submit input (commonly paired with a
			// CSS background-image icon like DuckDuckGo's search button): show a
			// compact "Go" label so the control stays clear without clipping.
			if c.inputType(id) == "submit" {
				return "Go"
			}
			return ""
		}
		switch c.inputType(id) {
		case "submit":
			return "Submit"
		case "reset":
			return "Reset"
		}
		return ""
	}
	return c.collapsedText(id)
}

func (c *ctx) selectedOption(id dom.NodeID) (label, value string, maxW float32) {
	cs := &c.st.Styles[id]
	bold, italic, mono := cs.FontWeight >= 600, cs.FontItalic, cs.Monospace
	first := true
	found := false
	c.doc.Walk(id, func(o dom.NodeID) bool {
		on := &c.doc.Nodes[o]
		if on.Type != dom.ElementNode || on.Tag != dom.TagOption {
			return true
		}
		t := c.collapsedText(o)
		v := c.attr(o, "value")
		if !c.doc.HasAttribute(o, "value") {
			v = t
		}
		maxW = max(maxW, measure(t, cs.FontSize, bold, italic, mono))
		if (first && !found) || (c.doc.HasAttribute(o, "selected") && !found) {
			label, value = t, v
			if c.doc.HasAttribute(o, "selected") {
				found = true
			}
		}
		first = false
		return true
	})
	return
}

// replacedDims returns the border-box size of a replaced element. availW < 0
// means the containing width is unknown (percentages are ignored).
func (c *ctx) replacedDims(id dom.NodeID, n *dom.Node, cs *css.ComputedStyle, availW float32) (float32, float32) {
	g := c.geomOf(cs, max(availW, 0))
	extW := g.pl + g.pr + g.bl + g.br
	extH := g.pt + g.pb + g.bt + g.bb
	bb := cs.BoxSizing == css.BoxSizingBorderBox
	pctOK := func(l css.Length) bool { return l.Unit != css.UnitPercent || availW >= 0 }
	wSet := !cs.Width.IsAuto() && pctOK(cs.Width)
	hSet := !cs.Height.IsAuto() && cs.Height.Unit != css.UnitPercent
	var w, h float32 // content box
	if wSet {
		w = c.res(cs.Width, max(availW, 0), cs)
		if bb {
			w -= extW
		}
	}
	if hSet {
		h = c.res(cs.Height, 0, cs)
		if bb {
			h -= extH
		}
	}
	w, h = max(w, 0), max(h, 0)
	setOuter := func(dw, dh float32) {
		if !wSet {
			w = dw
		}
		if !hSet {
			h = dh
		}
	}
	switch n.Tag {
	case dom.TagImg:
		ratio := defaultImgH / defaultImgW
		switch {
		case wSet && hSet && w > 0 && h > 0:
			ratio = h / w
		case wSet:
			h = w * ratio
		case hSet:
			w = h / ratio
		default:
			w = defaultImgW
			if availW > 0 && w > availW-extW {
				w = max(availW-extW, 0)
			}
			h = w * ratio
		}
		if !cs.MaxWidth.IsNone() && !cs.MaxWidth.IsAuto() && pctOK(cs.MaxWidth) {
			mw := c.res(cs.MaxWidth, max(availW, 0), cs)
			if bb {
				mw -= extW
			}
			if w > mw && w > 0 {
				h = h * mw / w
				w = max(mw, 0)
			}
		}
		if !cs.MinWidth.IsAuto() && !cs.MinWidth.IsNone() && pctOK(cs.MinWidth) {
			mw := c.res(cs.MinWidth, max(availW, 0), cs)
			if bb {
				mw -= extW
			}
			if w < mw && w > 0 {
				h = h * mw / w
				w = mw
			}
		}
	case dom.TagInput:
		switch t := c.inputType(id); t {
		case "checkbox", "radio":
			setOuter(14-extW, 14-extH)
		case "submit", "button", "reset", "image":
			setOuter(c.buttonContentW(id, n, cs, g), c.buttonContentH(id, n, cs, g))
			w = c.clampReplacedW(cs, w, availW, extW, bb, pctOK)
			h = c.clampReplacedH(cs, h, extH, bb)
		default:
			cw := float32(170)
			if sz, ok := numAttr(c, id, "size"); ok && sz > 0 {
				cw = sz*7 + 12
			}
			setOuter(cw-extW, max(cs.LineHeight+10, 28)-extH)
			w = c.clampReplacedW(cs, w, availW, extW, bb, pctOK)
			h = c.clampReplacedH(cs, h, extH, bb)
		}
	case dom.TagButton:
		setOuter(c.buttonContentW(id, n, cs, g), c.buttonContentH(id, n, cs, g))
		w = c.clampReplacedW(cs, w, availW, extW, bb, pctOK)
		h = c.clampReplacedH(cs, h, extH, bb)
	case dom.TagTextarea:
		cols, rows := float32(20), float32(2)
		if v, ok := numAttr(c, id, "cols"); ok && v > 0 {
			cols = v
		}
		if v, ok := numAttr(c, id, "rows"); ok && v > 0 {
			rows = v
		}
		setOuter(cols*7.2+16-extW, rows*cs.LineHeight+12-extH)
		h = c.clampReplacedH(cs, h, extH, bb)
	case dom.TagSelect:
		_, _, mw := c.selectedOption(id)
		setOuter(max(mw+34, 60)-extW, max(cs.LineHeight+10, 28)-extH)
		if wSet && availW > 0 && cs.Width.Unit == css.UnitPercent && cs.Width.Value > 100 && w+extW > availW {
			// Legacy CSS hack (e.g., width: 140% inside an overflow:hidden wrapper)
			// intended only to hide OS-native dropdown arrows; clamp to availW so
			// Cobalt's 4-sided border and dropdown indicator remain unclipped.
			w = max(availW-extW, 0)
		}
		h = c.clampReplacedH(cs, h, extH, bb)
	case dom.TagSvg:
		aw, okW := numAttr(c, id, "width")
		ah, okH := numAttr(c, id, "height")
		vbw, vbh := svgViewBox(c.attr(id, "viewbox"))
		haveVB := vbw > 0 && vbh > 0
		if wSet {
			aw, okW = w, true
		}
		if hSet {
			ah, okH = h, true
		}
		ratio := float32(1)
		switch {
		case haveVB:
			ratio = vbh / vbw
		case okW && okH && aw > 0 && ah > 0:
			ratio = ah / aw
		}
		switch {
		case okW && okH:
		case okW:
			ah = aw * ratio
		case okH:
			aw = ah / ratio
		case haveVB:
			aw, ah = vbw, vbh
			if availW > 0 && aw > availW-extW {
				aw = max(availW-extW, 0)
				ah = aw * ratio
			}
		default:
			aw, ah = 32, 32
		}
		cw := c.clampReplacedW(cs, aw, availW, extW, bb, pctOK)
		if cw != aw && !hSet && aw > 0 {
			ah = cw * ratio
		}
		aw = cw
		ch := c.clampReplacedH(cs, ah, extH, bb)
		if ch != ah && !wSet && ah > 0 && ratio > 0 {
			aw = ch / ratio
		}
		ah = ch
		w, h = aw, ah
	case dom.TagVideo:
		aw, okW := numAttr(c, id, "width")
		ah, okH := numAttr(c, id, "height")
		if wSet {
			aw, okW = w, true
		}
		if hSet {
			ah, okH = h, true
		}
		okW, okH = okW && aw > 0, okH && ah > 0
		const vr = float32(270) / 480
		switch {
		case okW && okH:
		case okW:
			ah = aw * vr
		case okH:
			aw = ah / vr
		default:
			aw, ah = 480, 270
			if availW > 0 && aw > availW-extW {
				aw = max(availW-extW, 0)
				ah = aw * vr
			}
		}
		w, h = aw, ah
	case dom.TagAudio:
		setOuter(300, 32)
	default:
		aw, ok1 := numAttr(c, id, "width")
		ah, ok2 := numAttr(c, id, "height")
		if !ok1 {
			aw = 300
		}
		if !ok2 {
			ah = 150
		}
		setOuter(aw, ah)
	}
	return max(w, 0) + extW, max(h, 0) + extH
}

func (c *ctx) clampReplacedW(cs *css.ComputedStyle, w, availW, extW float32, bb bool, pctOK func(css.Length) bool) float32 {
	if !cs.MaxWidth.IsNone() && !cs.MaxWidth.IsAuto() && pctOK(cs.MaxWidth) {
		mw := c.res(cs.MaxWidth, max(availW, 0), cs)
		if bb {
			mw -= extW
		}
		w = min(w, max(mw, 0))
	}
	if !cs.MinWidth.IsAuto() && !cs.MinWidth.IsNone() && pctOK(cs.MinWidth) {
		mw := c.res(cs.MinWidth, max(availW, 0), cs)
		if bb {
			mw -= extW
		}
		w = max(w, mw)
	}
	return max(w, 0)
}

func (c *ctx) clampReplacedH(cs *css.ComputedStyle, h, extH float32, bb bool) float32 {
	if !cs.MaxHeight.IsNone() && !cs.MaxHeight.IsAuto() && cs.MaxHeight.Unit != css.UnitPercent {
		mh := c.res(cs.MaxHeight, 0, cs)
		if bb {
			mh -= extH
		}
		h = min(h, max(mh, 0))
	}
	if !cs.MinHeight.IsAuto() && !cs.MinHeight.IsNone() && cs.MinHeight.Unit != css.UnitPercent {
		mh := c.res(cs.MinHeight, 0, cs)
		if bb {
			mh -= extH
		}
		h = max(h, mh)
	}
	return max(h, 0)
}

func (c *ctx) findButtonSVG(id dom.NodeID) dom.NodeID {
	found := dom.NoNode
	c.doc.Walk(id, func(ch dom.NodeID) bool {
		if ch == id {
			return true
		}
		cn := &c.doc.Nodes[ch]
		if cn.Removed || cn.Type != dom.ElementNode {
			return true
		}
		if c.skipped(ch) {
			return false
		}
		if cn.Tag == dom.TagSvg {
			found = ch
			return false
		}
		return true
	})
	return found
}

func (c *ctx) buttonContentW(id dom.NodeID, n *dom.Node, cs *css.ComputedStyle, g geom) float32 {
	label := c.buttonLabel(id, n)
	if label == "" && n.Tag == dom.TagButton {
		if svgID := c.findButtonSVG(id); svgID != dom.NoNode {
			sw, _ := c.replacedDims(svgID, &c.doc.Nodes[svgID], &c.st.Styles[svgID], -1)
			if sw > 0 {
				return sw
			}
		}
	}
	tw := measure(label, cs.FontSize, cs.FontWeight >= 600, cs.FontItalic, cs.Monospace)
	pad := g.pl + g.pr
	if pad < 16 {
		return max(tw+(16-pad), 44-g.bl-g.br-pad)
	}
	return tw
}

func (c *ctx) buttonContentH(id dom.NodeID, n *dom.Node, cs *css.ComputedStyle, g geom) float32 {
	if c.buttonLabel(id, n) == "" && n.Tag == dom.TagButton {
		if svgID := c.findButtonSVG(id); svgID != dom.NoNode {
			_, sh := c.replacedDims(svgID, &c.doc.Nodes[svgID], &c.st.Styles[svgID], -1)
			if sh > 0 {
				return sh
			}
		}
	}
	if g.pt+g.pb == 0 {
		return max(cs.LineHeight+10, 28) - g.bt - g.bb
	}
	return cs.LineHeight
}

func (c *ctx) layoutReplaced(id dom.NodeID, n *dom.Node, cs *css.ComputedStyle, x, y, availW float32, o boxOpts) boxRes {
	g := c.geomOf(cs, availW)
	if o.noMargins {
		g.ml, g.mr, g.mt, g.mb = 0, 0, 0, 0
		g.mlAuto, g.mrAuto = false, false
	}
	w, h := c.replacedDims(id, n, cs, availW)
	if o.forceW >= 0 {
		if cs.Height.IsAuto() && w > 0 && n.Tag == dom.TagImg {
			h = h * o.forceW / w
		}
		w = o.forceW
		g.mlAuto, g.mrAuto = false, false
	}
	if o.forceH >= 0 {
		h = o.forceH
	}
	if free := availW - w - g.ml - g.mr; free > 0 && !o.shrink && o.forceW < 0 && cs.Display == css.DisplayBlock {
		switch {
		case g.mlAuto && g.mrAuto:
			g.ml, g.mr = free/2, free/2
		case g.mlAuto:
			g.ml = free
		}
	}
	bx := x + g.ml
	rect := types.Rect{X: bx, Y: y, W: w, H: h}
	savedAlpha := c.alpha
	if cs.Opacity < 1 {
		c.alpha *= cs.Opacity
	}
	cmd0, hit0 := len(c.cmds), len(c.hits)
	visible := cs.Visibility == css.VisibilityVisible
	ref := c.reserve(cs)
	bo := h
	if visible {
		bo = c.paintReplaced(id, n, cs, g, rect)
		if n.Tag != dom.TagVideo {
			if pu := c.playURL(id, n); pu != "" {
				c.attachPlay(id, pu, rect, hit0)
			}
		}
	} else {
		bo = h
	}
	c.fillBox(ref, rect, cs)
	if ref.clip {
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPop})
	}
	if cs.Position == css.PositionRelative {
		if dx, dy := c.relOffset(cs, availW); dx != 0 || dy != 0 {
			c.shift(cmd0, hit0, dx, dy)
		}
	}
	c.alpha = savedAlpha
	var mb margins
	mb.add(g.mb)
	return boxRes{h: h, w: w, x: bx, y: y, ml: g.ml, mr: g.mr, mt: g.mt, mb: mb, ref: ref, bo: bo}
}

func (c *ctx) formOf(id dom.NodeID) (action, method string) {
	method = "GET"
	for p := c.doc.Nodes[id].Parent; p != dom.NoNode; p = c.doc.Nodes[p].Parent {
		if c.doc.Nodes[p].Tag == dom.TagForm {
			action = ResolveURL(c.base, c.attr(p, "action"))
			if action == "" {
				action = c.base
			}
			if m := strings.ToUpper(strings.TrimSpace(c.attr(p, "method"))); m != "" {
				method = m
			}
			return
		}
	}
	return "", method
}

func (c *ctx) inForm(id dom.NodeID) bool {
	for p := c.doc.Nodes[id].Parent; p != dom.NoNode; p = c.doc.Nodes[p].Parent {
		if c.doc.Nodes[p].Tag == dom.TagForm {
			return true
		}
	}
	return false
}

func (c *ctx) controlID(id dom.NodeID) string {
	if v := c.attr(id, "id"); v != "" {
		return v
	}
	if v := c.attr(id, "name"); v != "" {
		return v
	}
	return "input-" + strconv.Itoa(int(id))
}

// controlBox draws the default (or CSS-styled) frame of a form control and
// returns the foreground text color. When allowBorderless is true and the
// author explicitly cleared both border and background (e.g. border: none;
// background: none; on a search input wrapped in a styled container), no
// fallback UA border or fill is painted.
func (c *ctx) controlBox(cs *css.ComputedStyle, r types.Rect, fill types.Color, radius float32, allowBorderless bool) types.Color {
	styled := cs.HasBackground || hasBorder(cs) || (allowBorderless && cs.BorderExplicit && cs.BackgroundExplicit)
	if styled {
		if cs.HasBackground || (allowBorderless && cs.BorderExplicit && cs.BackgroundExplicit) {
			return cs.Color
		}
		return ctlText
	}
	if radius > 0 {
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawRoundedRect, Rect: r, Color: c.col(fill), Radius: radius})
	} else {
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawFillRect, Rect: r, Color: c.col(fill)})
	}
	c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawBorder, Rect: r, BorderWidth: 1, Color: c.col(ctlBorder), Radius: radius})
	return ctlText
}

func (c *ctx) ctlText(r types.Rect, text string, cs *css.ComputedStyle, col types.Color, center, truncate bool, g geom) {
	if text == "" {
		return
	}
	tcs := *cs
	tcs.Color = col
	// ctlText computes tx explicitly; force left alignment so the renderer
	// does not re-center or prematurely ellipsize within a tight text rect.
	tcs.TextAlign = types.TextAlignLeft
	bold, italic, mono := cs.FontWeight >= 600, cs.FontItalic, cs.Monospace
	padL := g.bl + g.pl
	padR := g.br + g.pr
	if padL == 0 && padR == 0 {
		padL, padR = ctlInsetX, ctlInsetX
	}
	minPad := min(padL, max(float32(2), r.W/8))
	availTextW := max(r.W-2*minPad, 0)
	tw := measure(text, cs.FontSize, bold, italic, mono)
	if truncate && tw > availTextW && availTextW > 0 {
		text = truncateText(text, availTextW, cs.FontSize, bold, italic, mono)
		tw = measure(text, cs.FontSize, bold, italic, mono)
	}
	tx := r.X + padL
	if center {
		tx = r.X + (r.W-tw)/2
		if tx < r.X+minPad {
			tx = r.X + minPad
		}
	} else if tx > r.X+r.W-minPad {
		tx = r.X + minPad
	}
	textH := renderFontSize(cs.FontSize) * 1.2
	ty := r.Y + (r.H-textH)/2
	tcs.LineHeight = textH
	tcs.TextUnderline, tcs.TextStrikethrough = false, false
	c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPush, Rect: r})
	c.emitText(types.Rect{X: tx, Y: ty, W: tw, H: textH}, text, &tcs, false)
	c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPop})
}

// paintReplaced emits commands and hit regions for a replaced element and
// returns the baseline offset from the border-box top.
func (c *ctx) paintReplaced(id dom.NodeID, n *dom.Node, cs *css.ComputedStyle, g geom, r types.Rect) float32 {
	fs := cs.FontSize
	base := r.H
	ctl := func(kind types.HitKind) types.HitRegion {
		act, meth := c.formOf(id)
		return types.HitRegion{ID: c.controlID(id), Kind: kind, Rect: r, Name: c.attr(id, "name"),
			FormAction: act, FormMethod: meth, Placeholder: c.attr(id, "placeholder")}
	}
	ctlBase := r.H/2 + 0.3*fs
	switch n.Tag {
	case dom.TagImg:
		if c.alpha <= 0 {
			return base
		}
		inner := types.Rect{X: r.X + g.bl + g.pl, Y: r.Y + g.bt + g.pt, W: max(r.W-g.bl-g.br-g.pl-g.pr, 0), H: max(r.H-g.bt-g.bb-g.pt-g.pb, 0)}
		src := resolveImageSrc(c.doc, id)
		alt := c.attr(id, "alt")
		if src == "" && alt == "" {
			return base
		}
		cmd := types.DrawCmd{Op: types.DrawImage, Rect: inner, Radius: cs.BorderRadius, ImageAlt: alt, ImageFit: cs.ObjectFit.String()}
		if isDataURI(src) {
			cmd.ImageBytes = c.decodeDataImage(src, inner.W, inner.H, effectiveSVGColor(cs))
		} else {
			cmd.ImageURL = ResolveURL(c.base, src)
		}
		c.cmds = append(c.cmds, cmd)
	case dom.TagSvg:
		if c.alpha <= 0 {
			return base
		}
		inner := types.Rect{X: r.X + g.bl + g.pl, Y: r.Y + g.bt + g.pt, W: max(r.W-g.bl-g.br-g.pl-g.pr, 0), H: max(r.H-g.bt-g.bb-g.pt-g.pb, 0)}
		if inner.W >= 0.5 && inner.H >= 0.5 {
			if png := c.rasterSVG(serializeSVG(c.doc, c.st, id), inner.W, inner.H, effectiveSVGColor(cs)); len(png) > 0 {
				c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawImage, Rect: inner, ImageBytes: png})
			}
		}
	case dom.TagVideo:
		c.paintVideo(id, cs, g, r)
	case dom.TagInput:
		t := c.inputType(id)
		switch t {
		case "checkbox", "radio":
			checked := c.doc.HasAttribute(id, "checked")
			rad := float32(2)
			if t == "radio" {
				rad = r.W / 2
			}
			fill := ctlFill
			if checked {
				fill = ctlAccent
			}
			if !cs.HasBackground && !hasBorder(cs) {
				c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawRoundedRect, Rect: r, Color: c.col(fill), Radius: rad},
					types.DrawCmd{Op: types.DrawBorder, Rect: r, BorderWidth: 1, Color: c.col(ctlBorder), Radius: rad})
			}
			if checked {
				if t == "radio" {
					in := types.Rect{X: r.X + r.W/2 - 3, Y: r.Y + r.H/2 - 3, W: 6, H: 6}
					c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawRoundedRect, Rect: in, Color: c.col(ctlFill), Radius: 3})
				} else {
					tcs := *cs
					tcs.Color, tcs.FontSize, tcs.LineHeight = ctlFill, 11, 12
					c.emitText(types.Rect{X: r.X + 2, Y: r.Y + (r.H-12)/2, W: 10, H: 12}, "✓", &tcs, false)
				}
			}
			hr := ctl(types.HitCheckbox)
			hr.InputType, hr.Checked, hr.Value = t, checked, c.attr(id, "value")
			if hr.Value == "" {
				hr.Value = "on"
			}
			c.hits = append(c.hits, hr)
			return r.H
		case "submit", "button", "reset", "image":
			col := c.controlBox(cs, r, ctlButton, 4, false)
			label := c.buttonLabel(id, n)
			if t == "submit" && !c.doc.HasAttribute(id, "value") && r.W < 56 {
				label = "Go"
			}
			c.ctlText(r, label, cs, col, true, true, g)
			kind := types.HitButton
			if t == "submit" || t == "image" {
				kind = types.HitSubmit
			}
			hr := ctl(kind)
			hr.InputType, hr.Value, hr.Label = t, c.attr(id, "value"), label
			c.hits = append(c.hits, hr)
			return ctlBase
		default:
			col := c.controlBox(cs, r, ctlFill, 3, true)
			val := c.attr(id, "value")
			text, tc := val, col
			if t == "password" {
				text = strings.Repeat("•", len([]rune(val)))
			}
			if val == "" {
				text, tc = c.attr(id, "placeholder"), ctlMuted
			}
			c.ctlText(r, text, cs, tc, false, false, g)
			hr := ctl(types.HitInput)
			hr.InputType, hr.Value = t, val
			c.hits = append(c.hits, hr)
			return ctlBase
		}
	case dom.TagButton:
		col := c.controlBox(cs, r, ctlButton, 4, false)
		label := c.buttonLabel(id, n)
		if c.alpha > 0 {
			if label != "" {
				c.ctlText(r, label, cs, col, true, true, g)
			} else if svgID := c.findButtonSVG(id); svgID != dom.NoNode {
				svgCS := &c.st.Styles[svgID]
				if svgCS.Visibility == css.VisibilityVisible && svgCS.Opacity > 0 {
					inW := max(r.W-g.bl-g.br-g.pl-g.pr, 0)
					inH := max(r.H-g.bt-g.bb-g.pt-g.pb, 0)
					sw, sh := c.replacedDims(svgID, &c.doc.Nodes[svgID], svgCS, inW)
					if sw > 0 && sh > 0 && inW > 0 && inH > 0 {
						if sw > inW {
							sh = sh * inW / sw
							sw = inW
						}
						if sh > inH {
							sw = sw * inH / sh
							sh = inH
						}
						ix := r.X + g.bl + g.pl + (inW-sw)/2
						iy := r.Y + g.bt + g.pt + (inH-sh)/2
						if png := c.rasterSVG(serializeSVG(c.doc, c.st, svgID), sw, sh, effectiveSVGColor(svgCS)); len(png) > 0 {
							c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawImage, Rect: types.Rect{X: ix, Y: iy, W: sw, H: sh}, ImageBytes: png})
						}
					}
				}
			}
		}
		t := strings.ToLower(strings.TrimSpace(c.attr(id, "type")))
		kind := types.HitButton
		if (t == "" || t == "submit") && c.inForm(id) {
			kind = types.HitSubmit
		}
		hr := ctl(kind)
		if t == "" {
			t = "submit"
		}
		hr.InputType, hr.Value, hr.Label = t, c.attr(id, "value"), label
		c.hits = append(c.hits, hr)
		return ctlBase
	case dom.TagTextarea:
		col := c.controlBox(cs, r, ctlFill, 3, true)
		val := c.doc.TextContent(id)
		val = strings.TrimPrefix(val, "\n")
		tc := col
		text := val
		if val == "" {
			text, tc = c.attr(id, "placeholder"), ctlMuted
		}
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPush, Rect: r})
		tcs := *cs
		tcs.Color = tc
		tcs.TextAlign = types.TextAlignLeft
		ty := r.Y + 6
		for _, ln := range strings.Split(text, "\n") {
			if ty > r.Y+r.H {
				break
			}
			c.emitText(types.Rect{X: r.X + ctlInsetX, Y: ty, W: measure(ln, fs, false, cs.FontItalic, cs.Monospace), H: cs.LineHeight}, strings.TrimRight(ln, "\r"), &tcs, false)
			ty += cs.LineHeight
		}
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPop})
		hr := ctl(types.HitTextarea)
		hr.InputType, hr.Value = "textarea", val
		c.hits = append(c.hits, hr)
		return r.H/2 + 0.3*fs
	case dom.TagSelect:
		frame := r
		if !cs.HasBackground && !hasBorder(cs) && r.W >= 4 && r.H >= 4 {
			// Inset by 1px so centered 1px borders stay crisp inside overflow:hidden wrappers.
			frame = types.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
		}
		col := c.controlBox(cs, frame, ctlFill, 3, false)
		label, value, _ := c.selectedOption(id)
		c.ctlText(types.Rect{X: frame.X, Y: frame.Y, W: max(frame.W-20, 0), H: frame.H}, label, cs, col, false, true, g)
		tcs := *cs
		tcs.Color = ctlMuted
		tcs.TextAlign = types.TextAlignLeft
		tcs.FontSize = max(cs.FontSize*0.6, 9)
		tcs.LineHeight = tcs.FontSize * 1.2
		aw := measure("▼", tcs.FontSize, false, false, false)
		c.emitText(types.Rect{X: frame.X + max(frame.W-aw-8, 0), Y: frame.Y + (frame.H-tcs.LineHeight)/2, W: aw, H: tcs.LineHeight}, "▼", &tcs, false)
		hr := ctl(types.HitInput)
		hr.InputType, hr.Value = "select", value
		c.hits = append(c.hits, hr)
		return ctlBase
	}
	return base
}

// svgViewBox parses a "minX minY w h" viewBox attribute.
func svgViewBox(v string) (w, h float32) {
	f := strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' })
	if len(f) != 4 {
		return 0, 0
	}
	w, ok1 := css.ParseNumber(f[2])
	h, ok2 := css.ParseNumber(f[3])
	if !ok1 || !ok2 || w <= 0 || h <= 0 {
		return 0, 0
	}
	return w, h
}

// isPlaceholderDataURI reports whether uri looks like a 1x1 transparent or
// empty placeholder data URI commonly used for lazy-loaded images.
func isPlaceholderDataURI(uri string) bool {
	if !isDataURI(uri) {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(uri))
	// 1x1 transparent GIF (R0lGODlhAQAB...) or 1x1 PNG (iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB...)
	if strings.HasPrefix(low, "data:image/gif;base64,r0lgodlhaqab") ||
		strings.HasPrefix(low, "data:image/png;base64,ivborw0kggoaaaansuheugaaaaeaaaab") {
		return true
	}
	if strings.HasPrefix(low, "data:image/svg+xml") && len(low) < 256 {
		hasShape := strings.Contains(low, "<path") || strings.Contains(low, "<rect") ||
			strings.Contains(low, "<circle") || strings.Contains(low, "<polygon") ||
			strings.Contains(low, "<ellipse") || strings.Contains(low, "<line") ||
			strings.Contains(low, "<polyline") || strings.Contains(low, "<text") ||
			strings.Contains(low, "%3cpath") || strings.Contains(low, "%3crect") ||
			strings.Contains(low, "%3ccircle") || strings.Contains(low, "%3cpolygon")
		if !hasShape && !strings.Contains(low, ";base64,") {
			return true
		}
	}
	return false
}

func isUnsupportedImageFormat(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	if semi := strings.IndexByte(low, ';'); semi >= 0 {
		low = strings.TrimSpace(low[:semi])
	}
	switch low {
	case "image/avif", "image/jxl", "image/heic", "image/heif":
		return true
	}
	path := low
	if q := strings.IndexAny(path, "?#"); q >= 0 {
		path = path[:q]
	}
	return strings.HasSuffix(path, ".avif") || strings.HasSuffix(path, ".jxl") ||
		strings.HasSuffix(path, ".heic") || strings.HasSuffix(path, ".heif")
}

// pickSrcsetURL parses an HTML srcset attribute and selects the best 1x / raster URL.
func pickSrcsetURL(srcset string) string {
	type cand struct {
		url     string
		density float64 // >0 when x descriptor (or default 1x)
		width   int     // >0 when w descriptor
		unsup   bool
	}
	var cands []cand
	s := srcset
	i := 0
	for i < len(s) {
		for i < len(s) && (isWS(s[i]) || s[i] == ',') {
			i++
		}
		if i >= len(s) {
			break
		}
		uStart := i
		for i < len(s) && !isWS(s[i]) {
			i++
		}
		u := s[uStart:i]
		trailingComma := false
		if strings.HasSuffix(u, ",") {
			u = strings.TrimRight(u, ",")
			trailingComma = true
		}
		desc := ""
		if !trailingComma {
			for i < len(s) && isWS(s[i]) {
				i++
			}
			dStart := i
			depth := 0
			for i < len(s) {
				if s[i] == '(' {
					depth++
				} else if s[i] == ')' && depth > 0 {
					depth--
				} else if s[i] == ',' && depth == 0 {
					break
				}
				i++
			}
			desc = strings.TrimSpace(s[dStart:i])
			if i < len(s) && s[i] == ',' {
				i++
			}
		}
		u = strings.TrimSpace(u)
		if u == "" || isPlaceholderDataURI(u) {
			continue
		}
		c := cand{url: u, density: 1, unsup: isUnsupportedImageFormat(u)}
		for _, tok := range strings.Fields(desc) {
			lt := strings.ToLower(tok)
			if strings.HasSuffix(lt, "x") {
				if f, err := strconv.ParseFloat(lt[:len(lt)-1], 64); err == nil && f > 0 {
					c.density = f
					c.width = 0
				}
			} else if strings.HasSuffix(lt, "w") {
				if w, err := strconv.Atoi(lt[:len(lt)-1]); err == nil && w > 0 {
					c.width = w
					c.density = 0
				}
			}
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return ""
	}
	bestIdx := 0
	bestScore := -1e9
	for idx, c := range cands {
		score := 0.0
		if !c.unsup {
			score += 1000
		}
		if c.width > 0 {
			// Prefer a crisp mid-size raster width around 600px.
			diff := float64(c.width - 600)
			if diff < 0 {
				diff = -diff * 1.5
			}
			score += 500 - diff/4
		} else {
			// Prefer 1x, then 2x, then closest to 1x.
			diff := c.density - 1.0
			if diff < 0 {
				diff = -diff * 2
			}
			score += 500 - diff*100
		}
		if score > bestScore {
			bestScore = score
			bestIdx = idx
		}
	}
	return cands[bestIdx].url
}

func pictureSourceSrc(doc *dom.Document, imgID dom.NodeID) string {
	parent := doc.Nodes[imgID].Parent
	if parent == dom.NoNode || !strings.EqualFold(doc.TagName(parent), "picture") {
		return ""
	}
	fallback := ""
	for ch := doc.Nodes[parent].FirstChild; ch != dom.NoNode; ch = doc.Nodes[ch].NextSibling {
		cn := &doc.Nodes[ch]
		if cn.Removed || cn.Type != dom.ElementNode || cn.Tag != dom.TagSource {
			continue
		}
		typ := strings.TrimSpace(doc.Attr(ch, "type"))
		var cand string
		if ss := strings.TrimSpace(doc.Attr(ch, "srcset")); ss != "" {
			cand = pickSrcsetURL(ss)
		}
		if cand == "" {
			if ss := strings.TrimSpace(doc.Attr(ch, "data-srcset")); ss != "" {
				cand = pickSrcsetURL(ss)
			}
		}
		if cand == "" {
			if s := strings.TrimSpace(doc.Attr(ch, "src")); s != "" && !isPlaceholderDataURI(s) {
				cand = s
			}
		}
		if cand == "" {
			continue
		}
		if typ != "" && isUnsupportedImageFormat(typ) {
			if fallback == "" {
				fallback = cand
			}
			continue
		}
		return cand
	}
	return fallback
}

// resolveImageSrc resolves the best image source for an <img> element, falling
// back from empty or 1x1-placeholder src to data-src/data-lazy-src/data-original,
// srcset, and parent <picture><source srcset>.
func resolveImageSrc(doc *dom.Document, id dom.NodeID) string {
	src := strings.TrimSpace(doc.Attr(id, "src"))
	if src != "" && !isPlaceholderDataURI(src) {
		return src
	}
	for _, attr := range []string{"data-src", "data-lazy-src", "data-original", "data-url"} {
		if v := strings.TrimSpace(doc.Attr(id, attr)); v != "" && !isPlaceholderDataURI(v) {
			return v
		}
	}
	for _, attr := range []string{"srcset", "data-srcset"} {
		if ss := strings.TrimSpace(doc.Attr(id, attr)); ss != "" {
			if u := pickSrcsetURL(ss); u != "" {
				return u
			}
		}
	}
	if u := pictureSourceSrc(doc, id); u != "" {
		return u
	}
	return src
}

// playURL returns the validated http(s) media URL of a data-cobalt-play
// attribute ("" if absent or unsafe).
func (c *ctx) playURL(id dom.NodeID, n *dom.Node) string {
	if n.Type != dom.ElementNode || n.Tag == dom.TagVideo || len(n.Attrs) == 0 {
		return ""
	}
	v := strings.TrimSpace(c.attr(id, "data-cobalt-play"))
	if v == "" {
		return ""
	}
	if u := ResolveURL(c.base, v); isHTTPURL(u) {
		return u
	}
	return ""
}

// attachPlay converts a button hit region into a video hit, or appends one.
func (c *ctx) attachPlay(id dom.NodeID, url string, r types.Rect, hit0 int) {
	for i := hit0; i < len(c.hits); i++ {
		if k := c.hits[i].Kind; k == types.HitButton || k == types.HitSubmit {
			c.hits[i].Kind = types.HitVideo
			c.hits[i].ID = "play-" + strconv.Itoa(int(id))
			c.hits[i].MediaURL = url
			if c.hits[i].Label == "" {
				c.hits[i].Label = c.label(id)
			}
			return
		}
	}
	c.hits = append(c.hits, types.HitRegion{ID: "play-" + strconv.Itoa(int(id)), Kind: types.HitVideo,
		Rect: r, MediaURL: url, Label: c.label(id)})
}

// videoURL resolves <video src> -> first <source src> -> data-cobalt-play.
func (c *ctx) videoURL(id dom.NodeID) string {
	cands := []string{c.attr(id, "src")}
	for ch := c.doc.Nodes[id].FirstChild; ch != dom.NoNode; ch = c.doc.Nodes[ch].NextSibling {
		cn := &c.doc.Nodes[ch]
		if !cn.Removed && cn.Type == dom.ElementNode && cn.Tag == dom.TagSource {
			cands = append(cands, c.attr(ch, "src"))
		}
	}
	cands = append(cands, c.attr(id, "data-cobalt-play"))
	for _, v := range cands {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if u := ResolveURL(c.base, v); isHTTPURL(u) {
			return u
		}
	}
	return ""
}

var (
	videoCard   = types.Color{R: 0x14, G: 0x18, B: 0x20, A: 255}
	videoBorder = types.Color{R: 0x33, G: 0x41, B: 0x55, A: 255}
)

func (c *ctx) paintVideo(id dom.NodeID, cs *css.ComputedStyle, g geom, r types.Rect) {
	mediaURL := c.videoURL(id)
	inner := types.Rect{X: r.X + g.bl + g.pl, Y: r.Y + g.bt + g.pt, W: max(r.W-g.bl-g.br-g.pl-g.pr, 0), H: max(r.H-g.bt-g.bb-g.pt-g.pb, 0)}
	poster := strings.TrimSpace(c.attr(id, "poster"))
	drewPoster := false
	if poster != "" {
		cmd := types.DrawCmd{Op: types.DrawImage, Rect: inner, ImageFit: "cover", Radius: cs.BorderRadius}
		if isDataURI(poster) {
			if b := c.decodeDataImage(poster, inner.W, inner.H, cs.Color); len(b) > 0 {
				cmd.ImageBytes, drewPoster = b, true
			}
		} else if u := ResolveURL(c.base, poster); isSafeSubresourceURL(u) {
			cmd.ImageURL, drewPoster = u, true
		}
		if drewPoster {
			c.cmds = append(c.cmds, cmd)
		}
	}
	pill := types.Color{R: 0, G: 0, B: 0, A: 150}
	if !drewPoster {
		c.cmds = append(c.cmds,
			types.DrawCmd{Op: types.DrawRoundedRect, Rect: inner, Color: c.col(videoCard), Radius: 8},
			types.DrawCmd{Op: types.DrawBorder, Rect: inner, BorderWidth: 1, Color: c.col(videoBorder), Radius: 8})
		pill = types.Color{R: 0xff, G: 0xff, B: 0xff, A: 40}
	}
	d := min(max(min(inner.W, inner.H)*0.25, 28), 64)
	if inner.W >= d && inner.H >= d {
		pr := types.Rect{X: inner.X + (inner.W-d)/2, Y: inner.Y + (inner.H-d)/2, W: d, H: d}
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawRoundedRect, Rect: pr, Color: c.col(pill), Radius: d / 2})
		tcs := *cs
		tcs.Color = types.Color{R: 255, G: 255, B: 255, A: 255}
		tcs.FontSize, tcs.LineHeight = d*0.42, d*0.5
		tcs.TextAlign = types.TextAlignLeft
		tcs.TextUnderline, tcs.TextStrikethrough = false, false
		tw := measure("▶", tcs.FontSize, false, false, false)
		c.emitText(types.Rect{X: pr.X + (d-tw)/2 + d*0.04, Y: pr.Y + (d-tcs.LineHeight)/2, W: tw, H: tcs.LineHeight}, "▶", &tcs, false)
	}
	if mediaURL != "" {
		label := strings.TrimSpace(c.attr(id, "title"))
		if label == "" {
			label = strings.TrimSpace(c.attr(id, "aria-label"))
		}
		if label == "" {
			label = "Play video"
		}
		c.hits = append(c.hits, types.HitRegion{ID: "video-" + strconv.Itoa(int(id)), Kind: types.HitVideo,
			Rect: r, MediaURL: mediaURL, Label: label})
	}
}
