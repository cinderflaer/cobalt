package css

import (
	"math"
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/types"
)

// LengthUnit identifies a CSS length unit.
type LengthUnit uint8

const (
	UnitAuto LengthUnit = iota
	UnitNone
	UnitPx
	UnitPercent
	UnitEm
	UnitRem
	UnitVw
	UnitVh
	UnitPt
)

// Length is a CSS length/percentage/keyword value.
type Length struct {
	Value float32
	Unit  LengthUnit
}

// IsAuto reports whether l is `auto`.
func (l Length) IsAuto() bool { return l.Unit == UnitAuto }

// IsNone reports whether l is `none`.
func (l Length) IsNone() bool { return l.Unit == UnitNone }

// Resolve converts l to pixels. Auto/None resolve to 0.
func (l Length) Resolve(containing, fontSize, rootFontSize, vw, vh float32) float32 {
	switch l.Unit {
	case UnitPx:
		return l.Value
	case UnitPercent:
		return l.Value / 100 * containing
	case UnitEm:
		return l.Value * fontSize
	case UnitRem:
		return l.Value * rootFontSize
	case UnitVw:
		return l.Value * vw / 100
	case UnitVh:
		return l.Value * vh / 100
	case UnitPt:
		return l.Value * 96 / 72
	}
	return 0
}

func px(v float32) Length { return Length{v, UnitPx} }

// parseNumber parses a leading float, returning the remainder.
func parseNumber(s string) (float64, string, bool) {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	d := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		d++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			d++
		}
	}
	if d == 0 {
		return 0, s, false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') && i+1 < len(s) {
		j := i + 1
		if s[j] == '+' || s[j] == '-' {
			j++
		}
		if j < len(s) && s[j] >= '0' && s[j] <= '9' {
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			i = j
		}
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, s, false
	}
	return f, s[i:], true
}

const (
	maxCalcDepth = 32
	maxCSSLength = 1e6
)

func clampFinite32(f float64) (float32, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	if f > maxCSSLength {
		f = maxCSSLength
	} else if f < -maxCSSLength {
		f = -maxCSSLength
	}
	v := float32(f)
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return 0, false
	}
	return v, true
}

// ParseNumber parses a plain unitless number.
func ParseNumber(raw string) (float32, bool) {
	f, rest, ok := parseNumber(strings.TrimSpace(raw))
	if !ok || rest != "" {
		return 0, false
	}
	v := float32(f)
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return 0, false
	}
	return v, true
}

// ParseLength parses a length, percentage, `auto`, `none` or simple calc().
func ParseLength(raw string) (Length, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Length{}, false
	}
	if len(s) > 5 && (s[0] == 'c' || s[0] == 'C') {
		ls := strings.ToLower(s)
		if strings.HasPrefix(ls, "calc(") && strings.HasSuffix(ls, ")") {
			return parseCalc(ls[5:len(ls)-1], 0)
		}
	}
	f, rest, ok := parseNumber(s)
	if !ok {
		switch strings.ToLower(s) {
		case "auto":
			return Length{Unit: UnitAuto}, true
		case "none":
			return Length{Unit: UnitNone}, true
		}
		return Length{}, false
	}
	v, ok := clampFinite32(f)
	if !ok {
		return Length{}, false
	}
	switch strings.ToLower(rest) {
	case "":
		if f == 0 {
			return px(0), true
		}
		return Length{}, false
	case "px":
		return px(v), true
	case "%":
		return Length{v, UnitPercent}, true
	case "em":
		return Length{v, UnitEm}, true
	case "rem":
		return Length{v, UnitRem}, true
	case "vw":
		return Length{v, UnitVw}, true
	case "vh", "vmin", "svh", "dvh", "lvh":
		return Length{v, UnitVh}, true
	case "vmax", "svw", "dvw", "lvw":
		return Length{v, UnitVw}, true
	case "pt":
		return Length{v, UnitPt}, true
	case "pc":
		return px(v * 16), true
	case "in":
		return px(v * 96), true
	case "cm":
		return px(v * 96 / 2.54), true
	case "mm":
		return px(v * 96 / 25.4), true
	case "q":
		return px(v * 96 / 101.6), true
	case "ch", "ex":
		return Length{v * 0.5, UnitEm}, true
	}
	return Length{}, false
}

// parseCalc evaluates a flat a+b / a-b / a*n / a/n expression. Terms must share a
// unit (em/rem/pt/px mix is converted to px). Mixed percent+absolute is rejected.
func parseCalc(expr string, depth int) (Length, bool) {
	if depth > maxCalcDepth {
		return Length{}, false
	}
	expr = strings.TrimSpace(expr)
	// strip redundant outer parens
	for strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") && balancedInner(expr) {
		expr = strings.TrimSpace(expr[1 : len(expr)-1])
	}
	toks := splitTopWS(expr)
	if len(toks) == 0 {
		return Length{}, false
	}
	var acc Length
	have := false
	sign := float32(1)
	var pendingOp byte
	var mulNum float32 = 1
	_ = mulNum
	for _, t := range toks {
		if len(t) == 1 && (t == "+" || t == "-" || t == "*" || t == "/") {
			pendingOp = t[0]
			continue
		}
		var cur Length
		if strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") {
			l, ok := parseCalc(t[1:len(t)-1], depth+1)
			if !ok {
				return Length{}, false
			}
			cur = l
		} else if strings.HasPrefix(t, "calc(") && strings.HasSuffix(t, ")") {
			l, ok := parseCalc(t[5:len(t)-1], depth+1)
			if !ok {
				return Length{}, false
			}
			cur = l
		} else if n, ok := ParseNumber(t); ok {
			cur = Length{n, UnitNone}
		} else if l, ok := ParseLength(t); ok && l.Unit != UnitAuto && l.Unit != UnitNone {
			cur = l
		} else {
			return Length{}, false
		}
		if !have {
			acc, have = cur, true
			continue
		}
		switch pendingOp {
		case '*':
			if cur.Unit == UnitNone {
				acc.Value *= cur.Value
			} else if acc.Unit == UnitNone {
				cur.Value *= acc.Value
				acc = cur
			} else {
				return Length{}, false
			}
		case '/':
			if cur.Unit != UnitNone || cur.Value == 0 {
				return Length{}, false
			}
			acc.Value /= cur.Value
		case '+', '-':
			if pendingOp == '-' {
				sign = -1
			} else {
				sign = 1
			}
			if acc.Unit != cur.Unit {
				a, ok1 := toPx(acc)
				b, ok2 := toPx(cur)
				if !ok1 || !ok2 {
					return Length{}, false
				}
				acc = px(a)
				cur = px(b)
			}
			acc.Value += sign * cur.Value
		default:
			return Length{}, false
		}
		if v, ok := clampFinite32(float64(acc.Value)); ok {
			acc.Value = v
		} else {
			return Length{}, false
		}
		pendingOp = 0
	}
	if acc.Unit == UnitNone {
		return Length{}, false
	}
	if v, ok := clampFinite32(float64(acc.Value)); ok {
		acc.Value = v
	} else {
		return Length{}, false
	}
	return acc, have
}

func balancedInner(s string) bool {
	d := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			d++
		case ')':
			d--
			if d == 0 && i != len(s)-1 {
				return false
			}
		}
	}
	return d == 0
}

func toPx(l Length) (float32, bool) {
	switch l.Unit {
	case UnitPx:
		return l.Value, true
	case UnitPt:
		return l.Value * 96 / 72, true
	case UnitEm, UnitRem:
		return l.Value * 16, true
	}
	return 0, false
}

// ---- colors ----

// ParseColor parses a CSS color. `currentcolor` returns opaque black with ok=true;
// callers that care should test IsCurrentColor first.
func ParseColor(raw string) (types.Color, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return types.Color{}, false
	}
	if s[0] == '#' {
		return parseHex(s[1:])
	}
	ls := strings.ToLower(s)
	if p := strings.IndexByte(ls, '('); p > 0 && strings.HasSuffix(ls, ")") {
		return parseColorFunc(ls[:p], ls[p+1:len(ls)-1])
	}
	switch ls {
	case "transparent":
		return types.Color{}, true
	case "currentcolor":
		return types.Color{A: 255}, true
	}
	if v, ok := namedColors[ls]; ok {
		return types.Color{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}, true
	}
	return types.Color{}, false
}

// IsCurrentColor reports whether raw is the currentcolor keyword.
func IsCurrentColor(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), "currentcolor")
}

func hexv(c byte) (uint8, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func parseHex(h string) (types.Color, bool) {
	var v [8]uint8
	for i := 0; i < len(h) && i < 9; i++ {
		x, ok := hexv(h[i])
		if !ok || i >= 8 {
			return types.Color{}, false
		}
		v[i] = x
	}
	switch len(h) {
	case 3, 4:
		c := types.Color{R: v[0] * 17, G: v[1] * 17, B: v[2] * 17, A: 255}
		if len(h) == 4 {
			c.A = v[3] * 17
		}
		return c, true
	case 6, 8:
		c := types.Color{R: v[0]<<4 | v[1], G: v[2]<<4 | v[3], B: v[4]<<4 | v[5], A: 255}
		if len(h) == 8 {
			c.A = v[6]<<4 | v[7]
		}
		return c, true
	}
	return types.Color{}, false
}

func clamp8(f float64) uint8 {
	if f < 0 {
		return 0
	}
	if f > 255 {
		return 255
	}
	return uint8(math.Round(f))
}

func parseAlpha(s string) (uint8, bool) {
	if strings.HasSuffix(s, "%") {
		f, rest, ok := parseNumber(s[:len(s)-1])
		if !ok || rest != "" {
			return 0, false
		}
		return clamp8(f / 100 * 255), true
	}
	f, rest, ok := parseNumber(s)
	if !ok || rest != "" {
		return 0, false
	}
	return clamp8(f * 255), true
}

func parseColorFunc(name, args string) (types.Color, bool) {
	args = strings.NewReplacer(",", " ", "/", " ").Replace(args)
	f := strings.Fields(args)
	if len(f) != 3 && len(f) != 4 {
		return types.Color{}, false
	}
	alpha := uint8(255)
	if len(f) == 4 {
		a, ok := parseAlpha(f[3])
		if !ok {
			return types.Color{}, false
		}
		alpha = a
	}
	switch name {
	case "rgb", "rgba":
		var c [3]uint8
		for i := 0; i < 3; i++ {
			pct := strings.HasSuffix(f[i], "%")
			t := strings.TrimSuffix(f[i], "%")
			n, rest, ok := parseNumber(t)
			if !ok || rest != "" {
				return types.Color{}, false
			}
			if pct {
				n = n / 100 * 255
			}
			c[i] = clamp8(n)
		}
		return types.Color{R: c[0], G: c[1], B: c[2], A: alpha}, true
	case "hsl", "hsla":
		hs := f[0]
		mult := 1.0
		switch {
		case strings.HasSuffix(hs, "deg"):
			hs = hs[:len(hs)-3]
		case strings.HasSuffix(hs, "turn"):
			hs, mult = hs[:len(hs)-4], 360
		case strings.HasSuffix(hs, "rad"):
			hs, mult = hs[:len(hs)-3], 180/math.Pi
		}
		h, rest, ok := parseNumber(hs)
		if !ok || rest != "" {
			return types.Color{}, false
		}
		h *= mult
		sat, ok1 := pctVal(f[1])
		lig, ok2 := pctVal(f[2])
		if !ok1 || !ok2 {
			return types.Color{}, false
		}
		r, g, b := hslToRGB(h, sat, lig)
		return types.Color{R: r, G: g, B: b, A: alpha}, true
	}
	return types.Color{}, false
}

func pctVal(s string) (float64, bool) {
	n, rest, ok := parseNumber(strings.TrimSuffix(s, "%"))
	if !ok || rest != "" {
		return 0, false
	}
	return math.Max(0, math.Min(1, n/100)), true
}

func hslToRGB(h, s, l float64) (uint8, uint8, uint8) {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	h /= 360
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	f := func(t float64) float64 {
		if t < 0 {
			t++
		}
		if t > 1 {
			t--
		}
		switch {
		case t < 1.0/6:
			return p + (q-p)*6*t
		case t < 0.5:
			return q
		case t < 2.0/3:
			return p + (q-p)*(2.0/3-t)*6
		}
		return p
	}
	return clamp8(f(h+1.0/3) * 255), clamp8(f(h) * 255), clamp8(f(h-1.0/3) * 255)
}

var namedColors = func() map[string]uint32 {
	const tbl = "aliceblue:f0f8ff,antiquewhite:faebd7,aqua:00ffff,aquamarine:7fffd4,azure:f0ffff,beige:f5f5dc,bisque:ffe4c4,black:000000,blanchedalmond:ffebcd,blue:0000ff,blueviolet:8a2be2,brown:a52a2a,burlywood:deb887,cadetblue:5f9ea0,chartreuse:7fff00,chocolate:d2691e,coral:ff7f50,cornflowerblue:6495ed,cornsilk:fff8dc,crimson:dc143c,cyan:00ffff,darkblue:00008b,darkcyan:008b8b,darkgoldenrod:b8860b,darkgray:a9a9a9,darkgreen:006400,darkgrey:a9a9a9,darkkhaki:bdb76b,darkmagenta:8b008b,darkolivegreen:556b2f,darkorange:ff8c00,darkorchid:9932cc,darkred:8b0000,darksalmon:e9967a,darkseagreen:8fbc8f,darkslateblue:483d8b,darkslategray:2f4f4f,darkslategrey:2f4f4f,darkturquoise:00ced1,darkviolet:9400d3,deeppink:ff1493,deepskyblue:00bfff,dimgray:696969,dimgrey:696969,dodgerblue:1e90ff,firebrick:b22222,floralwhite:fffaf0,forestgreen:228b22,fuchsia:ff00ff,gainsboro:dcdcdc,ghostwhite:f8f8ff,gold:ffd700,goldenrod:daa520,gray:808080,green:008000,greenyellow:adff2f,grey:808080,honeydew:f0fff0,hotpink:ff69b4,indianred:cd5c5c,indigo:4b0082,ivory:fffff0,khaki:f0e68c,lavender:e6e6fa,lavenderblush:fff0f5,lawngreen:7cfc00,lemonchiffon:fffacd,lightblue:add8e6,lightcoral:f08080,lightcyan:e0ffff,lightgoldenrodyellow:fafad2,lightgray:d3d3d3,lightgreen:90ee90,lightgrey:d3d3d3,lightpink:ffb6c1,lightsalmon:ffa07a,lightseagreen:20b2aa,lightskyblue:87cefa,lightslategray:778899,lightslategrey:778899,lightsteelblue:b0c4de,lightyellow:ffffe0,lime:00ff00,limegreen:32cd32,linen:faf0e6,magenta:ff00ff,maroon:800000,mediumaquamarine:66cdaa,mediumblue:0000cd,mediumorchid:ba55d3,mediumpurple:9370db,mediumseagreen:3cb371,mediumslateblue:7b68ee,mediumspringgreen:00fa9a,mediumturquoise:48d1cc,mediumvioletred:c71585,midnightblue:191970,mintcream:f5fffa,mistyrose:ffe4e1,moccasin:ffe4b5,navajowhite:ffdead,navy:000080,oldlace:fdf5e6,olive:808000,olivedrab:6b8e23,orange:ffa500,orangered:ff4500,orchid:da70d6,palegoldenrod:eee8aa,palegreen:98fb98,paleturquoise:afeeee,palevioletred:db7093,papayawhip:ffefd5,peachpuff:ffdab9,peru:cd853f,pink:ffc0cb,plum:dda0dd,powderblue:b0e0e6,purple:800080,rebeccapurple:663399,red:ff0000,rosybrown:bc8f8f,royalblue:4169e1,saddlebrown:8b4513,salmon:fa8072,sandybrown:f4a460,seagreen:2e8b57,seashell:fff5ee,sienna:a0522d,silver:c0c0c0,skyblue:87ceeb,slateblue:6a5acd,slategray:708090,slategrey:708090,snow:fffafa,springgreen:00ff7f,steelblue:4682b4,tan:d2b48c,teal:008080,thistle:d8bfd8,tomato:ff6347,turquoise:40e0d0,violet:ee82ee,wheat:f5deb3,white:ffffff,whitesmoke:f5f5f5,yellow:ffff00,yellowgreen:9acd32"
	m := make(map[string]uint32, 150)
	for _, e := range strings.Split(tbl, ",") {
		k, v, _ := strings.Cut(e, ":")
		n, _ := strconv.ParseUint(v, 16, 32)
		m[k] = uint32(n)
	}
	return m
}()
