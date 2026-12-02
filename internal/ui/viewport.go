package ui

import (
	"context"
	"image"
	"image/color"
	"net/url"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/cinderflaer/cobalt/internal/types"
)

// ViewportCallbacks connects the viewport to the browser shell.
type ViewportCallbacks struct {
	OnNavigate   func(rawURL string)
	OnSubmitForm func(action, method string, values map[string]string)
	OnReload     func()
	OnInvalidate func()
}

// ViewportWidget renders a DisplayList and handles page interaction.
type ViewportWidget struct {
	imgCache   *ImageCache
	retryClick widget.Clickable
	lastScroll time.Time
	hoverEdge  bool
	hoverID    string
}

// NewViewportWidget creates a viewport using imgCache for images.
func NewViewportWidget(imgCache *ImageCache) *ViewportWidget {
	return &ViewportWidget{imgCache: imgCache}
}

// ClampScroll limits scrollY to [0, contentHeight-viewportHeight].
func ClampScroll(scrollY, contentHeight, viewportHeight float32) float32 {
	max := contentHeight - viewportHeight
	if max < 0 {
		max = 0
	}
	if scrollY > max {
		scrollY = max
	}
	if scrollY < 0 {
		scrollY = 0
	}
	return scrollY
}

// HitTest returns the topmost region containing the point, or nil.
func HitTest(regions []types.HitRegion, contentX, contentY float32) *types.HitRegion {
	for i := len(regions) - 1; i >= 0; i-- {
		if regions[i].Rect.Contains(contentX, contentY) {
			return &regions[i]
		}
	}
	return nil
}

// BuildFormSubmissionURL builds the target URL (GET) or url-encoded body (POST).
func BuildFormSubmissionURL(baseURL, action, method string, values map[string]string) (string, []byte, bool) {
	target := ResolveRelativeURL(baseURL, action)
	vals := url.Values{}
	for k, v := range values {
		vals.Set(k, v)
	}
	enc := vals.Encode()
	if strings.EqualFold(method, "post") {
		return target, []byte(enc), true
	}
	if u, err := url.Parse(target); err == nil {
		u.RawQuery = enc
		u.Fragment = ""
		return u.String(), nil, false
	}
	return target, nil, false
}

func fieldKey(r *types.HitRegion) string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}

func isTextKind(k types.HitKind) bool { return k == types.HitInput || k == types.HitTextarea }

func collectForm(regions []types.HitRegion, vals map[string]string, src *types.HitRegion) map[string]string {
	out := map[string]string{}
	for i := range regions {
		r := &regions[i]
		if r.FormAction != src.FormAction || r.FormMethod != src.FormMethod || fieldKey(r) == "" {
			continue
		}
		switch r.Kind {
		case types.HitInput, types.HitTextarea:
			if r.InputType == "hidden" || r.Name != "" || true {
				v, ok := vals[fieldKey(r)]
				if !ok {
					v = r.Value
				}
				if r.Name != "" {
					out[r.Name] = v
				}
			}
		case types.HitCheckbox:
			v, ok := vals[fieldKey(r)]
			if !ok && r.Checked {
				v = "on"
			}
			if v != "" && r.Name != "" {
				out[r.Name] = v
			}
		}
	}
	if (src.Kind == types.HitButton || src.Kind == types.HitSubmit) && src.Name != "" {
		out[src.Name] = src.Value
	}
	return out
}

func (v *ViewportWidget) Layout(gtx layout.Context, th *UITheme, tab *Tab, cb ViewportCallbacks) layout.Dimensions {
	size := gtx.Constraints.Max
	ops := gtx.Ops
	defer clip.Rect(image.Rectangle{Max: size}).Push(ops).Pop()

	invalidate := func() {
		if cb.OnInvalidate != nil {
			cb.OnInvalidate()
		}
	}
	if tab == nil {
		paint.Fill(ops, ColorDefaultPageBg)
		return layout.Dimensions{Size: size}
	}
	page := &tab.Page
	dl := &page.DisplayList
	scale := gtx.Metric.PxPerDp
	if scale <= 0 {
		scale = 1
	}
	vpH := float32(size.Y) / scale

	if page.Error != "" {
		v.layoutError(gtx, th, tab, cb)
		return layout.Dimensions{Size: size}
	}

	// ---- Events ----
	if page.FormValues == nil {
		page.FormValues = map[string]string{}
	}
	scrolled := false
	for {
		ev, ok := gtx.Event(
			pointer.Filter{Target: v, Kinds: pointer.Move | pointer.Press | pointer.Release | pointer.Scroll | pointer.Leave | pointer.Enter,
				ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}},
		)
		if !ok {
			break
		}
		pe, isPtr := ev.(pointer.Event)
		if !isPtr {
			continue
		}
		cx := pe.Position.X/scale + page.ScrollX
		cy := pe.Position.Y/scale + page.ScrollY
		switch pe.Kind {
		case pointer.Leave:
			tab.HoverURL = ""
			v.hoverEdge = false
		case pointer.Scroll:
			page.ScrollY += pe.Scroll.Y / scale
			scrolled = true
		case pointer.Move, pointer.Enter:
			v.hoverEdge = pe.Position.X > float32(size.X)-24*scale
			if r := HitTest(dl.HitRegions, cx, cy); r != nil && r.Kind == types.HitLink {
				tab.HoverURL = r.Href
			} else {
				tab.HoverURL = ""
			}
			invalidate()
		case pointer.Press:
			gtx.Execute(key.FocusCmd{Tag: v})
			r := HitTest(dl.HitRegions, cx, cy)
			if r == nil {
				page.FocusedInputID = ""
				break
			}
			switch r.Kind {
			case types.HitLink:
				page.FocusedInputID = ""
				if cb.OnNavigate != nil {
					if target := ResolveRelativeURL(page.URL, r.Href); AllowPageInitiatedNavigation(page.URL, target) {
						cb.OnNavigate(target)
					}
				}
			case types.HitInput, types.HitTextarea:
				page.FocusedInputID = r.ID
				if _, ok := page.FormValues[fieldKey(r)]; !ok {
					page.FormValues[fieldKey(r)] = r.Value
				}
			case types.HitCheckbox:
				page.FocusedInputID = ""
				k := fieldKey(r)
				cur, ok := page.FormValues[k]
				if !ok && r.Checked {
					cur = "on"
				}
				if cur != "" {
					page.FormValues[k] = ""
				} else {
					page.FormValues[k] = "on"
				}
			case types.HitButton, types.HitSubmit:
				page.FocusedInputID = ""
				if cb.OnSubmitForm != nil {
					cb.OnSubmitForm(r.FormAction, r.FormMethod, collectForm(dl.HitRegions, page.FormValues, r))
				}
			}
			invalidate()
		}
	}

	// Keyboard.
	focusedInput := func() *types.HitRegion {
		if page.FocusedInputID == "" {
			return nil
		}
		for i := range dl.HitRegions {
			if dl.HitRegions[i].ID == page.FocusedInputID && isTextKind(dl.HitRegions[i].Kind) {
				return &dl.HitRegions[i]
			}
		}
		return nil
	}
	for {
		ev, ok := gtx.Event(
			key.FocusFilter{Target: v},
			key.Filter{Focus: v, Name: key.NamePageUp},
			key.Filter{Focus: v, Name: key.NamePageDown},
			key.Filter{Focus: v, Name: key.NameUpArrow},
			key.Filter{Focus: v, Name: key.NameDownArrow},
			key.Filter{Focus: v, Name: key.NameSpace},
			key.Filter{Focus: v, Name: key.NameHome},
			key.Filter{Focus: v, Name: key.NameEnd},
			key.Filter{Focus: v, Name: key.NameDeleteBackward},
			key.Filter{Focus: v, Name: key.NameReturn},
			key.Filter{Focus: v, Name: key.NameEnter},
			key.Filter{Focus: v, Name: key.NameEscape},
		)
		if !ok {
			break
		}
		fi := focusedInput()
		switch e := ev.(type) {
		case key.EditEvent:
			if fi != nil {
				page.FormValues[fieldKey(fi)] += e.Text
				invalidate()
			}
		case key.Event:
			if e.State != key.Press {
				continue
			}
			if fi != nil {
				k := fieldKey(fi)
				switch e.Name {
				case key.NameDeleteBackward:
					r := []rune(page.FormValues[k])
					if len(r) > 0 {
						page.FormValues[k] = string(r[:len(r)-1])
					}
				case key.NameReturn, key.NameEnter:
					if fi.Kind == types.HitTextarea {
						page.FormValues[k] += "\n"
					} else if cb.OnSubmitForm != nil {
						cb.OnSubmitForm(fi.FormAction, fi.FormMethod, collectForm(dl.HitRegions, page.FormValues, fi))
					}
				case key.NameEscape:
					page.FocusedInputID = ""
				case key.NameSpace:
					page.FormValues[k] += " "
				}
				invalidate()
				continue
			}
			switch e.Name {
			case key.NamePageUp:
				page.ScrollY -= vpH * 0.9
			case key.NamePageDown, key.NameSpace:
				page.ScrollY += vpH * 0.9
			case key.NameUpArrow:
				page.ScrollY -= 40
			case key.NameDownArrow:
				page.ScrollY += 40
			case key.NameHome:
				page.ScrollY = 0
			case key.NameEnd:
				page.ScrollY = dl.ContentHeight
			}
			scrolled = true
		}
	}
	if scrolled {
		v.lastScroll = gtx.Now
		invalidate()
	}
	page.ScrollY = ClampScroll(page.ScrollY, dl.ContentHeight, vpH)
	if page.ScrollX < 0 {
		page.ScrollX = 0
	}

	// Register input area and cursor.
	area := clip.Rect(image.Rectangle{Max: size}).Push(ops)
	event.Op(ops, v)
	if page.FocusedInputID != "" {
		key.InputHintOp{Tag: v, Hint: key.HintAny}.Add(ops)
	}
	cursorSet := false
	if tab.HoverURL != "" {
		pointer.CursorPointer.Add(ops)
		cursorSet = true
	}
	area.Pop()
	_ = cursorSet

	// ---- Paint ----
	bg := ColorDefaultPageBg
	if dl.Background.A > 0 {
		bg = ToNRGBA(dl.Background)
	}
	paint.Fill(ops, bg)

	var stacks []clip.Stack
	defer func() {
		for i := len(stacks) - 1; i >= 0; i-- {
			stacks[i].Pop()
		}
	}()
	px := func(f float32) int { return int(f*scale + 0.5) }
	toRect := func(r types.Rect) image.Rectangle {
		x0 := px(r.X - page.ScrollX)
		y0 := px(r.Y - page.ScrollY)
		x1 := px(r.X + r.W - page.ScrollX)
		y1 := px(r.Y + r.H - page.ScrollY)
		if x1 <= x0 && r.W > 0 {
			x1 = x0 + 1
		}
		if y1 <= y0 && r.H > 0 {
			y1 = y0 + 1
		}
		return image.Rect(x0, y0, x1, y1)
	}
	top, bot := page.ScrollY-96, page.ScrollY+vpH+96

	for i := range dl.Commands {
		cmd := &dl.Commands[i]
		switch cmd.Op {
		case types.DrawClipPush:
			stacks = append(stacks, clip.Rect(toRect(cmd.Rect)).Push(ops))
			continue
		case types.DrawClipPop:
			if n := len(stacks); n > 0 {
				stacks[n-1].Pop()
				stacks = stacks[:n-1]
			}
			continue
		}
		if cmd.Rect.Y+cmd.Rect.H < top || cmd.Rect.Y > bot {
			continue
		}
		col := ToNRGBA(cmd.Color)
		r := toRect(cmd.Rect)
		switch cmd.Op {
		case types.DrawFillRect:
			FillRect(ops, r, col)
		case types.DrawRoundedRect:
			FillRRect(ops, r, px(cmd.Radius), col)
		case types.DrawBorder:
			bw := cmd.BorderWidth * scale
			if bw < 1 {
				bw = 1
			}
			StrokeRRect(ops, r.Inset(0), px(cmd.Radius), bw, col)
		case types.DrawLine:
			bw := cmd.BorderWidth
			if bw <= 0 {
				bw = 1
			}
			var p clip.Path
			p.Begin(ops)
			p.MoveTo(f32.Pt(float32(r.Min.X), float32(r.Min.Y)))
			p.LineTo(f32.Pt(float32(r.Max.X), float32(r.Max.Y)))
			paint.FillShape(ops, col, clip.Stroke{Path: p.End(), Width: bw * scale}.Op())
		case types.DrawText:
			v.drawText(gtx, th, cmd, r, scale)
		case types.DrawImage:
			v.drawImage(gtx, th, cmd, r, scale)
		}
	}

	// Form overlays.
	for i := range dl.HitRegions {
		reg := &dl.HitRegions[i]
		if reg.Rect.Y+reg.Rect.H < top || reg.Rect.Y > bot {
			continue
		}
		r := toRect(reg.Rect)
		switch reg.Kind {
		case types.HitInput, types.HitTextarea:
			val, edited := page.FormValues[fieldKey(reg)]
			focused := page.FocusedInputID == reg.ID
			if edited || focused {
				FillRect(ops, r.Inset(px(1)), color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			}
			shown, tc := val, color.NRGBA{R: 0x20, G: 0x24, B: 0x2c, A: 255}
			if reg.InputType == "password" {
				shown = strings.Repeat("•", len([]rune(val)))
			}
			if edited && val == "" && reg.Placeholder != "" {
				shown, tc = reg.Placeholder, ColorTextMuted
			}
			if edited || focused {
				if shown != "" && th != nil {
					v.drawLabel(gtx, th, shown, 14, 400, false, false, tc, text.Start, r.Inset(px(6)))
				}
			}
			if focused {
				StrokeRRect(ops, r, px(4), 2*scale, ColorAccent)
				if (gtx.Now.UnixMilli()/500)%2 == 0 {
					cx := r.Min.X + px(6) + int(textWidthApprox(shown)*scale)
					FillRect(ops, image.Rect(cx, r.Min.Y+px(4), cx+px(1)+1, r.Max.Y-px(4)), ColorAccent)
				}
				gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(500 * time.Millisecond)})
			}
			if reg.Kind == types.HitInput || reg.Kind == types.HitTextarea {
				a := clip.Rect(r).Push(ops)
				pointer.CursorText.Add(ops)
				a.Pop()
			}
		case types.HitCheckbox:
			cur, ok := page.FormValues[fieldKey(reg)]
			if !ok && reg.Checked {
				cur = "on"
			}
			if cur != "" {
				var p clip.Path
				p.Begin(ops)
				w, h := float32(r.Dx()), float32(r.Dy())
				ox, oy := float32(r.Min.X), float32(r.Min.Y)
				p.MoveTo(f32.Pt(ox+w*0.22, oy+h*0.52))
				p.LineTo(f32.Pt(ox+w*0.43, oy+h*0.74))
				p.LineTo(f32.Pt(ox+w*0.78, oy+h*0.28))
				paint.FillShape(ops, ColorAccent, clip.Stroke{Path: p.End(), Width: 2 * scale}.Op())
			}
			a := clip.Rect(r).Push(ops)
			pointer.CursorPointer.Add(ops)
			a.Pop()
		case types.HitLink, types.HitButton, types.HitSubmit:
			a := clip.Rect(r).Push(ops)
			pointer.CursorPointer.Add(ops)
			a.Pop()
		}
	}
	// Drain remaining clips before overlay chrome.
	for i := len(stacks) - 1; i >= 0; i-- {
		stacks[i].Pop()
	}
	stacks = nil

	// Scrollbar.
	if dl.ContentHeight > vpH {
		age := gtx.Now.Sub(v.lastScroll)
		if v.hoverEdge || (!v.lastScroll.IsZero() && age < 1200*time.Millisecond) {
			alpha := uint8(150)
			if !v.hoverEdge && age > 800*time.Millisecond {
				alpha = uint8(150 * (1200 - age.Milliseconds()) / 400)
			}
			trackH := float32(size.Y)
			thumbH := trackH * vpH / dl.ContentHeight
			if thumbH < 28*scale {
				thumbH = 28 * scale
			}
			maxScroll := dl.ContentHeight - vpH
			y := (trackH - thumbH) * page.ScrollY / maxScroll
			w := px(6)
			x := size.X - w - px(3)
			FillRRect(ops, image.Rect(x, int(y), x+w, int(y+thumbH)), w/2, color.NRGBA{R: 0x94, G: 0xA3, B: 0xB8, A: alpha})
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(32 * time.Millisecond)})
		}
	}

	// Hover URL pill.
	if tab.HoverURL != "" && th != nil {
		label := ResolveRelativeURL(page.URL, tab.HoverURL)
		if len(label) > 90 {
			label = label[:89] + "…"
		}
		w := int((textWidthApprox(label) + 16) * scale)
		if w > size.X-px(16) {
			w = size.X - px(16)
		}
		h := px(24)
		r := image.Rect(px(8), size.Y-px(8)-h, px(8)+w, size.Y-px(8))
		FillRRect(ops, r, px(6), ColorSidebarTop)
		StrokeRRect(ops, r, px(6), 1, ColorDivider)
		defer clip.Rect(r).Push(ops).Pop()
		v.drawLabel(gtx, th, label, 11, 400, false, false, ColorTextSecondary, text.Start, image.Rect(r.Min.X+px(8), r.Min.Y+px(5), r.Max.X, r.Max.Y))
	}
	return layout.Dimensions{Size: size}
}

func textWidthApprox(s string) float32 { return float32(len([]rune(s))) * 7.2 }

func (v *ViewportWidget) drawLabel(gtx layout.Context, th *UITheme, s string, sizeDp float32, weight int, italic, mono bool, col color.NRGBA, align text.Alignment, r image.Rectangle) layout.Dimensions {
	return v.drawLabelEx(gtx, th, s, sizeDp, weight, italic, mono, col, align, r, 0)
}

func (v *ViewportWidget) drawLabelEx(gtx layout.Context, th *UITheme, s string, sizeDp float32, weight int, italic, mono bool, col color.NRGBA, align text.Alignment, r image.Rectangle, maxLines int) layout.Dimensions {
	if th == nil || s == "" || r.Dx() <= 0 {
		return layout.Dimensions{}
	}
	fnt := font.Font{}
	if weight >= 600 {
		fnt.Weight = font.Bold
	}
	if italic {
		fnt.Style = font.Italic
	}
	if mono {
		fnt.Typeface = font.Typeface("Go Mono")
	}
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(r.Dx(), 1<<20)}
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: col}.Add(gtx.Ops)
	cm := m.Stop()
	spPx := sizeDp
	if gtx.Metric.PxPerSp > 0 && gtx.Metric.PxPerDp > 0 {
		spPx = sizeDp * gtx.Metric.PxPerDp / gtx.Metric.PxPerSp
	}
	return widget.Label{Alignment: align, MaxLines: maxLines}.Layout(g, th.Shaper, fnt, unit.Sp(spPx), s, cm)
}

func (v *ViewportWidget) drawText(gtx layout.Context, th *UITheme, cmd *types.DrawCmd, r image.Rectangle, scale float32) {
	st := cmd.Style
	size := st.FontSize
	if size <= 0 {
		size = 16
	}
	al := text.Start
	switch st.Align {
	case types.TextAlignCenter:
		al = text.Middle
	case types.TextAlignRight:
		al = text.End
	}
	col := ToNRGBA(st.Color)
	if st.Color.A == 0 {
		col = color.NRGBA{A: 255}
	}
	rr := r
	maxLines := 0
	if !strings.Contains(cmd.Text, "\n") {
		// Layout engine already line-breaks text runs; avoid spurious double-wrapping when Gio font metrics are slightly wider.
		maxLines = 1
		if al == text.Start {
			rr.Max.X = rr.Min.X + int(scale*4000)
		} else if rr.Dx() < 4 {
			rr.Max.X = rr.Min.X + int(scale*2000)
		}
	} else if rr.Dx() < 4 {
		rr.Max.X = rr.Min.X + int(scale*2000)
	}
	dims := v.drawLabelEx(gtx, th, cmd.Text, size, st.FontWeight, st.Italic, st.Monospace, col, al, rr, maxLines)
	lineW := r.Dx()
	if dims.Size.X > 0 {
		lineW = dims.Size.X
	}
	lineH := r.Dy()
	if dims.Size.Y > 0 {
		lineH = dims.Size.Y
	}
	if st.Underline {
		y := r.Min.Y + lineH - maxInt(1, int(scale))
		FillRect(gtx.Ops, image.Rect(r.Min.X, y, r.Min.X+lineW, y+maxInt(1, int(scale))), col)
	}
	if st.Strikethrough {
		y := r.Min.Y + lineH/2
		FillRect(gtx.Ops, image.Rect(r.Min.X, y, r.Min.X+lineW, y+maxInt(1, int(scale))), col)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (v *ViewportWidget) drawImage(gtx layout.Context, th *UITheme, cmd *types.DrawCmd, r image.Rectangle, scale float32) {
	var (
		imgOp paint.ImageOp
		sz    image.Point
		ok    bool
	)
	if v.imgCache != nil {
		if len(cmd.ImageBytes) > 0 {
			imgOp, sz, ok = v.imgCache.DecodeBytes("bytes:"+hashBytes(cmd.ImageBytes), cmd.ImageBytes)
		} else if cmd.ImageURL != "" {
			imgOp, sz, ok = v.imgCache.GetOrFetch(context.Background(), cmd.ImageURL)
		}
	}
	if ok && sz.X > 0 && sz.Y > 0 && r.Dx() > 0 && r.Dy() > 0 {
		defer clip.Rect(r).Push(gtx.Ops).Pop()
		aff := f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(float32(r.Dx())/float32(sz.X), float32(r.Dy())/float32(sz.Y))).
			Offset(f32.Pt(float32(r.Min.X), float32(r.Min.Y)))
		defer op.Affine(aff).Push(gtx.Ops).Pop()
		imgOp.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		return
	}
	StrokeRRect(gtx.Ops, r, 2, 1, color.NRGBA{R: 0x94, G: 0xA3, B: 0xB8, A: 0x60})
	if cmd.ImageAlt != "" {
		defer clip.Rect(r).Push(gtx.Ops).Pop()
		v.drawLabel(gtx, th, cmd.ImageAlt, 12, 400, false, false, color.NRGBA{R: 0x64, G: 0x74, B: 0x8B, A: 0xFF}, text.Start, r.Inset(int(4*scale)))
	}
}

func hashBytes(b []byte) string {
	var h uint64 = 1469598103934665603
	for _, c := range b {
		h = (h ^ uint64(c)) * 1099511628211
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 16)
	for i := 15; i >= 0; i-- {
		out[i] = hex[h&15]
		h >>= 4
	}
	return string(out)
}

func (v *ViewportWidget) layoutError(gtx layout.Context, th *UITheme, tab *Tab, cb ViewportCallbacks) {
	ops := gtx.Ops
	paint.Fill(ops, ColorViewportTop)
	if v.retryClick.Clicked(gtx) && cb.OnReload != nil {
		cb.OnReload()
	}
	scale := gtx.Metric.PxPerDp
	if scale <= 0 {
		scale = 1
	}
	size := gtx.Constraints.Max
	cw := minInt(size.X-int(32*scale), int(460*scale))
	ch := int(220 * scale)
	if cw <= 0 {
		return
	}
	card := image.Rect((size.X-cw)/2, (size.Y-ch)/2, (size.X+cw)/2, (size.Y+ch)/2)
	FillRRect(ops, card, int(14*scale), ColorSurfaceGlass)
	StrokeRRect(ops, card, int(14*scale), 1, ColorDivider)
	pad := int(24 * scale)
	inner := image.Rect(card.Min.X+pad, card.Min.Y+pad, card.Max.X-pad, card.Max.Y-pad)
	v.drawLabel(gtx, th, "Can’t open this page", 18, 700, false, false, ColorTextPrimary, text.Start, inner)
	u := tab.Page.URL
	v.drawLabel(gtx, th, u, 12, 400, false, true, ColorAccentBright, text.Start, image.Rect(inner.Min.X, inner.Min.Y+int(30*scale), inner.Max.X, inner.Max.Y))
	v.drawLabel(gtx, th, tab.Page.Error, 13, 400, false, false, ColorTextSecondary, text.Start, image.Rect(inner.Min.X, inner.Min.Y+int(56*scale), inner.Max.X, inner.Max.Y-int(44*scale)))
	bw, bh := int(88*scale), int(34*scale)
	btn := image.Rect(inner.Min.X, inner.Max.Y-bh, inner.Min.X+bw, inner.Max.Y)
	defer op.Offset(btn.Min).Push(ops).Pop()
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(bw, bh))
	v.retryClick.Layout(bg, func(g layout.Context) layout.Dimensions {
		FillRRect(g.Ops, image.Rectangle{Max: image.Pt(bw, bh)}, int(8*scale), ColorAccent)
		pointer.CursorPointer.Add(g.Ops)
		v.drawLabel(g, th, "Retry", 14, 600, false, false, ColorTextPrimary, text.Middle, image.Rect(0, int(8*scale), bw, bh))
		return layout.Dimensions{Size: image.Pt(bw, bh)}
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
