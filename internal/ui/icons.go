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
	IconPoison
	IconMods
	IconSpeed
	IconGitHub
	IconHN
	IconGoDocs
	IconMDN
	IconWiki
	IconLobsters
)

// TileIcon maps a quick-tile ID to its icon kind.
func TileIcon(id string) IconKind {
	switch id {
	case "github":
		return IconGitHub
	case "hn":
		return IconHN
	case "godocs":
		return IconGoDocs
	case "mdn":
		return IconMDN
	case "wiki":
		return IconWiki
	default:
		return IconLobsters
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

// circle approximates a circle with 4 cubic segments (unit coordinates).
func (ip *iconPath) circle(cx, cy, r float32) {
	const k = 0.5523
	ip.move(cx+r, cy)
	c := func(x1, y1, x2, y2, x, y float32) {
		ip.p.CubeTo(ip.pt(x1, y1), ip.pt(x2, y2), ip.pt(x, y))
	}
	c(cx+r, cy+k*r, cx+k*r, cy+r, cx, cy+r)
	c(cx-k*r, cy+r, cx-r, cy+k*r, cx-r, cy)
	c(cx-r, cy-k*r, cx-k*r, cy-r, cx, cy-r)
	c(cx+k*r, cy-r, cx+r, cy-k*r, cx+r, cy)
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
	ip := &iconPath{ops: ops, scale: float32(sizePx) / 24}
	ip.p.Begin(ops)
	sw := float32(1.8)
	switch kind {
	case IconSidebar:
		ip.rrect(3.5, 4.5, 17, 15, 3.5)
		ip.stroke(sw, col)
		ip.move(9.5, 5)
		ip.line(9.5, 19)
		ip.stroke(sw, col)
	case IconBack:
		ip.move(19, 12)
		ip.line(5.5, 12)
		ip.move(11.5, 6)
		ip.line(5.5, 12)
		ip.line(11.5, 18)
		ip.stroke(sw, col)
	case IconForward:
		ip.move(5, 12)
		ip.line(18.5, 12)
		ip.move(12.5, 6)
		ip.line(18.5, 12)
		ip.line(12.5, 18)
		ip.stroke(sw, col)
	case IconReload:
		// ~300 degree arc from top-right going around, plus arrow head.
		ip.move(18.5, 8)
		ip.p.CubeTo(ip.pt(16.8, 5.4), ip.pt(14.6, 4.5), ip.pt(12, 4.5))
		ip.p.CubeTo(ip.pt(7.9, 4.5), ip.pt(4.5, 7.9), ip.pt(4.5, 12))
		ip.p.CubeTo(ip.pt(4.5, 16.1), ip.pt(7.9, 19.5), ip.pt(12, 19.5))
		ip.p.CubeTo(ip.pt(15.4, 19.5), ip.pt(18.2, 17.3), ip.pt(19.1, 14.2))
		ip.stroke(sw, col)
		ip.move(19.5, 3.5)
		ip.line(19, 8.5)
		ip.line(14, 8)
		ip.stroke(sw, col)
	case IconStop, IconClose:
		ip.move(6.5, 6.5)
		ip.line(17.5, 17.5)
		ip.move(17.5, 6.5)
		ip.line(6.5, 17.5)
		ip.stroke(sw, col)
	case IconPlus:
		ip.move(12, 5)
		ip.line(12, 19)
		ip.move(5, 12)
		ip.line(19, 12)
		ip.stroke(sw, col)
	case IconPoison:
		// shield with a drop-like center
		ip.move(12, 3.5)
		ip.line(19.5, 6.5)
		ip.quad(19.5, 14.5, 12, 20.5)
		ip.quad(4.5, 14.5, 4.5, 6.5)
		ip.p.Close()
		ip.stroke(sw, col)
		ip.circle(12, 11.5, 2.2)
		ip.fill(col)
	case IconMods:
		ip.move(4, 7)
		ip.line(20, 7)
		ip.move(4, 12)
		ip.line(20, 12)
		ip.move(4, 17)
		ip.line(20, 17)
		ip.stroke(1.6, col)
		ip.circle(9, 7, 2.2)
		ip.fill(col)
		ip.circle(15, 12, 2.2)
		ip.fill(col)
		ip.circle(8, 17, 2.2)
		ip.fill(col)
	case IconSpeed:
		ip.move(13.5, 2.5)
		ip.line(5.5, 13.5)
		ip.line(11.5, 13.5)
		ip.line(10.5, 21.5)
		ip.line(18.5, 10.5)
		ip.line(12.5, 10.5)
		ip.p.Close()
		ip.fill(col)
	case IconGitHub:
		// octocat-ish: rounded head with two ears and a tail curl
		ip.move(5, 10)
		ip.line(4.5, 4.5)
		ip.line(9, 6.5)
		ip.quad(12, 6, 15, 6.5)
		ip.line(19.5, 4.5)
		ip.line(19, 10)
		ip.quad(21, 17, 12, 19.5)
		ip.quad(3, 17, 5, 10)
		ip.p.Close()
		ip.fill(col)
		ip.circle(9.3, 12.2, 1.2)
		ip.fill(ColorWindowBg)
		ip.circle(14.7, 12.2, 1.2)
		ip.fill(ColorWindowBg)
	case IconHN:
		ip.rrect(3.5, 3.5, 17, 17, 3)
		ip.fill(col)
		ip.move(8, 7.5)
		ip.line(12, 13)
		ip.line(16, 7.5)
		ip.move(12, 13)
		ip.line(12, 18)
		ip.stroke(2, ColorWindowBg)
	case IconGoDocs:
		ip.move(8.5, 7)
		ip.line(3.5, 12)
		ip.line(8.5, 17)
		ip.move(15.5, 7)
		ip.line(20.5, 12)
		ip.line(15.5, 17)
		ip.move(13.5, 5)
		ip.line(10.5, 19)
		ip.stroke(2, col)
	case IconMDN:
		ip.move(3.5, 18)
		ip.line(3.5, 6)
		ip.line(8, 12.5)
		ip.line(12.5, 6)
		ip.line(12.5, 18)
		ip.move(20.5, 6)
		ip.line(20.5, 18)
		ip.move(20.5, 18)
		ip.line(16.5, 14)
		ip.move(20.5, 18)
		ip.line(20.5, 18)
		ip.stroke(2, col)
	case IconWiki:
		ip.circle(12, 12, 8.5)
		ip.stroke(1.7, col)
		ip.move(3.5, 12)
		ip.line(20.5, 12)
		ip.move(12, 3.5)
		ip.quad(7, 12, 12, 20.5)
		ip.move(12, 3.5)
		ip.quad(17, 12, 12, 20.5)
		ip.stroke(1.4, col)
	case IconLobsters:
		// stylised "L" claw mark inside a rounded square
		ip.rrect(3.5, 3.5, 17, 17, 4)
		ip.stroke(1.7, col)
		ip.move(9, 7)
		ip.line(9, 16)
		ip.line(16, 16)
		ip.stroke(2.2, col)
	}
	ip.p.End() // discard any trailing empty path
}

// LayoutIcon draws an icon with the given dp size, returning square dimensions.
func LayoutIcon(gtx layout.Context, kind IconKind, sizeDp int, col color.NRGBA) layout.Dimensions {
	px := gtx.Dp(unit.Dp(sizeDp))
	DrawIcon(gtx.Ops, kind, px, col)
	return layout.Dimensions{Size: image.Pt(px, px)}
}
