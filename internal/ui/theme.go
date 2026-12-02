package ui

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/font/gofont"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/widget/material"
	"github.com/cinderflaer/cobalt/internal/types"
)

// Cobalt frosted-glass deep slate-navy color palette (Zen/Arc-inspired).
var (
	// Outer window & sidebar layered frosted slate backdrop.
	ColorWindowBg      = color.NRGBA{R: 0x13, G: 0x1A, B: 0x24, A: 0xFF} // #131A24
	ColorSidebarTop    = color.NRGBA{R: 0x18, G: 0x20, B: 0x2B, A: 0xFF} // #18202B
	ColorSidebarBottom = color.NRGBA{R: 0x1D, G: 0x26, B: 0x33, A: 0xFF} // #1D2633

	// Main viewport & frosted cards/surfaces.
	ColorViewportTop    = color.NRGBA{R: 0x16, G: 0x1E, B: 0x29, A: 0xFF} // #161E29
	ColorViewportBottom = color.NRGBA{R: 0x1B, G: 0x24, B: 0x32, A: 0xFF} // #1B2432
	ColorSurface        = color.NRGBA{R: 0x1E, G: 0x28, B: 0x36, A: 0xFF} // #1E2836
	ColorSurfaceDeep    = color.NRGBA{R: 0x14, G: 0x1C, B: 0x27, A: 0xFF} // #141C27
	ColorSurfaceGlass   = color.NRGBA{R: 0x1B, G: 0x24, B: 0x33, A: 0xF0} // frosted glass drawer
	ColorScrim          = color.NRGBA{R: 0x09, G: 0x0E, B: 0x15, A: 0x88} // subtle drawer backdrop

	// Dividers, borders, pills, hover states.
	ColorDivider    = color.NRGBA{R: 0x2D, G: 0x3A, B: 0x4D, A: 0xFF} // #2D3A4D (1px hairline)
	ColorBorderSoft = color.NRGBA{R: 0x26, G: 0x32, B: 0x44, A: 0xFF} // #263244
	ColorActivePill = color.NRGBA{R: 0x2E, G: 0x3B, B: 0x4E, A: 0xFF} // #2E3B4E
	ColorHoverTint  = color.NRGBA{R: 0x25, G: 0x30, B: 0x40, A: 0xFF} // #253040
	ColorTileBg     = color.NRGBA{R: 0x21, G: 0x2B, B: 0x3A, A: 0xFF} // #212B3A

	// Cobalt blue & cyan accents.
	ColorAccent       = color.NRGBA{R: 0x4A, G: 0x89, B: 0xF3, A: 0xFF} // #4A89F3
	ColorAccentBright = color.NRGBA{R: 0x60, G: 0xA5, B: 0xFA, A: 0xFF} // #60A5FA
	ColorAccentSoft   = color.NRGBA{R: 0x4A, G: 0x89, B: 0xF3, A: 0x28} // translucent accent tint
	ColorCyan         = color.NRGBA{R: 0x38, G: 0xBD, B: 0xF8, A: 0xFF} // #38BDF8
	ColorCyanSoft     = color.NRGBA{R: 0x38, G: 0xBD, B: 0xF8, A: 0x26}

	// Text hierarchy.
	ColorTextPrimary   = color.NRGBA{R: 0xF0, G: 0xF4, B: 0xF8, A: 0xFF} // #F0F4F8
	ColorTextSecondary = color.NRGBA{R: 0x94, G: 0xA3, B: 0xB8, A: 0xFF} // #94A3B8
	ColorTextMuted     = color.NRGBA{R: 0x64, G: 0x74, B: 0x8B, A: 0xFF} // #64748B

	// Semantic status accents.
	ColorSuccess     = color.NRGBA{R: 0x34, G: 0xD3, B: 0x99, A: 0xFF} // #34D399
	ColorSuccessSoft = color.NRGBA{R: 0x34, G: 0xD3, B: 0x99, A: 0x26}
	ColorWarning     = color.NRGBA{R: 0xFB, G: 0xBF, B: 0x24, A: 0xFF} // #FBBF24
	ColorWarningSoft = color.NRGBA{R: 0xFB, G: 0xBF, B: 0x24, A: 0x26}
	ColorDanger      = color.NRGBA{R: 0xF8, G: 0x71, B: 0x71, A: 0xFF} // #F87171
	ColorDangerSoft  = color.NRGBA{R: 0xF8, G: 0x71, B: 0x71, A: 0x26}

	// Default web page background if a DisplayList does not specify one.
	ColorDefaultPageBg = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
)

// Layout constants matching the approved Cobalt visual specification.
const (
	SidebarWidthDp    = 204
	ViewportInsetDp   = 8
	CornerRadiusDp    = 10
	PillRadiusDp      = 8
	TileWidthDp       = 54
	TileHeightDp      = 38
	DrawerWidthDp     = 348
	CollapsedRailDp   = 44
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

// FillRRect paints a solid rounded rectangle.
func FillRRect(ops *op.Ops, rect image.Rectangle, radiusPx int, col color.NRGBA) {
	if rect.Empty() || col.A == 0 {
		return
	}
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
