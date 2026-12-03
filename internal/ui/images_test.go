package ui

import (
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/types"
)

type acceptCapturingNet struct {
	*mockNet
	mu      sync.Mutex
	accepts map[string]string
}

func (a *acceptCapturingNet) Fetch(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
	a.mu.Lock()
	if a.accepts == nil {
		a.accepts = map[string]string{}
	}
	a.accepts[req.URL] = req.Accept
	a.mu.Unlock()
	return a.mockNet.Fetch(ctx, req)
}

func TestImageCacheBraveStyleSVGWebPAndHeaders(t *testing.T) {
	// 1. Minimal valid 1x1 WebP (same test fixture as internal/svg).
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if err != nil {
		t.Fatal(err)
	}
	// 2. Brave-logo-style SVG with trailing <defs><linearGradient id="a"> after <path fill="url(#a)"/>.
	braveLogoSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="129" height="40" fill="none" viewBox="0 0 129 40">` +
		`<path fill="url(#a)" d="M0 0 H35 V40 H0 Z"/>` +
		`<path fill="#f3f5f7" d="M43 10 H125 V30 H43 Z"/>` +
		`<defs><linearGradient id="a" x1="0" x2="35" y1="20" y2="20" gradientUnits="userSpaceOnUse">` +
		`<stop stop-color="#ff5601"/><stop offset="1" stop-color="#ff1f01"/>` +
		`</linearGradient></defs></svg>`)

	n := &acceptCapturingNet{mockNet: newMockNet()}
	n.pages["https://cdn.brave.test/brave-logo-dark.svg"] = &types.FetchResponse{
		StatusCode:  200,
		ContentType: "image/svg+xml",
		Body:        braveLogoSVG,
	}
	n.pages["https://imgs.brave.test/thumb.webp"] = &types.FetchResponse{
		StatusCode:  200,
		ContentType: "image/webp",
		Body:        webpBytes,
	}
	n.pages["https://cdn.brave.test/proto-rel.png"] = &types.FetchResponse{
		StatusCode:  200,
		ContentType: "image/png",
		Body:        testPNG(t),
	}

	ready := make(chan struct{}, 8)
	c := NewImageCache(n, func() { ready <- struct{}{} })

	waitReady := func(label string) {
		t.Helper()
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s", label)
		}
	}

	// Fetch Brave-style SVG logo.
	if _, _, ok := c.GetOrFetch(context.Background(), "https://cdn.brave.test/brave-logo-dark.svg"); ok {
		t.Fatal("expected initial async miss for brave logo SVG")
	}
	waitReady("brave-logo-dark.svg")
	if _, sz, ok := c.GetOrFetch(context.Background(), "https://cdn.brave.test/brave-logo-dark.svg"); !ok || sz != image.Pt(129, 40) {
		t.Fatalf("brave logo SVG: ok=%v sz=%v, want 129x40", ok, sz)
	}

	// Fetch WebP thumbnail.
	if _, _, ok := c.GetOrFetch(context.Background(), "https://imgs.brave.test/thumb.webp"); ok {
		t.Fatal("expected initial async miss for webp")
	}
	waitReady("thumb.webp")
	if _, sz, ok := c.GetOrFetch(context.Background(), "https://imgs.brave.test/thumb.webp"); !ok || sz.X != 1 || sz.Y != 1 {
		t.Fatalf("webp thumbnail: ok=%v sz=%v, want 1x1", ok, sz)
	}

	// Fetch protocol-relative image URL ("//cdn.brave.test/proto-rel.png").
	if _, _, ok := c.GetOrFetch(context.Background(), "//cdn.brave.test/proto-rel.png"); ok {
		t.Fatal("expected initial async miss for protocol-relative PNG")
	}
	waitReady("proto-rel.png")
	if _, sz, ok := c.GetOrFetch(context.Background(), "//cdn.brave.test/proto-rel.png"); !ok || sz != image.Pt(2, 2) {
		t.Fatalf("protocol-relative PNG: ok=%v sz=%v, want 2x2", ok, sz)
	}

	// Verify Accept headers never advertise undecodable image/avif.
	n.mu.Lock()
	defer n.mu.Unlock()
	for u, acc := range n.accepts {
		if strings.Contains(strings.ToLower(acc), "image/avif") {
			t.Errorf("request to %s advertised image/avif in Accept: %q", u, acc)
		}
		if !strings.Contains(acc, "image/webp") || !strings.Contains(acc, "image/svg+xml") {
			t.Errorf("request to %s missing expected formats in Accept: %q", u, acc)
		}
	}
}

func TestDecodeBoundedMonochromeSVGUsesVisibleNeutralColor(t *testing.T) {
	// Monochrome SVG omitting fill (must NOT default to invisible black #000000).
	monoSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12"><rect width="12" height="12"/></svg>`)
	img, err := decodeBounded(monoSVG)
	if err != nil {
		t.Fatalf("decodeBounded mono SVG: %v", err)
	}
	c := color.NRGBAModel.Convert(img.At(6, 6)).(color.NRGBA)
	if c.A != 255 || c.R != defaultSVGColor.R || c.G != defaultSVGColor.G || c.B != defaultSVGColor.B {
		t.Fatalf("monochrome SVG pixel = %v, want neutral %v", c, defaultSVGColor)
	}

	// SVG preceded by a long XML comment (> 1024 bytes) must still be detected by looksLikeSVG.
	longComment := "<!-- " + strings.Repeat("license ", 200) + "-->\n"
	commentedSVG := append([]byte(longComment), monoSVG...)
	if !looksLikeSVG(commentedSVG) {
		t.Fatal("looksLikeSVG should detect SVG after long XML comment")
	}
	if _, err := decodeBounded(commentedSVG); err != nil {
		t.Fatalf("decodeBounded commented SVG: %v", err)
	}
}
