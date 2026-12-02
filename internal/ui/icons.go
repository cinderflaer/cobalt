package ui

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
)

// IconKind identifies a vector icon drawn purely with Gio paths.
type IconKind uint8

const (
	IconSidebar IconKind = iota
	IconBack
	IconForward
	IconReload
	IconStop
	IconClose
	IconPlus
	IconPin
	IconPoison
	IconMods
	IconSpeed
	IconHomeTab
	IconGlobe
	IconSearch
)

// TabIcon selects a clean monochrome fallback icon for a tab based on its route.
// Web tabs render their real decoded website favicon whenever available and fall back to IconGlobe.
func TabIcon(tab *Tab) IconKind {
	if tab == nil {
		return IconHomeTab
	}
	switch tab.Route() {
	case RouteHome:
		return IconHomeTab
	case RoutePoison:
		return IconPoison
	case RouteMods:
		return IconMods
	case RouteAbout:
		return IconSpeed
	default:
		return IconGlobe
	}
}

type iconPath struct {
	ops   *op.Ops
	p     clip.Path
	scale float32
}

func (ip *iconPath) pt(x, y float32) f32.Point { return f32.Pt(x*ip.scale, y*ip.scale) }
func (ip *iconPath) move(x, y float32)         { ip.p.MoveTo(ip.pt(x, y)) }
func (ip *iconPath) line(x, y float32)         { ip.p.LineTo(ip.pt(x, y)) }
func (ip *iconPath) quad(cx, cy, x, y float32) { ip.p.QuadTo(ip.pt(cx, cy), ip.pt(x, y)) }

// circle approximates a circle with 4 cubic segments (24-unit grid coordinates).
func (ip *iconPath) circle(cx, cy, r float32) {
	ip.oval(cx, cy, r, r)
}

func (ip *iconPath) oval(cx, cy, rx, ry float32) {
	const k = 0.5523
	ip.move(cx+rx, cy)
	c := func(x1, y1, x2, y2, x, y float32) {
		ip.p.CubeTo(ip.pt(x1, y1), ip.pt(x2, y2), ip.pt(x, y))
	}
	c(cx+rx, cy+k*ry, cx+k*rx, cy+ry, cx, cy+ry)
	c(cx-k*rx, cy+ry, cx-rx, cy+k*ry, cx-rx, cy)
	c(cx-rx, cy-k*ry, cx-k*rx, cy-ry, cx, cy-ry)
	c(cx+k*rx, cy-ry, cx+rx, cy-k*ry, cx+rx, cy)
	ip.p.Close()
}

func (ip *iconPath) rrect(x, y, w, h, r float32) {
	ip.move(x+r, y)
	ip.line(x+w-r, y)
	ip.quad(x+w, y, x+w, y+r)
	ip.line(x+w, y+h-r)
	ip.quad(x+w, y+h, x+w-r, y+h)
	ip.line(x+r, y+h)
	ip.quad(x, y+h, x, y+h-r)
	ip.line(x, y+r)
	ip.quad(x, y, x+r, y)
	ip.p.Close()
}

func (ip *iconPath) stroke(width float32, col color.NRGBA) {
	spec := ip.p.End()
	paint.FillShape(ip.ops, col, clip.Stroke{Path: spec, Width: width * ip.scale}.Op())
	ip.p.Begin(ip.ops)
}

func (ip *iconPath) fill(col color.NRGBA) {
	spec := ip.p.End()
	paint.FillShape(ip.ops, col, clip.Outline{Path: spec}.Op())
	ip.p.Begin(ip.ops)
}

// DrawIcon paints icon kind in a sizePx square at the current origin (24-unit design grid).
func DrawIcon(ops *op.Ops, kind IconKind, sizePx int, col color.NRGBA) {
	if sizePx <= 0 {
		return
	}
	ip := &iconPath{ops: ops, scale: float32(sizePx) / 24}
	ip.p.Begin(ops)
	sw := float32(1.55)
	switch kind {
	case IconSidebar:
		ip.rrect(3, 4.5, 18, 15, 3)
		ip.stroke(sw, col)
		ip.move(9, 4.8)
		ip.line(9, 19.2)
		ip.stroke(sw, col)
		// Subtle sidebar indicator ticks inside left pane.
		ip.move(5.2, 8.5)
		ip.line(7.0, 8.5)
		ip.move(5.2, 11.5)
		ip.line(7.0, 11.5)
		ip.stroke(1.25, col)
	case IconBack:
		ip.move(19, 12)
		ip.line(5.8, 12)
		ip.move(11.2, 6.6)
		ip.line(5.8, 12)
		ip.line(11.2, 17.4)
		ip.stroke(sw, col)
	case IconForward:
		ip.move(5, 12)
		ip.line(18.2, 12)
		ip.move(12.8, 6.6)
		ip.line(18.2, 12)
		ip.line(12.8, 17.4)
		ip.stroke(sw, col)
	case IconReload:
		// Crisp ~295 degree arc with clean small arrowhead.
		ip.move(18.2, 8.2)
		ip.p.CubeTo(ip.pt(16.6, 5.7), ip.pt(14.5, 4.8), ip.pt(12, 4.8))
		ip.p.CubeTo(ip.pt(8.0, 4.8), ip.pt(4.8, 8.0), ip.pt(4.8, 12))
		ip.p.CubeTo(ip.pt(4.8, 16.0), ip.pt(8.0, 19.2), ip.pt(12, 19.2))
		ip.p.CubeTo(ip.pt(15.3, 19.2), ip.pt(18.0, 17.1), ip.pt(18.9, 14.1))
		ip.stroke(sw, col)
		ip.move(18.8, 4.4)
		ip.line(18.5, 8.6)
		ip.line(14.3, 8.3)
		ip.stroke(sw, col)
	case IconStop:
		ip.move(6.8, 6.8)
		ip.line(17.2, 17.2)
		ip.move(17.2, 6.8)
		ip.line(6.8, 17.2)
		ip.stroke(1.8, col)
	case IconClose:
		// Crisp bold × glyph (~1.8dp stroke at 13dp, generous span inside 24-unit grid).
		ip.move(4.2, 4.2)
		ip.line(19.8, 19.8)
		ip.move(19.8, 4.2)
		ip.line(4.2, 19.8)
		ip.stroke(3.35, col)
	case IconPlus:
		ip.move(12, 5.5)
		ip.line(12, 18.5)
		ip.move(5.5, 12)
		ip.line(18.5, 12)
		ip.stroke(sw, col)
	case IconPin:
		// Clean tilted 45-degree pushpin glyph.
		ip.move(13.8, 4.4)
		ip.line(19.6, 10.2)
		ip.move(15.2, 5.8)
		ip.line(11.4, 9.6)
		ip.move(18.2, 8.8)
		ip.line(14.4, 12.6)
		ip.move(8.2, 9.0)
		ip.line(15.0, 15.8)
		ip.move(11.4, 12.6)
		ip.line(4.8, 19.2)
		ip.stroke(1.85, col)
	case IconHomeTab:
		// Serene minimal Cobalt compass/orbital emblem.
		ip.circle(12, 12, 8.2)
		ip.stroke(1.4, col)
		// Subtle diamond compass needle inside ring.
		ip.move(12, 7.2)
		ip.line(14.0, 12.0)
		ip.line(12, 16.8)
		ip.line(10.0, 12.0)
		ip.p.Close()
		ip.stroke(1.25, col)
		ip.circle(12, 12, 1.4)
		ip.fill(col)
	case IconGlobe:
		ip.circle(12, 12, 8.2)
		ip.stroke(1.45, col)
		ip.move(4.2, 12)
		ip.line(19.8, 12)
		ip.move(12, 3.8)
		ip.quad(7.6, 12, 12, 20.2)
		ip.move(12, 3.8)
		ip.quad(16.4, 12, 12, 20.2)
		ip.stroke(1.2, col)
	case IconPoison:
		ip.move(12, 3.4)
		ip.line(19.2, 6.4)
		ip.quad(19.2, 14.6, 12, 20.6)
		ip.quad(4.8, 14.6, 4.8, 6.4)
		ip.p.Close()
		ip.stroke(1.85, col)
		ip.circle(12, 11.6, 2.2)
		ip.fill(col)
	case IconMods:
		ip.move(3.8, 5.5)
		ip.line(20.2, 5.5)
		ip.move(3.8, 12)
		ip.line(20.2, 12)
		ip.move(3.8, 18.5)
		ip.line(20.2, 18.5)
		ip.stroke(1.75, col)
		ip.circle(9.0, 5.5, 2.3)
		ip.fill(col)
		ip.circle(15.2, 12, 2.3)
		ip.fill(col)
		ip.circle(8.4, 18.5, 2.3)
		ip.fill(col)
	case IconSpeed:
		ip.move(13.5, 2.8)
		ip.line(5.8, 13.4)
		ip.line(11.4, 13.4)
		ip.line(10.5, 21.2)
		ip.line(18.2, 10.6)
		ip.line(12.6, 10.6)
		ip.p.Close()
		ip.fill(col)
	case IconSearch:
		ip.circle(10.5, 10.5, 6.2)
		ip.stroke(1.7, col)
		ip.move(15.1, 15.1)
		ip.line(19.8, 19.8)
		ip.stroke(1.85, col)
	}
	ip.p.End() // discard any trailing empty path
}

// DrawFavicon renders a decoded website favicon scaled crisply into a sizePx square
// clipped with subtle rounded corners.
func DrawFavicon(ops *op.Ops, imgOp paint.ImageOp, imgSize image.Point, sizePx, radiusPx int) {
	if sizePx <= 0 || imgSize.X <= 0 || imgSize.Y <= 0 {
		return
	}
	rect := image.Rect(0, 0, sizePx, sizePx)
	var stack clip.Stack
	if radiusPx > 0 {
		stack = clip.UniformRRect(rect, radiusPx).Push(ops)
	} else {
		stack = clip.Rect(rect).Push(ops)
	}
	defer stack.Pop()

	sx := float32(sizePx) / float32(imgSize.X)
	sy := float32(sizePx) / float32(imgSize.Y)
	scale := sx
	if sy < scale {
		scale = sy
	}
	dw := float32(imgSize.X) * scale
	dh := float32(imgSize.Y) * scale
	ox := (float32(sizePx) - dw) * 0.5
	oy := (float32(sizePx) - dh) * 0.5

	aff := f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(scale, scale)).Offset(f32.Pt(ox, oy))
	defer op.Affine(aff).Push(ops).Pop()
	imgOp.Filter = paint.FilterLinear
	imgOp.Add(ops)
	paint.PaintOp{}.Add(ops)
}

// LayoutIcon draws an icon with the given dp size, returning square dimensions.
func LayoutIcon(gtx layout.Context, kind IconKind, sizeDp int, col color.NRGBA) layout.Dimensions {
	px := gtx.Dp(unit.Dp(sizeDp))
	DrawIcon(gtx.Ops, kind, px, col)
	return layout.Dimensions{Size: image.Pt(px, px)}
}
