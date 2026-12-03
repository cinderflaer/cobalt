package cobalt_e2e_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/cinderflaer/cobalt/internal/app"
	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/media"
	"github.com/cinderflaer/cobalt/internal/mod"
	cnet "github.com/cinderflaer/cobalt/internal/net"
	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/cinderflaer/cobalt/internal/ui"
)

func newE2EFrame(tb testing.TB, cfg *config.Config, extra ...app.Option) *app.Frame {
	tb.Helper()
	if cfg == nil {
		cfg = config.Default()
		cfg.Mods.Dirs = nil // isolate from host ~/.config/cobalt/mods
	}
	opts := []app.Option{
		app.WithDisableBackgroundDecoys(),
		app.WithModOptions(mod.WithStatePath(filepath.Join(tb.TempDir(), "mods-state.json"))),
	}
	opts = append(opts, extra...)

	f, err := app.NewFrame(cfg, opts...)
	if err != nil {
		tb.Fatalf("app.NewFrame failed: %v", err)
	}
	tb.Cleanup(func() { _ = f.Close() })
	return f
}

func certPoolFor(ts *httptest.Server) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ts.Certificate())
	return p
}

func collectDrawTexts(dl types.DisplayList) []string {
	var out []string
	for _, cmd := range dl.Commands {
		if cmd.Op == types.DrawText && cmd.Text != "" {
			out = append(out, cmd.Text)
		}
	}
	return out
}

func displayListContainsText(dl types.DisplayList, substr string) bool {
	joined := strings.Join(collectDrawTexts(dl), " ")
	return strings.Contains(joined, substr)
}

func compressBrotli(tb testing.TB, raw []byte) []byte {
	tb.Helper()
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	if _, err := w.Write(raw); err != nil {
		tb.Fatalf("brotli write: %v", err)
	}
	if err := w.Close(); err != nil {
		tb.Fatalf("brotli close: %v", err)
	}
	return buf.Bytes()
}

func compressZstd(tb testing.TB, raw []byte) []byte {
	tb.Helper()
	var buf bytes.Buffer
	w, err := zstd.NewWriter(&buf)
	if err != nil {
		tb.Fatalf("zstd new writer: %v", err)
	}
	if _, err := w.Write(raw); err != nil {
		tb.Fatalf("zstd write: %v", err)
	}
	if err := w.Close(); err != nil {
		tb.Fatalf("zstd close: %v", err)
	}
	return buf.Bytes()
}

// ---------------------------------------------------------------------------
// 1. End-to-End Microkernel Frame Verification
// ---------------------------------------------------------------------------

func TestE2EMicrokernelCoreModulesAndBuiltins(t *testing.T) {
	f := newE2EFrame(t, nil)

	listByID := func() map[string]types.ModInfo {
		mods := f.ModManager.ListMods()
		m := make(map[string]types.ModInfo, len(mods))
		for _, info := range mods {
			m[info.ID] = info
		}
		return m
	}

	byID := listByID()

	coreIDs := []string{
		app.CoreModFirefoxIdentity,
		app.CoreModRenderEngine,
		app.CoreModJSRuntime,
		app.CoreModMediaPlayer,
		app.CoreModDataPoisoning,
	}
	for _, id := range coreIDs {
		info, ok := byID[id]
		if !ok {
			t.Fatalf("core module %q not registered in ModManager", id)
		}
		if !info.Enabled {
			t.Fatalf("core module %q expected Enabled == true, got false", id)
		}
		if !f.ModManager.IsCore(id) {
			t.Fatalf("core module %q expected IsCore == true, got false", id)
		}
		if !slices.Contains(info.Hooks, mod.PermCore) {
			t.Fatalf("core module %q expected %q in Hooks, got %v", id, mod.PermCore, info.Hooks)
		}
		if err := f.ModManager.SetEnabled(id, false); !errors.Is(err, mod.ErrCoreModLocked) {
			t.Fatalf("SetEnabled(%q, false) = %v, want %v", id, err, mod.ErrCoreModLocked)
		}
		// Must still be enabled after attempted disable.
		if !listByID()[id].Enabled {
			t.Fatalf("core module %q became disabled after locked SetEnabled", id)
		}
	}

	if !f.NetClient.IsPoisoningEnabled() {
		t.Fatalf("expected core data-poisoning module to keep NetClient poisoning enabled")
	}

	// Verify all 9 mounted mods: 4 native core modules + 5 built-in mods (1 core + 4 toggleable).
	if len(byID) != 9 {
		t.Fatalf("expected 9 mounted mods (4 native core + 5 built-ins), got %d: %+v", len(byID), byID)
	}

	// youtube-native: default OFF & toggleable.
	ytNative, ok := byID["youtube-native"]
	if !ok {
		t.Fatalf("built-in mod %q not registered", "youtube-native")
	}
	if ytNative.Enabled {
		t.Fatalf("youtube-native expected Enabled == false by default")
	}
	if f.ModManager.IsCore("youtube-native") {
		t.Fatalf("youtube-native must not be locked as a core module")
	}
	if err := f.ModManager.SetEnabled("youtube-native", true); err != nil {
		t.Fatalf("enabling youtube-native failed: %v", err)
	}
	if !listByID()["youtube-native"].Enabled {
		t.Fatalf("youtube-native still disabled after SetEnabled(true)")
	}
	if err := f.ModManager.SetEnabled("youtube-native", false); err != nil {
		t.Fatalf("disabling youtube-native failed: %v", err)
	}
	if listByID()["youtube-native"].Enabled {
		t.Fatalf("youtube-native still enabled after SetEnabled(false)")
	}

	// clean-links: default ON & toggleable.
	cleanLinks, ok := byID["clean-links"]
	if !ok {
		t.Fatalf("built-in mod %q not registered", "clean-links")
	}
	if !cleanLinks.Enabled {
		t.Fatalf("clean-links expected Enabled == true by default")
	}
	if f.ModManager.IsCore("clean-links") {
		t.Fatalf("clean-links must not be locked as a core module")
	}
	if err := f.ModManager.SetEnabled("clean-links", false); err != nil {
		t.Fatalf("disabling clean-links failed: %v", err)
	}
	if listByID()["clean-links"].Enabled {
		t.Fatalf("clean-links still enabled after SetEnabled(false)")
	}
	if err := f.ModManager.SetEnabled("clean-links", true); err != nil {
		t.Fatalf("re-enabling clean-links failed: %v", err)
	}
	if !listByID()["clean-links"].Enabled {
		t.Fatalf("clean-links still disabled after SetEnabled(true)")
	}

	// ublock-origin: default ON & toggleable.
	ublock, ok := byID["ublock-origin"]
	if !ok {
		t.Fatalf("built-in mod %q not registered", "ublock-origin")
	}
	if !ublock.Enabled {
		t.Fatalf("ublock-origin expected Enabled == true by default")
	}
	if f.ModManager.IsCore("ublock-origin") {
		t.Fatalf("ublock-origin must not be locked as a core module")
	}
	if err := f.ModManager.SetEnabled("ublock-origin", false); err != nil {
		t.Fatalf("disabling ublock-origin failed: %v", err)
	}
	if listByID()["ublock-origin"].Enabled {
		t.Fatalf("ublock-origin still enabled after SetEnabled(false)")
	}
	if err := f.ModManager.SetEnabled("ublock-origin", true); err != nil {
		t.Fatalf("re-enabling ublock-origin failed: %v", err)
	}
	if !listByID()["ublock-origin"].Enabled {
		t.Fatalf("ublock-origin still disabled after SetEnabled(true)")
	}

	// cobalt-reader: default OFF & toggleable.
	reader, ok := byID["cobalt-reader"]
	if !ok {
		t.Fatalf("built-in mod %q not registered", "cobalt-reader")
	}
	if reader.Enabled {
		t.Fatalf("cobalt-reader expected Enabled == false by default")
	}
	if f.ModManager.IsCore("cobalt-reader") {
		t.Fatalf("cobalt-reader must not be locked as a core module")
	}
	if err := f.ModManager.SetEnabled("cobalt-reader", true); err != nil {
		t.Fatalf("enabling cobalt-reader failed: %v", err)
	}
	if !listByID()["cobalt-reader"].Enabled {
		t.Fatalf("cobalt-reader still disabled after SetEnabled(true)")
	}
	if err := f.ModManager.SetEnabled("cobalt-reader", false); err != nil {
		t.Fatalf("disabling cobalt-reader failed: %v", err)
	}
	if listByID()["cobalt-reader"].Enabled {
		t.Fatalf("cobalt-reader still enabled after SetEnabled(false)")
	}
}

// ---------------------------------------------------------------------------
// 2. End-to-End Firefox 133 Server Identity & Compression Verification
// ---------------------------------------------------------------------------

func TestE2EFirefox133IdentityAndCompression(t *testing.T) {
	var hdrMu sync.Mutex
	seenHeaders := make(map[string]http.Header)

	plainHTML := `<!doctype html><html><head><title>Identity TLS Page</title></head><body><h1>Firefox 133 Verified</h1><p>Direct TLS response.</p></body></html>`
	brotliHTML := `<!doctype html><html><head><title>Brotli Decoded Page</title></head><body><h1>Brotli Works</h1><p>Brotli decompression verified end-to-end.</p></body></html>`
	zstdHTML := `<!doctype html><html><head><title>Zstd Decoded Page</title></head><body><h1>Zstd Works</h1><p>Zstd decompression verified end-to-end.</p></body></html>`

	brBytes := compressBrotli(t, []byte(brotliHTML))
	zstdBytes := compressZstd(t, []byte(zstdHTML))

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdrMu.Lock()
		seenHeaders[r.URL.Path] = r.Header.Clone()
		hdrMu.Unlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/brotli":
			w.Header().Set("Content-Encoding", "br")
			_, _ = w.Write(brBytes)
		case "/zstd":
			w.Header().Set("Content-Encoding", "zstd")
			_, _ = w.Write(zstdBytes)
		default:
			_, _ = w.Write([]byte(plainHTML))
		}
	}))
	defer ts.Close()

	f := newE2EFrame(t, nil, app.WithNetOptions(cnet.WithTLSRootCAs(certPoolFor(ts))))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Load plain TLS page and verify Firefox 133 identity headers on the wire.
	page, err := f.LoadPage(ctx, ts.URL+"/plain", 1280)
	if err != nil {
		t.Fatalf("LoadPage /plain failed: %v", err)
	}
	if page.Title != "Identity TLS Page" {
		t.Fatalf("expected title %q, got %q", "Identity TLS Page", page.Title)
	}
	if !displayListContainsText(page.DisplayList, "Firefox 133 Verified") {
		t.Fatalf("expected rendered text %q in DisplayList, got %v", "Firefox 133 Verified", collectDrawTexts(page.DisplayList))
	}
	if page.Timings.TLSMs <= 0 {
		t.Fatalf("expected positive TLSMs from real uTLS handshake, got %v", page.Timings.TLSMs)
	}

	hdrMu.Lock()
	got := seenHeaders["/plain"]
	hdrMu.Unlock()

	const wantUA = "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"
	if ua := got.Get("User-Agent"); ua != wantUA {
		t.Errorf("User-Agent = %q, want %q", ua, wantUA)
	}
	ae := got.Get("Accept-Encoding")
	for _, enc := range []string{"gzip", "deflate", "br", "zstd"} {
		if !strings.Contains(ae, enc) {
			t.Errorf("Accept-Encoding %q missing %q", ae, enc)
		}
	}
	if v := got.Get("Sec-Fetch-Dest"); v != "document" {
		t.Errorf("Sec-Fetch-Dest = %q, want %q", v, "document")
	}
	if v := got.Get("Sec-Fetch-Mode"); v != "navigate" {
		t.Errorf("Sec-Fetch-Mode = %q, want %q", v, "navigate")
	}
	if v := got.Get("Upgrade-Insecure-Requests"); v != "1" {
		t.Errorf("Upgrade-Insecure-Requests = %q, want %q", v, "1")
	}

	// Load Brotli-compressed HTML page end-to-end.
	brPage, err := f.LoadPage(ctx, ts.URL+"/brotli", 1280)
	if err != nil {
		t.Fatalf("LoadPage /brotli failed: %v", err)
	}
	if brPage.Title != "Brotli Decoded Page" {
		t.Fatalf("brotli page title = %q, want %q", brPage.Title, "Brotli Decoded Page")
	}
	if !displayListContainsText(brPage.DisplayList, "Brotli decompression verified end-to-end.") {
		t.Fatalf("brotli decoded body text missing from DisplayList: %v", collectDrawTexts(brPage.DisplayList))
	}

	// Load Zstd-compressed HTML page end-to-end.
	zstdPage, err := f.LoadPage(ctx, ts.URL+"/zstd", 1280)
	if err != nil {
		t.Fatalf("LoadPage /zstd failed: %v", err)
	}
	if zstdPage.Title != "Zstd Decoded Page" {
		t.Fatalf("zstd page title = %q, want %q", zstdPage.Title, "Zstd Decoded Page")
	}
	if !displayListContainsText(zstdPage.DisplayList, "Zstd decompression verified end-to-end.") {
		t.Fatalf("zstd decoded body text missing from DisplayList: %v", collectDrawTexts(zstdPage.DisplayList))
	}
}

// ---------------------------------------------------------------------------
// 3. End-to-End Data Poisoning + uBlock Origin + Reader + Decoys + User Mod
// ---------------------------------------------------------------------------

func TestE2EDataPoisoningUBlockAndReaderMode(t *testing.T) {
	var reqMu sync.Mutex
	var lastQuery string
	var cssHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/article.css":
			cssHits.Add(1)
			w.Header().Set("Content-Type", "text/css")
			w.Header().Set("Cache-Control", "public, max-age=300")
			// Site CSS tries to make .ad-banner visible; uBlock cosmetic CSS must override it.
			_, _ = w.Write([]byte(`
				body { background: #ffffff; color: #111111; font-size: 16px; }
				.ad-banner { display: block; background: #ff0000; color: #ffffff; padding: 16px; }
				article { padding: 12px; }
			`))
		default:
			reqMu.Lock()
			lastQuery = r.URL.RawQuery
			reqMu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
  <title>Privacy Engineering Article</title>
  <link rel="stylesheet" href="/article.css">
</head>
<body>
  <div class="ad-banner">PROMOTED_AD_BANNER_SECRET_TEXT</div>
  <main>
    <article>
      <h1>Cobalt Privacy Architecture</h1>
      <p>Clean article prose renders reliably without ad clutter.</p>
      <a href="/next-story">Continue reading</a>
    </article>
    <aside>
      <h2>Related Sidebar Clutter</h2>
      <p>ASIDE_SIDEBAR_NOISE_TOKEN</p>
    </aside>
  </main>
</body>
</html>`))
		}
	}))
	defer srv.Close()

	f := newE2EFrame(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 3a. Disable clean-links to verify data-poisoning's query-param decoy rewriting end-to-end.
	if err := f.ModManager.SetEnabled("clean-links", false); err != nil {
		t.Fatalf("SetEnabled(clean-links, false) failed: %v", err)
	}
	// Load page with tracking query params, embedded .ad-banner, external stylesheet, and links.
	targetURL := srv.URL + "/article?id=7&utm_source=real_campaign&fbclid=real_fb_123"
	page, err := f.LoadPage(ctx, targetURL, 1280)
	if err != nil {
		t.Fatalf("LoadPage failed: %v", err)
	}
	if err := f.ModManager.SetEnabled("clean-links", true); err != nil {
		t.Fatalf("SetEnabled(clean-links, true) failed: %v", err)
	}

	reqMu.Lock()
	gotQuery := lastQuery
	reqMu.Unlock()

	if !strings.Contains(gotQuery, "id=7") {
		t.Errorf("non-tracking param id=7 was lost; server received query %q", gotQuery)
	}
	if strings.Contains(gotQuery, "real_campaign") {
		t.Errorf("utm_source was NOT poisoned; server received query %q", gotQuery)
	}
	if strings.Contains(gotQuery, "real_fb_123") {
		t.Errorf("fbclid was NOT poisoned; server received query %q", gotQuery)
	}
	if !strings.Contains(gotQuery, "utm_source=") || !strings.Contains(gotQuery, "fbclid=") {
		t.Errorf("expected poisoned utm_source and fbclid params present, got query %q", gotQuery)
	}
	if stats := f.NetClient.PoisonStats(); stats.TrackerParamsPoisoned == 0 {
		t.Errorf("expected PoisonStats.TrackerParamsPoisoned > 0, got %+v", stats)
	}
	if cssHits.Load() == 0 {
		t.Errorf("expected external stylesheet /article.css to be fetched")
	}
	if page.StylesheetCount == 0 {
		t.Errorf("expected page.StylesheetCount > 0")
	}

	// Verify link hit region exists.
	hasLink := false
	for _, hr := range page.DisplayList.HitRegions {
		if hr.Kind == types.HitLink && strings.Contains(hr.Href, "/next-story") {
			hasLink = true
			break
		}
	}
	if !hasLink {
		t.Errorf("expected HitLink for /next-story in DisplayList.HitRegions, got %+v", page.DisplayList.HitRegions)
	}

	// 3b. Verify ublock-origin cosmetic CSS hides .ad-banner (zero DrawText for ad text) while real article renders.
	if displayListContainsText(page.DisplayList, "PROMOTED_AD_BANNER_SECRET_TEXT") {
		t.Fatalf("uBlock cosmetic CSS failed to hide .ad-banner text in DisplayList")
	}
	if !displayListContainsText(page.DisplayList, "Cobalt Privacy Architecture") {
		t.Fatalf("real article heading missing from DisplayList")
	}
	if !displayListContainsText(page.DisplayList, "Clean article prose renders reliably without ad clutter.") {
		t.Fatalf("real article paragraph missing from DisplayList")
	}

	// Before enabling cobalt-reader, <aside> content must be rendered.
	if !displayListContainsText(page.DisplayList, "ASIDE_SIDEBAR_NOISE_TOKEN") {
		t.Fatalf("expected <aside> text to render before enabling cobalt-reader")
	}

	// 3c. Verify ublock-origin network blocking blocks adsbygoogle.js in microseconds.
	const adScriptURL = "https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js"
	hookCtx := &types.ModHookContext{
		URL:     adScriptURL,
		Method:  http.MethodGet,
		Headers: make(http.Header),
		Metadata: map[string]string{
			"resource_type": "script",
			"page_url":      srv.URL + "/article",
		},
	}
	blockStart := time.Now()
	if err := f.ModManager.RunRequestHooks(hookCtx); err != nil {
		t.Fatalf("RunRequestHooks error: %v", err)
	}
	blockDur := time.Since(blockStart)
	t.Logf("uBlock network block for %s completed in %v (rule=%q)", adScriptURL, blockDur, hookCtx.Metadata["ublock_rule"])

	if !hookCtx.Cancel {
		t.Fatalf("expected ublock-origin to cancel request to %s", adScriptURL)
	}
	if hookCtx.Metadata["ublock_blocked"] != "true" || hookCtx.Metadata["blocked_by"] != "ublock-origin" {
		t.Fatalf("expected ublock metadata on blocked request, got %+v", hookCtx.Metadata)
	}
	// Even under -race detector, local filter matching runs far below 50ms (typically tens of microseconds).
	if blockDur > 50*time.Millisecond {
		t.Errorf("uBlock network block took unexpectedly long: %v", blockDur)
	}

	// Also verify Frame.LoadPage short-circuits navigation to the ad script URL without network I/O.
	if _, err := f.LoadPage(ctx, adScriptURL, 1280); err == nil {
		t.Fatalf("expected LoadPage(%q) to be blocked by ublock-origin", adScriptURL)
	}

	// 3d. Toggle cobalt-reader ON -> strips <aside> content and applies reader styling on next LoadPage.
	if err := f.ModManager.SetEnabled("cobalt-reader", true); err != nil {
		t.Fatalf("SetEnabled(cobalt-reader, true) failed: %v", err)
	}
	readerPage, err := f.LoadPage(ctx, srv.URL+"/article?id=9", 1280)
	if err != nil {
		t.Fatalf("LoadPage with cobalt-reader failed: %v", err)
	}
	if displayListContainsText(readerPage.DisplayList, "ASIDE_SIDEBAR_NOISE_TOKEN") {
		t.Fatalf("expected cobalt-reader to strip <aside> text from DisplayList")
	}
	if !displayListContainsText(readerPage.DisplayList, "Cobalt Privacy Architecture") {
		t.Fatalf("expected cobalt-reader to keep main article heading")
	}
	// cobalt-reader/mod.css sets `html { background: #fafaf7; }` and `body { background: #fafaf7; color: #222; font: 18px/1.7 ... }`.
	wantReaderBg := types.Color{R: 0xfa, G: 0xfa, B: 0xf7, A: 255}
	hasReaderBg := readerPage.DisplayList.Background == wantReaderBg
	if !hasReaderBg {
		for _, cmd := range readerPage.DisplayList.Commands {
			if cmd.Op == types.DrawFillRect && cmd.Color == wantReaderBg {
				hasReaderBg = true
				break
			}
		}
	}
	if !hasReaderBg {
		t.Errorf("expected cobalt-reader styling (#fafaf7 background) in DisplayList, got background=%+v", readerPage.DisplayList.Background)
	}
}

func TestE2ECleanLinksAntiRelayAndDOMRewrite(t *testing.T) {
	var relayHits atomic.Int32
	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relayHits.Add(1)
		http.Error(w, "relay server should never be contacted", http.StatusTeapot)
	}))
	defer relaySrv.Close()

	var destMu sync.Mutex
	var gotDestPath, gotDestQuery string
	destSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destMu.Lock()
		gotDestPath = r.URL.Path
		gotDestQuery = r.URL.RawQuery
		destMu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Direct File Release</title></head>
<body>
  <main>
    <h1>Direct Download Ready</h1>
    <p><a href="https://www.google.com/url?q=https%3A%2F%2Fcdn.example.org%2Fcobalt.tar.gz%3Futm_source%3Dsearch&amp;sa=U">Download Tarball</a></p>
    <p><a href="https://nam10.safelinks.protection.outlook.com/?url=https%3A%2F%2Fdocs.example.org%2Fnotes%3Fid%3D12%26fbclid%3Dtrack99&amp;data=05">Release Notes</a></p>
    <p><a href="https://github.com/login/oauth/authorize?client_id=abc&amp;redirect_uri=https%3A%2F%2Fapp.example.org%2Fcb">Sign In</a></p>
  </main>
</body>
</html>`))
	}))
	defer destSrv.Close()

	f := newE2EFrame(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Navigate through a file-download relay wrapping a tracked destination URL.
	directWithTracking := destSrv.URL + "/releases/v1?id=99&utm_source=newsletter&fbclid=fb123"
	relayedURL := relaySrv.URL + "/download?url=" + url.QueryEscape(directWithTracking)

	page, err := f.LoadPage(ctx, relayedURL, 1280)
	if err != nil {
		t.Fatalf("LoadPage through relay failed: %v", err)
	}

	if hits := relayHits.Load(); hits != 0 {
		t.Fatalf("expected relay server to receive 0 hits (completely bypassed), got %d", hits)
	}

	destMu.Lock()
	p, q := gotDestPath, gotDestQuery
	destMu.Unlock()
	if p != "/releases/v1" {
		t.Errorf("destination path = %q, want %q", p, "/releases/v1")
	}
	if q != "id=99" {
		t.Errorf("destination query = %q, want %q (tracking params must be stripped)", q, "id=99")
	}
	if page.Title != "Direct File Release" {
		t.Errorf("page.Title = %q, want %q", page.Title, "Direct File Release")
	}

	// Verify DOM <a href> links were unwrapped and cleaned before layout hit-region generation.
	var hrefs []string
	for _, hr := range page.DisplayList.HitRegions {
		if hr.Kind == types.HitLink {
			hrefs = append(hrefs, hr.Href)
		}
	}
	if !slices.Contains(hrefs, "https://cdn.example.org/cobalt.tar.gz") {
		t.Errorf("expected unwrapped Google relay link in HitRegions, got %v", hrefs)
	}
	if !slices.Contains(hrefs, "https://docs.example.org/notes?id=12") {
		t.Errorf("expected unwrapped Outlook SafeLink in HitRegions, got %v", hrefs)
	}
	if !slices.Contains(hrefs, "https://github.com/login/oauth/authorize?client_id=abc&redirect_uri=https%3A%2F%2Fapp.example.org%2Fcb") {
		t.Errorf("expected OAuth link preserved untouched in HitRegions, got %v", hrefs)
	}
}

func TestE2EYouTubeNativeRendersDisplayList(t *testing.T) {
	f := newE2EFrame(t, nil)
	if err := f.ModManager.SetEnabled("youtube-native", true); err != nil {
		t.Fatalf("enabling youtube-native failed: %v", err)
	}
	ytURL := "https://www.youtube.com/results?search_query=cobalt"
	ytHTML := `<!doctype html><html><head><title>YouTube</title></head><body><ytd-app></ytd-app><script>var ytInitialData = {
		"contents": {"twoColumnSearchResultsRenderer": {"primaryContents": {"sectionListRenderer": {"contents": [{"itemSectionRenderer": {"contents": [
			{"videoRenderer": {
				"videoId": "dQw4w9WgXcQ",
				"title": {"simpleText": "Cobalt Browser Deep Dive"},
				"ownerText": {"simpleText": "Systems Channel"},
				"shortViewCountText": {"simpleText": "250K views"},
				"publishedTimeText": {"simpleText": "1 week ago"},
				"lengthText": {"simpleText": "15:00"}
			}},
			{"videoRenderer": {
				"videoId": "abcDEF_1234",
				"title": {"simpleText": "Writing a Browser in Go"},
				"ownerText": {"simpleText": "Go Engineering"},
				"shortViewCountText": {"simpleText": "95K views"},
				"publishedTimeText": {"simpleText": "3 days ago"},
				"lengthText": {"simpleText": "22:10"}
			}}
		]}}]}}}}
	};</script></body></html>`

	hookCtx := &types.ModHookContext{
		URL:      ytURL,
		Method:   http.MethodGet,
		HTML:     ytHTML,
		Headers:  make(http.Header),
		Metadata: map[string]string{"resource_type": "document", "page_url": ytURL},
	}
	if err := f.ModManager.RunDOMHooks(hookCtx); err != nil {
		t.Fatalf("RunDOMHooks failed: %v", err)
	}
	if hookCtx.Metadata["youtube_native"] != "active" {
		t.Fatalf("expected youtube-native active, got metadata %+v", hookCtx.Metadata)
	}

	rendered, err := f.Engine.ParseAndLayout([]byte(hookCtx.HTML), ytURL, nil, 1280, f.ModManager.CollectInjectedCSS(ytURL))
	if err != nil {
		t.Fatalf("ParseAndLayout failed: %v", err)
	}
	if rendered.Title != "cobalt - YouTube" {
		t.Errorf("Title = %q, want %q", rendered.Title, "cobalt - YouTube")
	}
	if !displayListContainsText(rendered.DisplayList, "Cobalt Browser Deep Dive") {
		t.Errorf("expected rendered video title in DisplayList, got %v", collectDrawTexts(rendered.DisplayList))
	}
	if !displayListContainsText(rendered.DisplayList, "Writing a Browser in Go") {
		t.Errorf("expected second video title in DisplayList")
	}
	var hrefs []string
	for _, hr := range rendered.DisplayList.HitRegions {
		if hr.Kind == types.HitLink {
			hrefs = append(hrefs, hr.Href)
		}
	}
	if !slices.Contains(hrefs, "https://www.youtube.com/watch?v=dQw4w9WgXcQ") {
		t.Errorf("expected watch link in HitRegions, got %v", hrefs)
	}
	if !slices.Contains(hrefs, "https://www.youtube.com/watch?v=abcDEF_1234") {
		t.Errorf("expected second watch link in HitRegions, got %v", hrefs)
	}
}

func TestE2EDecoyBurstHitsLocalServer(t *testing.T) {
	var mu sync.Mutex
	var seenUAs []string
	var seenCookies []string

	decoySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenUAs = append(seenUAs, r.Header.Get("User-Agent"))
		seenCookies = append(seenCookies, r.Header.Get("Cookie"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("decoy ok"))
	}))
	defer decoySrv.Close()

	cfg := config.Default()
	cfg.Mods.Dirs = nil
	cfg.Poisoning.DecoyURLPools = []string{
		decoySrv.URL + "/wiki/Botany",
		decoySrv.URL + "/wiki/Astronomy",
		decoySrv.URL + "/wiki/Typography",
	}

	f := newE2EFrame(t, cfg)

	before := f.NetClient.PoisonStats().DecoysSent
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := f.NetClient.TriggerDecoyBurst(ctx); err != nil {
		t.Fatalf("TriggerDecoyBurst failed: %v", err)
	}

	after := f.NetClient.PoisonStats().DecoysSent
	if after <= before {
		t.Fatalf("expected PoisonStats.DecoysSent to increment: before=%d after=%d", before, after)
	}

	mu.Lock()
	uas := append([]string(nil), seenUAs...)
	cookies := append([]string(nil), seenCookies...)
	mu.Unlock()

	if len(uas) == 0 {
		t.Fatalf("expected decoy server to receive requests, got 0")
	}
	for i, ua := range uas {
		if ua != config.DefaultFirefoxUA {
			t.Errorf("decoy[%d] User-Agent = %q, want %q", i, ua, config.DefaultFirefoxUA)
		}
		if cookies[i] == "" {
			t.Errorf("decoy[%d] expected synthetic Cookie header", i)
		}
	}
}

func TestE2ECustomUserModFromDirAndDisplayListHook(t *testing.T) {
	// Drop a custom user mod into a temp cfg.Mods.Dirs directory with OnRequest + OnDOM + CSS.
	modsDir := t.TempDir()
	customDir := filepath.Join(modsDir, "custom-qa-mod")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatalf("mkdir custom mod: %v", err)
	}

	manifestJSON := `{
  "id": "custom-qa-mod",
  "name": "Custom QA User Mod",
  "version": "1.0.0",
  "author": "QA",
  "description": "End-to-end test user mod exercising onRequest, onDOM, and injected CSS.",
  "enabled_by_default": true,
  "permissions": ["engine.net", "engine.dom", "engine.css"],
  "matches": ["*://*/*"],
  "script": "mod.js",
  "style": "mod.css"
}`
	modJS := `
cobalt.registerHook("onRequest", function (req) {
  req.setHeader("X-Custom-User-Mod", "qa-verified");
});
cobalt.registerHook("onDOM", function (doc) {
  doc.title = "Custom Modded Title";
  doc.replaceHTML("ORIGINAL_PLACEHOLDER_TOKEN", "DOM_HOOK_TRANSFORMED_TEXT");
});
`
	modCSS := `html, body { background: #123456 !important; }`

	if err := os.WriteFile(filepath.Join(customDir, "manifest.json"), []byte(manifestJSON), 0o644); err != nil {
		t.Fatalf("write manifest.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "mod.js"), []byte(modJS), 0o644); err != nil {
		t.Fatalf("write mod.js: %v", err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "mod.css"), []byte(modCSS), 0o644); err != nil {
		t.Fatalf("write mod.css: %v", err)
	}

	var gotModHeader atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotModHeader.Store(r.Header.Get("X-Custom-User-Mod"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Original Title</title></head>
<body><h1>ORIGINAL_PLACEHOLDER_TOKEN</h1></body>
</html>`))
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.Mods.Dirs = []string{modsDir}
	f := newE2EFrame(t, cfg)

	// Verify disk mod was discovered and enabled.
	foundCustom := false
	for _, m := range f.ModManager.ListMods() {
		if m.ID == "custom-qa-mod" && m.Enabled && m.HasJS && m.HasCSS {
			foundCustom = true
			break
		}
	}
	if !foundCustom {
		t.Fatalf("custom-qa-mod not discovered/enabled from cfg.Mods.Dirs; mods=%+v", f.ModManager.ListMods())
	}

	// Register deep-access OnDisplayList hook on the same ModManager.
	sentinelColor := types.Color{R: 0xab, G: 0xcd, B: 0xef, A: 255}
	var dlHookCalls atomic.Int32
	err := f.ModManager.RegisterNativeMod(mod.NativeMod{
		ID:               "custom-qa-displaylist",
		Name:             "Custom QA DisplayList Hook",
		Version:          "1.0.0",
		EnabledByDefault: true,
		Permissions:      []string{"engine.displaylist"},
		Matches:          []string{"*://*/*"},
		OnDisplayList: func(dl *types.DisplayList, pageURL string) error {
			dlHookCalls.Add(1)
			dl.Commands = append(dl.Commands, types.DrawCmd{
				Op:    types.DrawFillRect,
				Rect:  types.Rect{X: 1, Y: 2, W: 3, H: 4},
				Color: sentinelColor,
			})
			return nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterNativeMod failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := f.LoadPage(ctx, srv.URL+"/custom", 1024)
	if err != nil {
		t.Fatalf("LoadPage failed: %v", err)
	}

	// Assert OnRequest header reached server.
	if h, _ := gotModHeader.Load().(string); h != "qa-verified" {
		t.Errorf("X-Custom-User-Mod header = %q, want %q", h, "qa-verified")
	}

	// Assert OnDOM title & HTML rewrite took effect.
	if page.Title != "Custom Modded Title" {
		t.Errorf("page.Title = %q, want %q", page.Title, "Custom Modded Title")
	}
	if !displayListContainsText(page.DisplayList, "DOM_HOOK_TRANSFORMED_TEXT") {
		t.Errorf("expected DOM_HOOK_TRANSFORMED_TEXT in DisplayList, got %v", collectDrawTexts(page.DisplayList))
	}
	if displayListContainsText(page.DisplayList, "ORIGINAL_PLACEHOLDER_TOKEN") {
		t.Errorf("ORIGINAL_PLACEHOLDER_TOKEN should have been replaced by onDOM hook")
	}

	// Assert mod.css applied.
	wantCSSBg := types.Color{R: 0x12, G: 0x34, B: 0x56, A: 255}
	hasCSSBg := page.DisplayList.Background == wantCSSBg
	if !hasCSSBg {
		for _, cmd := range page.DisplayList.Commands {
			if cmd.Op == types.DrawFillRect && cmd.Color == wantCSSBg {
				hasCSSBg = true
				break
			}
		}
	}
	if !hasCSSBg {
		t.Errorf("expected mod.css background #123456 in DisplayList, got background=%+v", page.DisplayList.Background)
	}

	// Assert OnDisplayList hook ran and injected sentinel command.
	if dlHookCalls.Load() != 1 {
		t.Errorf("OnDisplayList hook calls = %d, want 1", dlHookCalls.Load())
	}
	hasSentinel := false
	for _, cmd := range page.DisplayList.Commands {
		if cmd.Op == types.DrawFillRect && cmd.Color == sentinelColor {
			hasSentinel = true
			break
		}
	}
	if !hasSentinel {
		t.Errorf("sentinel DrawFillRect from OnDisplayList hook missing in DisplayList")
	}
}

// ---------------------------------------------------------------------------
// 4. End-to-End CLI Smoke Test & Full-Site Speed Benchmark
// ---------------------------------------------------------------------------

func TestE2ECLIBenchSmoke(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/smoke.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte(`body { font-family: sans-serif; margin: 16px; } h1 { color: #2563eb; }`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
  <title>Cobalt CLI Smoke</title>
  <link rel="stylesheet" href="/smoke.css">
</head>
<body>
  <main>
    <h1>Cobalt CLI Bench Smoke Test</h1>
    <p>Verifying headless benchmark mode end-to-end.</p>
    <a href="/docs">Documentation</a>
  </main>
</body>
</html>`))
		}
	}))
	defer srv.Close()

	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	binPath := filepath.Join(t.TempDir(), "cobalt")

	buildCtx, buildCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer buildCancel()
	buildCmd := exec.CommandContext(buildCtx, "go", "build", "-o", binPath, "./cmd/cobalt")
	buildCmd.Dir = repoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/cobalt failed: %v\n%s", err, string(out))
	}

	runCtx, runCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer runCancel()
	runCmd := exec.CommandContext(runCtx, binPath, "--bench", srv.URL, "--no-decoys")
	runCmd.Dir = t.TempDir()
	// Isolate HOME so host ~/.config/cobalt state does not affect the smoke test.
	runCmd.Env = append(os.Environ(), "HOME="+t.TempDir())

	outBytes, err := runCmd.CombinedOutput()
	output := string(outBytes)
	t.Logf("cobalt --bench output:\n%s", output)
	if err != nil {
		t.Fatalf("cobalt --bench exited with error: %v\noutput:\n%s", err, output)
	}

	for _, want := range []string{
		"Parse:",
		"Style:",
		"Layout:",
		"Total:",
		"[CORE]",
		"core-firefox-identity [CORE]",
		"core-render-engine [CORE]",
		"data-poisoning [CORE]",
		"Firefox/133.0",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("CLI --bench stdout missing %q\nfull output:\n%s", want, output)
		}
	}
}

func buildRealisticSiteHTML() []byte {
	var b strings.Builder
	b.WriteString(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Cobalt Benchmark — Realistic Multi-Section Portal</title>
  <link rel="stylesheet" href="/css/base.css">
  <link rel="stylesheet" href="/css/components.css">
</head>
<body>
  <header class="site-header">
    <div class="brand">Cobalt Daily</div>
    <nav class="top-nav">
      <a href="/news?utm_source=nav&id=1">News</a>
      <a href="/tech?fbclid=track123&id=2">Technology</a>
      <a href="/science?gclid=track456&id=3">Science</a>
      <a href="/privacy?id=4">Privacy</a>
    </nav>
  </header>
  <div class="ad-banner">Top Sponsored Banner Advertisement</div>
  <main class="container">
    <section class="hero">
      <h1>High-Speed Privacy-First Browsing From Scratch</h1>
      <p class="lead">Measuring Cobalt's complete fetch, data-poisoning, uBlock filtering, HTML5 parsing, hash-indexed CSS cascade, and single-pass layout pipeline.</p>
    </section>
    <div class="grid">
      <div class="content">
`)
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&b, `
        <article class="card">
          <h2>Section %d: Systems Engineering &amp; Render Pipeline Analysis</h2>
          <p>Modern web documents mix semantic containers, flexbox grids, typography rules, and interactive controls. Cobalt parses HTML directly into a flat Arena DOM without heap pointer chasing, matches CSS selectors via hash-indexed tag, class, and ID buckets, and resolves geometry in a single pass.</p>
          <p>Meanwhile, active data poisoning neutralizes tracking query parameters such as <a href="/story/%d?id=%d&utm_source=feed&fbclid=abc%d">Read full report #%d</a> while uBlock Origin cosmetic and network filters keep the page crisp and distraction-free.</p>
          <div class="meta"><span>Category: Engineering</span> <span>Reading time: %d min</span></div>
        </article>
`, i, i, i, i, i, 3+i%5)
	}
	b.WriteString(`
        <section class="metrics-table">
          <h2>Pipeline Stage Summary</h2>
          <table>
            <thead><tr><th>Stage</th><th>Target</th><th>Architecture</th></tr></thead>
            <tbody>
              <tr><td>Network</td><td>Firefox 133 uTLS</td><td>Persistent HTTP/2 + DNS cache + Brotli/Zstd</td></tr>
              <tr><td>Privacy</td><td>Always-on Core</td><td>Decoy bursts + Param/Cookie poisoning + uBlock</td></tr>
              <tr><td>Parser</td><td>&lt; 1 ms</td><td>Arena DOM + Single-pass HTML5 tokenizer</td></tr>
              <tr><td>Layout</td><td>&lt; 2 ms</td><td>Hash-indexed CSS cascade + Block/Inline/Flex/Table</td></tr>
            </tbody>
          </table>
        </section>
      </div>
      <aside class="sidebar">
        <div class="widget">
          <h3>Trending Topics</h3>
          <ul>
            <li><a href="/t/1?utm_campaign=sidebar">Memory-safe Arena Allocators</a></li>
            <li><a href="/t/2?utm_campaign=sidebar">TLS Fingerprint Masquerading</a></li>
            <li><a href="/t/3?utm_campaign=sidebar">EasyList Fast Token Indexing</a></li>
            <li><a href="/t/4?utm_campaign=sidebar">Immediate-Mode GPU Rendering</a></li>
          </ul>
        </div>
        <div class="ad-slot">Sidebar Promoted Content</div>
      </aside>
    </div>
  </main>
  <footer class="site-footer">
    <p>&copy; 2026 Cobalt Benchmark Fixture — <a href="https://www.google-analytics.com/collect?v=2">Tracker link</a></p>
  </footer>
</body>
</html>`)
	return []byte(b.String())
}

const benchBaseCSS = `
* { box-sizing: border-box; }
html, body { margin: 0; padding: 0; font-family: system-ui, -apple-system, sans-serif; font-size: 16px; line-height: 1.6; color: #1f2937; background: #f8fafc; }
a { color: #2563eb; text-decoration: none; }
h1 { font-size: 32px; line-height: 1.2; margin: 0 0 12px 0; color: #0f172a; }
h2 { font-size: 22px; line-height: 1.3; margin: 0 0 8px 0; color: #1e293b; }
h3 { font-size: 18px; margin: 0 0 8px 0; }
p { margin: 0 0 10px 0; }
ul { margin: 0; padding-left: 20px; }
table { width: 100%; border-collapse: collapse; margin-top: 12px; }
th, td { border: 1px solid #cbd5e1; padding: 8px 10px; text-align: left; }
th { background: #e2e8f0; font-weight: 700; }
`

const benchComponentsCSS = `
.site-header { display: flex; justify-content: space-between; align-items: center; padding: 14px 24px; background: #0f172a; color: #f8fafc; }
.brand { font-size: 20px; font-weight: 700; }
.top-nav { display: flex; gap: 16px; }
.top-nav a { color: #e2e8f0; }
.container { max-width: 1120px; margin: 0 auto; padding: 20px; }
.hero { background: #ffffff; border: 1px solid #e2e8f0; border-radius: 8px; padding: 24px; margin-bottom: 20px; }
.lead { font-size: 18px; color: #475569; }
.grid { display: flex; gap: 20px; align-items: flex-start; }
.content { flex: 3; }
.sidebar { flex: 1; }
.card { background: #ffffff; border: 1px solid #e2e8f0; border-radius: 8px; padding: 18px; margin-bottom: 16px; }
.meta { display: flex; gap: 16px; font-size: 13px; color: #64748b; }
.widget { background: #ffffff; border: 1px solid #e2e8f0; border-radius: 8px; padding: 16px; }
.site-footer { text-align: center; padding: 20px; color: #64748b; border-top: 1px solid #e2e8f0; margin-top: 24px; }
`

func BenchmarkCobaltFullSiteLoad(b *testing.B) {
	siteHTML := buildRealisticSiteHTML()
	baseCSSBytes := []byte(benchBaseCSS)
	compCSSBytes := []byte(benchComponentsCSS)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/css/base.css":
			w.Header().Set("Content-Type", "text/css")
			if r.URL.Query().Get("cache") == "no" {
				w.Header().Set("Cache-Control", "no-store")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=300")
			}
			_, _ = w.Write(baseCSSBytes)
		case "/css/components.css":
			w.Header().Set("Content-Type", "text/css")
			if r.URL.Query().Get("cache") == "no" {
				w.Header().Set("Cache-Control", "no-store")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=300")
			}
			_, _ = w.Write(compCSSBytes)
		case "/cold":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(bytes.ReplaceAll(siteHTML, []byte(`.css"`), []byte(`.css?cache=no"`)))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=300")
			_, _ = w.Write(siteHTML)
		}
	}))
	defer srv.Close()

	runSub := func(b *testing.B, urlPath string, warmup bool) {
		f := newE2EFrame(b, nil)
		ctx := context.Background()
		target := srv.URL + urlPath

		if warmup {
			page, err := f.LoadPage(ctx, target, 1280)
			if err != nil {
				b.Fatalf("warmup LoadPage failed: %v", err)
			}
			if len(page.DisplayList.Commands) == 0 {
				b.Fatalf("warmup produced empty DisplayList")
			}
		}

		var sumParseUs, sumStyleUs, sumLayoutUs, sumPaintUs int64
		var sumTotalMs float64

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			page, err := f.LoadPage(ctx, target, 1280)
			if err != nil {
				b.Fatalf("LoadPage failed: %v", err)
			}
			if len(page.DisplayList.Commands) == 0 {
				b.Fatalf("empty DisplayList")
			}
			sumParseUs += page.Timings.ParseUs
			sumStyleUs += page.Timings.StyleUs
			sumLayoutUs += page.Timings.LayoutUs
			sumPaintUs += page.Timings.PaintUs
			sumTotalMs += page.Timings.TotalMs
		}
		b.StopTimer()

		n := float64(b.N)
		b.ReportMetric(float64(sumParseUs)/n, "parse_us/op")
		b.ReportMetric(float64(sumStyleUs)/n, "style_us/op")
		b.ReportMetric(float64(sumLayoutUs)/n, "layout_us/op")
		b.ReportMetric(float64(sumPaintUs)/n, "paint_us/op")
		b.ReportMetric(sumTotalMs/n, "total_ms/op")
	}

	b.Run("Cold", func(b *testing.B) {
		runSub(b, "/cold?id=42&utm_source=bench&fbclid=bench123", false)
	})

	b.Run("WarmCache", func(b *testing.B) {
		runSub(b, "/warm", true)
	})
}

// ---------------------------------------------------------------------------
// 7. Phase C Upgrades: Modern Visuals, Sandboxed JS, YouTube+Media, Brave Search
// ---------------------------------------------------------------------------

func TestE2EModernVisualsSVGGradientShadowGridFloat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
<title>Modern Visuals E2E</title>
<style>
  body { margin: 0; padding: 16px; background: #0f172a; color: #f8fafc; }
  .banner {
    background: linear-gradient(135deg, #2563eb, #db2777);
    box-shadow: 0 8px 20px rgba(0,0,0,0.45);
    border-radius: 12px;
    padding: 16px;
  }
  .grid {
    display: grid;
    grid-template-columns: repeat(2, 1fr);
    gap: 16px;
    margin-top: 16px;
  }
  .cell { background: #1e293b; padding: 12px; border-radius: 8px; }
  .float-card { float: left; width: 120px; height: 60px; margin-right: 12px; background: #10b981; }
  .clear { clear: both; }
</style>
</head>
<body>
  <div class="banner">
    <svg width="32" height="32" viewBox="0 0 32 32"><circle cx="16" cy="16" r="14" fill="#38bdf8"/></svg>
    <h1>Modern Banner</h1>
  </div>
  <div class="grid">
    <div class="cell">GRID_CELL_LEFT</div>
    <div class="cell">GRID_CELL_RIGHT</div>
  </div>
  <div>
    <div class="float-card">FLOATED_BOX</div>
    <p>WRAPPED_BESIDE_FLOAT</p>
    <div class="clear"></div>
  </div>
</body>
</html>`))
	}))
	defer srv.Close()

	f := newE2EFrame(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	page, err := f.LoadPage(ctx, srv.URL+"/", 1000)
	if err != nil {
		t.Fatalf("LoadPage failed: %v", err)
	}

	var hasSVGImage, hasGradient, hasShadow bool
	var leftX, rightX, floatX, textX float32
	for _, cmd := range page.DisplayList.Commands {
		switch cmd.Op {
		case types.DrawImage:
			if len(cmd.ImageBytes) > 0 {
				hasSVGImage = true
			}
		case types.DrawLinearGradient:
			if len(cmd.GradientStops) >= 2 {
				hasGradient = true
			}
		case types.DrawBoxShadow:
			hasShadow = true
		case types.DrawText:
			switch {
			case strings.Contains(cmd.Text, "GRID_CELL_LEFT"):
				leftX = cmd.Rect.X
			case strings.Contains(cmd.Text, "GRID_CELL_RIGHT"):
				rightX = cmd.Rect.X
			case strings.Contains(cmd.Text, "FLOATED_BOX"):
				floatX = cmd.Rect.X
			case strings.Contains(cmd.Text, "WRAPPED_BESIDE_FLOAT"):
				textX = cmd.Rect.X
			}
		}
	}

	if !hasSVGImage {
		t.Errorf("expected rasterized inline <svg> DrawImage command in DisplayList")
	}
	if !hasGradient {
		t.Errorf("expected DrawLinearGradient command in DisplayList")
	}
	if !hasShadow {
		t.Errorf("expected DrawBoxShadow command in DisplayList")
	}
	if rightX <= leftX+200 {
		t.Errorf("expected 2-column CSS Grid placement: leftX=%v rightX=%v", leftX, rightX)
	}
	if textX <= floatX+80 {
		t.Errorf("expected paragraph text narrowed beside float: floatX=%v textX=%v", floatX, textX)
	}
}

func TestE2EWebpageJSHydrationAndSecurityGuards(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/data.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"msg":"FETCH_HYDRATED_OK"}`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
<title>Initial Title</title>
<style>
  .highlight { color: #38bdf8; }
</style>
</head>
<body>
  <h1 id="headline">BEFORE_JS</h1>
  <div id="fetch-out">BEFORE_FETCH</div>
  <div id="ad-out">BEFORE_AD_CHECK</div>
  <div id="redir-out">BEFORE_REDIR_CHECK</div>
  <script>
    document.title = "JS Hydrated Title";
    var h = document.getElementById("headline");
    h.classList.add("highlight");
    h.innerHTML = "<span>AFTER_JS_DOM_HYDRATION</span>";

    // Attempt privileged scheme redirect — MUST be blocked!
    try {
      location.href = "cobalt://poison";
      document.getElementById("redir-out").textContent = "REDIR_NOT_THROWN";
    } catch (e) {
      document.getElementById("redir-out").textContent = "PRIVILEGED_REDIRECT_BLOCKED";
    }

    // Legitimate same-origin fetch works.
    fetch("/api/data.json").then(function(r) { return r.json(); }).then(function(d) {
      document.getElementById("fetch-out").textContent = d.msg;
    });

    // Tracker/ad fetch MUST be blocked by ublock-origin mod!
    fetch("https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js").then(
      function() { document.getElementById("ad-out").textContent = "AD_FETCH_UNEXPECTEDLY_ALLOWED"; },
      function() { document.getElementById("ad-out").textContent = "AD_FETCH_BLOCKED_BY_UBLOCK"; }
    );
  </script>
</body>
</html>`))
		}
	}))
	defer srv.Close()

	f := newE2EFrame(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	page, err := f.LoadPage(ctx, srv.URL+"/", 1280)
	if err != nil {
		t.Fatalf("LoadPage failed: %v", err)
	}

	if page.URL != srv.URL+"/" {
		t.Fatalf("location.href = cobalt://poison escaped to %q", page.URL)
	}
	if page.Title != "JS Hydrated Title" {
		t.Errorf("page.Title = %q, want %q", page.Title, "JS Hydrated Title")
	}
	if page.Timings.ScriptsExecuted < 1 {
		t.Errorf("expected ScriptsExecuted >= 1, got %d", page.Timings.ScriptsExecuted)
	}
	if !displayListContainsText(page.DisplayList, "AFTER_JS_DOM_HYDRATION") {
		t.Errorf("expected innerHTML DOM mutation in DisplayList, got %v", collectDrawTexts(page.DisplayList))
	}
	if !displayListContainsText(page.DisplayList, "FETCH_HYDRATED_OK") {
		t.Errorf("expected fetch() JSON hydration in DisplayList, got %v", collectDrawTexts(page.DisplayList))
	}
	if !displayListContainsText(page.DisplayList, "AD_FETCH_BLOCKED_BY_UBLOCK") {
		t.Errorf("expected ublock-origin to reject ad fetch(), got %v", collectDrawTexts(page.DisplayList))
	}
	if !displayListContainsText(page.DisplayList, "PRIVILEGED_REDIRECT_BLOCKED") {
		t.Errorf("expected cobalt:// redirect to be blocked, got %v", collectDrawTexts(page.DisplayList))
	}
}

func TestE2EYouTubeWatchVideoHitAndMediaValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html lang="en" data-cobalt-youtube="1">
<head><title>Cobalt Watch Demo - YouTube</title></head>
<body>
  <section class="yt-watch-hero">
    <video class="yt-player" width="640" height="360" poster="https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg" data-cobalt-play="https://www.youtube.com/watch?v=dQw4w9WgXcQ"></video>
    <button class="yt-play" type="button" data-cobalt-play="https://www.youtube.com/watch?v=dQw4w9WgXcQ">Play in Native Player (mpv)</button>
    <video width="320" height="180" data-cobalt-play="file:///etc/passwd"></video>
  </section>
  <script>document.title = "SHOULD_NOT_RUN_ON_COBALT_YOUTUBE";</script>
</body>
</html>`))
	}))
	defer srv.Close()

	f := newE2EFrame(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	page, err := f.LoadPage(ctx, srv.URL+"/watch?v=dQw4w9WgXcQ", 1280)
	if err != nil {
		t.Fatalf("LoadPage failed: %v", err)
	}
	if page.Title != "Cobalt Watch Demo - YouTube" {
		t.Errorf("expected JS skipped on data-cobalt-youtube=1 HTML, got title %q", page.Title)
	}
	if page.Timings.ScriptsExecuted != 0 {
		t.Errorf("expected 0 scripts executed on Cobalt-rendered YouTube HTML, got %d", page.Timings.ScriptsExecuted)
	}

	var videoHits []types.HitRegion
	for _, hr := range page.DisplayList.HitRegions {
		if hr.Kind == types.HitVideo {
			videoHits = append(videoHits, hr)
		}
	}
	if len(videoHits) < 2 {
		t.Fatalf("expected >= 2 HitVideo regions (<video> + play button), got %+v", videoHits)
	}
	for _, vh := range videoHits {
		if err := media.ValidateMediaURL(vh.MediaURL); err != nil {
			t.Errorf("HitVideo MediaURL %q failed ValidateMediaURL: %v", vh.MediaURL, err)
		}
		if vh.MediaURL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
			t.Errorf("unexpected HitVideo MediaURL %q", vh.MediaURL)
		}
	}

	// Verify media.ValidateMediaURL rejects unsafe inputs directly.
	for _, bad := range []string{"file:///etc/passwd", "cobalt://poison", "--ytdl-raw-options=x", "javascript:alert(1)"} {
		if err := media.ValidateMediaURL(bad); err == nil {
			t.Errorf("ValidateMediaURL(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestE2EDefaultSearchEngineBrave(t *testing.T) {
	if config.DefaultSearchURL != "https://search.brave.com/search?q=%s" {
		t.Fatalf("DefaultSearchURL = %q, want Brave Search", config.DefaultSearchURL)
	}
	cfg := config.Default()
	if cfg.UI.SearchURL != config.DefaultSearchURL {
		t.Fatalf("cfg.UI.SearchURL = %q, want %q", cfg.UI.SearchURL, config.DefaultSearchURL)
	}
	got := ui.NormalizeInput("golang generics", "")
	if got != "https://search.brave.com/search?q=golang+generics" {
		t.Fatalf("NormalizeInput default search = %q, want Brave Search query URL", got)
	}
	if strings.Contains(got, "duckduckgo") {
		t.Fatalf("default search URL must not reference DuckDuckGo: %q", got)
	}
}
