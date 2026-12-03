package webkit

import (
	"bytes"
	"embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"
)

//go:embed assets/icons/*.png
var iconAssetsFS embed.FS

// IconName identifies one of Cobalt's embedded 64x64 transparent monochrome PNG icons.
type IconName string

const (
	IconSidebar IconName = "sidebar"
	IconBack    IconName = "back"
	IconForward IconName = "forward"
	IconReload  IconName = "reload"
	IconClose   IconName = "close"
	IconPlus    IconName = "plus"
	IconPin     IconName = "pin"
	IconPoison  IconName = "poison"
	IconMods    IconName = "mods"
	IconSpeed   IconName = "speed"
	IconHome    IconName = "home"
	IconSearch  IconName = "search"
)

var (
	// IconColorMuted is the calm muted white used for default sidebar icons.
	IconColorMuted = color.NRGBA{R: 0xC4, G: 0xD3, B: 0xE3, A: 0xEE}
	// IconColorBright is crisp frosted white for active/hovered controls.
	IconColorBright = color.NRGBA{R: 0xF0, G: 0xF6, B: 0xFC, A: 0xFF}
	// IconColorCyan is the subtle cyan accent used for active Data Poisoning indicators.
	IconColorCyan = color.NRGBA{R: 0x38, G: 0xBD, B: 0xF8, A: 0xFF}
	// IconColorSubtle is a softer tone for secondary metadata/fallback glyphs.
	IconColorSubtle = color.NRGBA{R: 0x94, G: 0xA8, B: 0xBE, A: 0xD8}
)

type tintedPNGKey struct {
	name IconName
	col  color.NRGBA
}

var (
	iconCacheMu    sync.Mutex
	iconMaskCache  = make(map[IconName]*image.NRGBA, 12)
	tintedPNGCache = make(map[tintedPNGKey][]byte, 32)
)

// RawIconPNG returns the unmodified embedded PNG bytes for name, if present.
func RawIconPNG(name IconName) ([]byte, bool) {
	data, err := iconAssetsFS.ReadFile("assets/icons/" + string(name) + ".png")
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

// TintedIconPNG returns PNG bytes of the embedded monochrome icon alpha mask tinted to col.
// Results are cached in memory for zero-overhead GTK texture creation.
func TintedIconPNG(name IconName, col color.NRGBA) ([]byte, bool) {
	key := tintedPNGKey{name: name, col: col}
	iconCacheMu.Lock()
	if cached, ok := tintedPNGCache[key]; ok {
		iconCacheMu.Unlock()
		return cached, true
	}
	mask, ok := iconMaskCache[name]
	iconCacheMu.Unlock()

	if !ok {
		raw, found := RawIconPNG(name)
		if !found {
			return nil, false
		}
		decoded, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, false
		}
		b := decoded.Bounds()
		nrgba, isNRGBA := decoded.(*image.NRGBA)
		if !isNRGBA || b.Min != (image.Point{}) {
			nrgba = image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(nrgba, nrgba.Bounds(), decoded, b.Min, draw.Src)
		}
		mask = nrgba
		iconCacheMu.Lock()
		iconMaskCache[name] = mask
		iconCacheMu.Unlock()
	}

	b := mask.Bounds()
	w, h := b.Dx(), b.Dy()
	tinted := image.NewNRGBA(image.Rect(0, 0, w, h))
	srcPix := mask.Pix
	dstPix := tinted.Pix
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
			dstPix[di] = col.R
			dstPix[di+1] = col.G
			dstPix[di+2] = col.B
			dstPix[di+3] = a
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, tinted); err != nil {
		return nil, false
	}
	out := buf.Bytes()

	iconCacheMu.Lock()
	tintedPNGCache[key] = out
	iconCacheMu.Unlock()
	return out, true
}
