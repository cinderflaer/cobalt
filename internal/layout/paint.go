package layout

import (
	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/types"
)

// col scales a color's alpha by the current accumulated opacity.
func (c *ctx) col(k types.Color) types.Color {
	if c.alpha < 1 {
		k.A = uint8(float32(k.A)*c.alpha + 0.5)
	}
	return k
}

func hasBorder(cs *css.ComputedStyle) bool {
	return cs.BorderTopWidth > 0 || cs.BorderRightWidth > 0 || cs.BorderBottomWidth > 0 || cs.BorderLeftWidth > 0
}

// reserve allocates placeholder command slots (geometry marker, bg/borders and
// an optional clip push) that are filled in once the box geometry is known.
// Slot 0 is a no-op carrying the border box so it tracks shifts.
func (c *ctx) reserve(cs *css.ComputedStyle) boxRef {
	clip := cs.OverflowX != css.OverflowVisible || cs.OverflowY != css.OverflowVisible
	extra := len(cs.BoxShadows) > 0 || cs.BackgroundImage != "" || cs.BackgroundGradient != nil
	vis := cs.Visibility == css.VisibilityVisible && (cs.HasBackground || hasBorder(cs) || len(cs.BoxShadows) > 0)
	if !clip && !vis {
		return boxRef{base: -1}
	}
	base := len(c.cmds)
	visSlots := 5
	if extra {
		// shadows + bg color + gradient + image + up to four border strips
		visSlots = len(cs.BoxShadows) + 7
	}
	n := 1 + visSlots
	if clip {
		n++
	}
	for i := 0; i < n; i++ {
		c.cmds = append(c.cmds, types.DrawCmd{Op: opNoop})
	}
	return boxRef{base: base, clip: clip, visCount: visSlots}
}

func (c *ctx) shadowCmd(r types.Rect, cs *css.ComputedStyle, sh *css.BoxShadow) types.DrawCmd {
	return types.DrawCmd{Op: types.DrawBoxShadow, Rect: r, Radius: cs.BorderRadius, Color: c.col(sh.Color),
		ShadowOffsetX: sh.OffsetX, ShadowOffsetY: sh.OffsetY, ShadowBlur: sh.Blur, ShadowSpread: sh.Spread, ShadowInset: sh.Inset}
}

// visual appends shadow, background and border commands for rect r.
func (c *ctx) visual(dst []types.DrawCmd, r types.Rect, cs *css.ComputedStyle, left, right bool) []types.DrawCmd {
	if cs.Visibility != css.VisibilityVisible {
		return dst
	}
	full := left && right
	if full && len(cs.BoxShadows) > 0 {
		for i := len(cs.BoxShadows) - 1; i >= 0; i-- {
			if sh := &cs.BoxShadows[i]; !sh.Inset {
				dst = append(dst, c.shadowCmd(r, cs, sh))
			}
		}
	}
	if cs.HasBackground && cs.BackgroundColor.A > 0 {
		cmd := types.DrawCmd{Op: types.DrawFillRect, Rect: r, Color: c.col(cs.BackgroundColor)}
		if cs.BorderRadius > 0 {
			cmd.Op = types.DrawRoundedRect
			cmd.Radius = cs.BorderRadius
		}
		dst = append(dst, cmd)
	}
	if g := cs.BackgroundGradient; g != nil && len(g.Stops) > 0 {
		stops := make([]types.GradientStop, len(g.Stops))
		for i, st := range g.Stops {
			stops[i] = types.GradientStop{Color: c.col(st.Color), Pos: st.Pos}
		}
		dst = append(dst, types.DrawCmd{Op: types.DrawLinearGradient, Rect: r, Radius: cs.BorderRadius,
			GradientAngle: g.Angle, GradientStops: stops})
	}
	if cs.BackgroundImage != "" {
		cmd := types.DrawCmd{Op: types.DrawImage, Rect: r, Radius: cs.BorderRadius,
			ImageFit: cs.BackgroundSize.FitString(), ImageRepeat: cs.BackgroundRepeat.String(),
			ImagePosX: cs.BackgroundPosX, ImagePosY: cs.BackgroundPosY}
		ok := false
		if isDataURI(cs.BackgroundImage) {
			bw, bh := r.W, r.H
			switch cs.BackgroundSize.Kind {
			case css.BgSizeAuto:
				bw, bh = 0, 0
			case css.BgSizeLength:
				bw, bh = 0, 0
				if !cs.BackgroundSize.Width.IsAuto() {
					bw = c.res(cs.BackgroundSize.Width, r.W, cs)
				}
				if !cs.BackgroundSize.Height.IsAuto() {
					bh = c.res(cs.BackgroundSize.Height, r.H, cs)
				}
			case css.BgSizeCover, css.BgSizeContain:
				bw, bh = max(r.W, r.H), 0
			}
			if b := c.decodeDataImage(cs.BackgroundImage, bw, bh, effectiveSVGColor(cs)); len(b) > 0 {
				cmd.ImageBytes, ok = b, true
			}
		} else if u := ResolveURL(c.base, cs.BackgroundImage); u != "" && isSafeSubresourceURL(u) {
			cmd.ImageURL, ok = u, true
		}
		if ok {
			dst = append(dst, cmd)
		}
	}
	if full && len(cs.BoxShadows) > 0 {
		for i := len(cs.BoxShadows) - 1; i >= 0; i-- {
			if sh := &cs.BoxShadows[i]; sh.Inset {
				dst = append(dst, c.shadowCmd(r, cs, sh))
			}
		}
	}
	bt, br, bb, bl := cs.BorderTopWidth, cs.BorderRightWidth, cs.BorderBottomWidth, cs.BorderLeftWidth
	if !left {
		bl = 0
	}
	if !right {
		br = 0
	}
	if bt == 0 && br == 0 && bb == 0 && bl == 0 {
		return dst
	}
	if left && right && bt == br && br == bb && bb == bl &&
		cs.BorderTopColor == cs.BorderRightColor && cs.BorderRightColor == cs.BorderBottomColor && cs.BorderBottomColor == cs.BorderLeftColor {
		if cs.BorderTopColor.A > 0 {
			dst = append(dst, types.DrawCmd{Op: types.DrawBorder, Rect: r, BorderWidth: bt,
				Color: c.col(cs.BorderTopColor), Radius: cs.BorderRadius})
		}
		return dst
	}
	strip := func(w float32, k types.Color, x, y, ww, hh float32) {
		if w > 0 && k.A > 0 && ww > 0 && hh > 0 {
			dst = append(dst, types.DrawCmd{Op: types.DrawFillRect, Rect: types.Rect{X: x, Y: y, W: ww, H: hh}, Color: c.col(k)})
		}
	}
	strip(bt, cs.BorderTopColor, r.X, r.Y, r.W, bt)
	strip(bb, cs.BorderBottomColor, r.X, r.Y+r.H-bb, r.W, bb)
	strip(bl, cs.BorderLeftColor, r.X, r.Y+bt, bl, r.H-bt-bb)
	strip(br, cs.BorderRightColor, r.X+r.W-br, r.Y+bt, br, r.H-bt-bb)
	return dst
}

// fillBox writes a box's visual commands into its reserved slots.
func (c *ctx) fillBox(ref boxRef, r types.Rect, cs *css.ComputedStyle) {
	if ref.base < 0 {
		return
	}
	var vis []types.DrawCmd
	if ref.visCount <= 5 {
		var buf [5]types.DrawCmd
		vis = c.visual(buf[:0], r, cs, true, true)
	} else {
		vis = c.visual(make([]types.DrawCmd, 0, ref.visCount), r, cs, true, true)
	}
	c.cmds[ref.base] = types.DrawCmd{Op: opNoop, Rect: r}
	for i := 0; i < ref.visCount; i++ {
		if i < len(vis) {
			c.cmds[ref.base+1+i] = vis[i]
		} else {
			c.cmds[ref.base+1+i] = types.DrawCmd{Op: opNoop, Rect: r}
		}
	}
	if ref.clip {
		c.cmds[ref.base+1+ref.visCount] = types.DrawCmd{Op: types.DrawClipPush, Rect: types.Rect{
			X: r.X + cs.BorderLeftWidth, Y: r.Y + cs.BorderTopWidth,
			W: max(r.W-cs.BorderLeftWidth-cs.BorderRightWidth, 0) + ref.clipPad,
			H: max(r.H-cs.BorderTopWidth-cs.BorderBottomWidth, 0)}}
	}
}

// setBoxHeight stretches an already-filled box to height nh (flex stretch / table rows).
func (c *ctx) setBoxHeight(ref boxRef, cs *css.ComputedStyle, nh float32) {
	if ref.base < 0 {
		return
	}
	r := c.cmds[ref.base].Rect
	r.H = nh
	c.fillBox(ref, r, cs)
}

func (c *ctx) emitText(r types.Rect, text string, cs *css.ComputedStyle, decorate bool) {
	if text == "" || cs.Visibility != css.VisibilityVisible {
		return
	}
	st := types.TextStyle{
		FontFamily: cs.FontFamily, FontSize: renderFontSize(cs.FontSize), FontWeight: cs.FontWeight,
		Italic: cs.FontItalic, Monospace: cs.Monospace, Color: c.col(cs.Color),
		LineHeight: cs.LineHeight, Align: cs.TextAlign,
	}
	if decorate {
		st.Underline = cs.TextUnderline
		st.Strikethrough = cs.TextStrikethrough
	}
	c.cmds = append(c.cmds, types.DrawCmd{Op: types.DrawText, Rect: r, Text: text, Style: st})
}

// finish compacts the command list and computes document metrics/background.
func (c *ctx) finish(rootH float32, dark bool) types.DisplayList {
	out := c.cmds[:0]
	var maxX, maxY float32
	var clipStack []types.Rect
	for i := range c.cmds {
		cm := &c.cmds[i]
		if cm.Op == opNoop {
			continue
		}
		switch cm.Op {
		case types.DrawClipPush:
			cr := cm.Rect
			if n := len(clipStack); n > 0 {
				p := clipStack[n-1]
				x0 := max(cr.X, p.X)
				y0 := max(cr.Y, p.Y)
				x1 := min(cr.X+cr.W, p.X+p.W)
				y1 := min(cr.Y+cr.H, p.Y+p.H)
				cr = types.Rect{X: x0, Y: y0, W: max(x1-x0, 0), H: max(y1-y0, 0)}
			}
			clipStack = append(clipStack, cr)
			if cr.W > 0 && cr.H > 0 {
				maxX = max(maxX, cr.X+cr.W)
				maxY = max(maxY, cr.Y+cr.H)
			}
		case types.DrawClipPop:
			if n := len(clipStack); n > 0 {
				clipStack = clipStack[:n-1]
			}
		default:
			rx, ry := cm.Rect.X+cm.Rect.W, cm.Rect.Y+cm.Rect.H
			if n := len(clipStack); n > 0 {
				p := clipStack[n-1]
				if p.W <= 0 || p.H <= 0 {
					break
				}
				rx = min(rx, p.X+p.W)
				ry = min(ry, p.Y+p.H)
			}
			maxX = max(maxX, rx)
			maxY = max(maxY, ry)
		}
		out = append(out, *cm)
	}
	for i := range c.hits {
		r := c.hits[i].Rect
		maxY = max(maxY, r.Y+r.H)
	}
	bg := types.Color{R: 255, G: 255, B: 255, A: 255}
	if dark {
		bg = types.Color{R: 0x12, G: 0x14, B: 0x1a, A: 255}
	}
	found := false
	if c.doc.Body >= 0 && int(c.doc.Body) < len(c.st.Styles) {
		if s := &c.st.Styles[c.doc.Body]; s.HasBackground && s.BackgroundColor.A > 0 {
			bg, found = s.BackgroundColor, true
		}
	}
	if !found && c.doc.HTML >= 0 && int(c.doc.HTML) < len(c.st.Styles) {
		if s := &c.st.Styles[c.doc.HTML]; s.HasBackground && s.BackgroundColor.A > 0 {
			bg = s.BackgroundColor
		}
	}
	bg.A = 255
	return types.DisplayList{
		Commands: out, HitRegions: c.hits,
		ContentWidth:  max(c.vw, maxX),
		ContentHeight: max(rootH, maxY),
		Background:    bg,
	}
}
