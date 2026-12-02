package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"sync/atomic"
	"testing"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func TestSecurity_PageInitiatedNavigationBlocksPrivilegedSchemes(t *testing.T) {
	// Untrusted web origin must never navigate to cobalt://, file:, javascript:, or data:.
	for _, bad := range []string{
		"cobalt://poison",
		"cobalt://mods",
		"cobalt://about",
		"COBALT://POISON",
		"about:blank",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"data:text/html,<h1>x</h1>",
	} {
		if AllowPageInitiatedNavigation("https://evil.test/page", bad) {
			t.Fatalf("web page allowed to navigate to privileged/disallowed URL %q", bad)
		}
	}
	if !AllowPageInitiatedNavigation("https://evil.test/page", "https://good.test/next") {
		t.Fatal("web-to-web navigation should be allowed")
	}
	if !AllowPageInitiatedNavigation("cobalt://home", "cobalt://poison") {
		t.Fatal("internal-to-internal navigation should remain allowed")
	}

	// End-to-end check on BrowserApp: navigateFromPage and submitForm block cobalt:// from web page,
	// while trusted user omnibox Navigate("cobalt://poison") still succeeds.
	app := NewApp(config.Default(), nil, nil, nil)
	defer app.Close()
	app.Navigate("https://evil.test/")
	app.navigateFromPage("cobalt://poison")
	if got := app.State().CurrentTab().Page.URL; got != "https://evil.test/" {
		t.Fatalf("navigateFromPage escaped to %q", got)
	}
	app.submitForm("cobalt://mods", "GET", map[string]string{"x": "1"})
	if got := app.State().CurrentTab().Page.URL; got != "https://evil.test/" {
		t.Fatalf("submitForm escaped to %q", got)
	}
	// Trusted user omnibox navigation to cobalt://poison must still work.
	app.Navigate("cobalt://poison")
	if got := app.State().CurrentTab().Page.URL; got != "cobalt://poison" {
		t.Fatalf("omnibox Navigate to cobalt://poison failed: got %q", got)
	}
}

// buildFakePNGHeader constructs a minimal PNG byte stream whose IHDR claims w x h pixels.
func buildFakePNGHeader(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	var chunk bytes.Buffer
	chunk.WriteString("IHDR")
	chunk.Write(ihdr)
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(ihdr)))
	buf.Write(chunk.Bytes())
	_ = binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(chunk.Bytes()))
	return buf.Bytes()
}

func TestSecurity_ImageCacheRejectsPixelBomb(t *testing.T) {
	cache := NewImageCache(nil, nil)
	bomb := buildFakePNGHeader(65535, 65535)
	if _, _, ok := cache.DecodeBytes("bomb", bomb); ok {
		t.Fatal("65535x65535 pixel bomb PNG should have been rejected before decoding")
	}
}

type countingNetClient struct {
	calls atomic.Int64
}

func (c *countingNetClient) Fetch(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
	c.calls.Add(1)
	return &types.FetchResponse{StatusCode: 200}, nil
}
func (c *countingNetClient) Identity() types.FirefoxIdentity           { return types.FirefoxIdentity{} }
func (c *countingNetClient) PoisonStats() types.PoisonStats            { return types.PoisonStats{} }
func (c *countingNetClient) SetPoisoningEnabled(bool)                  {}
func (c *countingNetClient) IsPoisoningEnabled() bool                  { return true }
func (c *countingNetClient) TriggerDecoyBurst(context.Context) error   { return nil }
func (c *countingNetClient) Close() error                              { return nil }

func TestSecurity_ImageCacheRejectsNonWebSchemes(t *testing.T) {
	nc := &countingNetClient{}
	cache := NewImageCache(nc, nil)
	for _, bad := range []string{"cobalt://poison", "file:///etc/passwd", "javascript:alert(1)", "data:image/png;base64,AA=="} {
		cache.GetOrFetch(context.Background(), bad)
	}
	if nc.calls.Load() != 0 {
		t.Fatalf("ImageCache fetched disallowed scheme URL (%d calls)", nc.calls.Load())
	}
}
