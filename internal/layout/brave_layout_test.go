package layout

import (
	"bytes"
	"encoding/base64"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/cinderflaer/cobalt/internal/types"
)

func TestInlineSVGCSSFillInheritanceAndButtonIcon(t *testing.T) {
	html := `<!doctype html><html><head><style>
		body { background: #17191e; color: #c9c9ca; }
		.icon { --size: 20px; fill: currentColor; width: var(--size); height: var(--size); }
		.orange { fill: #ff950b; }
		.btn { width: 36px; height: 36px; border: 1px solid transparent; background: transparent; padding: 0; }
	</style></head><body>
		<svg class="icon" viewBox="0 0 20 20"><rect width="20" height="20"/></svg>
		<svg class="icon orange" viewBox="0 0 20 20"><rect width="20" height="20"/></svg>
		<button class="btn" aria-label="Search">
			<svg class="icon" viewBox="0 0 20 20"><rect width="20" height="20"/></svg>
		</button>
	</body></html>`

	page, err := NewEngine(WithDarkMode(true)).ParseAndLayout([]byte(html), "https://example.com/", nil, 800, nil)
	if err != nil {
		t.Fatal(err)
	}
	var imgs []types.DrawCmd
	for _, cmd := range page.DisplayList.Commands {
		if cmd.Op == types.DrawImage && len(cmd.ImageBytes) > 0 {
			imgs = append(imgs, cmd)
		}
	}
	if len(imgs) != 3 {
		t.Fatalf("expected 3 rasterized SVG images (2 standalone + 1 button icon), got %d", len(imgs))
	}

	sampleCenter := func(pngBytes []byte) color.NRGBA {
		im, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png decode: %v", err)
		}
		b := im.Bounds()
		return color.NRGBAModel.Convert(im.At((b.Min.X+b.Max.X)/2, (b.Min.Y+b.Max.Y)/2)).(color.NRGBA)
	}

	// 1) First SVG uses fill: currentColor -> inherited #c9c9ca (NOT black!).
	c0 := sampleCenter(imgs[0].ImageBytes)
	if c0.R < 180 || c0.G < 180 || c0.B < 180 || c0.A < 250 {
		t.Fatalf("first SVG expected #c9c9ca fill, got %+v", c0)
	}
	// 2) Second SVG uses explicit fill: #ff950b.
	c1 := sampleCenter(imgs[1].ImageBytes)
	if c1.R < 240 || c1.G < 130 || c1.G > 170 || c1.B > 30 {
		t.Fatalf("second SVG expected #ff950b fill, got %+v", c1)
	}
	// 3) Button child SVG is rasterized and centered inside the 36x36 button.
	c2 := sampleCenter(imgs[2].ImageBytes)
	if c2.R < 180 || c2.G < 180 || c2.B < 180 {
		t.Fatalf("button SVG expected #c9c9ca fill, got %+v", c2)
	}
	if imgs[2].Rect.W != 20 || imgs[2].Rect.H != 20 {
		t.Fatalf("button SVG size = %.1fx%.1f, want 20x20", imgs[2].Rect.W, imgs[2].Rect.H)
	}
}

func TestRepeatingSVGBackgroundUsesNaturalTileSize(t *testing.T) {
	starSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="13" height="12" viewBox="0 0 13 12"><rect width="13" height="12" fill="#FF950B"/></svg>`
	dataURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(starSVG))
	html := `<!doctype html><html><head><style>
		.rating { width: 63px; height: 12px; background: url(` + dataURI + `); overflow: hidden; }
	</style></head><body><div class="rating"></div></body></html>`

	page, err := NewEngine().ParseAndLayout([]byte(html), "https://example.com/", nil, 800, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cmd := range page.DisplayList.Commands {
		if cmd.Op == types.DrawImage && len(cmd.ImageBytes) > 0 {
			found = true
			cfg, err := png.DecodeConfig(bytes.NewReader(cmd.ImageBytes))
			if err != nil {
				t.Fatalf("png config: %v", err)
			}
			if cfg.Width != 13 || cfg.Height != 12 {
				t.Fatalf("repeating SVG background rasterized at %dx%d, want intrinsic 13x12", cfg.Width, cfg.Height)
			}
			if cmd.ImageRepeat != "repeat" {
				t.Fatalf("expected repeat, got %q", cmd.ImageRepeat)
			}
		}
	}
	if !found {
		t.Fatalf("expected DrawImage command for repeating SVG background")
	}
}

func TestImageSrcsetDataSrcAndPictureResolution(t *testing.T) {
	tinyGif := "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"
	html := `<!doctype html><html><body>
		<img id="a" src="` + tinyGif + `" data-src="/lazy.jpg" width="100" height="50">
		<img id="b" srcset="/small.webp 1x, /large.webp 2x" width="100" height="50">
		<picture>
			<source type="image/avif" srcset="/hero.avif 1x">
			<source type="image/webp" srcset="/hero.webp 1x, /hero2x.webp 2x">
			<img id="c" width="100" height="50">
		</picture>
		<img id="d" data-original="https://cdn.example.com/orig.png" width="100" height="50">
		<img id="e" style="opacity: 0" width="100" height="50">
	</body></html>`

	page, err := NewEngine().ParseAndLayout([]byte(html), "https://example.com/page/", nil, 800, nil)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}
	imgCmds := 0
	for _, cmd := range page.DisplayList.Commands {
		if cmd.Op == types.DrawImage {
			imgCmds++
			got[cmd.ImageURL] = true
		}
	}
	if imgCmds != 4 {
		t.Fatalf("expected 4 visible DrawImage commands (opacity:0 skipped), got %d", imgCmds)
	}
	for _, want := range []string{
		"https://example.com/lazy.jpg",
		"https://example.com/small.webp",
		"https://example.com/hero.webp",
		"https://cdn.example.com/orig.png",
	} {
		if !got[want] {
			t.Errorf("missing resolved DrawImage URL %q; got=%v", want, got)
		}
	}

	// Verify Engine.ImageURLs includes all resolved URLs for prefetching.
	urlSet := map[string]bool{}
	for _, u := range page.ImageURLs {
		urlSet[u] = true
	}
	for _, want := range []string{
		"https://example.com/lazy.jpg",
		"https://example.com/small.webp",
		"https://example.com/hero.webp",
		"https://cdn.example.com/orig.png",
	} {
		if !urlSet[want] {
			t.Errorf("Engine.ImageURLs missing %q; got=%v", want, page.ImageURLs)
		}
	}
}

func TestFlexNoPrematureWrapAndCommentTextCoalescing(t *testing.T) {
	// Outer overflow-x: hidden reproduces Brave's clipDepth > 0 wrapper.
	html := `<!doctype html><html><head><style>
		.outer { overflow-x: hidden; width: 800px; }
		.hdr { display: flex; align-items: center; gap: 8px; }
		.title { font-size: 16px; line-height: 24px; }
		.rating-row { display: flex; align-items: center; gap: 12px; font-size: 14px; line-height: 22px; }
		.stars { width: 63px; height: 12px; }
	</style></head><body>
		<div class="outer">
			<header class="hdr">
				<svg width="16" height="16" viewBox="0 0 16 16"><rect width="16" height="16"/></svg>
				<span class="title">In the News</span>
			</header>
			<div class="rating-row">
				<div class="stars"></div>
				Rating: 3.8 &#8203; <!--[0-->- &#8203;
				173M
				votes<!--]-->
			</div>
		</div>
	</body></html>`

	page, err := NewEngine().ParseAndLayout([]byte(html), "https://example.com/", nil, 900, nil)
	if err != nil {
		t.Fatal(err)
	}
	var texts []types.DrawCmd
	for _, cmd := range page.DisplayList.Commands {
		if cmd.Op == types.DrawText {
			texts = append(texts, cmd)
		}
	}
	if len(texts) != 2 {
		for i, tx := range texts {
			t.Logf("text[%d] = %q rect=%+v", i, tx.Text, tx.Rect)
		}
		t.Fatalf("expected exactly 2 single-line DrawText commands ('In the News' and 'Rating: 3.8 - 173M votes'), got %d", len(texts))
	}
	if texts[0].Text != "In the News" {
		t.Errorf("first text = %q, want %q", texts[0].Text, "In the News")
	}
	if texts[1].Text != "Rating: 3.8 - 173M votes" {
		t.Errorf("second text = %q, want %q", texts[1].Text, "Rating: 3.8 - 173M votes")
	}
}

func TestLineClampPreventsCardTimestampClipping(t *testing.T) {
	html := `<!doctype html><html><head><style>
		.carousel { display: flex; gap: 8px; overflow-x: auto; width: 400px; }
		.card { display: flex; flex-direction: column; width: 185px; min-width: 185px; height: 218px; padding: 10px; box-sizing: border-box; gap: 8px; overflow: hidden; }
		.img { width: 100%; height: 110px; }
		.content { display: flex; flex-direction: column; flex: 1; gap: 4px; overflow: hidden; }
		.site { font-size: 11px; line-height: 16px; }
		.title { font-size: 12px; line-height: 18px; display: -webkit-box; -webkit-line-clamp: 2; overflow: hidden; }
		.meta { font-size: 11px; line-height: 16px; margin-top: auto; }
	</style></head><body>
		<div class="carousel">
			<div class="card">
				<div class="img"></div>
				<div class="content">
					<div class="site">spiegel.de</div>
					<div class="title">YouTube-Überflieger 2026: Arda Saatçi sammelt in Deutschland die meisten Neuabos – DER SPIEGEL</div>
					<div class="meta">10 hours ago</div>
				</div>
			</div>
			<div class="card">
				<div class="img"></div>
				<div class="content">
					<div class="site">faz.net</div>
					<div class="title">Short title</div>
					<div class="meta">16 hours ago</div>
				</div>
			</div>
			<div class="card">
				<div class="img"></div>
				<div class="content">
					<div class="site">extra.de</div>
					<div class="title">Third card outside carousel clip</div>
					<div class="meta">20 hours ago</div>
				</div>
			</div>
		</div>
	</body></html>`

	page, err := NewEngine().ParseAndLayout([]byte(html), "https://example.com/", nil, 600, nil)
	if err != nil {
		t.Fatal(err)
	}

	var card1TitleLines []types.DrawCmd
	var ts1, ts2 types.DrawCmd
	for _, cmd := range page.DisplayList.Commands {
		if cmd.Op != types.DrawText {
			continue
		}
		if cmd.Rect.X < 185 && cmd.Style.FontSize == 12 {
			card1TitleLines = append(card1TitleLines, cmd)
		}
		if cmd.Text == "10 hours ago" {
			ts1 = cmd
		}
		if cmd.Text == "16 hours ago" {
			ts2 = cmd
		}
	}
	if len(card1TitleLines) != 2 {
		t.Fatalf("expected card 1 title clamped to 2 lines, got %d: %+v", len(card1TitleLines), card1TitleLines)
	}
	if !strings.HasSuffix(card1TitleLines[1].Text, "…") {
		t.Errorf("expected clamped line 2 to end with ellipsis, got %q", card1TitleLines[1].Text)
	}
	if ts1.Text == "" || ts2.Text == "" {
		t.Fatalf("missing timestamps ts1=%q ts2=%q", ts1.Text, ts2.Text)
	}
	// Card height is 218px (y starts at body margin 8px -> bottom at 226px); timestamp must fit strictly inside.
	if ts1.Rect.Y+ts1.Rect.H > 226 {
		t.Errorf("card 1 timestamp clipped: bottom=%.1f > 226", ts1.Rect.Y+ts1.Rect.H)
	}
	// margin-top: auto aligns timestamps across both long-title and short-title cards.
	if diff := ts1.Rect.Y - ts2.Rect.Y; diff < -0.5 || diff > 0.5 {
		t.Errorf("timestamps not aligned by margin-top:auto: ts1.Y=%.1f vs ts2.Y=%.1f", ts1.Rect.Y, ts2.Rect.Y)
	}
	// Clipped horizontal carousel must not inflate page ContentWidth beyond viewport.
	if page.DisplayList.ContentWidth > 601 {
		t.Errorf("clipped carousel inflated ContentWidth to %.1f (viewport 600)", page.DisplayList.ContentWidth)
	}
}

func TestSearchInputVerticalCenteringWithMinHeight(t *testing.T) {
	html := `<!doctype html><html><head><style>
		body { margin: 0; }
		.bar { display: flex; align-items: center; height: 48px; }
		.box { min-height: 48px; font-size: 16px; border: none; background: transparent; padding: 0 16px; flex: 1; }
	</style></head><body>
		<div class="bar"><input class="box" type="text" value="youtube"></div>
	</body></html>`

	page, err := NewEngine().ParseAndLayout([]byte(html), "https://example.com/", nil, 600, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cmd := range page.DisplayList.Commands {
		if cmd.Op == types.DrawText && cmd.Text == "youtube" {
			found = true
			center := cmd.Rect.Y + cmd.Rect.H/2
			if center < 22 || center > 26 {
				t.Fatalf("input text center = %.1f (rect=%+v), want ~24.0 inside 48px bar", center, cmd.Rect)
			}
		}
	}
	if !found {
		t.Fatalf("missing 'youtube' DrawText")
	}
}
