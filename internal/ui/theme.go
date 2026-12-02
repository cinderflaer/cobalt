package ui

import (
	"image"
	"image/color"
	"math"
	"sync"

	"gioui.org/f32"
	"gioui.org/font/gofont"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/widget/material"
	"github.com/cinderflaer/cobalt/internal/types"
)

// Cobalt frosted-glass deep slate-blue color palette (Zen/Arc-inspired).
var (
	// Outer window & sidebar layered frosted slate backdrop.
	ColorWindowBg      = color.NRGBA{R: 0x22, G: 0x2C, B: 0x39, A: 0xFF} // #222C39
	ColorSidebarTop    = color.NRGBA{R: 0x2B, G: 0x38, B: 0x48, A: 0xFF} // #2B3848
	ColorSidebarBottom = color.NRGBA{R: 0x1E, G: 0x27, B: 0x33, A: 0xFF} // #1E2733

	// Main viewport & frosted cards/surfaces.
	ColorViewportTop    = color.NRGBA{R: 0x28, G: 0x38, B: 0x4A, A: 0xFF} // #28384A
	ColorViewportBottom = color.NRGBA{R: 0x1D, G: 0x27, B: 0x34, A: 0xFF} // #1D2734
	ColorViewportBorder = color.NRGBA{R: 0x56, G: 0x67, B: 0x7D, A: 0xFF} // #56677D (crisp frosted 1px frame)
	ColorSurface        = color.NRGBA{R: 0x28, G: 0x34, B: 0x44, A: 0xE8} // frosted card surface
	ColorSurfaceDeep    = color.NRGBA{R: 0x1E, G: 0x28, B: 0x36, A: 0xFF} // #1E2836
	ColorSurfaceGlass   = color.NRGBA{R: 0x23, G: 0x2F, B: 0x3E, A: 0xF4} // frosted glass drawer
	ColorScrim          = color.NRGBA{R: 0x0C, G: 0x12, B: 0x1B, A: 0x82} // subtle drawer backdrop

	// Omnibox, dividers, borders, pills, hover states.
	ColorOmniboxBg     = color.NRGBA{R: 0x36, G: 0x44, B: 0x56, A: 0xFF} // #364456 frosted input fill
	ColorOmniboxBorder = color.NRGBA{R: 0x62, G: 0x76, B: 0x8E, A: 0xFF} // #62768E crisp frosted outline
	ColorDivider       = color.NRGBA{R: 0x48, G: 0x58, B: 0x6C, A: 0xFF} // #48586C (1px hairline)
	ColorBorderSoft    = color.NRGBA{R: 0x4A, G: 0x5B, B: 0x70, A: 0xB8} // translucent glass card rim
	ColorActivePill    = color.NRGBA{R: 0x3D, G: 0x4C, B: 0x5F, A: 0xFF} // #3D4C5F frosted active tab pill
	ColorHoverTint     = color.NRGBA{R: 0x44, G: 0x55, B: 0x6A, A: 0xE6} // #44556A brighter frosted hover highlight
	ColorHoverBright   = color.NRGBA{R: 0x4F, G: 0x63, B: 0x7B, A: 0xF0} // #4F637B crisp bright frosted pill hover
	ColorTileBg        = color.NRGBA{R: 0x36, G: 0x44, B: 0x55, A: 0xEE} // uniform frosted quick-tile fill

	// Cobalt blue & cyan accents.
	ColorAccent       = color.NRGBA{R: 0x4A, G: 0x89, B: 0xF3, A: 0xFF} // #4A89F3
	ColorAccentBright = color.NRGBA{R: 0x6E, G: 0xAC, B: 0xFA, A: 0xFF} // #6EACFA
	ColorAccentSoft   = color.NRGBA{R: 0x4A, G: 0x89, B: 0xF3, A: 0x30} // translucent accent tint
	ColorCyan         = color.NRGBA{R: 0x38, G: 0xBD, B: 0xF8, A: 0xFF} // #38BDF8
	ColorCyanSoft     = color.NRGBA{R: 0x38, G: 0xBD, B: 0xF8, A: 0x28}

	// Text hierarchy.
	ColorIconBright    = color.NRGBA{R: 0xF0, G: 0xF6, B: 0xFC, A: 0xFF} // #F0F6FC crisp bright hover icon
	ColorTextPrimary   = color.NRGBA{R: 0xEC, G: 0xF2, B: 0xF8, A: 0xFF} // #ECF2F8
	ColorWordmark      = color.NRGBA{R: 0xDE, G: 0xE8, B: 0xF4, A: 0xFF} // #DEE8F4 serene cool white
	ColorTextSecondary = color.NRGBA{R: 0xB4, G: 0xC3, B: 0xD6, A: 0xFF} // #B4C3D6
	ColorTextMuted     = color.NRGBA{R: 0x76, G: 0x88, B: 0x9F, A: 0xFF} // #76889F

	// Semantic status accents.
	ColorSuccess     = color.NRGBA{R: 0x34, G: 0xD3, B: 0x99, A: 0xFF} // #34D399
	ColorSuccessSoft = color.NRGBA{R: 0x34, G: 0xD3, B: 0x99, A: 0x28}
	ColorWarning     = color.NRGBA{R: 0xFB, G: 0xBF, B: 0x24, A: 0xFF} // #FBBF24
	ColorWarningSoft = color.NRGBA{R: 0xFB, G: 0xBF, B: 0x24, A: 0x28}
	ColorDanger      = color.NRGBA{R: 0xF8, G: 0x71, B: 0x71, A: 0xFF} // #F87171
	ColorDangerSoft  = color.NRGBA{R: 0xF8, G: 0x71, B: 0x71, A: 0x28}

	// Default web page background if a DisplayList does not specify one.
	ColorDefaultPageBg = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
)

// Layout constants matching the approved Cobalt visual specification.
const (
	SidebarWidthDp  = 216
	ViewportInsetDp = 9
	CornerRadiusDp  = 10
	PillRadiusDp    = 8
	TileWidthDp     = 58
	TileHeightDp    = 36
	DrawerWidthDp   = 348
	CollapsedRailDp = 44
)

// UITheme holds the Gio material theme and text shaper configured with Go fonts.
type UITheme struct {
	Material *material.Theme
	Shaper   *text.Shaper
}

// NewUITheme constructs a UITheme with bundled Go fonts and Cobalt's dark slate palette.
func NewUITheme() *UITheme {
	shaper := text.NewShaper(text.WithCollection(gofont.Collection()))
	mt := material.NewTheme()
	mt.Shaper = shaper
	mt.Palette = material.Palette{
		Bg:         ColorWindowBg,
		Fg:         ColorTextPrimary,
		ContrastBg: ColorAccent,
		ContrastFg: ColorTextPrimary,
	}
	return &UITheme{
		Material: mt,
		Shaper:   shaper,
	}
}

// ToNRGBA converts an internal types.Color to Go's standard color.NRGBA.
func ToNRGBA(c types.Color) color.NRGBA {
	return color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A}
}

// FillRect paints a solid axis-aligned rectangle.
func FillRect(ops *op.Ops, rect image.Rectangle, col color.NRGBA) {
	if rect.Empty() || col.A == 0 {
		return
	}
	defer clip.Rect(rect).Push(ops).Pop()
	paint.ColorOp{Color: col}.Add(ops)
	paint.PaintOp{}.Add(ops)
}

func clampRadius(rect image.Rectangle, radiusPx int) int {
	if radiusPx <= 0 {
		return 0
	}
	maxR := rect.Dx() / 2
	if hy := rect.Dy() / 2; hy < maxR {
		maxR = hy
	}
	if radiusPx > maxR {
		return maxR
	}
	return radiusPx
}

// FillRRect paints a solid rounded rectangle.
func FillRRect(ops *op.Ops, rect image.Rectangle, radiusPx int, col color.NRGBA) {
	if rect.Empty() || col.A == 0 {
		return
	}
	radiusPx = clampRadius(rect, radiusPx)
	if radiusPx <= 0 {
		FillRect(ops, rect, col)
		return
	}
	defer clip.UniformRRect(rect, radiusPx).Push(ops).Pop()
	paint.ColorOp{Color: col}.Add(ops)
	paint.PaintOp{}.Add(ops)
}

// StrokeRRect paints a rounded rectangle outline of widthPx pixels.
func StrokeRRect(ops *op.Ops, rect image.Rectangle, radiusPx int, widthPx float32, col color.NRGBA) {
	if rect.Empty() || widthPx <= 0 || col.A == 0 {
		return
	}
	radiusPx = clampRadius(rect, radiusPx)
	rr := clip.UniformRRect(rect, radiusPx)
	paint.FillShape(ops, col, clip.Stroke{
		Path:  rr.Path(ops),
		Width: widthPx,
	}.Op())
}

// FillGradientRRect paints a vertical linear gradient inside a rounded rectangle.
func FillGradientRRect(ops *op.Ops, rect image.Rectangle, radiusPx int, topCol, bottomCol color.NRGBA) {
	if rect.Empty() {
		return
	}
	radiusPx = clampRadius(rect, radiusPx)
	var stack clip.Stack
	if radiusPx > 0 {
		stack = clip.UniformRRect(rect, radiusPx).Push(ops)
	} else {
		stack = clip.Rect(rect).Push(ops)
	}
	defer stack.Pop()
	paint.LinearGradientOp{
		Stop1:  f32.Pt(float32(rect.Min.X), float32(rect.Min.Y)),
		Color1: topCol,
		Stop2:  f32.Pt(float32(rect.Min.X), float32(rect.Max.Y)),
		Color2: bottomCol,
	}.Add(ops)
	paint.PaintOp{}.Add(ops)
}

// DrawHairlineH draws a 1px horizontal divider of the given width.
func DrawHairlineH(ops *op.Ops, width int, col color.NRGBA) {
	if width <= 0 {
		return
	}
	FillRect(ops, image.Rect(0, 0, width, 1), col)
}

// DrawHairlineV draws a 1px vertical divider of the given height.
func DrawHairlineV(ops *op.Ops, height int, col color.NRGBA) {
	if height <= 0 {
		return
	}
	FillRect(ops, image.Rect(0, 0, 1, height), col)
}

// WithAlpha returns col with its alpha channel replaced by a.
func WithAlpha(col color.NRGBA, a uint8) color.NRGBA {
	col.A = a
	return col
}

// Cached frosted-glass ambient atmosphere textures (generated once and GPU-filtered cleanly).
var (
	atmosphereOnce sync.Once
	homeAtmoOp     paint.ImageOp
	pageAtmoOp     paint.ImageOp
	atmoSize       = image.Pt(256, 160)
)

type ambientLobe struct {
	cx, cy, rx, ry float64
	r, g, b        float64
	weight         float64
}

func buildAtmosphereImage(w, h int, subtle bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))

	// Soft heavily-diffused frosted-glass lobes matching Cobalt's serene translucent slate-blue aesthetic.
	lobes := []ambientLobe{
		// Airy upper-right slate-cerulean sky bloom.
		{cx: 0.78, cy: 0.14, rx: 0.44, ry: 0.34, r: 72, g: 100, b: 128, weight: 0.62},
		// Upper-left gentle frosted sky-cloud luminance.
		{cx: 0.14, cy: 0.10, rx: 0.36, ry: 0.28, r: 62, g: 84, b: 108, weight: 0.46},
		// Upper-left/mid subtle muted warm sunlit reflection beneath frost.
		{cx: 0.16, cy: 0.33, rx: 0.25, ry: 0.25, r: 100, g: 82, b: 70, weight: 0.40},
		// Central-left deep serene cobalt-navy basin behind the wordmark.
		{cx: 0.42, cy: 0.54, rx: 0.36, ry: 0.38, r: 28, g: 62, b: 100, weight: 0.68},
		// Mid-right cool slate reflection.
		{cx: 0.76, cy: 0.45, rx: 0.32, ry: 0.30, r: 58, g: 82, b: 108, weight: 0.46},
		// Lower-left muted warm alpine-amber glow through frost.
		{cx: 0.24, cy: 0.87, rx: 0.24, ry: 0.21, r: 106, g: 70, b: 50, weight: 0.48},
		// Lower-right soft warm ochre-umber atmospheric glow.
		{cx: 0.76, cy: 0.84, rx: 0.31, ry: 0.26, r: 108, g: 78, b: 56, weight: 0.56},
		// Deep dark charcoal-slate anchor along far bottom-left & bottom-center edges.
		{cx: 0.04, cy: 0.90, rx: 0.22, ry: 0.28, r: 22, g: 31, b: 42, weight: 0.54},
		{cx: 0.50, cy: 0.96, rx: 0.28, ry: 0.18, r: 24, g: 34, b: 46, weight: 0.48},
	}

	lobeScale := 1.0
	if subtle {
		lobeScale = 0.42
	}

	for y := 0; y < h; y++ {
		ny := float64(y) / float64(h-1)
		// Base frosted vertical slate-blue gradient.
		baseR := 45.0*(1-ny) + 27.0*ny
		baseG := 64.0*(1-ny) + 37.0*ny
		baseB := 85.0*(1-ny) + 50.0*ny
		if subtle {
			baseR = 37.0*(1-ny) + 25.0*ny
			baseG = 51.0*(1-ny) + 34.0*ny
			baseB = 67.0*(1-ny) + 46.0*ny
		}

		for x := 0; x < w; x++ {
			nx := float64(x) / float64(w-1)
			r, g, b := baseR, baseG, baseB

			for _, lb := range lobes {
				dx := (nx - lb.cx) / lb.rx
				dy := (ny - lb.cy) / lb.ry
				d2 := dx*dx + dy*dy
				if d2 > 6.5 {
					continue
				}
				a := lb.weight * lobeScale * math.Exp(-1.35*d2)
				r = r*(1-a) + lb.r*a
				g = g*(1-a) + lb.g*a
				b = b*(1-a) + lb.b*a
			}

			// Whisper-fine frosted-glass dither to prevent 8-bit gradient banding.
			hval := uint32(x*374761393+y*668265263) ^ uint32(x*y*1274126177)
			hval = (hval ^ (hval >> 13)) * 1274126177
			dither := (float64(hval&255)/255.0 - 0.5) * 2.2

			img.SetRGBA(x, y, color.RGBA{
				R: clampU8(r + dither),
				G: clampU8(g + dither),
				B: clampU8(b + dither),
				A: 255,
			})
		}
	}
	return img
}

func clampU8(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func ensureAtmosphereOps() {
	atmosphereOnce.Do(func() {
		homeAtmoOp = paint.NewImageOp(buildAtmosphereImage(atmoSize.X, atmoSize.Y, false))
		pageAtmoOp = paint.NewImageOp(buildAtmosphereImage(atmoSize.X, atmoSize.Y, true))
	})
}

// PaintFrostedAtmosphere renders Cobalt's serene frosted-glass ambient atmosphere inside rect.
// When subtle is true, a quieter atmospheric wash is used for internal dashboards (mods/poison/about).
func PaintFrostedAtmosphere(ops *op.Ops, rect image.Rectangle, subtle bool) {
	if rect.Empty() {
		return
	}
	ensureAtmosphereOps()
	imgOp := homeAtmoOp
	if subtle {
		imgOp = pageAtmoOp
	}
	defer clip.Rect(rect).Push(ops).Pop()
	sx := float32(rect.Dx()) / float32(atmoSize.X)
	sy := float32(rect.Dy()) / float32(atmoSize.Y)
	aff := f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(sx, sy)).
		Offset(f32.Pt(float32(rect.Min.X), float32(rect.Min.Y)))
	defer op.Affine(aff).Push(ops).Pop()
	imgOp.Add(ops)
	paint.PaintOp{}.Add(ops)
}
