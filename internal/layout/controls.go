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
		v := c.attr(id, "value")
		if v == "" {
			switch c.inputType(id) {
			case "submit":
				v = "Submit"
			case "reset":
				v = "Reset"
			}
		}
		return v
	}
	return c.collapsedText(id)
}

func (c *ctx) selectedOption(id dom.NodeID) (label, value string, maxW float32) {
	cs := &c.st.Styles[id]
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
		maxW = max(maxW, measure(t, cs.FontSize, false, false))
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
			setOuter(c.buttonContentW(id, n, cs, g), c.buttonContentH(cs, g))
		default:
			cw := float32(170)
			if sz, ok := numAttr(c, id, "size"); ok && sz > 0 {
				cw = sz*7 + 12
			}
			setOuter(cw-extW, max(cs.LineHeight+10, 28)-extH)
		}
	case dom.TagButton:
		setOuter(c.buttonContentW(id, n, cs, g), c.buttonContentH(cs, g))
	case dom.TagTextarea:
		cols, rows := float32(20), float32(2)
		if v, ok := numAttr(c, id, "cols"); ok && v > 0 {
			cols = v
		}
		if v, ok := numAttr(c, id, "rows"); ok && v > 0 {
			rows = v
		}
		setOuter(cols*7.2+16-extW, rows*cs.LineHeight+12-extH)
	case dom.TagSelect:
		_, _, mw := c.selectedOption(id)
		setOuter(max(mw+34, 60)-extW, max(cs.LineHeight+10, 28)-extH)
	case dom.TagSvg:
		aw, _ := numAttr(c, id, "width")
		ah, _ := numAttr(c, id, "height")
		setOuter(aw, ah)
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

func (c *ctx) buttonContentW(id dom.NodeID, n *dom.Node, cs *css.ComputedStyle, g geom) float32 {
	tw := measure(c.buttonLabel(id, n), cs.FontSize, cs.FontWeight >= 600, cs.Monospace)
	if g.pl+g.pr == 0 {
		return max(tw+24, 60-g.bl-g.br)
	}
	return tw
}

func (c *ctx) buttonContentH(cs *css.ComputedStyle, g geom) float32 {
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
// returns the foreground text color.
func (c *ctx) controlBox(cs *css.ComputedStyle, r types.Rect, fill types.Color, radius float32) types.Color {
	styled := cs.HasBackground || hasBorder(cs)
	if styled {
		if cs.HasBackground {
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

func (c *ctx) ctlText(r types.Rect, text string, cs *css.ComputedStyle, col types.Color, center bool, g geom) {
	if text == "" {
		return
	}
	tcs := *cs
	tcs.Color = col
	tw := measure(text, cs.FontSize, cs.FontWeight >= 600, cs.Monospace)
	inset := ctlInsetX
	if g.pl+g.bl > 0 {
		inset = g.pl + g.bl
	}
	tx := r.X + inset
	if center {
		tx = r.X + (r.W-tw)/2
	}
	ty := r.Y + (r.H-cs.LineHeight)/2
	tcs.TextUnderline, tcs.TextStrikethrough = false, false
	c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPush, Rect: r})
	c.emitText(types.Rect{X: tx, Y: ty, W: tw, H: cs.LineHeight}, text, &tcs, false)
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
		inner := types.Rect{X: r.X + g.bl + g.pl, Y: r.Y + g.bt + g.pt, W: max(r.W-g.bl-g.br-g.pl-g.pr, 0), H: max(r.H-g.bt-g.bb-g.pt-g.pb, 0)}
		src := strings.TrimSpace(c.attr(id, "src"))
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawImage, Rect: inner, ImageURL: ResolveURL(c.base, src), ImageAlt: c.attr(id, "alt")})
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
			col := c.controlBox(cs, r, ctlButton, 4)
			label := c.buttonLabel(id, n)
			c.ctlText(r, label, cs, col, true, g)
			kind := types.HitButton
			if t == "submit" || t == "image" {
				kind = types.HitSubmit
			}
			hr := ctl(kind)
			hr.InputType, hr.Value, hr.Label = t, c.attr(id, "value"), label
			c.hits = append(c.hits, hr)
			return ctlBase
		default:
			col := c.controlBox(cs, r, ctlFill, 3)
			val := c.attr(id, "value")
			text, tc := val, col
			if t == "password" {
				text = strings.Repeat("•", len([]rune(val)))
			}
			if val == "" {
				text, tc = c.attr(id, "placeholder"), ctlMuted
			}
			c.ctlText(r, text, cs, tc, false, g)
			hr := ctl(types.HitInput)
			hr.InputType, hr.Value = t, val
			c.hits = append(c.hits, hr)
			return ctlBase
		}
	case dom.TagButton:
		col := c.controlBox(cs, r, ctlButton, 4)
		label := c.buttonLabel(id, n)
		c.ctlText(r, label, cs, col, true, g)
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
		col := c.controlBox(cs, r, ctlFill, 3)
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
		ty := r.Y + 6
		for _, ln := range strings.Split(text, "\n") {
			if ty > r.Y+r.H {
				break
			}
			c.emitText(types.Rect{X: r.X + ctlInsetX, Y: ty, W: measure(ln, fs, false, cs.Monospace), H: cs.LineHeight}, strings.TrimRight(ln, "\r"), &tcs, false)
			ty += cs.LineHeight
		}
		c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawClipPop})
		hr := ctl(types.HitTextarea)
		hr.InputType, hr.Value = "textarea", val
		c.hits = append(c.hits, hr)
		return r.H/2 + 0.3*fs
	case dom.TagSelect:
		col := c.controlBox(cs, r, ctlFill, 3)
		label, value, _ := c.selectedOption(id)
		c.ctlText(types.Rect{X: r.X, Y: r.Y, W: r.W - 20, H: r.H}, label, cs, col, false, g)
		tcs := *cs
		tcs.Color = ctlMuted
		c.emitText(types.Rect{X: r.X + r.W - 18, Y: r.Y + (r.H-cs.LineHeight)/2, W: 10, H: cs.LineHeight}, "▾", &tcs, false)
		hr := ctl(types.HitInput)
		hr.InputType, hr.Value = "select", value
		c.hits = append(c.hits, hr)
		return ctlBase
	}
	return base
}
