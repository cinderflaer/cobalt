// Package svg provides a bounded, pure-Go SVG rasterizer and data-URI image decoder.
package svg

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // register GIF decoder
	_ "image/jpeg" // register JPEG decoder
	"image/png"
	"math"
	"net/url"
	"regexp"
	"strings"

	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	_ "golang.org/x/image/webp" // register WebP decoder
)

const (
	maxSVGBytes     = 2 * 1024 * 1024
	maxURIBytes     = 3 * 1024 * 1024
	maxPayloadBytes = 2 * 1024 * 1024
	maxDim          = 1024
	defaultDim      = 32
	maxRasterPixels = 64 * 1024 * 1024
)

var (
	reEntity    = regexp.MustCompile(`(?i)<!ENTITY`)
	reDoctype   = regexp.MustCompile(`(?is)<!DOCTYPE[^>]*`)
	reDoctypeKw = regexp.MustCompile(`(?i)\b(SYSTEM|PUBLIC)\b|\[`)
	reBadTag    = regexp.MustCompile(`(?i)<\s*(image|feimage|use)[\s/>]`)
	reHref      = regexp.MustCompile(`(?i)\b(?:xlink:)?href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>"']+))`)
	reScript    = regexp.MustCompile(`(?is)<script\b[^>]*/>|<script\b.*?</script\s*>`)
	reForeign   = regexp.MustCompile(`(?is)<foreignObject\b[^>]*/>|<foreignObject\b.*?</foreignObject\s*>`)
	reCurrent   = regexp.MustCompile(`(?i)currentcolor`)
	reSVGTag    = regexp.MustCompile(`(?i)<svg\b[^>]*>`)
	reXmlns     = regexp.MustCompile(`(?i)\sxmlns\s*=`)
	reSVGOpen   = regexp.MustCompile(`(?i)<svg\b`)
)

// normalizations maps lowercase HTML5-serialized names to SVG camelCase.
var normalizers = func() []struct {
	re   *regexp.Regexp
	repl string
} {
	attrs := []string{"viewBox", "preserveAspectRatio", "gradientUnits", "gradientTransform",
		"spreadMethod", "clipPathUnits", "patternUnits", "patternTransform", "maskUnits",
		"maskContentUnits", "markerWidth", "markerHeight", "refX", "refY", "stdDeviation",
		"baseFrequency", "pathLength", "textLength", "patternContentUnits", "filterUnits",
		"primitiveUnits", "markerUnits", "preserveAlpha"}
	tags := []string{"linearGradient", "radialGradient", "clipPath", "foreignObject",
		"textPath", "feGaussianBlur", "feOffset", "feBlend", "feColorMatrix", "feComposite",
		"feFlood", "feMerge", "feMergeNode", "feMorphology"}
	var out []struct {
		re   *regexp.Regexp
		repl string
	}
	for _, a := range attrs {
		out = append(out, struct {
			re   *regexp.Regexp
			repl string
		}{regexp.MustCompile(`(?i)(\s)` + strings.ToLower(a) + `(\s*=)`), "${1}" + a + "${2}"})
	}
	for _, t := range tags {
		out = append(out, struct {
			re   *regexp.Regexp
			repl string
		}{regexp.MustCompile(`(?i)(</?)` + strings.ToLower(t) + `([\s/>])`), "${1}" + t + "${2}"})
	}
	return out
}()

func hexColor(c types.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// validate applies security rejections to raw SVG bytes.
func validate(s string) error {
	if reEntity.MatchString(s) {
		return errors.New("svg: entity declarations are not allowed")
	}
	for _, d := range reDoctype.FindAllString(s, -1) {
		if reDoctypeKw.MatchString(d) {
			return errors.New("svg: external or internal DOCTYPE subset not allowed")
		}
	}
	if reBadTag.MatchString(s) {
		return errors.New("svg: image/use elements are not allowed")
	}
	for _, m := range reHref.FindAllStringSubmatch(s, -1) {
		v := m[1]
		if v == "" {
			v = m[2]
		}
		if v == "" {
			v = m[3]
		}
		v = strings.TrimSpace(v)
		if v == "" || strings.HasPrefix(v, "#") {
			continue
		}
		return errors.New("svg: non-fragment href not allowed")
	}
	return nil
}

func preprocess(s string, cc types.Color) string {
	s = reScript.ReplaceAllString(s, "")
	s = reForeign.ReplaceAllString(s, "")
	s = reCurrent.ReplaceAllString(s, hexColor(cc))
	for _, n := range normalizers {
		s = n.re.ReplaceAllString(s, n.repl)
	}
	if loc := reSVGTag.FindStringIndex(s); loc != nil {
		tag := s[loc[0]:loc[1]]
		if !reXmlns.MatchString(tag) {
			ins := reSVGOpen.FindStringIndex(tag)
			tag = tag[:ins[1]] + ` xmlns="http://www.w3.org/2000/svg"` + tag[ins[1]:]
			s = s[:loc[0]] + tag + s[loc[1]:]
		}
	}
	return s
}

func clamp(w, h int) (int, int) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if w > maxDim || h > maxDim {
		scale := math.Min(float64(maxDim)/float64(w), float64(maxDim)/float64(h))
		w = int(math.Round(float64(w) * scale))
		h = int(math.Round(float64(h) * scale))
		if w < 1 {
			w = 1
		}
		if h < 1 {
			h = 1
		}
		if w > maxDim {
			w = maxDim
		}
		if h > maxDim {
			h = maxDim
		}
	}
	return w, h
}

// RasterizeSVG renders svgBytes to PNG. It returns the PNG bytes and the output size.
func RasterizeSVG(svgBytes []byte, width, height int, currentColor types.Color) (out []byte, ow, oh int, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, ow, oh, err = nil, 0, 0, fmt.Errorf("svg: panic during rasterization: %v", r)
		}
	}()
	if len(svgBytes) == 0 {
		return nil, 0, 0, errors.New("svg: empty input")
	}
	if len(svgBytes) > maxSVGBytes {
		return nil, 0, 0, errors.New("svg: input too large")
	}
	raw := string(svgBytes)
	if err := validate(raw); err != nil {
		return nil, 0, 0, err
	}
	src := preprocess(raw, currentColor)
	// Re-validate after stripping, in case of constructs hidden within removed blocks (no-op otherwise).
	if err := validate(src); err != nil {
		return nil, 0, 0, err
	}

	icon, err := func() (ic *oksvg.SvgIcon, e error) {
		defer func() {
			if r := recover(); r != nil {
				ic, e = nil, fmt.Errorf("svg: panic during parse: %v", r)
			}
		}()
		return oksvg.ReadIconStream(strings.NewReader(src), oksvg.IgnoreErrorMode)
	}()
	if err != nil {
		return nil, 0, 0, fmt.Errorf("svg: parse: %w", err)
	}
	if icon == nil {
		return nil, 0, 0, errors.New("svg: parse produced no icon")
	}

	iw, ih := icon.ViewBox.W, icon.ViewBox.H
	if iw <= 0 || ih <= 0 || math.IsNaN(iw) || math.IsNaN(ih) || math.IsInf(iw, 0) || math.IsInf(ih, 0) {
		iw, ih = defaultDim, defaultDim
	}
	aspect := iw / ih
	w, h := width, height
	switch {
	case w > 0 && h > 0:
	case w > 0:
		h = int(math.Round(float64(w) / aspect))
		if aspect <= 0 {
			h = w
		}
	case h > 0:
		w = int(math.Round(float64(h) * aspect))
	default:
		w, h = int(math.Round(iw)), int(math.Round(ih))
	}
	w, h = clamp(w, h)

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	err = func() (e error) {
		defer func() {
			if r := recover(); r != nil {
				e = fmt.Errorf("svg: panic during draw: %v", r)
			}
		}()
		icon.SetTarget(0, 0, float64(w), float64(h))
		scanner := rasterx.NewScannerGV(w, h, img, img.Bounds())
		dasher := rasterx.NewDasher(w, h, scanner)
		icon.Draw(dasher, 1.0)
		return nil
	}()
	if err != nil {
		return nil, 0, 0, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}

func decodeBase64(s string) ([]byte, bool) {
	if strings.Contains(s, "%") {
		if u, err := url.PathUnescape(s); err == nil {
			s = u
		}
	}
	var sb strings.Builder
	for _, r := range s {
		switch r {
		case ' ', '\t', '\r', '\n':
			continue
		}
		sb.WriteRune(r)
	}
	t := strings.TrimRight(sb.String(), "=")
	t = strings.NewReplacer("-", "+", "_", "/").Replace(t)
	b, err := base64.RawStdEncoding.DecodeString(t)
	if err != nil {
		return nil, false
	}
	return b, true
}

// DecodeDataURIImage decodes a data: URI. SVGs are rasterized to PNG; PNG/JPEG/GIF/WebP are returned as-is.
func DecodeDataURIImage(uri string, width, height int, currentColor types.Color) (out []byte, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			out, ok = nil, false
		}
	}()
	uri = strings.TrimSpace(uri)
	if len(uri) > maxURIBytes || len(uri) < 5 || !strings.EqualFold(uri[:5], "data:") {
		return nil, false
	}
	rest := uri[5:]
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return nil, false
	}
	meta, data := strings.ToLower(strings.TrimSpace(rest[:comma])), rest[comma+1:]
	parts := strings.Split(meta, ";")
	mime := strings.TrimSpace(parts[0])
	isB64 := false
	for _, p := range parts[1:] {
		if strings.TrimSpace(p) == "base64" {
			isB64 = true
		}
	}
	var payload []byte
	if isB64 {
		b, good := decodeBase64(data)
		if !good {
			return nil, false
		}
		payload = b
	} else {
		if u, err := url.PathUnescape(data); err == nil {
			payload = []byte(u)
		} else {
			payload = []byte(data)
		}
	}
	if len(payload) == 0 || len(payload) > maxPayloadBytes {
		return nil, false
	}
	switch mime {
	case "image/svg+xml":
		png, _, _, err := RasterizeSVG(payload, width, height, currentColor)
		if err != nil {
			return nil, false
		}
		return png, true
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp":
		if !isB64 {
			return nil, false
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(payload))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxRasterPixels {
			return nil, false
		}
		return payload, true
	}
	return nil, false
}
