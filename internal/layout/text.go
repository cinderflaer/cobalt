package layout

import (
	"math"
	"sync"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Exact glyph-advance tables parsed once from the bundled gofont TTFs that Gio
// renders (Regular, Bold, Italic, BoldItalic, Mono).
//
// Each variant precomputes an O(1) [256]float32 table of normalized advances
// (advance / unitsPerEm) covering ASCII and Latin-1, plus a lock-free sync.Map
// cache for non-Latin-1 runes (en/em dashes, bullets, punctuation, etc.).

const (
	fontRegular = iota
	fontBold
	fontItalic
	fontBoldItalic
	fontMono
	fontVariantCount
)

type fontMetrics struct {
	adv   [256]float32 // normalized advance (advance / unitsPerEm) for r < 256
	font  *sfnt.Font
	upem  float32
	mono  bool
	extra sync.Map // map[rune]float32 for r >= 256
}

var (
	metricsOnce sync.Once
	metricsTbl  [fontVariantCount]fontMetrics
)

func initFontMetrics() {
	sources := [fontVariantCount]struct {
		ttf  []byte
		mono bool
	}{
		fontRegular:    {goregular.TTF, false},
		fontBold:       {gobold.TTF, false},
		fontItalic:     {goitalic.TTF, false},
		fontBoldItalic: {gobolditalic.TTF, false},
		fontMono:       {gomono.TTF, true},
	}
	for idx, src := range sources {
		m := &metricsTbl[idx]
		m.mono = src.mono
		f, err := sfnt.Parse(src.ttf)
		if err != nil {
			// Fallback should never happen with bundled gofont TTFs.
			for r := 32; r < 256; r++ {
				if src.mono {
					m.adv[r] = 0.6
				} else {
					m.adv[r] = 0.556
				}
			}
			m.adv[' '] = 0.278
			if src.mono {
				m.adv[' '] = 0.6
			}
			m.adv['\t'] = 4 * m.adv[' ']
			continue
		}
		m.font = f
		upemInt := f.UnitsPerEm()
		m.upem = float32(upemInt)
		ppem := fixed.Int26_6(upemInt)
		var buf sfnt.Buffer
		for r := rune(32); r < 256; r++ {
			if r >= 127 && r < 160 {
				continue
			}
			gi, err := f.GlyphIndex(&buf, r)
			if err != nil || gi == 0 {
				if src.mono {
					m.adv[r] = 0.6
				} else {
					m.adv[r] = 0.556
				}
				continue
			}
			adv, err := f.GlyphAdvance(&buf, gi, ppem, 0)
			if err != nil {
				if src.mono {
					m.adv[r] = 0.6
				} else {
					m.adv[r] = 0.556
				}
				continue
			}
			m.adv[r] = float32(adv) / m.upem
		}
		if m.adv[' '] == 0 {
			m.adv[' '] = 0.278
			if src.mono {
				m.adv[' '] = 0.6
			}
		}
		m.adv['\t'] = 4 * m.adv[' ']
	}
}

func metricsFor(bold, italic, mono bool) *fontMetrics {
	metricsOnce.Do(initFontMetrics)
	switch {
	case mono:
		return &metricsTbl[fontMono]
	case bold && italic:
		return &metricsTbl[fontBoldItalic]
	case bold:
		return &metricsTbl[fontBold]
	case italic:
		return &metricsTbl[fontItalic]
	default:
		return &metricsTbl[fontRegular]
	}
}

func isZeroWidth(r rune) bool {
	switch r {
	case 0x00AD, 0x200B, 0x200C, 0x200D, 0x2060, 0xFEFF:
		return true
	}
	return false
}

func isZeroWidthOnly(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if !isZeroWidth(r) {
			return false
		}
	}
	return true
}

func (m *fontMetrics) runeAdvance(r rune) float32 {
	if isZeroWidth(r) {
		return 0
	}
	if r < 256 {
		if r < 0 {
			return 0
		}
		return m.adv[r]
	}
	if v, ok := m.extra.Load(r); ok {
		return v.(float32)
	}
	var norm float32
	found := false
	if m.font != nil {
		var buf sfnt.Buffer
		if gi, err := m.font.GlyphIndex(&buf, r); err == nil && gi != 0 {
			if adv, err := m.font.GlyphAdvance(&buf, gi, fixed.Int26_6(m.font.UnitsPerEm()), 0); err == nil {
				norm = float32(adv) / m.upem
				found = true
			}
		}
	}
	if !found {
		switch {
		case r >= 0x2E80 && r < 0xA000, r >= 0xAC00 && r < 0xD7B0,
			r >= 0xF900 && r < 0xFB00, r >= 0xFF00 && r < 0xFFF0,
			r >= 0x1F300 && r < 0x1FB00:
			if m.mono {
				norm = 1.2
			} else {
				norm = 1.0
			}
		default:
			norm = 0.6
		}
	}
	m.extra.Store(r, norm)
	return norm
}

// renderFontSize snaps font sizes >= 1 to the nearest integer dp so layout
// measurement matches Gio's text.Shaper integer-pixel font sizing identically
// across 1x, 1.5x, and 2x DPI displays (preventing fractional-size drift like
// 14.4px vs 14px or 18.86px vs 19px).
func renderFontSize(fs float32) float32 {
	if fs >= 1 {
		return float32(math.Round(float64(fs)))
	}
	return fs
}

// measure returns the pixel width of s using exact gofont glyph advances.
func measure(s string, fs float32, bold, italic, mono bool) float32 {
	if s == "" || fs <= 0 {
		return 0
	}
	m := metricsFor(bold, italic, mono)
	rfs := renderFontSize(fs)
	var sum float32
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x80 {
			sum += m.adv[b]
			continue
		}
		for _, r := range s[i:] {
			if r < 256 {
				sum += m.adv[r]
			} else {
				sum += m.runeAdvance(r)
			}
		}
		break
	}
	return sum * rfs
}

// truncateText shortens s with a trailing ellipsis so its measured width does
// not exceed maxW. Used only when an explicit CSS width forces a button label
// narrower than its natural width.
func truncateText(s string, maxW, fs float32, bold, italic, mono bool) string {
	if s == "" || maxW <= 0 {
		return ""
	}
	if measure(s, fs, bold, italic, mono) <= maxW {
		return s
	}
	const ell = "…"
	ellW := measure(ell, fs, bold, italic, mono)
	if ellW > maxW {
		// Fit as many leading runes as possible without ellipsis.
		m := metricsFor(bold, italic, mono)
		rfs := renderFontSize(fs)
		var w float32
		cut := 0
		for i, r := range s {
			rw := m.runeAdvance(r) * rfs
			if w+rw > maxW {
				break
			}
			w += rw
			cut = i + len(string(r))
		}
		return s[:cut]
	}
	m := metricsFor(bold, italic, mono)
	rfs := renderFontSize(fs)
	budget := maxW - ellW
	var w float32
	cut := 0
	for i, r := range s {
		rw := m.runeAdvance(r) * rfs
		if w+rw > budget {
			break
		}
		w += rw
		cut = i + len(string(r))
	}
	if cut == 0 {
		return ell
	}
	return s[:cut] + ell
}

func isWS(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' }

func isBlank(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isWS(s[i]) {
			return false
		}
	}
	return true
}

// spaceWidth is the advance of a single space in the given gofont variant.
func spaceWidth(fs float32, bold, italic, mono bool) float32 {
	if fs <= 0 {
		return 0
	}
	return metricsFor(bold, italic, mono).adv[' '] * renderFontSize(fs)
}
