package layout

import (
	"fmt"
	"hash/fnv"
	"math"
	"net/url"
	"strings"
	"sync"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/svg"
	"github.com/cinderflaer/cobalt/internal/types"
)

const (
	imgCacheMaxEntries = 512
	imgCacheMaxBytes   = 64 << 20
)

// imgCache is a bounded, concurrency-safe cache of rasterized SVG / decoded
// data-URI images keyed by an FNV-1a hash of the source plus size and color.
type imgCache struct {
	mu    sync.RWMutex
	m     map[uint64][]byte
	bytes int
}

func (ic *imgCache) get(k uint64) ([]byte, bool) {
	ic.mu.RLock()
	b, ok := ic.m[k]
	ic.mu.RUnlock()
	return b, ok
}

func (ic *imgCache) put(k uint64, b []byte) {
	ic.mu.Lock()
	if ic.m == nil || len(ic.m) >= imgCacheMaxEntries || ic.bytes+len(b) > imgCacheMaxBytes {
		ic.m = make(map[uint64][]byte, 64)
		ic.bytes = 0
	}
	if _, dup := ic.m[k]; !dup {
		ic.m[k] = b
		ic.bytes += len(b)
	}
	ic.mu.Unlock()
}

func imgKey(kind byte, src string, w, h int, col types.Color) uint64 {
	f := fnv.New64a()
	f.Write([]byte{kind})
	f.Write([]byte(src))
	f.Write([]byte{0, byte(w), byte(w >> 8), byte(w >> 16), byte(h), byte(h >> 8), byte(h >> 16), col.R, col.G, col.B, col.A})
	return f.Sum64()
}

func (c *ctx) cached(key uint64, gen func() []byte) []byte {
	if c.eng == nil {
		return gen()
	}
	if b, ok := c.eng.imgs.get(key); ok {
		return b
	}
	b := gen()
	c.eng.imgs.put(key, b)
	return b
}

func isDataURI(s string) bool {
	return len(s) >= 5 && strings.EqualFold(s[:5], "data:")
}

func rnd(v float32) int { return int(math.Round(float64(v))) }

// decodeDataImage decodes a data: URI image (cached).
func (c *ctx) decodeDataImage(uri string, w, h float32, col types.Color) []byte {
	uri = strings.TrimSpace(uri)
	iw, ih := rnd(w), rnd(h)
	return c.cached(imgKey('d', uri, iw, ih, col), func() []byte {
		b, ok := svg.DecodeDataURIImage(uri, iw, ih, col)
		if !ok {
			return nil
		}
		return b
	})
}

// rasterSVG rasterizes serialized SVG bytes to PNG (cached).
func (c *ctx) rasterSVG(xml []byte, w, h float32, col types.Color) []byte {
	iw, ih := rnd(w), rnd(h)
	return c.cached(imgKey('s', string(xml), iw, ih, col), func() []byte {
		b, _, _, err := svg.RasterizeSVG(xml, iw, ih, col)
		if err != nil {
			return nil
		}
		return b
	})
}

// isHTTPURL reports whether raw is an absolute http(s) URL with a host.
func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	sch := strings.ToLower(u.Scheme)
	return (sch == "http" || sch == "https") && u.Host != ""
}

// ---------------------------------------------------------------- SVG serialization

func escAttr(sb *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			sb.WriteString("&amp;")
		case '"':
			sb.WriteString("&quot;")
		case '<':
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		default:
			sb.WriteByte(s[i])
		}
	}
}

func escText(sb *strings.Builder, s string) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			sb.WriteString("&amp;")
		case '<':
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		default:
			sb.WriteByte(s[i])
		}
	}
}

// effectiveSVGColor returns the color to pass as currentColor when rasterizing
// an SVG: explicit CSS fill (when not none), falling back to CSS color.
func effectiveSVGColor(cs *css.ComputedStyle) types.Color {
	if cs == nil {
		return types.Color{A: 255}
	}
	if cs.FillSet && !cs.FillNone {
		return cs.Fill
	}
	return cs.Color
}

func svgHexColor(c types.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// serializeSVG writes the <svg> subtree rooted at id back to XML, injecting
// computed CSS fill/stroke attributes when not already specified in XML.
func serializeSVG(doc *dom.Document, st *css.StyleTree, id dom.NodeID) []byte {
	var sb strings.Builder
	var rec func(id dom.NodeID, root, ancXMLFill, ancXMLStroke bool, parentCS *css.ComputedStyle)
	rec = func(id dom.NodeID, root, ancXMLFill, ancXMLStroke bool, parentCS *css.ComputedStyle) {
		n := &doc.Nodes[id]
		if n.Removed {
			return
		}
		switch n.Type {
		case dom.TextNode:
			escText(&sb, n.Data)
		case dom.ElementNode:
			name := doc.TagName(id)
			if name == "" {
				name = "g"
			}
			var cs *css.ComputedStyle
			if st != nil {
				cs = st.Style(id)
			}
			sb.WriteByte('<')
			sb.WriteString(name)
			hasNS := false
			hasFillAttr := false
			hasStrokeAttr := false
			for _, a := range n.Attrs {
				if strings.EqualFold(a.Name, "xmlns") {
					hasNS = true
				} else if strings.EqualFold(a.Name, "fill") {
					hasFillAttr = true
				} else if strings.EqualFold(a.Name, "stroke") {
					hasStrokeAttr = true
				}
				sb.WriteByte(' ')
				sb.WriteString(a.Name)
				sb.WriteString(`="`)
				escAttr(&sb, a.Value)
				sb.WriteByte('"')
			}
			if root && !hasNS {
				sb.WriteString(` xmlns="http://www.w3.org/2000/svg"`)
			}
			if cs != nil {
				if !hasFillAttr {
					ownFill := parentCS != nil && (cs.FillSet != parentCS.FillSet || cs.FillNone != parentCS.FillNone || cs.Fill != parentCS.Fill)
					if !ancXMLFill || ownFill {
						if cs.FillNone {
							sb.WriteString(` fill="none"`)
						} else if cs.FillSet {
							sb.WriteString(` fill="`)
							sb.WriteString(svgHexColor(cs.Fill))
							sb.WriteByte('"')
						}
					}
				}
				if !hasStrokeAttr {
					ownStroke := parentCS != nil && (cs.StrokeSet != parentCS.StrokeSet || cs.StrokeNone != parentCS.StrokeNone || cs.Stroke != parentCS.Stroke)
					if !ancXMLStroke || ownStroke {
						if cs.StrokeNone {
							sb.WriteString(` stroke="none"`)
						} else if cs.StrokeSet {
							sb.WriteString(` stroke="`)
							sb.WriteString(svgHexColor(cs.Stroke))
							sb.WriteByte('"')
						}
					}
				}
			}
			sb.WriteByte('>')
			nextAncFill := ancXMLFill || hasFillAttr
			nextAncStroke := ancXMLStroke || hasStrokeAttr
			for ch := n.FirstChild; ch != dom.NoNode; ch = doc.Nodes[ch].NextSibling {
				rec(ch, false, nextAncFill, nextAncStroke, cs)
			}
			sb.WriteString("</")
			sb.WriteString(name)
			sb.WriteByte('>')
		}
	}
	rec(id, true, false, false, nil)
	return []byte(sb.String())
}
