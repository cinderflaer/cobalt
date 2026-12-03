// Package svg provides a bounded, pure-Go SVG rasterizer and data-URI image decoder.
package svg

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // register GIF decoder
	_ "image/jpeg" // register JPEG decoder
	"image/png"
	"io"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	_ "golang.org/x/image/webp" // register WebP decoder
)

const (
	maxSVGBytes      = 2 * 1024 * 1024
	maxURIBytes      = 3 * 1024 * 1024
	maxPayloadBytes  = 2 * 1024 * 1024
	maxDim           = 1024
	defaultDim       = 32
	maxRasterPixels  = 64 * 1024 * 1024
	maxUseDepth      = 4
	maxUseExpansions = 64
	svgNS            = "http://www.w3.org/2000/svg"
	xlinkNS          = "http://www.w3.org/1999/xlink"
)

var (
	reEntity    = regexp.MustCompile(`(?i)<!ENTITY`)
	reDoctype   = regexp.MustCompile(`(?is)<!DOCTYPE[^>]*`)
	reDoctypeKw = regexp.MustCompile(`(?i)\b(SYSTEM|PUBLIC)\b|\[`)
	reBadTag    = regexp.MustCompile(`(?i)<\s*(image|feimage)[\s/>]`)
	reUseTag    = regexp.MustCompile(`(?i)<\s*use[\s/>]`)
	reUseElem   = regexp.MustCompile(`(?is)<\s*use\b[^>]*>`)
	reHref      = regexp.MustCompile(`(?i)\b(?:xlink:)?href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>"']+))`)
	reScript    = regexp.MustCompile(`(?is)<script\b[^>]*/>|<script\b.*?</script\s*>`)
	reForeign   = regexp.MustCompile(`(?is)<foreignObject\b[^>]*/>|<foreignObject\b.*?</foreignObject\s*>`)
	reCurrent   = regexp.MustCompile(`(?i)currentcolor`)
	reCSSVar    = regexp.MustCompile(`(?i)var\(\s*--[a-zA-Z0-9_-]+(?:\s*,\s*([^)]+))?\s*\)`)
	reSVGTag    = regexp.MustCompile(`(?is)<svg\b[^>]*>`)
	reXmlns     = regexp.MustCompile(`(?i)\sxmlns\s*=`)
	reAttrFill  = regexp.MustCompile(`(?i)\sfill\s*=`)
	reStyleFill = regexp.MustCompile(`(?i)style\s*=\s*(?:"[^"]*(?:^|[;\s])fill\s*:[^"]*"|'[^']*(?:^|[;\s])fill\s*:[^']*')`)
	reSVGOpen   = regexp.MustCompile(`(?i)<svg\b`)
	reDefsBlock = regexp.MustCompile(`(?is)<defs\b[^>]*>.*?</defs\s*>`)
	rePARAttr   = regexp.MustCompile(`(?i)\spreserveAspectRatio\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>"']+))`)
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

func firstSubmatch(m []string) string {
	for i := 1; i < len(m); i++ {
		if m[i] != "" {
			return m[i]
		}
	}
	return ""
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
		return errors.New("svg: image elements are not allowed")
	}
	for _, m := range reHref.FindAllStringSubmatch(s, -1) {
		v := strings.TrimSpace(firstSubmatch(m))
		if v == "" || strings.HasPrefix(v, "#") {
			continue
		}
		return errors.New("svg: non-fragment href not allowed")
	}
	if reUseTag.MatchString(s) {
		for _, elem := range reUseElem.FindAllString(s, -1) {
			m := reHref.FindStringSubmatch(elem)
			if m == nil {
				return errors.New("svg: use element requires internal fragment href")
			}
			v := strings.TrimSpace(firstSubmatch(m))
			if !strings.HasPrefix(v, "#") || len(v) < 2 {
				return errors.New("svg: use element requires internal fragment href")
			}
		}
	}
	return nil
}

func preprocess(s string, cc types.Color) string {
	s = reScript.ReplaceAllString(s, "")
	s = reForeign.ReplaceAllString(s, "")
	ccHex := hexColor(cc)
	s = reCurrent.ReplaceAllString(s, ccHex)
	fallbackVar := "#888888"
	if cc.A > 0 {
		fallbackVar = ccHex
	}
	s = reCSSVar.ReplaceAllStringFunc(s, func(match string) string {
		m := reCSSVar.FindStringSubmatch(match)
		if len(m) > 1 {
			fb := strings.TrimSpace(m[1])
			if fb != "" && !strings.HasPrefix(strings.ToLower(fb), "var(") {
				return fb
			}
		}
		return fallbackVar
	})
	for _, n := range normalizers {
		s = n.re.ReplaceAllString(s, n.repl)
	}
	if loc := reSVGTag.FindStringIndex(s); loc != nil {
		tag := s[loc[0]:loc[1]]
		modified := false
		if !reXmlns.MatchString(tag) {
			ins := reSVGOpen.FindStringIndex(tag)
			tag = tag[:ins[1]] + ` xmlns="http://www.w3.org/2000/svg"` + tag[ins[1]:]
			modified = true
		}
		// Inject implicit fill from currentColor on root <svg> when no explicit fill is set,
		// so monochrome icons without fill attributes inherit foreground color instead of black.
		if cc.A > 0 && !reAttrFill.MatchString(tag) && !reStyleFill.MatchString(tag) {
			ins := reSVGOpen.FindStringIndex(tag)
			tag = tag[:ins[1]] + ` fill="` + ccHex + `"` + tag[ins[1]:]
			modified = true
		}
		if modified {
			s = s[:loc[0]] + tag + s[loc[1]:]
		}
	}
	// Hoist <defs>...</defs> blocks immediately after the opening root <svg> tag.
	// oksvg parses in a single forward pass, so trailing <defs> (common in SVGO/Figma output
	// such as Brave's logos) otherwise fails with "cannot read color string url(#a)".
	if loc := reSVGTag.FindStringIndex(s); loc != nil {
		rootTag := s[loc[0]:loc[1]]
		if !strings.HasSuffix(strings.TrimSpace(rootTag), "/>") {
			afterRoot := s[loc[1]:]
			defsBlocks := reDefsBlock.FindAllString(afterRoot, -1)
			if len(defsBlocks) > 0 {
				stripped := reDefsBlock.ReplaceAllString(afterRoot, "")
				s = s[:loc[1]] + strings.Join(defsBlocks, "") + stripped
			}
		}
	}
	return s
}

// ---------------------------------------------------------------- Bounded internal <use> expansion

type xmlNode struct {
	isText   bool
	text     string
	name     xml.Name
	attrs    []xml.Attr
	children []*xmlNode
}

func parseXMLTree(src string) ([]*xmlNode, error) {
	dec := xml.NewDecoder(strings.NewReader(src))
	dec.Strict = false
	dec.Entity = map[string]string{} // disable custom entity expansion

	var roots []*xmlNode
	var stack []*xmlNode

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			attrs := make([]xml.Attr, len(t.Attr))
			copy(attrs, t.Attr)
			node := &xmlNode{name: t.Name, attrs: attrs}
			if len(stack) == 0 {
				roots = append(roots, node)
			} else {
				p := stack[len(stack)-1]
				p.children = append(p.children, node)
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				s := string(t)
				if s != "" {
					p := stack[len(stack)-1]
					p.children = append(p.children, &xmlNode{isText: true, text: s})
				}
			}
		}
	}
	return roots, nil
}

func nodeAttr(n *xmlNode, local string) string {
	for _, a := range n.attrs {
		if strings.EqualFold(a.Name.Local, local) {
			return a.Value
		}
	}
	return ""
}

func nodeHref(n *xmlNode) string {
	for _, a := range n.attrs {
		if strings.EqualFold(a.Name.Local, "href") &&
			(a.Name.Space == "" || a.Name.Space == xlinkNS || strings.EqualFold(a.Name.Space, "xlink")) {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

func indexByID(nodes []*xmlNode, byID map[string]*xmlNode) {
	for _, n := range nodes {
		if n.isText {
			continue
		}
		if id := strings.TrimSpace(nodeAttr(n, "id")); id != "" {
			if _, exists := byID[id]; !exists {
				byID[id] = n
			}
		}
		indexByID(n.children, byID)
	}
}

func parseViewBoxAttr(vb string) (vx, vy, vw, vh float64, ok bool) {
	fields := strings.FieldsFunc(vb, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(fields) != 4 {
		return 0, 0, 0, 0, false
	}
	var vals [4]float64
	for i := 0; i < 4; i++ {
		v, err := strconv.ParseFloat(fields[i], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, 0, 0, 0, false
		}
		vals[i] = v
	}
	if vals[2] <= 0 || vals[3] <= 0 {
		return 0, 0, 0, 0, false
	}
	return vals[0], vals[1], vals[2], vals[3], true
}

func parseLength(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "px")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func cloneWithoutID(n *xmlNode) *xmlNode {
	if n.isText {
		return &xmlNode{isText: true, text: n.text}
	}
	attrs := make([]xml.Attr, 0, len(n.attrs))
	for _, a := range n.attrs {
		if strings.EqualFold(a.Name.Local, "id") {
			continue
		}
		attrs = append(attrs, a)
	}
	return &xmlNode{name: n.name, attrs: attrs}
}

func expandNode(n *xmlNode, byID map[string]*xmlNode, depth int, inStack map[string]bool, count *int) (*xmlNode, error) {
	if n.isText {
		return &xmlNode{isText: true, text: n.text}, nil
	}
	if strings.EqualFold(n.name.Local, "use") {
		href := nodeHref(n)
		if !strings.HasPrefix(href, "#") || len(href) < 2 {
			return nil, errors.New("svg: use element requires internal fragment href")
		}
		targetID := href[1:]
		target, ok := byID[targetID]
		if !ok {
			return nil, fmt.Errorf("svg: unresolved <use> reference #%s", targetID)
		}
		if inStack[targetID] {
			return nil, fmt.Errorf("svg: cyclic <use> reference #%s", targetID)
		}
		if depth >= maxUseDepth {
			return nil, errors.New("svg: <use> nesting depth limit exceeded")
		}
		*count++
		if *count > maxUseExpansions {
			return nil, errors.New("svg: <use> expansion limit exceeded")
		}

		// Build <g> wrapper carrying <use> position/transform/presentation attrs.
		g := &xmlNode{name: xml.Name{Local: "g"}}
		var xVal, yVal float64
		var useTransform string
		for _, a := range n.attrs {
			kl := strings.ToLower(a.Name.Local)
			switch kl {
			case "href", "id", "width", "height":
				continue
			case "x":
				if v, ok := parseLength(a.Value); ok {
					xVal = v
				}
			case "y":
				if v, ok := parseLength(a.Value); ok {
					yVal = v
				}
			case "transform":
				useTransform = strings.TrimSpace(a.Value)
			default:
				g.attrs = append(g.attrs, a)
			}
		}
		if xVal != 0 || yVal != 0 {
			tr := fmt.Sprintf("translate(%g,%g)", xVal, yVal)
			if useTransform != "" {
				tr = tr + " " + useTransform
			}
			g.attrs = append(g.attrs, xml.Attr{Name: xml.Name{Local: "transform"}, Value: tr})
		} else if useTransform != "" {
			g.attrs = append(g.attrs, xml.Attr{Name: xml.Name{Local: "transform"}, Value: useTransform})
		}

		inStack[targetID] = true
		defer delete(inStack, targetID)

		if strings.EqualFold(target.name.Local, "symbol") {
			inner := &xmlNode{name: xml.Name{Local: "g"}}
			// Apply viewBox -> width/height scaling if both present.
			if vx, vy, vw, vh, hasVB := parseViewBoxAttr(nodeAttr(target, "viewBox")); hasVB {
				uw, hasW := parseLength(nodeAttr(n, "width"))
				uh, hasH := parseLength(nodeAttr(n, "height"))
				if hasW && hasH && uw > 0 && uh > 0 {
					tx, ty, tw, th := computeAspectRect(uw, uh, vw, vh, nodeAttr(target, "preserveAspectRatio"))
					sx := tw / vw
					sy := th / vh
					tr := fmt.Sprintf("translate(%g,%g) scale(%g,%g) translate(%g,%g)", tx, ty, sx, sy, -vx, -vy)
					inner.attrs = append(inner.attrs, xml.Attr{Name: xml.Name{Local: "transform"}, Value: tr})
				} else if vx != 0 || vy != 0 {
					inner.attrs = append(inner.attrs, xml.Attr{
						Name:  xml.Name{Local: "transform"},
						Value: fmt.Sprintf("translate(%g,%g)", -vx, -vy),
					})
				}
			}
			for _, ch := range target.children {
				ec, err := expandNode(ch, byID, depth+1, inStack, count)
				if err != nil {
					return nil, err
				}
				inner.children = append(inner.children, ec)
			}
			g.children = append(g.children, inner)
		} else {
			cloned := cloneWithoutID(target)
			for _, ch := range target.children {
				ec, err := expandNode(ch, byID, depth+1, inStack, count)
				if err != nil {
					return nil, err
				}
				cloned.children = append(cloned.children, ec)
			}
			g.children = append(g.children, cloned)
		}
		return g, nil
	}

	out := &xmlNode{name: n.name, attrs: n.attrs}
	if len(n.children) > 0 {
		out.children = make([]*xmlNode, 0, len(n.children))
		for _, ch := range n.children {
			ec, err := expandNode(ch, byID, depth, inStack, count)
			if err != nil {
				return nil, err
			}
			out.children = append(out.children, ec)
		}
	}
	return out, nil
}

func writeEscaped(sb *strings.Builder, s string, attr bool) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			sb.WriteString("&amp;")
		case '<':
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		case '"':
			if attr {
				sb.WriteString("&quot;")
			} else {
				sb.WriteByte('"')
			}
		default:
			sb.WriteByte(s[i])
		}
	}
}

func serializeXMLNode(sb *strings.Builder, n *xmlNode, isRoot bool) error {
	if sb.Len() > maxSVGBytes {
		return errors.New("svg: expanded output too large")
	}
	if n.isText {
		writeEscaped(sb, n.text, false)
		return nil
	}
	sb.WriteByte('<')
	sb.WriteString(n.name.Local)
	hasXmlns := false
	for _, a := range n.attrs {
		if a.Name.Space == "" && a.Name.Local == "xmlns" {
			hasXmlns = true
		}
		sb.WriteByte(' ')
		switch a.Name.Space {
		case "", svgNS:
			sb.WriteString(a.Name.Local)
		case "xmlns":
			sb.WriteString("xmlns:")
			sb.WriteString(a.Name.Local)
		case xlinkNS:
			sb.WriteString("xlink:")
			sb.WriteString(a.Name.Local)
		default:
			sb.WriteString(a.Name.Local)
		}
		sb.WriteString(`="`)
		writeEscaped(sb, a.Value, true)
		sb.WriteByte('"')
	}
	if isRoot && !hasXmlns && strings.EqualFold(n.name.Local, "svg") {
		sb.WriteString(` xmlns="http://www.w3.org/2000/svg"`)
	}
	if len(n.children) == 0 {
		sb.WriteString("/>")
		return nil
	}
	sb.WriteByte('>')
	for _, ch := range n.children {
		if err := serializeXMLNode(sb, ch, false); err != nil {
			return err
		}
	}
	sb.WriteString("</")
	sb.WriteString(n.name.Local)
	sb.WriteByte('>')
	if sb.Len() > maxSVGBytes {
		return errors.New("svg: expanded output too large")
	}
	return nil
}

func expandUses(src string) (string, error) {
	if !reUseTag.MatchString(src) {
		return src, nil
	}
	roots, err := parseXMLTree(src)
	if err != nil {
		return "", fmt.Errorf("svg: parse for use expansion: %w", err)
	}
	byID := make(map[string]*xmlNode)
	indexByID(roots, byID)

	count := 0
	inStack := make(map[string]bool)
	var sb strings.Builder
	sb.Grow(len(src))
	for _, r := range roots {
		expanded, err := expandNode(r, byID, 0, inStack, &count)
		if err != nil {
			return "", err
		}
		if err := serializeXMLNode(&sb, expanded, true); err != nil {
			return "", err
		}
	}
	return sb.String(), nil
}

// ---------------------------------------------------------------- Aspect-ratio preservation

// extractPreserveAspectRatio reads the root <svg>'s preserveAspectRatio attribute if present.
func extractPreserveAspectRatio(src string) string {
	loc := reSVGTag.FindStringIndex(src)
	if loc == nil {
		return ""
	}
	tag := src[loc[0]:loc[1]]
	m := rePARAttr.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(firstSubmatch(m))
}

// computeAspectRect computes the SVG target rect (tx, ty, tw, th) inside (w, h)
// for a viewBox of size (iw, ih), honoring preserveAspectRatio (default: "xMidYMid meet").
func computeAspectRect(w, h, iw, ih float64, par string) (tx, ty, tw, th float64) {
	if w <= 0 || h <= 0 || iw <= 0 || ih <= 0 {
		return 0, 0, w, h
	}
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(par)))
	// Skip optional "defer" keyword per SVG spec.
	if len(fields) > 0 && fields[0] == "defer" {
		fields = fields[1:]
	}
	align := "xmidymid"
	meetOrSlice := "meet"
	if len(fields) >= 1 && fields[0] != "" {
		align = fields[0]
	}
	if len(fields) >= 2 && (fields[1] == "meet" || fields[1] == "slice") {
		meetOrSlice = fields[1]
	}
	if align == "none" {
		return 0, 0, w, h
	}

	sx := w / iw
	sy := h / ih
	scale := sx
	if meetOrSlice == "slice" {
		if sy > scale {
			scale = sy
		}
	} else {
		if sy < scale {
			scale = sy
		}
	}
	tw = iw * scale
	th = ih * scale

	switch {
	case strings.HasPrefix(align, "xmin"):
		tx = 0
	case strings.HasPrefix(align, "xmax"):
		tx = w - tw
	default:
		tx = (w - tw) / 2
	}
	switch {
	case strings.HasSuffix(align, "ymin"):
		ty = 0
	case strings.HasSuffix(align, "ymax"):
		ty = h - th
	default:
		ty = (h - th) / 2
	}
	return tx, ty, tw, th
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
	src, err = expandUses(src)
	if err != nil {
		return nil, 0, 0, err
	}

	par := extractPreserveAspectRatio(src)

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

	tx, ty, tw, th := computeAspectRect(float64(w), float64(h), iw, ih, par)

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	err = func() (e error) {
		defer func() {
			if r := recover(); r != nil {
				e = fmt.Errorf("svg: panic during draw: %v", r)
			}
		}()
		icon.SetTarget(tx, ty, tw, th)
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
