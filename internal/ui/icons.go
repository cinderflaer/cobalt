package ui

import (
	"bytes"
	"embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
)

//go:embed assets/icons/*.png
var iconAssetsFS embed.FS

// IconKind identifies a monochrome UI icon rendered from embedded 64x64 transparent
// PNG assets (tinted dynamically to the requested color) or vector fallback.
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

var iconAssetFiles = map[IconKind]string{
	IconSidebar: "assets/icons/sidebar.png",
	IconBack:    "assets/icons/back.png",
	IconForward: "assets/icons/forward.png",
	IconReload:  "assets/icons/reload.png",
	IconStop:    "assets/icons/close.png",
	IconClose:   "assets/icons/close.png",
	IconPlus:    "assets/icons/plus.png",
	IconPin:     "assets/icons/pin.png",
	IconPoison:  "assets/icons/poison.png",
	IconMods:    "assets/icons/mods.png",
	IconSpeed:   "assets/icons/speed.png",
	IconHomeTab: "assets/icons/home.png",
	IconSearch:  "assets/icons/search.png",
}

type iconCacheKey struct {
	file string
	col  color.NRGBA
}

type tintedIconEntry struct {
	op   paint.ImageOp
	size image.Point
}

const maxTintedIconCache = 256

var (
	iconMasksOnce sync.Once
	iconMasks     map[string]*image.NRGBA

	tintedIconMu    sync.Mutex
	tintedIconCache = make(map[iconCacheKey]tintedIconEntry, 64)
)

func loadIconMasks() map[string]*image.NRGBA {
	iconMasksOnce.Do(func() {
		iconMasks = make(map[string]*image.NRGBA, 12)
		for _, path := range iconAssetFiles {
			if _, exists := iconMasks[path]; exists {
				continue
			}
			data, err := iconAssetsFS.ReadFile(path)
			if err != nil {
				continue
			}
			decoded, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				continue
			}
			b := decoded.Bounds()
			nrgba, ok := decoded.(*image.NRGBA)
			if !ok || b.Min != (image.Point{}) {
				nrgba = image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
				draw.Draw(nrgba, nrgba.Bounds(), decoded, b.Min, draw.Src)
			}
			iconMasks[path] = nrgba
		}
	})
	return iconMasks
}

func getTintedIconOp(kind IconKind, col color.NRGBA) (paint.ImageOp, image.Point, bool) {
	path, ok := iconAssetFiles[kind]
	if !ok {
		return paint.ImageOp{}, image.Point{}, false
	}
	masks := loadIconMasks()
	mask, ok := masks[path]
	if !ok || mask == nil {
		return paint.ImageOp{}, image.Point{}, false
	}

	key := iconCacheKey{file: path, col: col}
	tintedIconMu.Lock()
	if entry, hit := tintedIconCache[key]; hit {
		tintedIconMu.Unlock()
		return entry.op, entry.size, true
	}
	tintedIconMu.Unlock()

	b := mask.Bounds()
	w, h := b.Dx(), b.Dy()
	tinted := image.NewNRGBA(image.Rect(0, 0, w, h))
	srcPix := mask.Pix
	dstPix := tinted.Pix
	cr, cg, cb := col.R, col.G, col.B
	ca := uint16(col.A)
	for y := 0; y < h; y++ {
		sOff := y * mask.Stride
		dOff := y * tinted.Stride
		for x := 0; x < w; x++ {
			maskA := uint16(srcPix[sOff+x*4+3])
			if maskA == 0 {
				continue
			}
			a := uint8((maskA*ca + 127) / 255)
			if a == 0 {
				continue
			}
			di := dOff + x*4
			dstPix[di] = cr
			dstPix[di+1] = cg
			dstPix[di+2] = cb
			dstPix[di+3] = a
		}
	}

	imgOp := paint.NewImageOp(tinted)
	imgOp.Filter = paint.FilterLinear
	sz := image.Pt(w, h)

	tintedIconMu.Lock()
	if len(tintedIconCache) >= maxTintedIconCache {
		clear(tintedIconCache)
	}
	tintedIconCache[key] = tintedIconEntry{op: imgOp, size: sz}
	tintedIconMu.Unlock()

	return imgOp, sz, true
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

func (ip *iconPath) stroke(width float32, col color.NRGBA) {
	spec := ip.p.End()
	paint.FillShape(ip.ops, col, clip.Stroke{Path: spec, Width: width * ip.scale}.Op())
	ip.p.Begin(ip.ops)
}

func drawVectorGlobe(ops *op.Ops, sizePx int, col color.NRGBA) {
	ip := &iconPath{ops: ops, scale: float32(sizePx) / 24}
	ip.p.Begin(ops)
	ip.circle(12, 12, 8.2)
	ip.stroke(1.45, col)
	ip.move(4.2, 12)
	ip.line(19.8, 12)
	ip.move(12, 3.8)
	ip.quad(7.6, 12, 12, 20.2)
	ip.move(12, 3.8)
	ip.quad(16.4, 12, 12, 20.2)
	ip.stroke(1.2, col)
	ip.p.End()
}

// DrawIcon paints icon kind in a sizePx square at the current origin.
// Built-in UI icons render from embedded 64x64 transparent PNG assets tinted to col;
// IconGlobe uses a crisp monochrome vector fallback for websites without favicons.
func DrawIcon(ops *op.Ops, kind IconKind, sizePx int, col color.NRGBA) {
	if sizePx <= 0 || col.A == 0 {
		return
	}
	if kind != IconGlobe {
		if imgOp, sz, ok := getTintedIconOp(kind, col); ok && sz.X > 0 && sz.Y > 0 {
			defer clip.Rect(image.Rect(0, 0, sizePx, sizePx)).Push(ops).Pop()
			sx := float32(sizePx) / float32(sz.X)
			sy := float32(sizePx) / float32(sz.Y)
			defer op.Affine(f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(sx, sy))).Push(ops).Pop()
			imgOp.Add(ops)
			paint.PaintOp{}.Add(ops)
			return
		}
	}
	drawVectorGlobe(ops, sizePx, col)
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
