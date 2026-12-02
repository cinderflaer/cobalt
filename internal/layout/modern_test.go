package layout

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strings"
	"sync"
	"testing"

	"github.com/cinderflaer/cobalt/internal/types"
)

func cmdsByOp(p *types.RenderedPage, op types.DrawOp) []types.DrawCmd {
	var out []types.DrawCmd
	for _, c := range p.DisplayList.Commands {
		if c.Op == op {
			out = append(out, c)
		}
	}
	return out
}

func hitsByKind(p *types.RenderedPage, kind types.HitKind) []types.HitRegion {
	var out []types.HitRegion
	for _, h := range p.DisplayList.HitRegions {
		if h.Kind == kind {
			out = append(out, h)
		}
	}
	return out
}

// ---------------------------------------------------------------- Inline SVG & Data-URI Images

func TestInlineSVGRasterizationAndSizing(t *testing.T) {
	html := `<body style="margin:0">
		<svg id="vb" viewBox="0 0 60 30" style="color:#e11d48"><rect width="60" height="30" fill="currentColor"/></svg>
		<svg id="one" viewBox="0 0 100 50" width="80"><circle cx="50" cy="25" r="20" fill="#2563eb"/></svg>
		<svg id="def"><rect width="32" height="32" fill="#10b981"/></svg>
	</body>`
	p := lay(t, html, 800)
	imgs := cmdsByOp(p, types.DrawImage)
	if len(imgs) != 3 {
		t.Fatalf("expected 3 DrawImage commands for 3 inline SVGs, got %d", len(imgs))
	}

	// 1) viewBox="0 0 60 30" -> 60x30 with currentColor (#e11d48)
	if !near(imgs[0].Rect.W, 60) || !near(imgs[0].Rect.H, 30) {
		t.Errorf("svg[0] rect = %.1fx%.1f, want 60x30", imgs[0].Rect.W, imgs[0].Rect.H)
	}
	decoded, err := png.Decode(bytes.NewReader(imgs[0].ImageBytes))
	if err != nil {
		t.Fatalf("svg[0] ImageBytes is not valid PNG: %v", err)
	}
	r, g, b, a := decoded.At(30, 15).RGBA()
	if r>>8 < 200 || g>>8 > 50 || b>>8 > 100 || a>>8 < 200 {
		t.Errorf("svg[0] center pixel RGBA=(%d,%d,%d,%d), expected currentColor #e11d48", r>>8, g>>8, b>>8, a>>8)
	}

	// 2) viewBox="0 0 100 50" width="80" -> aspect ratio preserved: 80x40
	if !near(imgs[1].Rect.W, 80) || !near(imgs[1].Rect.H, 40) {
		t.Errorf("svg[1] rect = %.1fx%.1f, want 80x40", imgs[1].Rect.W, imgs[1].Rect.H)
	}
	if len(imgs[1].ImageBytes) == 0 {
		t.Errorf("svg[1] missing rasterized PNG bytes")
	}

	// 3) no width/height/viewBox -> default 32x32
	if !near(imgs[2].Rect.W, 32) || !near(imgs[2].Rect.H, 32) {
		t.Errorf("svg[2] rect = %.1fx%.1f, want 32x32", imgs[2].Rect.W, imgs[2].Rect.H)
	}
}

func TestInlineSVGCachingAndConcurrency(t *testing.T) {
	eng := NewEngine()
	html := `<body style="margin:0"><svg width="24" height="24" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10" fill="#3b82f6"/></svg></body>`
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := eng.ParseAndLayout([]byte(html), "https://example.com/", nil, 800, nil)
			if err != nil {
				t.Errorf("ParseAndLayout failed: %v", err)
				return
			}
			imgs := cmdsByOp(p, types.DrawImage)
			if len(imgs) != 1 || len(imgs[0].ImageBytes) == 0 {
				t.Errorf("expected rasterized SVG image bytes")
			}
		}()
	}
	wg.Wait()

	eng.imgs.mu.RLock()
	entries := len(eng.imgs.m)
	eng.imgs.mu.RUnlock()
	if entries != 1 {
		t.Errorf("expected 1 cached SVG entry after repeated identical renders, got %d", entries)
	}
}

func TestImgDataURIAndObjectFit(t *testing.T) {
	rawSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"><rect width="20" height="20" fill="#f59e0b"/></svg>`
	dataURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(rawSVG))
	html := `<body style="margin:0">
		<img src="` + dataURI + `" style="width:40px;height:40px;object-fit:cover">
		<img src="/photo.jpg" style="width:100px;height:60px;object-fit:contain">
	</body>`
	p := lay(t, html, 800)
	imgs := cmdsByOp(p, types.DrawImage)
	if len(imgs) != 2 {
		t.Fatalf("expected 2 DrawImage commands, got %d", len(imgs))
	}
	if imgs[0].ImageURL != "" {
		t.Errorf("data URI img should have empty ImageURL, got %q", imgs[0].ImageURL)
	}
	if len(imgs[0].ImageBytes) == 0 {
		t.Errorf("data URI img should have decoded ImageBytes")
	}
	if imgs[0].ImageFit != "cover" {
		t.Errorf("imgs[0].ImageFit = %q, want cover", imgs[0].ImageFit)
	}
	if imgs[1].ImageURL != "https://example.com/photo.jpg" {
		t.Errorf("imgs[1].ImageURL = %q, want https://example.com/photo.jpg", imgs[1].ImageURL)
	}
	if imgs[1].ImageFit != "contain" {
		t.Errorf("imgs[1].ImageFit = %q, want contain", imgs[1].ImageFit)
	}
}

// ---------------------------------------------------------------- Backgrounds, Gradients & Box Shadows

func TestBackgroundGradientAndImageAndURLs(t *testing.T) {
	rawSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#22c55e"/></svg>`
	dataURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(rawSVG))
	html := `<body style="margin:0">
		<div style="width:200px;height:80px;background-image:linear-gradient(90deg, #ff0000, #0000ff);border-radius:6px"></div>
		<div style="width:200px;height:80px;background-image:url('/hero.png');background-size:cover;background-repeat:no-repeat;background-position:center center"></div>
		<div style="width:60px;height:60px;background-image:url('` + dataURI + `')"></div>
	</body>`
	p := lay(t, html, 800)

	grads := cmdsByOp(p, types.DrawLinearGradient)
	if len(grads) != 1 {
		t.Fatalf("expected 1 DrawLinearGradient, got %d", len(grads))
	}
	if !near(grads[0].GradientAngle, 90) || len(grads[0].GradientStops) != 2 || !near(grads[0].Radius, 6) {
		t.Errorf("unexpected gradient cmd: %+v", grads[0])
	}

	imgs := cmdsByOp(p, types.DrawImage)
	if len(imgs) != 2 {
		t.Fatalf("expected 2 DrawImage commands for background images, got %d", len(imgs))
	}
	if imgs[0].ImageURL != "https://example.com/hero.png" || imgs[0].ImageFit != "cover" || imgs[0].ImageRepeat != "no-repeat" || !near(imgs[0].ImagePosX, 0.5) || !near(imgs[0].ImagePosY, 0.5) {
		t.Errorf("unexpected URL bg image cmd: %+v", imgs[0])
	}
	if imgs[1].ImageURL != "" || len(imgs[1].ImageBytes) == 0 {
		t.Errorf("expected data-URI bg image to populate ImageBytes and leave ImageURL empty")
	}

	foundHero := false
	for _, u := range p.ImageURLs {
		if strings.HasPrefix(u, "data:") {
			t.Errorf("data URI should not be in page.ImageURLs: %q", u)
		}
		if u == "https://example.com/hero.png" {
			foundHero = true
		}
	}
	if !foundHero {
		t.Errorf("expected https://example.com/hero.png in page.ImageURLs, got %v", p.ImageURLs)
	}
}

func TestBoxShadowOrderAndInset(t *testing.T) {
	html := `<body style="margin:0">
		<div style="width:120px;height:60px;background:#ffffff;border:2px solid #000000;box-shadow:0 4px 8px rgba(0,0,0,0.3), inset 0 1px 2px rgba(255,0,0,0.5)"></div>
	</body>`
	p := lay(t, html, 800)

	outerIdx, bgIdx, insetIdx, borderIdx := -1, -1, -1, -1
	for i, cm := range p.DisplayList.Commands {
		switch cm.Op {
		case types.DrawBoxShadow:
			if cm.ShadowInset {
				insetIdx = i
			} else {
				outerIdx = i
			}
		case types.DrawFillRect:
			if cm.Color == (types.Color{R: 255, G: 255, B: 255, A: 255}) {
				bgIdx = i
			}
		case types.DrawBorder:
			borderIdx = i
		}
	}
	if outerIdx < 0 || bgIdx < 0 || insetIdx < 0 || borderIdx < 0 {
		t.Fatalf("missing expected commands: outer=%d bg=%d inset=%d border=%d", outerIdx, bgIdx, insetIdx, borderIdx)
	}
	if !(outerIdx < bgIdx && bgIdx < insetIdx && insetIdx < borderIdx) {
		t.Errorf("wrong paint order: outer=%d bg=%d inset=%d border=%d (want outer < bg < inset < border)", outerIdx, bgIdx, insetIdx, borderIdx)
	}
}

// ---------------------------------------------------------------- CSS Grid

func TestGridMultiColumnFrAndGaps(t *testing.T) {
	html := `<body style="margin:0">
		<div style="display:grid;grid-template-columns:1fr 2fr;column-gap:20px;row-gap:10px;width:620px">
			<div style="height:40px;background:#f00">A</div>
			<div style="height:60px;background:#0f0">B</div>
			<div style="height:30px;background:#00f">C</div>
			<div style="height:30px;background:#ff0">D</div>
		</div>
	</body>`
	p := lay(t, html, 800)
	red := fills(p, types.Color{R: 255, G: 0, B: 0, A: 255})[0].Rect
	green := fills(p, types.Color{R: 0, G: 255, B: 0, A: 255})[0].Rect
	blue := fills(p, types.Color{R: 0, G: 0, B: 255, A: 255})[0].Rect
	yellow := fills(p, types.Color{R: 255, G: 255, B: 0, A: 255})[0].Rect

	// 620 - 20 gap = 600 -> 1fr = 200, 2fr = 400
	if !near(red.X, 0) || !near(red.W, 200) || !near(red.Y, 0) {
		t.Errorf("col 1 rect = %+v, want x=0 w=200 y=0", red)
	}
	if !near(green.X, 220) || !near(green.W, 400) || !near(green.Y, 0) {
		t.Errorf("col 2 rect = %+v, want x=220 w=400 y=0", green)
	}
	// Row 1 height = max(40, 60) = 60, + row-gap 10 = 70
	if !near(blue.Y, 70) || !near(yellow.Y, 70) || !near(blue.W, 200) || !near(yellow.W, 400) {
		t.Errorf("row 2 rects blue=%+v yellow=%+v, want y=70", blue, yellow)
	}
}

func TestGridRepeatAutoFillAndAutoFit(t *testing.T) {
	// auto-fill: 800px / (240px + 20px) -> 3 columns (3*240 + 2*20 = 760 <= 800), each ~253.3px even with only 2 items
	htmlFill := `<body style="margin:0">
		<div style="display:grid;grid-template-columns:repeat(auto-fill, minmax(240px, 1fr));column-gap:20px;width:800px">
			<div style="height:40px;background:#f00">1</div>
			<div style="height:40px;background:#0f0">2</div>
		</div>
	</body>`
	pFill := lay(t, htmlFill, 800)
	r1 := fills(pFill, types.Color{R: 255, G: 0, B: 0, A: 255})[0].Rect
	if !near(r1.W, (800-40)/3.0) {
		t.Errorf("auto-fill item width = %.2f, want ~%.2f (3 tracks)", r1.W, (800-40)/3.0)
	}

	// auto-fit: with only 2 items, unused 3rd track collapses -> 2 tracks of (800-20)/2 = 390px
	htmlFit := `<body style="margin:0">
		<div style="display:grid;grid-template-columns:repeat(auto-fit, minmax(240px, 1fr));column-gap:20px;width:800px">
			<div style="height:40px;background:#f00">1</div>
			<div style="height:40px;background:#0f0">2</div>
		</div>
	</body>`
	pFit := lay(t, htmlFit, 800)
	f1 := fills(pFit, types.Color{R: 255, G: 0, B: 0, A: 255})[0].Rect
	f2 := fills(pFit, types.Color{R: 0, G: 255, B: 0, A: 255})[0].Rect
	if !near(f1.W, 390) || !near(f2.W, 390) || !near(f2.X, 410) {
		t.Errorf("auto-fit rects f1=%+v f2=%+v, want w=390, f2.x=410", f1, f2)
	}
}

func TestGridSpansAndExplicitRows(t *testing.T) {
	html := `<body style="margin:0">
		<div style="display:grid;grid-template-columns:repeat(3, 1fr);grid-template-rows:50px 80px;gap:10px;width:620px">
			<div style="grid-column:1 / -1;background:#f00">Header</div>
			<div style="grid-column:span 2;background:#0f0">Main</div>
			<div style="background:#00f">Side</div>
		</div>
	</body>`
	p := lay(t, html, 800)
	hdr := fills(p, types.Color{R: 255, G: 0, B: 0, A: 255})[0].Rect
	main := fills(p, types.Color{R: 0, G: 255, B: 0, A: 255})[0].Rect
	side := fills(p, types.Color{R: 0, G: 0, B: 255, A: 255})[0].Rect

	// 3 cols in 620px with 10px gap -> colW = 200px
	if !near(hdr.W, 620) || !near(hdr.H, 50) || !near(hdr.Y, 0) {
		t.Errorf("header (1 / -1) = %+v, want w=620 h=50 y=0", hdr)
	}
	if !near(main.X, 0) || !near(main.W, 410) || !near(main.Y, 60) || !near(main.H, 80) {
		t.Errorf("main (span 2) = %+v, want x=0 w=410 y=60 h=80", main)
	}
	if !near(side.X, 420) || !near(side.W, 200) || !near(side.Y, 60) || !near(side.H, 80) {
		t.Errorf("side = %+v, want x=420 w=200 y=60 h=80", side)
	}
}

// ---------------------------------------------------------------- CSS Floats & Clear

func TestFloatsWrapInlineTextAndClear(t *testing.T) {
	html := `<body style="margin:0">
		<div style="overflow:hidden;width:400px;background:#eeeeee">
			<div style="float:left;width:100px;height:60px;background:#ff0000"></div>
			<div style="float:right;width:80px;height:40px;background:#00ff00"></div>
			<p style="margin:0;font-size:16px;line-height:20px">First line wraps between left and right floats and then continues across several lines until below both floats.</p>
			<div style="clear:both;height:20px;background:#0000ff">Cleared</div>
		</div>
	</body>`
	p := lay(t, html, 600)
	fl := fills(p, types.Color{R: 255, G: 0, B: 0, A: 255})[0].Rect
	fr := fills(p, types.Color{R: 0, G: 255, B: 0, A: 255})[0].Rect
	cl := fills(p, types.Color{R: 0, G: 0, B: 255, A: 255})[0].Rect
	wrap := fills(p, types.Color{R: 0xee, G: 0xee, B: 0xee, A: 255})[0].Rect

	if !near(fl.X, 0) || !near(fl.Y, 0) || !near(fl.W, 100) {
		t.Errorf("left float rect = %+v, want x=0 y=0 w=100", fl)
	}
	if !near(fr.X, 320) || !near(fr.Y, 0) || !near(fr.W, 80) {
		t.Errorf("right float rect = %+v, want x=320 y=0 w=80", fr)
	}

	// First text line must start at x >= 100 (clear of left float) and end <= 320 (clear of right float).
	firstLine := findText(t, p, "First")
	if firstLine.Rect.X < 99.5 || firstLine.Rect.X+firstLine.Rect.W > 321 {
		t.Errorf("first line %q at x=%.1f..%.1f should sit between floats [100, 320]", firstLine.Text, firstLine.Rect.X, firstLine.Rect.X+firstLine.Rect.W)
	}

	// Cleared block must be at y >= 60 (below left float).
	if cl.Y < 59.5 {
		t.Errorf("clear:both block at y=%.1f, want >= 60", cl.Y)
	}
	// BFC container encloses floats + cleared block.
	if wrap.H < cl.Y+cl.H-0.5 {
		t.Errorf("BFC wrapper height %.1f did not enclose content bottom %.1f", wrap.H, cl.Y+cl.H)
	}
}

func TestFloatClearSidesAndBFCEnclose(t *testing.T) {
	html := `<body style="margin:0">
		<div style="overflow:hidden;width:400px;background:#cccccc">
			<div style="float:left;width:100px;height:120px;background:#ff0000"></div>
			<div style="float:right;width:100px;height:50px;background:#00ff00"></div>
			<div style="clear:right;height:10px;background:#0000ff"></div>
		</div>
	</body>`
	p := lay(t, html, 600)
	clR := fills(p, types.Color{R: 0, G: 0, B: 255, A: 255})[0].Rect
	bfc := fills(p, types.Color{R: 0xcc, G: 0xcc, B: 0xcc, A: 255})[0].Rect

	// clear:right clears the 50px right float, not the 120px left float
	if !near(clR.Y, 50) {
		t.Errorf("clear:right y = %.1f, want 50", clR.Y)
	}
	// BFC still encloses the 120px left float
	if !near(bfc.H, 120) {
		t.Errorf("BFC auto height = %.1f, want 120 to enclose tall float", bfc.H)
	}
}

// ---------------------------------------------------------------- Video & Playable Media Regions

func TestVideoPosterFallbackAndHitRegion(t *testing.T) {
	html := `<body style="margin:0">
		<video poster="/thumb.jpg" width="320" height="180" title="Demo Clip">
			<source src="https://cdn.example.com/clip.mp4" type="video/mp4">
		</video>
		<video src="/local-video.mp4"></video>
	</body>`
	p := lay(t, html, 800)

	vids := hitsByKind(p, types.HitVideo)
	if len(vids) != 2 {
		t.Fatalf("expected 2 HitVideo regions, got %d: %+v", len(vids), vids)
	}
	if vids[0].MediaURL != "https://cdn.example.com/clip.mp4" || vids[0].Label != "Demo Clip" {
		t.Errorf("vids[0] = %+v", vids[0])
	}
	if !near(vids[0].Rect.W, 320) || !near(vids[0].Rect.H, 180) {
		t.Errorf("vids[0] rect = %+v, want 320x180", vids[0].Rect)
	}
	if vids[1].MediaURL != "https://example.com/local-video.mp4" {
		t.Errorf("vids[1].MediaURL = %q, want https://example.com/local-video.mp4", vids[1].MediaURL)
	}
	if !near(vids[1].Rect.W, 480) || !near(vids[1].Rect.H, 270) {
		t.Errorf("default video rect = %+v, want 480x270", vids[1].Rect)
	}

	// Poster image must be emitted as DrawImage(cover) and collected in page.ImageURLs.
	imgs := cmdsByOp(p, types.DrawImage)
	if len(imgs) != 1 || imgs[0].ImageURL != "https://example.com/thumb.jpg" || imgs[0].ImageFit != "cover" {
		t.Errorf("expected 1 poster DrawImage(cover), got %+v", imgs)
	}
	foundPoster := false
	for _, u := range p.ImageURLs {
		if u == "https://example.com/thumb.jpg" {
			foundPoster = true
		}
	}
	if !foundPoster {
		t.Errorf("expected poster URL in page.ImageURLs, got %v", p.ImageURLs)
	}

	// Fallback dark player card for second video
	cards := fills(p, videoCard)
	if len(cards) != 1 {
		t.Errorf("expected 1 fallback dark video card, got %d", len(cards))
	}
}

func TestDataCobaltPlayAndSchemeSecurity(t *testing.T) {
	html := `<body style="margin:0">
		<div data-cobalt-play="https://media.example.com/watch?v=1" style="width:200px;height:100px">Card</div>
		<a href="https://example.com/fallback" data-cobalt-play="https://media.example.com/watch?v=2">Play Link</a>
		<button data-cobalt-play="https://media.example.com/watch?v=3">Play Btn</button>
		<video src="javascript:alert(1)"></video>
		<video src="file:///etc/passwd"></video>
		<video src="cobalt://settings"></video>
		<div data-cobalt-play="javascript:alert(1)" style="width:50px;height:50px">Bad1</div>
		<div data-cobalt-play="file:///etc/passwd" style="width:50px;height:50px">Bad2</div>
		<div data-cobalt-play="cobalt://internal" style="width:50px;height:50px">Bad3</div>
	</body>`
	p := lay(t, html, 800)

	vids := hitsByKind(p, types.HitVideo)
	if len(vids) != 3 {
		t.Fatalf("expected exactly 3 safe HitVideo regions (rejecting all unsafe schemes), got %d: %+v", len(vids), vids)
	}
	want := map[string]bool{
		"https://media.example.com/watch?v=1": false,
		"https://media.example.com/watch?v=2": false,
		"https://media.example.com/watch?v=3": false,
	}
	for _, v := range vids {
		if _, ok := want[v.MediaURL]; !ok {
			t.Errorf("unexpected HitVideo MediaURL %q", v.MediaURL)
		}
		want[v.MediaURL] = true
	}
	for u, seen := range want {
		if !seen {
			t.Errorf("missing expected HitVideo MediaURL %q", u)
		}
	}
	// The <a data-cobalt-play> should emit HitVideo instead of HitLink.
	if links := hitsByKind(p, types.HitLink); len(links) != 0 {
		t.Errorf("expected 0 HitLink when <a> has valid data-cobalt-play, got %+v", links)
	}
}

// ---------------------------------------------------------------- Long-Heading Clipping & Text-Overflow Ellipsis

func TestLongHeadingNoClippingInsideOverflowHidden(t *testing.T) {
	title := "Letter E Song | Letter Sounds and Recognition with Gracie's Corner"
	html := `<body style="margin:0">
		<div style="width:420px;overflow:hidden">
			<h2 style="margin:0;font-size:18px;font-weight:700;overflow:hidden;white-space:normal">` + title + `</h2>
		</div>
	</body>`
	p := lay(t, html, 800)

	clips := cmdsByOp(p, types.DrawClipPush)
	if len(clips) == 0 {
		t.Fatalf("expected at least one DrawClipPush for overflow:hidden heading")
	}
	clipRight := clips[0].Rect.X + clips[0].Rect.W
	for _, cl := range clips {
		if r := cl.Rect.X + cl.Rect.W; r < clipRight {
			clipRight = r
		}
	}

	tcmds := texts(p)
	if len(tcmds) < 2 {
		t.Fatalf("expected heading to wrap onto 2+ lines, got %d line(s): %+v", len(tcmds), tcmds)
	}
	var joined []string
	for _, tc := range tcmds {
		right := tc.Rect.X + tc.Rect.W
		if right > clipRight-2 {
			t.Errorf("line %q right edge %.2f is too close to / past clip right %.2f (risk of clipped last letter)", tc.Text, right, clipRight)
		}
		joined = append(joined, tc.Text)
	}
	if got := strings.Join(joined, " "); got != title {
		t.Errorf("wrapped lines lost characters: got %q, want %q", got, title)
	}
}

func TestTextOverflowEllipsis(t *testing.T) {
	html := `<body style="margin:0">
		<div style="width:120px;overflow:hidden;white-space:nowrap;text-overflow:ellipsis;font-size:16px">
			A very long single line heading that should be truncated cleanly with an ellipsis
		</div>
	</body>`
	p := lay(t, html, 800)
	tcmds := texts(p)
	if len(tcmds) != 1 {
		t.Fatalf("expected 1 DrawText command, got %d", len(tcmds))
	}
	if !strings.HasSuffix(tcmds[0].Text, "…") {
		t.Errorf("expected truncated text ending in ellipsis, got %q", tcmds[0].Text)
	}
	if tcmds[0].Rect.W > 120.5 {
		t.Errorf("truncated text width %.2f exceeds container width 120", tcmds[0].Rect.W)
	}
}
