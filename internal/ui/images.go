package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"gioui.org/op/paint"
	"github.com/cinderflaer/cobalt/internal/svg"
	"github.com/cinderflaer/cobalt/internal/types"
	_ "golang.org/x/image/webp"
)

const (
	maxCachedImages = 128
	// Decode limits: reject pixel bombs from the header before allocating pixels.
	maxImageInputBytes = 20 << 20
	maxImageDimension  = 16384
	maxImagePixels     = 16 << 20 // 16 Mpx (~64 MiB RGBA)
	maxCacheBytes      = 256 << 20
	maxFailedEntries   = 4096
	maxInflightImages  = 32

	// ICO-specific security limits.
	maxICOEntries   = 64
	maxICODimension = 512
)

// defaultSVGColor is a neutral mid-tone used only when a standalone SVG (fetched via
// URL or data: URI without CSS color context) omits explicit fill colors or uses currentColor.
// Visible on both dark and light page backgrounds while preserving all explicit SVG fills.
var defaultSVGColor = types.Color{R: 0x94, G: 0xa3, B: 0xb8, A: 255}

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// normalizeImageURL trims whitespace and upgrades protocol-relative URLs ("//host/path")
// to "https://host/path". Other URLs (including data: URIs) are returned trimmed.
func normalizeImageURL(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	return s
}

// isICO reports whether data starts with the standard Windows ICO magic (00 00 01 00).
func isICO(data []byte) bool {
	return len(data) >= 6 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00
}

// looksLikeSVG reports whether data appears to be an SVG XML document.
func looksLikeSVG(data []byte) bool {
	trimmed := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	trimmed = bytes.TrimLeft(trimmed, " \t\r\n")
	if len(trimmed) < 4 || trimmed[0] != '<' {
		return false
	}
	probeLen := len(trimmed)
	if probeLen > 4096 {
		probeLen = 4096
	}
	probe := strings.ToLower(string(trimmed[:probeLen]))
	if strings.HasPrefix(probe, "<svg") && (len(probe) == 4 || probe[4] == ' ' || probe[4] == '>' || probe[4] == '/' || probe[4] == '\t' || probe[4] == '\n' || probe[4] == '\r') {
		return true
	}
	if strings.HasPrefix(probe, "<?xml") || strings.HasPrefix(probe, "<!--") || strings.HasPrefix(probe, "<!doctype svg") {
		return strings.Contains(probe, "<svg")
	}
	return false
}

// decodeBounded decodes data only if its declared dimensions are sane.
// Supports PNG, JPEG, GIF, WebP, SVG (via internal/svg), and Windows ICO (PNG-encoded and BMP DIB).
func decodeBounded(data []byte) (image.Image, error) {
	if len(data) == 0 {
		return nil, errors.New("image: empty input")
	}
	if len(data) > maxImageInputBytes {
		return nil, errors.New("image: input too large")
	}
	if isICO(data) {
		return decodeICOBounded(data)
	}
	if looksLikeSVG(data) {
		pngBytes, _, _, err := svg.RasterizeSVG(data, 0, 0, defaultSVGColor)
		if err != nil {
			return nil, err
		}
		return decodeStandardBounded(pngBytes, maxImageDimension)
	}
	return decodeStandardBounded(data, maxImageDimension)
}

func decodeStandardBounded(data []byte, maxDim int) (image.Image, error) {
	if maxDim <= 0 || maxDim > maxImageDimension {
		maxDim = maxImageDimension
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxDim || cfg.Height > maxDim ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, errors.New("image: dimensions exceed limit")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

type icoCandidate struct {
	width  int
	height int
	bpp    int
	offset uint64
	size   uint64
	isPNG  bool
	score  int
}

// decodeICOBounded safely decodes a Windows .ico container, selecting the crispest
// icon entry (preferring 32x32/48x48 and highest bit depth) within strict bounds.
func decodeICOBounded(data []byte) (image.Image, error) {
	if !isICO(data) {
		return nil, errors.New("ico: invalid header")
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count == 0 || count > maxICOEntries {
		return nil, errors.New("ico: invalid entry count")
	}
	dirEnd := uint64(6 + count*16)
	if uint64(len(data)) < dirEnd {
		return nil, errors.New("ico: truncated directory")
	}

	candidates := make([]icoCandidate, 0, count)
	dataLen := uint64(len(data))
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(data[off])
		if w == 0 {
			w = 256
		}
		h := int(data[off+1])
		if h == 0 {
			h = 256
		}
		if w <= 0 || h <= 0 || w > maxICODimension || h > maxICODimension {
			continue
		}
		bpp := int(binary.LittleEndian.Uint16(data[off+6 : off+8]))
		resSize := uint64(binary.LittleEndian.Uint32(data[off+8 : off+12]))
		resOff := uint64(binary.LittleEndian.Uint32(data[off+12 : off+16]))
		if resSize == 0 || resOff < dirEnd || resOff > dataLen || resSize > dataLen-resOff {
			continue
		}
		payload := data[resOff : resOff+resSize]
		isPNG := len(payload) >= 8 && bytes.Equal(payload[:8], pngSignature)
		effBPP := bpp
		if isPNG && effBPP < 32 {
			effBPP = 32
		}
		candidates = append(candidates, icoCandidate{
			width:  w,
			height: h,
			bpp:    effBPP,
			offset: resOff,
			size:   resSize,
			isPNG:  isPNG,
			score:  icoEntryScore(w, h, effBPP, isPNG),
		})
	}
	if len(candidates) == 0 {
		return nil, errors.New("ico: no valid icon entries")
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	var lastErr error
	for _, cand := range candidates {
		payload := data[cand.offset : cand.offset+cand.size]
		var (
			img image.Image
			err error
		)
		if cand.isPNG {
			img, err = decodeStandardBounded(payload, maxICODimension)
		} else {
			img, err = decodeICODIB(payload)
		}
		if err == nil && img != nil {
			return img, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("ico: failed to decode entries")
	}
	return nil, lastErr
}

func icoEntryScore(w, h, bpp int, isPNG bool) int {
	dim := w
	if h < dim {
		dim = h
	}
	score := 0
	switch {
	case dim == 32:
		score += 120
	case dim == 48:
		score += 115
	case dim == 64:
		score += 105
	case dim > 32 && dim <= 128:
		score += 95
	case dim >= 24 && dim < 32:
		score += 85
	case dim == 256:
		score += 75
	case dim == 16:
		score += 60
	default:
		score += 30
	}
	if w == h {
		score += 10
	}
	if bpp > 32 {
		bpp = 32
	}
	score += bpp
	if isPNG {
		score += 4
	}
	return score
}

// decodeICODIB decodes an uncompressed Windows BITMAPINFOHEADER DIB stored inside an ICO entry.
func decodeICODIB(payload []byte) (image.Image, error) {
	if len(payload) < 40 {
		return nil, errors.New("ico: DIB header too short")
	}
	hdrSize := binary.LittleEndian.Uint32(payload[0:4])
	if hdrSize < 40 || hdrSize > 128 || uint64(hdrSize) > uint64(len(payload)) {
		return nil, errors.New("ico: unsupported DIB header size")
	}
	biWidth := int32(binary.LittleEndian.Uint32(payload[4:8]))
	biHeight := int32(binary.LittleEndian.Uint32(payload[8:12]))
	biPlanes := binary.LittleEndian.Uint16(payload[12:14])
	biBitCount := binary.LittleEndian.Uint16(payload[14:16])
	biCompression := binary.LittleEndian.Uint32(payload[16:20])
	biClrUsed := binary.LittleEndian.Uint32(payload[32:36])

	if biWidth <= 0 || biHeight == 0 || (biPlanes != 0 && biPlanes != 1) || biCompression != 0 {
		return nil, errors.New("ico: unsupported DIB parameters")
	}
	topDown := biHeight < 0
	absH := int64(biHeight)
	if absH < 0 {
		absH = -absH
	}
	w := int(biWidth)
	// ICO DIB height includes both the XOR color bitmap and the 1bpp AND transparency mask.
	h := int(absH / 2)
	if w <= 0 || h <= 0 || w > maxICODimension || h > maxICODimension || int64(w)*int64(h) > maxImagePixels {
		return nil, errors.New("ico: DIB dimensions exceed limit")
	}

	switch biBitCount {
	case 1, 4, 8, 24, 32:
	default:
		return nil, errors.New("ico: unsupported DIB bit depth")
	}

	var palette []color.NRGBA
	palBytes := uint64(0)
	if biBitCount <= 8 {
		palCount := int(biClrUsed)
		if palCount == 0 {
			palCount = 1 << biBitCount
		}
		if palCount > 256 {
			return nil, errors.New("ico: palette exceeds limit")
		}
		palBytes = uint64(palCount) * 4
		if uint64(hdrSize)+palBytes > uint64(len(payload)) {
			return nil, errors.New("ico: truncated palette")
		}
		palette = make([]color.NRGBA, palCount)
		base := int(hdrSize)
		for i := 0; i < palCount; i++ {
			p := base + i*4
			palette[i] = color.NRGBA{
				R: payload[p+2],
				G: payload[p+1],
				B: payload[p],
				A: 0xFF,
			}
		}
	} else if biClrUsed > 0 {
		if biClrUsed > 256 {
			return nil, errors.New("ico: color table exceeds limit")
		}
		palBytes = uint64(biClrUsed) * 4
		if uint64(hdrSize)+palBytes > uint64(len(payload)) {
			return nil, errors.New("ico: truncated color table")
		}
	}

	xorOff := uint64(hdrSize) + palBytes
	xorStride := uint64(((w*int(biBitCount) + 31) / 32) * 4)
	xorSize := xorStride * uint64(h)
	if xorOff > uint64(len(payload)) || xorSize > uint64(len(payload))-xorOff {
		return nil, errors.New("ico: truncated XOR pixel data")
	}
	xorData := payload[xorOff : xorOff+xorSize]

	andOff := xorOff + xorSize
	andStride := uint64(((w + 31) / 32) * 4)
	andSize := andStride * uint64(h)
	var andData []byte
	if andOff <= uint64(len(payload)) && andSize <= uint64(len(payload))-andOff {
		andData = payload[andOff : andOff+andSize]
	}

	andTransparent := func(rowIdx, x int) bool {
		if len(andData) == 0 {
			return false
		}
		b := andData[uint64(rowIdx)*andStride+uint64(x/8)]
		return ((b >> uint(7-(x%8))) & 1) != 0
	}

	useAlpha32 := false
	if biBitCount == 32 {
		for rowIdx := 0; rowIdx < h && !useAlpha32; rowIdx++ {
			row := xorData[uint64(rowIdx)*xorStride:]
			for x := 0; x < w; x++ {
				if row[x*4+3] != 0 {
					useAlpha32 = true
					break
				}
			}
		}
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for rowIdx := 0; rowIdx < h; rowIdx++ {
		dstY := h - 1 - rowIdx
		if topDown {
			dstY = rowIdx
		}
		row := xorData[uint64(rowIdx)*xorStride:]
		for x := 0; x < w; x++ {
			var c color.NRGBA
			switch biBitCount {
			case 32:
				p := x * 4
				a := row[p+3]
				if !useAlpha32 {
					if andTransparent(rowIdx, x) {
						a = 0
					} else {
						a = 0xFF
					}
				}
				c = color.NRGBA{R: row[p+2], G: row[p+1], B: row[p], A: a}
			case 24:
				p := x * 3
				a := uint8(0xFF)
				if andTransparent(rowIdx, x) {
					a = 0
				}
				c = color.NRGBA{R: row[p+2], G: row[p+1], B: row[p], A: a}
			case 8:
				idx := int(row[x])
				if idx < len(palette) {
					c = palette[idx]
				}
				if andTransparent(rowIdx, x) {
					c.A = 0
				}
			case 4:
				b := row[x/2]
				var idx int
				if x%2 == 0 {
					idx = int((b >> 4) & 0x0F)
				} else {
					idx = int(b & 0x0F)
				}
				if idx < len(palette) {
					c = palette[idx]
				}
				if andTransparent(rowIdx, x) {
					c.A = 0
				}
			case 1:
				idx := int((row[x/8] >> uint(7-(x%8))) & 1)
				if idx < len(palette) {
					c = palette[idx]
				}
				if andTransparent(rowIdx, x) {
					c.A = 0
				}
			}
			img.SetNRGBA(x, dstY, c)
		}
	}
	return img, nil
}

// OriginFaviconURL returns the origin's default /favicon.ico URL for an http(s) URL.
func OriginFaviconURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	sch := strings.ToLower(u.Scheme)
	if (sch != "http" && sch != "https") || u.Host == "" {
		return ""
	}
	return (&url.URL{Scheme: sch, Host: u.Host, Path: "/favicon.ico"}).String()
}

type cachedImage struct {
	op   paint.ImageOp
	size image.Point
}

// ImageCache is a thread-safe bounded cache of decoded images.
type ImageCache struct {
	mu        sync.Mutex
	net       types.NetClient
	onReady   func()
	items     map[string]cachedImage
	order     []string
	bytesUsed int64
	inflight  map[string]bool
	failed    map[string]bool
}

// NewImageCache creates an image cache; onReady is invoked after async loads complete.
func NewImageCache(netClient types.NetClient, onReady func()) *ImageCache {
	return &ImageCache{
		net:      netClient,
		onReady:  onReady,
		items:    map[string]cachedImage{},
		inflight: map[string]bool{},
		failed:   map[string]bool{},
	}
}

func (c *ImageCache) store(key string, ci cachedImage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cost := int64(ci.size.X) * int64(ci.size.Y) * 4
	if old, ok := c.items[key]; ok {
		c.bytesUsed -= int64(old.size.X) * int64(old.size.Y) * 4
	} else {
		c.order = append(c.order, key)
	}
	c.items[key] = ci
	c.bytesUsed += cost
	for len(c.order) > 1 && (len(c.order) > maxCachedImages || c.bytesUsed > maxCacheBytes) {
		if old, ok := c.items[c.order[0]]; ok {
			c.bytesUsed -= int64(old.size.X) * int64(old.size.Y) * 4
		}
		delete(c.items, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *ImageCache) markFailedLocked(key string) {
	if len(c.failed) >= maxFailedEntries {
		c.failed = map[string]bool{}
	}
	c.failed[key] = true
}

func (c *ImageCache) lookup(key string) (cachedImage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ci, ok := c.items[key]
	return ci, ok
}

// HasFailed reports whether key previously failed to fetch or decode.
func (c *ImageCache) HasFailed(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failed[key]
}

// DecodeBytes decodes (or returns the cached) image for key.
func (c *ImageCache) DecodeBytes(key string, data []byte) (paint.ImageOp, image.Point, bool) {
	if ci, ok := c.lookup(key); ok {
		return ci.op, ci.size, true
	}
	c.mu.Lock()
	bad := c.failed[key]
	c.mu.Unlock()
	if bad || len(data) == 0 {
		return paint.ImageOp{}, image.Point{}, false
	}
	img, err := decodeBounded(data)
	if err != nil {
		c.mu.Lock()
		c.markFailedLocked(key)
		c.mu.Unlock()
		return paint.ImageOp{}, image.Point{}, false
	}
	ci := cachedImage{op: paint.NewImageOp(img), size: img.Bounds().Size()}
	c.store(key, ci)
	return ci.op, ci.size, true
}

func (c *ImageCache) fetchAndDecode(ctx context.Context, imgURL string) (cachedImage, bool) {
	imgURL = normalizeImageURL(imgURL)
	if !IsWebURL(imgURL) || c.net == nil {
		return cachedImage{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	resp, err := c.net.Fetch(fctx, &types.FetchRequest{
		URL:           imgURL,
		Method:        "GET",
		Accept:        "image/webp,image/png,image/jpeg,image/gif,image/svg+xml,image/x-icon,image/vnd.microsoft.icon,*/*;q=0.8",
		IsSubresource: true,
		Timeout:       8 * time.Second,
	})
	if err != nil || resp == nil || resp.StatusCode >= 400 || len(resp.Body) == 0 {
		return cachedImage{}, false
	}
	img, err := decodeBounded(resp.Body)
	if err != nil {
		return cachedImage{}, false
	}
	return cachedImage{op: paint.NewImageOp(img), size: img.Bounds().Size()}, true
}

// GetOrFetch returns a cached image or starts an async fetch.
func (c *ImageCache) GetOrFetch(ctx context.Context, imgURL string) (paint.ImageOp, image.Point, bool) {
	normalized := normalizeImageURL(imgURL)
	if ci, ok := c.lookup(normalized); ok {
		return ci.op, ci.size, true
	}
	// Support inline data:image/* (including data:image/svg+xml) URIs synchronously without network I/O.
	if len(normalized) >= 5 && strings.EqualFold(normalized[:5], "data:") {
		c.mu.Lock()
		bad := c.failed[normalized]
		c.mu.Unlock()
		if bad {
			return paint.ImageOp{}, image.Point{}, false
		}
		if decoded, ok := svg.DecodeDataURIImage(normalized, 0, 0, defaultSVGColor); ok {
			if img, err := decodeBounded(decoded); err == nil {
				ci := cachedImage{op: paint.NewImageOp(img), size: img.Bounds().Size()}
				c.store(normalized, ci)
				return ci.op, ci.size, true
			}
		}
		c.mu.Lock()
		c.markFailedLocked(normalized)
		c.mu.Unlock()
		return paint.ImageOp{}, image.Point{}, false
	}
	// Subresources may only be fetched over http(s): never cobalt://, file:, javascript:.
	if !IsWebURL(normalized) {
		return paint.ImageOp{}, image.Point{}, false
	}
	c.mu.Lock()
	if normalized == "" || c.net == nil || c.inflight[normalized] || c.failed[normalized] || len(c.inflight) >= maxInflightImages {
		c.mu.Unlock()
		return paint.ImageOp{}, image.Point{}, false
	}
	c.inflight[normalized] = true
	c.mu.Unlock()

	go func() {
		ci, ok := c.fetchAndDecode(ctx, normalized)
		if ok {
			c.store(normalized, ci)
		}
		c.mu.Lock()
		delete(c.inflight, normalized)
		if !ok {
			c.markFailedLocked(normalized)
		}
		c.mu.Unlock()
		if c.onReady != nil {
			c.onReady()
		}
	}()
	return paint.ImageOp{}, image.Point{}, false
}

// GetOrFetchFavicon returns a cached website favicon or asynchronously fetches it over http(s).
// If the page-declared faviconURL fails to fetch or decode (e.g., SVG), it automatically tries
// the page origin's /favicon.ico fallback once.
func (c *ImageCache) GetOrFetchFavicon(ctx context.Context, faviconURL, pageURL string) (paint.ImageOp, image.Point, bool) {
	if c == nil {
		return paint.ImageOp{}, image.Point{}, false
	}
	primary := ""
	fallback := OriginFaviconURL(pageURL)
	normFav := normalizeImageURL(faviconURL)
	if IsWebURL(normFav) {
		primary = normFav
		if fallback == primary {
			fallback = ""
		}
	} else {
		primary = fallback
		fallback = ""
	}
	if primary == "" {
		return paint.ImageOp{}, image.Point{}, false
	}
	if ci, ok := c.lookup(primary); ok {
		return ci.op, ci.size, true
	}
	if fallback != "" {
		if ci, ok := c.lookup(fallback); ok {
			return ci.op, ci.size, true
		}
	}

	c.mu.Lock()
	if c.net == nil {
		c.mu.Unlock()
		return paint.ImageOp{}, image.Point{}, false
	}
	if c.failed[primary] {
		if fallback == "" || c.failed[fallback] || c.inflight[fallback] || len(c.inflight) >= maxInflightImages {
			c.mu.Unlock()
			return paint.ImageOp{}, image.Point{}, false
		}
		c.inflight[fallback] = true
		c.mu.Unlock()
		go func() {
			ci, ok := c.fetchAndDecode(ctx, fallback)
			if ok {
				c.store(fallback, ci)
			}
			c.mu.Lock()
			delete(c.inflight, fallback)
			if !ok {
				c.markFailedLocked(fallback)
			}
			c.mu.Unlock()
			if c.onReady != nil {
				c.onReady()
			}
		}()
		return paint.ImageOp{}, image.Point{}, false
	}
	if c.inflight[primary] || len(c.inflight) >= maxInflightImages {
		c.mu.Unlock()
		return paint.ImageOp{}, image.Point{}, false
	}
	c.inflight[primary] = true
	c.mu.Unlock()

	go func() {
		ci, ok := c.fetchAndDecode(ctx, primary)
		if ok {
			c.store(primary, ci)
			c.mu.Lock()
			delete(c.inflight, primary)
			c.mu.Unlock()
			if c.onReady != nil {
				c.onReady()
			}
			return
		}

		tryFallback := false
		c.mu.Lock()
		delete(c.inflight, primary)
		c.markFailedLocked(primary)
		if fallback != "" && IsWebURL(fallback) && !c.failed[fallback] && !c.inflight[fallback] {
			if _, cached := c.items[fallback]; !cached {
				c.inflight[fallback] = true
				tryFallback = true
			}
		}
		c.mu.Unlock()

		if tryFallback {
			fci, fok := c.fetchAndDecode(ctx, fallback)
			if fok {
				c.store(fallback, fci)
			}
			c.mu.Lock()
			delete(c.inflight, fallback)
			if !fok {
				c.markFailedLocked(fallback)
			}
			c.mu.Unlock()
		}

		if c.onReady != nil {
			c.onReady()
		}
	}()
	return paint.ImageOp{}, image.Point{}, false
}

// Clear drops all cached images and failure records.
func (c *ImageCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = map[string]cachedImage{}
	c.order = nil
	c.bytesUsed = 0
	c.failed = map[string]bool{}
}
