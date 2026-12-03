package ui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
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
	OnPlayMedia  func(mediaURL, title string)
	OnReload     func()
	OnInvalidate func()
}

const (
	maxGradientCacheEntries = 64
	maxImageTilesPerAxis    = 64
)

type cachedGradient struct {
	op   paint.ImageOp
	size image.Point
}

type hScrollBox struct {
	pushIdx   int
	popIdx    int
	rect      types.Rect
	maxScroll float32
}

// ViewportWidget renders a DisplayList and handles page interaction.
type ViewportWidget struct {
	imgCache   *ImageCache
	retryClick widget.Clickable
	lastScroll time.Time
	hoverEdge  bool
	hoverID    string

	gradCache map[string]cachedGradient
	gradOrder []string

	hScroll       map[int]float32
	hScrollURL    string
	hScrollCmdLen int
}

// NewViewportWidget creates a viewport using imgCache for images.
func NewViewportWidget(imgCache *ImageCache) *ViewportWidget {
	return &ViewportWidget{
		imgCache:  imgCache,
		gradCache: make(map[string]cachedGradient, 16),
		hScroll:   make(map[int]float32, 8),
	}
}

func findHScrollContainers(cmds []types.DrawCmd) []hScrollBox {
	type frame struct {
		pushIdx int
		rect    types.Rect
		maxX    float32
	}
	var stack []frame
	var out []hScrollBox
	for i := range cmds {
		c := &cmds[i]
		switch c.Op {
		case types.DrawClipPush:
			stack = append(stack, frame{pushIdx: i, rect: c.Rect, maxX: c.Rect.X + c.Rect.W})
		case types.DrawClipPop:
			if n := len(stack); n > 0 {
				f := stack[n-1]
				stack = stack[:n-1]
				if len(stack) > 0 {
					childRight := f.rect.X + f.rect.W
					if f.maxX > childRight {
						childRight = f.maxX
					}
					if childRight > stack[len(stack)-1].maxX {
						stack[len(stack)-1].maxX = childRight
					}
				}
				if f.rect.W >= 40 && f.rect.H >= 20 && f.maxX > f.rect.X+f.rect.W+4 {
					out = append(out, hScrollBox{
						pushIdx:   f.pushIdx,
						popIdx:    i,
						rect:      f.rect,
						maxScroll: f.maxX - (f.rect.X + f.rect.W),
					})
				}
			}
		default:
			if n := len(stack); n > 0 {
				if right := c.Rect.X + c.Rect.W; right > stack[n-1].maxX {
					stack[n-1].maxX = right
				}
			}
		}
	}
	return out
}

func (v *ViewportWidget) hScrollOffsetAt(boxes []hScrollBox, cx, cy float32) float32 {
	var off float32
	for _, b := range boxes {
		if b.rect.Contains(cx, cy) {
			off += v.hScroll[b.pushIdx]
		}
	}
	return off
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
	vpW := float32(size.X) / scale
	vpH := float32(size.Y) / scale

	if page.Error != "" {
		v.layoutError(gtx, th, tab, cb)
		return layout.Dimensions{Size: size}
	}

	if v.hScroll == nil || v.hScrollURL != page.URL || v.hScrollCmdLen != len(dl.Commands) {
		v.hScroll = make(map[int]float32, 8)
		v.hScrollURL = page.URL
		v.hScrollCmdLen = len(dl.Commands)
	}
	hBoxes := findHScrollContainers(dl.Commands)

	// ---- Events ----
	if page.FormValues == nil {
		page.FormValues = map[string]string{}
	}
	scrolled := false
	for {
		ev, ok := gtx.Event(
			pointer.Filter{Target: v, Kinds: pointer.Move | pointer.Press | pointer.Release | pointer.Scroll | pointer.Leave | pointer.Enter,
				ScrollX: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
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
		hcx := cx + v.hScrollOffsetAt(hBoxes, cx, cy)
		switch pe.Kind {
		case pointer.Leave:
			tab.HoverURL = ""
			tab.HoverVideoURL = ""
			v.hoverEdge = false
		case pointer.Scroll:
			dx := pe.Scroll.X / scale
			dy := pe.Scroll.Y / scale
			if dx == 0 && pe.Modifiers.Contain(key.ModShift) && dy != 0 {
				dx, dy = dy, 0
			}
			if dx != 0 {
				handled := false
				for _, b := range hBoxes {
					if b.rect.Contains(cx, cy) {
						cur := v.hScroll[b.pushIdx] + dx
						if cur < 0 {
							cur = 0
						} else if cur > b.maxScroll {
							cur = b.maxScroll
						}
						v.hScroll[b.pushIdx] = cur
						handled = true
						break
					}
				}
				if !handled && dl.ContentWidth > vpW {
					page.ScrollX = ClampScroll(page.ScrollX+dx, dl.ContentWidth, vpW)
				}
			}
			if dy != 0 {
				page.ScrollY += dy
			}
			scrolled = true
		case pointer.Move, pointer.Enter:
			v.hoverEdge = pe.Position.X > float32(size.X)-24*scale
			if r := HitTest(dl.HitRegions, hcx, cy); r != nil {
				switch r.Kind {
				case types.HitLink:
					tab.HoverURL = r.Href
					tab.HoverVideoURL = ""
				case types.HitVideo:
					tab.HoverURL = ""
					tab.HoverVideoURL = r.MediaURL
				default:
					tab.HoverURL = ""
					tab.HoverVideoURL = ""
				}
			} else {
				tab.HoverURL = ""
				tab.HoverVideoURL = ""
			}
			invalidate()
		case pointer.Press:
			gtx.Execute(key.FocusCmd{Tag: v})
			r := HitTest(dl.HitRegions, hcx, cy)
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
			case types.HitVideo:
				page.FocusedInputID = ""
				if cb.OnPlayMedia != nil && r.MediaURL != "" {
					title := strings.TrimSpace(r.Label)
					if title == "" {
						title = strings.TrimSpace(page.Title)
					}
					cb.OnPlayMedia(r.MediaURL, title)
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
	page.ScrollX = ClampScroll(page.ScrollX, dl.ContentWidth, vpW)

	// Register input area and cursor.
	area := clip.Rect(image.Rectangle{Max: size}).Push(ops)
	event.Op(ops, v)
	if page.FocusedInputID != "" {
		key.InputHintOp{Tag: v, Hint: key.HintAny}.Add(ops)
	}
	cursorSet := false
	if tab.HoverURL != "" || tab.HoverVideoURL != "" {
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
	var hScrollStack []float32
	var activeHX float32
	defer func() {
		for i := len(stacks) - 1; i >= 0; i-- {
			stacks[i].Pop()
		}
	}()
	px := func(f float32) int { return int(f*scale + 0.5) }
	toRectOff := func(r types.Rect, hx float32) image.Rectangle {
		x0 := px(r.X - page.ScrollX - hx)
		y0 := px(r.Y - page.ScrollY)
		x1 := px(r.X + r.W - page.ScrollX - hx)
		y1 := px(r.Y + r.H - page.ScrollY)
		if x1 <= x0 && r.W > 0 {
			x1 = x0 + 1
		}
		if y1 <= y0 && r.H > 0 {
			y1 = y0 + 1
		}
		return image.Rect(x0, y0, x1, y1)
	}
	toRect := func(r types.Rect) image.Rectangle {
		return toRectOff(r, activeHX)
	}
	top, bot := page.ScrollY-96, page.ScrollY+vpH+96

	for i := range dl.Commands {
		cmd := &dl.Commands[i]
		switch cmd.Op {
		case types.DrawClipPush:
			stacks = append(stacks, clip.Rect(toRectOff(cmd.Rect, activeHX)).Push(ops))
			off := v.hScroll[i]
			hScrollStack = append(hScrollStack, off)
			activeHX += off
			continue
		case types.DrawClipPop:
			if n := len(stacks); n > 0 {
				stacks[n-1].Pop()
				stacks = stacks[:n-1]
			}
			if n := len(hScrollStack); n > 0 {
				activeHX -= hScrollStack[n-1]
				hScrollStack = hScrollStack[:n-1]
			}
			continue
		}
		cmdTop := cmd.Rect.Y
		cmdBot := cmd.Rect.Y + cmd.Rect.H
		if cmd.Op == types.DrawBoxShadow && !cmd.ShadowInset {
			extra := float32(math.Abs(float64(cmd.ShadowOffsetY))) + cmd.ShadowBlur
			if cmd.ShadowSpread > 0 {
				extra += cmd.ShadowSpread
			}
			cmdTop -= extra
			cmdBot += extra
		}
		if cmdBot < top || cmdTop > bot {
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
		case types.DrawBoxShadow:
			v.drawBoxShadow(ops, cmd, r, scale)
		case types.DrawLinearGradient:
			v.drawLinearGradient(ops, cmd, r, scale)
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
		case types.HitLink, types.HitButton, types.HitSubmit, types.HitVideo:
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

	// Hover URL or Video preview pill (bottom-left).
	if th != nil && (tab.HoverVideoURL != "" || tab.HoverURL != "") {
		var label string
		borderCol := ColorDivider
		textCol := ColorTextSecondary
		if tab.HoverVideoURL != "" {
			label = "▶ Play in mpv: " + tab.HoverVideoURL
			borderCol = ColorAccent
			textCol = ColorTextPrimary
		} else {
			label = ResolveRelativeURL(page.URL, tab.HoverURL)
		}
		if rLabel := []rune(label); len(rLabel) > 96 {
			label = string(rLabel[:95]) + "…"
		}
		w := int((textWidthApprox(label) + 16) * scale)
		if w > size.X-px(16) {
			w = size.X - px(16)
		}
		h := px(24)
		r := image.Rect(px(8), size.Y-px(8)-h, px(8)+w, size.Y-px(8))
		FillRRect(ops, r, px(6), ColorSidebarTop)
		StrokeRRect(ops, r, px(6), 1, borderCol)
		st := clip.Rect(r).Push(ops)
		v.drawLabel(gtx, th, label, 11, 400, false, false, textCol, text.Start, image.Rect(r.Min.X+px(8), r.Min.Y+px(5), r.Max.X, r.Max.Y))
		st.Pop()
	}

	// Transient media launch/error status banner (bottom-right).
	if th != nil && tab.MediaStatus != "" {
		if !tab.MediaStatusUntil.IsZero() && !gtx.Now.Before(tab.MediaStatusUntil) {
			tab.MediaStatus = ""
			tab.MediaStatusErr = false
		} else {
			label := tab.MediaStatus
			if rLabel := []rune(label); len(rLabel) > 84 {
				label = string(rLabel[:83]) + "…"
			}
			w := int((textWidthApprox(label) + 20) * scale)
			if w > size.X-px(16) {
				w = size.X - px(16)
			}
			h := px(28)
			r := image.Rect(size.X-px(10)-w, size.Y-px(10)-h, size.X-px(10), size.Y-px(10))
			bgCol := ColorSidebarTop
			bdCol := ColorSuccess
			fgCol := ColorTextPrimary
			if tab.MediaStatusErr {
				bdCol = ColorDanger
				fgCol = ColorDanger
			}
			FillRRect(ops, r, px(8), bgCol)
			StrokeRRect(ops, r, px(8), 1.2, bdCol)
			st := clip.Rect(r).Push(ops)
			v.drawLabel(gtx, th, label, 12, 500, false, false, fgCol, text.Start, image.Rect(r.Min.X+px(10), r.Min.Y+px(6), r.Max.X-px(8), r.Max.Y))
			st.Pop()
			if !tab.MediaStatusUntil.IsZero() {
				gtx.Execute(op.InvalidateCmd{At: tab.MediaStatusUntil})
			}
		}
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

// textHalfLeadingOffset returns the vertical CSS half-leading offset (in dp)
// needed to center a single line of glyphs within its CSS line-height box.
func textHalfLeadingOffset(lineH, fontSize float32) float32 {
	glyphH := fontSize * 1.2
	if lineH > glyphH {
		return (lineH - glyphH) / 2
	}
	return 0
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
		lineH := cmd.Rect.H
		if lineH <= 0 {
			lineH = st.LineHeight
		}
		if off := textHalfLeadingOffset(lineH, size); off > 0 {
			rr.Min.Y += int(math.Round(float64(off * scale)))
		}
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
		y := rr.Min.Y + lineH - maxInt(1, int(scale))
		FillRect(gtx.Ops, image.Rect(r.Min.X, y, r.Min.X+lineW, y+maxInt(1, int(scale))), col)
	}
	if st.Strikethrough {
		y := rr.Min.Y + lineH/2
		FillRect(gtx.Ops, image.Rect(r.Min.X, y, r.Min.X+lineW, y+maxInt(1, int(scale))), col)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (v *ViewportWidget) drawBoxShadow(ops *op.Ops, cmd *types.DrawCmd, r image.Rectangle, scale float32) {
	if r.Empty() || cmd.Color.A == 0 {
		return
	}
	col := ToNRGBA(cmd.Color)
	ox := int(math.Round(float64(cmd.ShadowOffsetX * scale)))
	oy := int(math.Round(float64(cmd.ShadowOffsetY * scale)))
	spread := int(math.Round(float64(cmd.ShadowSpread * scale)))
	blur := float64(cmd.ShadowBlur * scale)
	if blur < 0 {
		blur = 0
	}
	if blur > 120 {
		blur = 120
	}
	rad := int(math.Round(float64(cmd.Radius * scale)))
	if rad < 0 {
		rad = 0
	}

	if cmd.ShadowInset {
		var st clip.Stack
		if rad > 0 {
			st = clip.UniformRRect(r, minInt(rad, minInt(r.Dx(), r.Dy())/2)).Push(ops)
		} else {
			st = clip.Rect(r).Push(ops)
		}
		defer st.Pop()

		strokeRect := image.Rect(r.Min.X+ox, r.Min.Y+oy, r.Max.X+ox, r.Max.Y+oy)
		maxW := float32(maxInt(spread, 0)) + float32(blur)*0.75
		if maxW < 1.5 {
			maxW = 1.5
		}
		layers := 4
		if blur < 1 {
			layers = 1
		}
		maxAlpha := float64(col.A) / 255.0 * 0.55
		prev := 0.0
		for i := layers - 1; i >= 0; i-- {
			t := 0.0
			if layers > 1 {
				t = float64(i) / float64(layers-1)
			}
			w := maxW * (0.25 + 0.75*float32(t))
			target := maxAlpha * math.Exp(-2.6*t*t)
			if target <= prev {
				continue
			}
			a := (target - prev) / (1.0 - prev)
			prev = target
			alphaU8 := uint8(math.Round(a * 255.0))
			if alphaU8 == 0 {
				continue
			}
			StrokeRRect(ops, strokeRect, rad, w*2, WithAlpha(col, alphaU8))
		}
		return
	}

	base := image.Rect(r.Min.X+ox-spread, r.Min.Y+oy-spread, r.Max.X+ox+spread, r.Max.Y+oy+spread)
	if base.Empty() {
		return
	}
	baseRad := rad + spread
	if baseRad < 0 {
		baseRad = 0
	}
	if blur < 1 {
		FillRRect(ops, base, minInt(baseRad, minInt(base.Dx(), base.Dy())/2), col)
		return
	}

	layers := int(math.Round(blur / 2.0))
	if layers < 5 {
		layers = 5
	}
	if layers > 10 {
		layers = 10
	}
	maxAlpha := float64(col.A) / 255.0 * 0.85
	prev := 0.0
	for i := layers - 1; i >= 0; i-- {
		t := float64(i) / float64(layers-1)
		expPx := int(math.Round(blur * 0.85 * t))
		target := maxAlpha * math.Exp(-2.8*t*t)
		if target <= prev {
			continue
		}
		a := (target - prev) / (1.0 - prev)
		prev = target
		alphaU8 := uint8(math.Round(a * 255.0))
		if alphaU8 == 0 {
			continue
		}
		layerRect := image.Rect(base.Min.X-expPx, base.Min.Y-expPx, base.Max.X+expPx, base.Max.Y+expPx)
		layerRad := baseRad + expPx
		maxRad := minInt(layerRect.Dx(), layerRect.Dy()) / 2
		if layerRad > maxRad {
			layerRad = maxRad
		}
		FillRRect(ops, layerRect, layerRad, WithAlpha(col, alphaU8))
	}
}

func (v *ViewportWidget) drawLinearGradient(ops *op.Ops, cmd *types.DrawCmd, r image.Rectangle, scale float32) {
	stops := cmd.GradientStops
	if len(stops) == 0 || r.Empty() {
		return
	}
	rad := int(math.Round(float64(cmd.Radius * scale)))
	if rad < 0 {
		rad = 0
	}
	if len(stops) == 1 {
		FillRRect(ops, r, minInt(rad, minInt(r.Dx(), r.Dy())/2), ToNRGBA(stops[0].Color))
		return
	}

	ang := math.Mod(float64(cmd.GradientAngle), 360.0)
	if ang < 0 {
		ang += 360.0
	}
	tw, th := 64, 64
	aspect := float64(r.Dx()) / float64(r.Dy())
	if aspect < 0.125 {
		aspect = 0.125
	}
	if aspect > 8.0 {
		aspect = 8.0
	}
	aspectBucket := int(math.Round(aspect * 8.0))

	switch {
	case ang < 0.25 || math.Abs(ang-180.0) < 0.25 || math.Abs(ang-360.0) < 0.25:
		tw, th = 1, 64
		aspectBucket = 0
	case math.Abs(ang-90.0) < 0.25 || math.Abs(ang-270.0) < 0.25:
		tw, th = 64, 1
		aspectBucket = 0
	}

	var kb strings.Builder
	fmt.Fprintf(&kb, "%d:%d:%dx%d", int(math.Round(ang*2)), aspectBucket, tw, th)
	for _, st := range stops {
		fmt.Fprintf(&kb, "|%02x%02x%02x%02x@%d", st.Color.R, st.Color.G, st.Color.B, st.Color.A, int(math.Round(float64(st.Pos)*1000)))
	}
	key := kb.String()

	if v.gradCache == nil {
		v.gradCache = make(map[string]cachedGradient, 16)
	}
	cg, ok := v.gradCache[key]
	if !ok {
		effAspect := aspect
		if aspectBucket > 0 {
			effAspect = float64(aspectBucket) / 8.0
		}
		img := renderLinearGradientImage(tw, th, ang, effAspect, stops)
		cg = cachedGradient{op: paint.NewImageOp(img), size: img.Bounds().Size()}
		if len(v.gradOrder) >= maxGradientCacheEntries {
			delete(v.gradCache, v.gradOrder[0])
			v.gradOrder = v.gradOrder[1:]
		}
		v.gradCache[key] = cg
		v.gradOrder = append(v.gradOrder, key)
	}

	var st clip.Stack
	if rad > 0 {
		st = clip.UniformRRect(r, minInt(rad, minInt(r.Dx(), r.Dy())/2)).Push(ops)
	} else {
		st = clip.Rect(r).Push(ops)
	}
	defer st.Pop()

	sx := float32(r.Dx()) / float32(cg.size.X)
	sy := float32(r.Dy()) / float32(cg.size.Y)
	aff := f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(sx, sy)).
		Offset(f32.Pt(float32(r.Min.X), float32(r.Min.Y)))
	defer op.Affine(aff).Push(ops).Pop()
	cg.op.Add(ops)
	paint.PaintOp{}.Add(ops)
}

func renderLinearGradientImage(w, h int, angleDeg, aspect float64, stops []types.GradientStop) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rad := angleDeg * math.Pi / 180.0
	// CSS linear-gradient angle: 0deg = to top, 90deg = to right, 180deg = to bottom.
	dx := math.Sin(rad)
	dy := -math.Cos(rad)
	boxW := aspect
	boxH := 1.0
	gradLen := math.Abs(boxW*dx) + math.Abs(boxH*dy)
	if gradLen < 1e-6 {
		gradLen = 1
	}

	for y := 0; y < h; y++ {
		ny := 0.0
		if h > 1 {
			ny = float64(y)/float64(h-1) - 0.5
		}
		py := ny * boxH
		for x := 0; x < w; x++ {
			nx := 0.0
			if w > 1 {
				nx = float64(x)/float64(w-1) - 0.5
			}
			px := nx * boxW
			t := (px*dx+py*dy)/gradLen + 0.5
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			pr, pg, pb, pa := sampleGradientStopsPremul(stops, float32(t))
			// Subtle deterministic dither to prevent 8-bit banding.
			hval := uint32(x*374761393+y*668265263) ^ uint32(x*y*1274126177)
			hval = (hval ^ (hval >> 13)) * 1274126177
			d := (float64(hval&255)/255.0 - 0.5) * 0.9
			a8 := clampU8(pa*255.0 + d*0.5)
			r8 := clampU8(pr*255.0 + d)
			g8 := clampU8(pg*255.0 + d)
			b8 := clampU8(pb*255.0 + d)
			if r8 > a8 {
				r8 = a8
			}
			if g8 > a8 {
				g8 = a8
			}
			if b8 > a8 {
				b8 = a8
			}
			img.SetRGBA(x, y, color.RGBA{R: r8, G: g8, B: b8, A: a8})
		}
	}
	return img
}

func sampleGradientStopsPremul(stops []types.GradientStop, t float32) (r, g, b, a float64) {
	premul := func(c types.Color) (float64, float64, float64, float64) {
		af := float64(c.A) / 255.0
		return float64(c.R) / 255.0 * af, float64(c.G) / 255.0 * af, float64(c.B) / 255.0 * af, af
	}
	if t <= stops[0].Pos {
		return premul(stops[0].Color)
	}
	last := stops[len(stops)-1]
	if t >= last.Pos {
		return premul(last.Color)
	}
	for i := 0; i < len(stops)-1; i++ {
		s0, s1 := stops[i], stops[i+1]
		if t <= s1.Pos {
			span := s1.Pos - s0.Pos
			if span <= 1e-6 {
				return premul(s1.Color)
			}
			f := float64((t - s0.Pos) / span)
			r0, g0, b0, a0 := premul(s0.Color)
			r1, g1, b1, a1 := premul(s1.Color)
			return r0 + (r1-r0)*f, g0 + (g1-g0)*f, b0 + (b1-b0)*f, a0 + (a1-a0)*f
		}
	}
	return premul(last.Color)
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
		rad := int(math.Round(float64(cmd.Radius * scale)))
		var st clip.Stack
		if rad > 0 {
			st = clip.UniformRRect(r, minInt(rad, minInt(r.Dx(), r.Dy())/2)).Push(gtx.Ops)
		} else {
			st = clip.Rect(r).Push(gtx.Ops)
		}
		defer st.Pop()

		rw, rh := float32(r.Dx()), float32(r.Dy())
		sw, sh := float32(sz.X), float32(sz.Y)
		fit := strings.ToLower(strings.TrimSpace(cmd.ImageFit))
		rep := strings.ToLower(strings.TrimSpace(cmd.ImageRepeat))

		var drawW, drawH float32
		switch fit {
		case "cover":
			s := rw / sw
			if rh/sh > s {
				s = rh / sh
			}
			drawW, drawH = sw*s, sh*s
		case "contain":
			s := rw / sw
			if rh/sh < s {
				s = rh / sh
			}
			drawW, drawH = sw*s, sh*s
		case "none":
			drawW, drawH = sw*scale, sh*scale
		case "fill":
			drawW, drawH = rw, rh
		default:
			if rep != "" {
				// CSS background-image with background-size: auto draws at natural size.
				drawW, drawH = sw*scale, sh*scale
			} else {
				drawW, drawH = rw, rh
			}
		}
		if drawW <= 0 || drawH <= 0 {
			return
		}

		posX, posY := cmd.ImagePosX, cmd.ImagePosY
		if rep == "" && posX == 0 && posY == 0 && (fit == "cover" || fit == "contain" || fit == "none") {
			posX, posY = 0.5, 0.5
		}
		ox := float32(r.Min.X) + (rw-drawW)*posX
		oy := float32(r.Min.Y) + (rh-drawH)*posY
		sx, sy := drawW/sw, drawH/sh

		paintAt := func(px, py float32) {
			aff := f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(sx, sy)).Offset(f32.Pt(px, py))
			t := op.Affine(aff).Push(gtx.Ops)
			imgOp.Add(gtx.Ops)
			paint.PaintOp{}.Add(gtx.Ops)
			t.Pop()
		}

		switch rep {
		case "repeat", "repeat-x", "repeat-y":
			startX, endX := ox, ox+1
			if rep == "repeat" || rep == "repeat-x" {
				if drawW >= 1 {
					startX = ox + float32(math.Floor(float64(float32(r.Min.X)-ox)/float64(drawW)))*drawW
					endX = float32(r.Max.X)
				}
			}
			startY, endY := oy, oy+1
			if rep == "repeat" || rep == "repeat-y" {
				if drawH >= 1 {
					startY = oy + float32(math.Floor(float64(float32(r.Min.Y)-oy)/float64(drawH)))*drawH
					endY = float32(r.Max.Y)
				}
			}
			stepX := drawW
			if rep == "repeat-y" {
				stepX = endX - startX + 1
			}
			stepY := drawH
			if rep == "repeat-x" {
				stepY = endY - startY + 1
			}
			if stepX < 1 {
				stepX = 1
			}
			if stepY < 1 {
				stepY = 1
			}
			for y, ny := startY, 0; y < endY && ny < maxImageTilesPerAxis; y, ny = y+stepY, ny+1 {
				for x, nx := startX, 0; x < endX && nx < maxImageTilesPerAxis; x, nx = x+stepX, nx+1 {
					paintAt(x, y)
				}
			}
		default:
			paintAt(ox, oy)
		}
		return
	}
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return
	}
	rad := int(math.Round(float64(cmd.Radius * scale)))
	if rad <= 0 {
		rad = int(math.Round(float64(4 * scale)))
	}
	rad = minInt(rad, minInt(r.Dx(), r.Dy())/2)
	FillRRect(gtx.Ops, r, rad, color.NRGBA{R: 0x94, G: 0xA3, B: 0xB8, A: 0x18})
	StrokeRRect(gtx.Ops, r, rad, 1, color.NRGBA{R: 0x94, G: 0xA3, B: 0xB8, A: 0x38})
	if cmd.ImageAlt != "" && r.Dx() >= int(80*scale) && r.Dy() >= int(28*scale) {
		defer clip.Rect(r).Push(gtx.Ops).Pop()
		const altSize = float32(11)
		altH := int(math.Round(float64(altSize * 1.2 * scale)))
		padX := int(6 * scale)
		ty := r.Min.Y + maxInt(0, (r.Dy()-altH)/2)
		altRect := image.Rect(r.Min.X+padX, ty, r.Max.X-padX, r.Max.Y)
		v.drawLabelEx(gtx, th, cmd.ImageAlt, altSize, 400, false, false, color.NRGBA{R: 0x94, G: 0xA3, B: 0xB8, A: 0xC8}, text.Middle, altRect, 1)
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
