package ui

import (
	"image"
	"image/color"
	"strings"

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
	IconHomeTab
	IconGlobe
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

// TabIcon selects a clean monochrome icon for a tab based on its route or host.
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
	}
	u := strings.ToLower(tab.Page.URL)
	switch {
	case strings.Contains(u, "github.com"):
		return IconGitHub
	case strings.Contains(u, "ycombinator.com"):
		return IconHN
	case strings.Contains(u, "pkg.go.dev") || strings.Contains(u, "go.dev"):
		return IconGoDocs
	case strings.Contains(u, "mozilla.org"):
		return IconMDN
	case strings.Contains(u, "wikipedia.org"):
		return IconWiki
	case strings.Contains(u, "lobste.rs"):
		return IconLobsters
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
	case IconStop, IconClose:
		ip.move(6.8, 6.8)
		ip.line(17.2, 17.2)
		ip.move(17.2, 6.8)
		ip.line(6.8, 17.2)
		ip.stroke(sw, col)
	case IconPlus:
		ip.move(12, 5.5)
		ip.line(12, 18.5)
		ip.move(5.5, 12)
		ip.line(18.5, 12)
		ip.stroke(sw, col)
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
		ip.move(12, 3.5)
		ip.line(19.2, 6.5)
		ip.quad(19.2, 14.5, 12, 20.5)
		ip.quad(4.8, 14.5, 4.8, 6.5)
		ip.p.Close()
		ip.stroke(sw, col)
		ip.circle(12, 11.6, 2.0)
		ip.fill(col)
	case IconMods:
		ip.move(4, 7)
		ip.line(20, 7)
		ip.move(4, 12)
		ip.line(20, 12)
		ip.move(4, 17)
		ip.line(20, 17)
		ip.stroke(1.45, col)
		ip.circle(9, 7, 2.0)
		ip.fill(col)
		ip.circle(15, 12, 2.0)
		ip.fill(col)
		ip.circle(8, 17, 2.0)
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
	case IconGitHub:
		// Clean recognizable Octocat head & shoulders silhouette (no hard-coded bg cutout).
		ip.move(12, 3.4)
		ip.p.CubeTo(ip.pt(7.2, 3.4), ip.pt(3.4, 7.2), ip.pt(3.4, 12.1))
		ip.p.CubeTo(ip.pt(3.4, 15.9), ip.pt(5.9, 19.2), ip.pt(9.3, 20.3))
		ip.line(9.3, 18.0)
		ip.p.CubeTo(ip.pt(7.0, 18.5), ip.pt(6.5, 17.0), ip.pt(6.5, 17.0))
		ip.p.CubeTo(ip.pt(6.1, 16.0), ip.pt(5.5, 15.7), ip.pt(5.5, 15.7))
		ip.p.CubeTo(ip.pt(4.8, 15.2), ip.pt(5.6, 15.2), ip.pt(5.6, 15.2))
		ip.p.CubeTo(ip.pt(6.4, 15.3), ip.pt(6.9, 16.1), ip.pt(6.9, 16.1))
		ip.p.CubeTo(ip.pt(7.6, 17.3), ip.pt(8.8, 17.0), ip.pt(9.3, 16.7))
		ip.p.CubeTo(ip.pt(9.4, 16.1), ip.pt(9.7, 15.7), ip.pt(10.0, 15.5))
		ip.p.CubeTo(ip.pt(8.0, 15.3), ip.pt(6.0, 14.5), ip.pt(6.0, 11.2))
		ip.p.CubeTo(ip.pt(6.0, 10.2), ip.pt(6.4, 9.4), ip.pt(7.0, 8.8))
		ip.p.CubeTo(ip.pt(6.9, 8.5), ip.pt(6.6, 7.5), ip.pt(7.1, 6.2))
		ip.p.CubeTo(ip.pt(7.1, 6.2), ip.pt(7.9, 5.9), ip.pt(9.7, 7.1))
		ip.p.CubeTo(ip.pt(10.4, 6.9), ip.pt(11.2, 6.8), ip.pt(12.0, 6.8))
		ip.p.CubeTo(ip.pt(12.8, 6.8), ip.pt(13.6, 6.9), ip.pt(14.3, 7.1))
		ip.p.CubeTo(ip.pt(16.1, 5.9), ip.pt(16.9, 6.2), ip.pt(16.9, 6.2))
		ip.p.CubeTo(ip.pt(17.4, 7.5), ip.pt(17.1, 8.5), ip.pt(17.0, 8.8))
		ip.p.CubeTo(ip.pt(17.6, 9.4), ip.pt(18.0, 10.2), ip.pt(18.0, 11.2))
		ip.p.CubeTo(ip.pt(18.0, 14.5), ip.pt(16.0, 15.3), ip.pt(14.0, 15.5))
		ip.p.CubeTo(ip.pt(14.4, 15.8), ip.pt(14.7, 16.4), ip.pt(14.7, 17.3))
		ip.line(14.7, 20.3)
		ip.p.CubeTo(ip.pt(18.1, 19.2), ip.pt(20.6, 15.9), ip.pt(20.6, 12.1))
		ip.p.CubeTo(ip.pt(20.6, 7.2), ip.pt(16.8, 3.4), ip.pt(12, 3.4))
		ip.p.Close()
		ip.fill(col)
	case IconHN:
		// Crisp outlined rounded square with Y inside (clean monochrome/frosted look).
		ip.rrect(4, 4, 16, 16, 3.0)
		ip.stroke(1.5, col)
		ip.move(8.5, 7.8)
		ip.line(12, 12.5)
		ip.line(15.5, 7.8)
		ip.move(12, 12.5)
		ip.line(12, 16.8)
		ip.stroke(1.75, col)
	case IconGoDocs:
		// Stylized "GO" monogram with clean speed dashes on the left (Go brand style).
		ip.move(1.6, 10.2)
		ip.line(4.8, 10.2)
		ip.move(2.4, 13.4)
		ip.line(4.8, 13.4)
		ip.stroke(1.35, WithAlpha(col, 0xB8))
		// "G"
		ip.move(12.8, 9.4)
		ip.p.CubeTo(ip.pt(12.0, 7.9), ip.pt(9.6, 7.6), ip.pt(8.0, 8.8))
		ip.p.CubeTo(ip.pt(6.4, 10.1), ip.pt(6.4, 13.9), ip.pt(8.0, 15.2))
		ip.p.CubeTo(ip.pt(9.6, 16.4), ip.pt(12.4, 16.0), ip.pt(13.0, 14.0))
		ip.line(13.0, 12.3)
		ip.line(10.3, 12.3)
		ip.stroke(1.75, col)
		// "O"
		ip.oval(18.6, 12.0, 3.1, 3.8)
		ip.stroke(1.75, col)
	case IconMDN:
		// Clean stylized MDN geometric "M" + slash web-docs mark.
		ip.move(3.5, 16.8)
		ip.line(3.5, 7.2)
		ip.line(8.2, 13.0)
		ip.line(12.9, 7.2)
		ip.line(12.9, 16.8)
		ip.stroke(1.85, col)
		ip.move(16.2, 17.2)
		ip.line(19.8, 6.8)
		ip.stroke(1.85, col)
	case IconWiki:
		// Crisp minimal Wikipedia globe emblem.
		ip.circle(12, 12, 8.2)
		ip.stroke(1.45, col)
		ip.move(4.0, 12)
		ip.line(20.0, 12)
		ip.move(5.6, 8.2)
		ip.quad(12, 9.5, 18.4, 8.2)
		ip.move(5.6, 15.8)
		ip.quad(12, 14.5, 18.4, 15.8)
		ip.move(12, 3.8)
		ip.quad(7.6, 12, 12, 20.2)
		ip.move(12, 3.8)
		ip.quad(16.4, 12, 12, 20.2)
		ip.stroke(1.15, col)
	case IconLobsters:
		// Clean minimalist geometric lobster/crab silhouette (echoing reference bottom-right tile).
		ip.oval(12, 13.2, 3.6, 4.2)
		ip.fill(col)
		// Tail fan.
		ip.move(9.8, 17.0)
		ip.line(12, 20.4)
		ip.line(14.2, 17.0)
		ip.p.Close()
		ip.fill(col)
		// Left & right raised pincer claws.
		ip.move(9.0, 11.2)
		ip.quad(5.4, 9.6, 6.0, 6.0)
		ip.quad(7.4, 7.8, 8.4, 5.2)
		ip.move(15.0, 11.2)
		ip.quad(18.6, 9.6, 18.0, 6.0)
		ip.quad(16.6, 7.8, 15.6, 5.2)
		ip.stroke(1.7, col)
		// Subtle legs.
		ip.move(8.4, 13.2)
		ip.line(5.2, 13.8)
		ip.move(8.8, 15.2)
		ip.line(5.8, 16.6)
		ip.move(15.6, 13.2)
		ip.line(18.8, 13.8)
		ip.move(15.2, 15.2)
		ip.line(18.2, 16.6)
		ip.stroke(1.3, col)
	}
	ip.p.End() // discard any trailing empty path
}

// LayoutIcon draws an icon with the given dp size, returning square dimensions.
func LayoutIcon(gtx layout.Context, kind IconKind, sizeDp int, col color.NRGBA) layout.Dimensions {
	px := gtx.Dp(unit.Dp(sizeDp))
	DrawIcon(gtx.Ops, kind, px, col)
	return layout.Dimensions{Size: image.Pt(px, px)}
}
