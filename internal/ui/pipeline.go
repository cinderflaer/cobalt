package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/dom"
	chtml "github.com/cinderflaer/cobalt/internal/html"
	"github.com/cinderflaer/cobalt/internal/js"
	"github.com/cinderflaer/cobalt/internal/media"
	"github.com/cinderflaer/cobalt/internal/types"
	xhtml "golang.org/x/net/html"
)

// DocumentLayouter is an optional Engine extension that styles and lays out an
// already-parsed (and potentially JS-mutated) DOM document without re-parsing.
type DocumentLayouter interface {
	LayoutDocument(doc *dom.Document, baseURL string, cssFetcher types.CSSFetcher, viewportWidth float32, injectedCSS []string) (*types.RenderedPage, error)
}

// SyntheticResponse carries a mod-generated response that bypasses network I/O.
type SyntheticResponse struct {
	StatusCode  int
	ContentType string
	Body        string
	Headers     http.Header
}

// PipelineHooks provides optional host integrations (such as Frame's mod
// SyntheticResponse extractor and subresource cache prefetcher) to RunPagePipeline.
type PipelineHooks struct {
	GetSyntheticResponse func(ctx *types.ModHookContext) (SyntheticResponse, bool)
	PrefetchSubresources func(ctx context.Context, htmlBytes []byte, baseURL string)
}

// PageRequest describes a single document navigation through Cobalt's page pipeline.
type PageRequest struct {
	URL           string
	Method        string
	Body          []byte
	Referer       string
	ViewportWidth float32
	JSConfig      config.JSConfig
}

// PageResult holds the completed rendered page and reusable artifacts from RunPagePipeline.
type PageResult struct {
	FinalURL string
	Rendered *types.RenderedPage
	RawHTML  []byte
	Doc      *dom.Document
	CSSCache map[string][]byte
	Timings  types.PageTimings
}

const (
	maxMetaRefreshHops = 3
	maxJSRedirectHops  = 2
)

var cobaltYouTubeMarker = []byte(`data-cobalt-youtube="1"`)

func syntheticFromHook(hooks PipelineHooks, hookCtx *types.ModHookContext) (SyntheticResponse, bool) {
	if hooks.GetSyntheticResponse != nil {
		return hooks.GetSyntheticResponse(hookCtx)
	}
	if hookCtx != nil && hookCtx.Metadata["cobalt.synthetic"] == "1" {
		return SyntheticResponse{
			StatusCode:  hookCtx.StatusCode,
			ContentType: hookCtx.Metadata["cobalt.synthetic_content_type"],
			Body:        hookCtx.HTML,
			Headers:     hookCtx.Headers,
		}, true
	}
	return SyntheticResponse{}, false
}

// RunPagePipeline executes Cobalt's unified document loading pipeline shared by
// Frame.LoadPage and BrowserApp:
//  1. Mod request hooks (clean-links, ublock-origin, data-poisoning, user mods, SyntheticResponse)
//  2. NetClient.Fetch + safe <meta http-equiv="refresh"> (max 3 hops, http(s) only)
//  3. YouTube InnerTube enhancement via media.EnhanceYouTubeHTML
//  4. Mod response hooks + DOM hooks + injected CSS
//  5. HTML parse -> sandboxed webpage JS execution (skipped on Cobalt-rendered YouTube HTML)
//     -> safe JS location redirect (max 2 hops, http(s) only) -> LayoutDocument / ParseAndLayout
//     -> DisplayList hooks
func RunPagePipeline(
	ctx context.Context,
	cfg *config.Config,
	netClient types.NetClient,
	engine types.Engine,
	mods types.ModManager,
	req PageRequest,
	hooks PipelineHooks,
) (*PageResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg == nil {
		cfg = config.Default()
	}
	targetURL := strings.TrimSpace(req.URL)
	if targetURL == "" {
		return nil, errors.New("pipeline: empty URL")
	}
	if engine == nil {
		return nil, errors.New("rendering engine unavailable")
	}

	viewportW := req.ViewportWidth
	if viewportW <= 0 || math.IsNaN(float64(viewportW)) || math.IsInf(float64(viewportW), 0) {
		viewportW = float32(cfg.UI.WindowWidth)
		if viewportW <= 0 {
			viewportW = 1280
		}
	}

	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	body := req.Body
	referer := req.Referer
	jsCfg := req.JSConfig

	startTime := time.Now()

	// 0. Custom mod-provided cobalt:// routes.
	if strings.HasPrefix(strings.ToLower(targetURL), "cobalt://") && mods != nil {
		if resolver, ok := mods.(modPageResolver); ok {
			if modHTML, handled := resolver.ResolveModPage(targetURL); handled {
				injectedCSS := mods.CollectInjectedCSS(targetURL)
				rendered, err := engine.ParseAndLayout([]byte(modHTML), targetURL, nil, viewportW, injectedCSS)
				if err != nil {
					return nil, err
				}
				if dlRunner, ok := mods.(displayListHookRunner); ok {
					_ = dlRunner.RunDisplayListHooks(&rendered.DisplayList, targetURL)
				}
				timings := rendered.Timings
				timings.TotalMs = float64(time.Since(startTime).Microseconds()) / 1000.0
				rendered.Timings = timings
				return &PageResult{
					FinalURL: targetURL,
					Rendered: rendered,
					RawHTML:  []byte(modHTML),
					Timings:  timings,
				}, nil
			}
		}
	}

	timeout := cfg.Net.RequestTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	var (
		metaHops        int
		jsHops          int
		subFetched      int
		cacheHits       int
		trackersBlocked int
		scriptUs        int64
		scriptsExecuted int
	)

	var (
		prefetchWG     sync.WaitGroup
		prefetchCancel context.CancelFunc
	)
	stopPrefetch := func() {
		if prefetchCancel != nil {
			prefetchCancel()
			prefetchCancel = nil
		}
		prefetchWG.Wait()
	}
	defer stopPrefetch()

	for {
		stopPrefetch()

		reqHeaders := make(http.Header)
		var injectedCSS []string
		var resp *types.FetchResponse

		// 1. Mod request hooks (clean-links, ublock-origin, data-poisoning, user mods, SyntheticResponse).
		if mods != nil {
			reqHook := &types.ModHookContext{
				URL:      targetURL,
				Method:   method,
				Headers:  reqHeaders,
				Metadata: map[string]string{"resource_type": "document", "page_url": targetURL},
			}
			_ = mods.RunRequestHooks(reqHook)
			if syn, ok := syntheticFromHook(hooks, reqHook); ok {
				status := syn.StatusCode
				if status == 0 {
					status = http.StatusOK
				}
				resp = &types.FetchResponse{
					URL:            targetURL,
					StatusCode:     status,
					Status:         fmt.Sprintf("%d %s", status, http.StatusText(status)),
					Headers:        syn.Headers,
					Body:           []byte(syn.Body),
					ContentType:    syn.ContentType,
					ShortCircuited: true,
				}
			} else if reqHook.Cancel {
				return nil, fmt.Errorf("navigation to %s blocked by active mod", targetURL)
			} else {
				if reqHook.URL != "" {
					targetURL = reqHook.URL
				}
				if reqHook.Headers != nil {
					reqHeaders = reqHook.Headers
				}
				injectedCSS = append(injectedCSS, reqHook.InjectedCSS...)
			}
		}

		// 2. Network fetch (unless satisfied by a mod SyntheticResponse).
		if resp == nil {
			if netClient == nil {
				return nil, errors.New("network client unavailable")
			}
			fetchReq := &types.FetchRequest{
				URL:     targetURL,
				Method:  method,
				Headers: reqHeaders,
				Body:    body,
				Referer: referer,
				Accept:  "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
				Timeout: timeout,
			}
			if method == http.MethodPost {
				fetchReq.ContentType = "application/x-www-form-urlencoded"
			}
			var err error
			resp, err = netClient.Fetch(ctx, fetchReq)
			if err != nil {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}

		finalURL := resp.URL
		if finalURL == "" {
			finalURL = targetURL
		}
		htmlBytes := resp.Body
		if resp.FromCache {
			cacheHits++
		}
		if resp.ShortCircuited {
			trackersBlocked++
		}

		// Safe immediate <meta http-equiv="refresh"> redirect (max 3 hops, http(s) only).
		if !resp.ShortCircuited && metaHops < maxMetaRefreshHops {
			if nextURL := extractMetaRefreshURL(htmlBytes, finalURL); nextURL != "" {
				metaHops++
				referer = finalURL
				targetURL = nextURL
				method = http.MethodGet
				body = nil
				continue
			}
		}

		// 3. YouTube InnerTube enhancer (Home feed, Search, Watch with <video data-cobalt-play>).
		if media.IsYouTubeURL(finalURL) {
			if enhanced, ok := media.EnhanceYouTubeHTML(ctx, finalURL, htmlBytes, netClient); ok {
				htmlBytes = enhanced
			}
		}

		// Kick off optional async subresource prefetching to warm HTTP cache while hooks & JS run.
		if hooks.PrefetchSubresources != nil && len(htmlBytes) > 0 && !resp.ShortCircuited {
			pctx, pcancel := context.WithCancel(ctx)
			prefetchCancel = pcancel
			snapshot := htmlBytes
			snapURL := finalURL
			prefetchWG.Add(1)
			go func() {
				defer prefetchWG.Done()
				hooks.PrefetchSubresources(pctx, snapshot, snapURL)
			}()
		}

		// 4. Response hooks + DOM hooks + injected CSS.
		if mods != nil {
			respHook := &types.ModHookContext{
				URL:        finalURL,
				Method:     method,
				Headers:    resp.Headers,
				StatusCode: resp.StatusCode,
				HTML:       string(htmlBytes),
				Metadata:   map[string]string{"resource_type": "document", "page_url": finalURL},
			}
			_ = mods.RunResponseHooks(respHook)
			_ = mods.RunDOMHooks(respHook)
			if respHook.HTML != "" {
				htmlBytes = []byte(respHook.HTML)
			}
			injectedCSS = append(injectedCSS, respHook.InjectedCSS...)
			injectedCSS = append(injectedCSS, mods.CollectInjectedCSS(finalURL)...)
		}

		// 5. External CSS subresource fetcher with mod request filtering & local cache.
		var cssMu sync.Mutex
		localCSSCache := make(map[string][]byte)

		cssFetcher := func(rawCSSURL string) ([]byte, error) {
			resolved := ResolveRelativeURL(finalURL, rawCSSURL)
			if !IsWebURL(resolved) {
				return nil, fmt.Errorf("pipeline: blocked stylesheet subresource scheme %q", resolved)
			}
			cssMu.Lock()
			if cached, ok := localCSSCache[resolved]; ok {
				cssMu.Unlock()
				return cached, nil
			}
			cssMu.Unlock()

			subHeaders := make(http.Header)
			if mods != nil {
				subHook := &types.ModHookContext{
					URL:      resolved,
					Method:   http.MethodGet,
					Headers:  subHeaders,
					Metadata: map[string]string{"resource_type": "stylesheet", "page_url": finalURL},
				}
				_ = mods.RunRequestHooks(subHook)
				if syn, ok := syntheticFromHook(hooks, subHook); ok {
					b := []byte(syn.Body)
					cssMu.Lock()
					localCSSCache[resolved] = b
					cssMu.Unlock()
					return b, nil
				}
				if subHook.Cancel {
					cssMu.Lock()
					trackersBlocked++
					cssMu.Unlock()
					return nil, nil
				}
				if subHook.URL != "" {
					resolved = subHook.URL
				}
				if subHook.Headers != nil {
					subHeaders = subHook.Headers
				}
			}

			if netClient == nil {
				return nil, errors.New("network client unavailable")
			}
			subResp, subErr := netClient.Fetch(ctx, &types.FetchRequest{
				URL:           resolved,
				Method:        http.MethodGet,
				Headers:       subHeaders,
				Referer:       finalURL,
				Accept:        "text/css,*/*;q=0.1",
				IsSubresource: true,
				Timeout:       5 * time.Second,
			})
			if subErr != nil {
				return nil, subErr
			}

			cssMu.Lock()
			subFetched++
			if subResp.FromCache {
				cacheHits++
			}
			if subResp.ShortCircuited {
				trackersBlocked++
			}
			localCSSCache[resolved] = subResp.Body
			cssMu.Unlock()
			return subResp.Body, nil
		}

		// 6. Parse HTML -> Execute webpage JS -> LayoutDocument (or ParseAndLayout fallback).
		var (
			doc      *dom.Document
			rendered *types.RenderedPage
			err      error
		)
		if docEngine, ok := engine.(DocumentLayouter); ok {
			parseStart := time.Now()
			doc = chtml.Parse(htmlBytes)
			parseUs := time.Since(parseStart).Microseconds()

			// Skip webpage JS on Cobalt-rendered YouTube HTML so Polymer bundles never burn 150ms.
			if jsCfg.Enabled && IsWebURL(finalURL) && !bytes.Contains(htmlBytes, cobaltYouTubeMarker) {
				execRes, _ := js.ExecutePageScripts(ctx, doc, finalURL, jsCfg, netClient, mods)
				if execRes != nil {
					scriptUs += execRes.Duration.Microseconds()
					scriptsExecuted += execRes.ScriptsExecuted
					if execRes.RedirectURL != "" && jsHops < maxJSRedirectHops &&
						IsWebURL(execRes.RedirectURL) &&
						AllowPageInitiatedNavigation(finalURL, execRes.RedirectURL) &&
						execRes.RedirectURL != finalURL {
						jsHops++
						referer = finalURL
						targetURL = execRes.RedirectURL
						method = http.MethodGet
						body = nil
						continue
					}
				}
			}

			rendered, err = docEngine.LayoutDocument(doc, finalURL, cssFetcher, viewportW, injectedCSS)
			if err != nil {
				return nil, err
			}
			rendered.Timings.ParseUs = parseUs
			rendered.Timings.ScriptUs = scriptUs
			rendered.Timings.ScriptsExecuted = scriptsExecuted
		} else {
			rendered, err = engine.ParseAndLayout(htmlBytes, finalURL, cssFetcher, viewportW, injectedCSS)
			if err != nil {
				return nil, err
			}
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		// 7. Deep-access DisplayList hooks.
		if dlRunner, ok := mods.(displayListHookRunner); ok {
			_ = dlRunner.RunDisplayListHooks(&rendered.DisplayList, finalURL)
		}

		// 8. Aggregate timings across network, JS, and layout engine layers.
		timings := rendered.Timings
		timings.DNSMs = resp.DNSMs
		timings.TLSMs = resp.TLSMs
		timings.TTFBMs = resp.TTFBMs
		if subFetched > 0 {
			timings.SubresourcesFetched = subFetched
		}
		timings.CacheHits += cacheHits
		timings.TrackersShortCircuited += trackersBlocked
		timings.TotalMs = float64(time.Since(startTime).Microseconds()) / 1000.0
		rendered.Timings = timings

		return &PageResult{
			FinalURL: finalURL,
			Rendered: rendered,
			RawHTML:  htmlBytes,
			Doc:      doc,
			CSSCache: localCSSCache,
			Timings:  timings,
		}, nil
	}
}

// extractMetaRefreshURL scans htmlBytes for an immediate <meta http-equiv="refresh" content="0; url=...">
// redirect and returns the resolved http(s) target URL if allowed by AllowPageInitiatedNavigation.
// Non-http(s) targets (cobalt://, file:, javascript:, etc.), delayed refreshes (>5s), and self-redirects return "".
func extractMetaRefreshURL(htmlBytes []byte, baseURL string) string {
	const maxScanBytes = 128 * 1024
	scan := htmlBytes
	if len(scan) > maxScanBytes {
		scan = scan[:maxScanBytes]
	}
	z := xhtml.NewTokenizer(bytes.NewReader(scan))
	templateDepth := 0
	for {
		tt := z.Next()
		switch tt {
		case xhtml.ErrorToken:
			return ""
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			if strings.EqualFold(string(name), "template") && templateDepth > 0 {
				templateDepth--
			}
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := strings.ToLower(string(name))
			if tag == "template" {
				if tt == xhtml.StartTagToken {
					templateDepth++
				}
				continue
			}
			if templateDepth > 0 || tag != "meta" || !hasAttr {
				continue
			}
			var httpEquiv, content string
			for {
				k, v, more := z.TagAttr()
				ks := strings.ToLower(string(k))
				if ks == "http-equiv" {
					httpEquiv = string(v)
				} else if ks == "content" {
					content = string(v)
				}
				if !more {
					break
				}
			}
			if !strings.EqualFold(strings.TrimSpace(httpEquiv), "refresh") {
				continue
			}
			rawTarget := parseMetaRefreshContent(content)
			if rawTarget == "" {
				continue
			}
			resolved := ResolveRelativeURL(baseURL, rawTarget)
			if !IsWebURL(resolved) || !AllowPageInitiatedNavigation(baseURL, resolved) {
				return ""
			}
			if resolved == baseURL {
				return ""
			}
			return resolved
		}
	}
}

func parseMetaRefreshContent(content string) string {
	s := strings.TrimSpace(content)
	if s == "" {
		return ""
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return ""
	}
	delay, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || delay < 0 || delay > 5.0 {
		return ""
	}
	rest := strings.TrimSpace(s[i:])
	if rest == "" {
		return ""
	}
	if rest[0] == ';' || rest[0] == ',' {
		rest = strings.TrimSpace(rest[1:])
	}
	if rest == "" {
		return ""
	}
	if len(rest) >= 3 && strings.EqualFold(rest[:3], "url") {
		after := strings.TrimSpace(rest[3:])
		if strings.HasPrefix(after, "=") {
			rest = strings.TrimSpace(after[1:])
		}
	}
	if rest == "" {
		return ""
	}
	if rest[0] == '\'' || rest[0] == '"' {
		q := rest[0]
		rest = rest[1:]
		if end := strings.IndexByte(rest, q); end >= 0 {
			rest = rest[:end]
		}
	}
	return strings.TrimSpace(rest)
}
