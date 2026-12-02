// Package app assembles Cobalt's Microkernel Frame, mounting every core engine
// subsystem and built-in/user mod onto the single unified deep-access Mod API.
package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/layout"
	"github.com/cinderflaer/cobalt/internal/mod"
	cnet "github.com/cinderflaer/cobalt/internal/net"
	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/cinderflaer/cobalt/internal/ui"
)

const (
	// Version is the current Cobalt build version.
	Version = "0.1.0-dev"

	// Core module identifiers mounted onto the unified Mod API.
	CoreModFirefoxIdentity = "core-firefox-identity"
	CoreModRenderEngine    = "core-render-engine"
	CoreModDataPoisoning   = "data-poisoning"
)

type subresourceBatchFetcher interface {
	FetchBatch(ctx context.Context, reqs []*types.FetchRequest) ([]*types.FetchResponse, []error)
}

// Frame is Cobalt's microkernel host connecting networking, data poisoning,
// the from-scratch HTML/CSS/layout engine, deep-access mods, and the native Gio UI.
type Frame struct {
	Config     *config.Config
	NetClient  types.NetClient
	Engine     types.Engine
	ModManager *mod.Manager

	ownsNetClient bool
	closeOnce     sync.Once
}

type frameOptions struct {
	netClient types.NetClient
	netOpts   []cnet.ClientOption
	engine    types.Engine
	modOpts   []mod.Option
	noDecoys  bool
}

// Option customizes NewFrame.
type Option func(*frameOptions)

// WithNetClient injects a custom NetClient implementation (e.g. offline test client).
func WithNetClient(client types.NetClient) Option {
	return func(o *frameOptions) { o.netClient = client }
}

// WithNetOptions appends internal/net.ClientOption values when Frame constructs its own NetClient.
func WithNetOptions(opts ...cnet.ClientOption) Option {
	return func(o *frameOptions) { o.netOpts = append(o.netOpts, opts...) }
}

// WithEngine injects a custom Engine implementation.
func WithEngine(engine types.Engine) Option {
	return func(o *frameOptions) { o.engine = engine }
}

// WithModOptions appends internal/mod.Option values when Frame constructs ModManager.
func WithModOptions(opts ...mod.Option) Option {
	return func(o *frameOptions) { o.modOpts = append(o.modOpts, opts...) }
}

// WithDisableBackgroundDecoys disables background decoy traffic (useful for offline tests and benchmarks).
func WithDisableBackgroundDecoys() Option {
	return func(o *frameOptions) { o.noDecoys = true }
}

// NewFrame initializes Cobalt's microkernel Frame and mounts all locked Core Modules
// alongside built-in and user mods onto the single unified ModManager.
func NewFrame(cfg *config.Config, opts ...Option) (*Frame, error) {
	if cfg == nil {
		cfg = config.Default()
	}

	var o frameOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}

	netClient := o.netClient
	ownsNet := false
	if netClient == nil {
		netOpts := append([]cnet.ClientOption(nil), o.netOpts...)
		if o.noDecoys {
			netOpts = append(netOpts, cnet.WithDisableBackgroundDecoys())
		}
		netClient = cnet.NewClient(cfg, netOpts...)
		ownsNet = true
	}

	cleanupOnErr := func() {
		if ownsNet && netClient != nil {
			_ = netClient.Close()
		}
	}

	engine := o.engine
	if engine == nil {
		vh := float32(cfg.UI.WindowHeight)
		if vh <= 0 {
			vh = 900
		}
		engine = layout.NewEngine(
			layout.WithDarkMode(strings.EqualFold(cfg.UI.Theme, "dark")),
			layout.WithViewportHeight(vh),
		)
	}

	modMgr, err := mod.NewManager(cfg.Mods, o.modOpts...)
	if err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("frame: init mod manager: %w", err)
	}

	// Mount every core engine subsystem onto the exact same deep-access Mod API
	// as locked-on Core Modules (Core: true — cannot be disabled).
	if err := modMgr.RegisterCoreModule(mod.NativeMod{
		ID:          CoreModFirefoxIdentity,
		Name:        "Firefox Identity",
		Version:     "133.0",
		Author:      "Cobalt",
		Description: "Firefox 133 Linux x86_64 TLS fingerprint (uTLS), HTTP/2, and header masquerading core module.",
		Permissions: []string{"engine.net", "engine.transport", mod.PermCore},
		Matches:     []string{"*"},
	}); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("frame: register %s: %w", CoreModFirefoxIdentity, err)
	}

	if err := modMgr.RegisterCoreModule(mod.NativeMod{
		ID:          CoreModRenderEngine,
		Name:        "Cobalt Render Engine",
		Version:     "1.0.0",
		Author:      "Cobalt",
		Description: "From-scratch Arena DOM, HTML5 tokenizer/tree builder, hash-indexed CSS cascade, and single-pass layout engine.",
		Permissions: []string{"engine.dom", "engine.css", "engine.layout", "engine.displaylist", mod.PermCore},
		Matches:     []string{"*"},
	}); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("frame: register %s: %w", CoreModRenderEngine, err)
	}

	if err := modMgr.RegisterCoreDataPoisoningMod(netClient); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("frame: register %s: %w", CoreModDataPoisoning, err)
	}

	return &Frame{
		Config:        cfg,
		NetClient:     netClient,
		Engine:        engine,
		ModManager:    modMgr,
		ownsNetClient: ownsNet,
	}, nil
}

// LoadPage runs Cobalt's complete high-speed fetch -> mod -> engine -> display-list
// pipeline for rawURL and returns the rendered page with full per-stage PageTimings.
func (f *Frame) LoadPage(ctx context.Context, rawURL string, viewportWidth float32) (*types.RenderedPage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetURL := strings.TrimSpace(rawURL)
	if targetURL == "" {
		return nil, errors.New("frame: empty URL")
	}
	if viewportWidth <= 0 || math.IsNaN(float64(viewportWidth)) || math.IsInf(float64(viewportWidth), 0) {
		viewportWidth = float32(f.Config.UI.WindowWidth)
		if viewportWidth <= 0 {
			viewportWidth = 1280
		}
	}

	start := time.Now()

	// 0. Custom mod-provided cobalt:// routes.
	if strings.HasPrefix(strings.ToLower(targetURL), "cobalt://") && f.ModManager != nil {
		if modHTML, handled := f.ModManager.ResolveModPage(targetURL); handled {
			injectedCSS := f.ModManager.CollectInjectedCSS(targetURL)
			rendered, err := f.Engine.ParseAndLayout([]byte(modHTML), targetURL, nil, viewportWidth, injectedCSS)
			if err != nil {
				return nil, err
			}
			_ = f.ModManager.RunDisplayListHooks(&rendered.DisplayList, targetURL)
			rendered.Timings.TotalMs = elapsedMs(start)
			return rendered, nil
		}
	}

	reqHeaders := make(http.Header)
	var injectedCSS []string
	var resp *types.FetchResponse
	var trackersBlocked int

	// 1. Mod request hooks (uBlock, Data Poisoning, custom JS/native mods, SyntheticResponse).
	if f.ModManager != nil {
		reqHook := &types.ModHookContext{
			URL:      targetURL,
			Method:   http.MethodGet,
			Headers:  reqHeaders,
			Metadata: map[string]string{"resource_type": "document", "page_url": targetURL},
		}
		_ = f.ModManager.RunRequestHooks(reqHook)
		if syn, ok := mod.GetSyntheticResponse(reqHook); ok {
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
			return nil, fmt.Errorf("frame: navigation to %s blocked by active mod", targetURL)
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
		timeout := f.Config.Net.RequestTimeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		var err error
		resp, err = f.NetClient.Fetch(ctx, &types.FetchRequest{
			URL:     targetURL,
			Method:  http.MethodGet,
			Headers: reqHeaders,
			Accept:  "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
			Timeout: timeout,
		})
		if err != nil {
			return nil, err
		}
	}

	finalURL := resp.URL
	if finalURL == "" {
		finalURL = targetURL
	}
	htmlBytes := resp.Body

	// 3. Kick off async subresource prefetching (stylesheets & images) to warm the HTTP cache
	// while response/DOM hooks and HTML parsing execute in parallel. Every prefetched request
	// passes through ModManager.RunRequestHooks so uBlock/privacy/user mods are always enforced.
	var prefetchWG sync.WaitGroup
	prefetchCtx, prefetchCancel := context.WithCancel(ctx)
	defer func() {
		prefetchCancel()
		prefetchWG.Wait()
	}()
	if bf, ok := f.NetClient.(subresourceBatchFetcher); ok && f.Config.Net.EnableHTTPCache && len(htmlBytes) > 0 && !resp.ShortCircuited {
		htmlSnapshot := htmlBytes
		prefetchWG.Add(1)
		go func() {
			defer prefetchWG.Done()
			f.prefetchSubresources(prefetchCtx, bf, htmlSnapshot, finalURL)
		}()
	}

	// 4. Response hooks, DOM hooks, and injected mod/cosmetic CSS.
	if f.ModManager != nil {
		respHook := &types.ModHookContext{
			URL:        finalURL,
			Method:     http.MethodGet,
			Headers:    resp.Headers,
			StatusCode: resp.StatusCode,
			HTML:       string(htmlBytes),
			Metadata:   map[string]string{"resource_type": "document", "page_url": finalURL},
		}
		_ = f.ModManager.RunResponseHooks(respHook)
		_ = f.ModManager.RunDOMHooks(respHook)
		if respHook.HTML != "" {
			htmlBytes = []byte(respHook.HTML)
		}
		injectedCSS = append(injectedCSS, respHook.InjectedCSS...)
		injectedCSS = append(injectedCSS, f.ModManager.CollectInjectedCSS(finalURL)...)
	}

	// 5. External stylesheet subresource fetcher with mod request filtering & per-page counters.
	var cssMu sync.Mutex
	localCSS := make(map[string][]byte)
	var subFetched, cacheHits int
	if resp.FromCache {
		cacheHits++
	}
	if resp.ShortCircuited {
		trackersBlocked++
	}

	cssFetcher := func(rawCSSURL string) ([]byte, error) {
		resolved := layout.ResolveURL(finalURL, rawCSSURL)
		if u, err := url.Parse(resolved); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("frame: blocked stylesheet subresource scheme %q", resolved)
		}
		cssMu.Lock()
		if cached, ok := localCSS[resolved]; ok {
			cssMu.Unlock()
			return cached, nil
		}
		cssMu.Unlock()

		subHeaders := make(http.Header)
		if f.ModManager != nil {
			subHook := &types.ModHookContext{
				URL:      resolved,
				Method:   http.MethodGet,
				Headers:  subHeaders,
				Metadata: map[string]string{"resource_type": "stylesheet", "page_url": finalURL},
			}
			_ = f.ModManager.RunRequestHooks(subHook)
			if syn, ok := mod.GetSyntheticResponse(subHook); ok {
				body := []byte(syn.Body)
				cssMu.Lock()
				localCSS[resolved] = body
				cssMu.Unlock()
				return body, nil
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

		subResp, subErr := f.NetClient.Fetch(ctx, &types.FetchRequest{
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
		localCSS[resolved] = subResp.Body
		cssMu.Unlock()
		return subResp.Body, nil
	}

	// 6. From-scratch HTML parse -> CSS cascade -> single-pass layout -> DisplayList.
	rendered, err := f.Engine.ParseAndLayout(htmlBytes, finalURL, cssFetcher, viewportWidth, injectedCSS)
	if err != nil {
		return nil, err
	}

	// 7. Deep-access DisplayList hooks.
	if f.ModManager != nil {
		_ = f.ModManager.RunDisplayListHooks(&rendered.DisplayList, finalURL)
	}

	// 8. Aggregate end-to-end timings across net + engine layers.
	rendered.Timings.DNSMs = resp.DNSMs
	rendered.Timings.TLSMs = resp.TLSMs
	rendered.Timings.TTFBMs = resp.TTFBMs
	rendered.Timings.SubresourcesFetched = subFetched
	rendered.Timings.CacheHits = cacheHits
	rendered.Timings.TrackersShortCircuited = trackersBlocked
	rendered.Timings.TotalMs = elapsedMs(start)
	return rendered, nil
}

// NewUIApp constructs Cobalt's native Gio BrowserApp wired directly to Frame's subsystems.
func (f *Frame) NewUIApp() *ui.BrowserApp {
	return ui.NewApp(f.Config, f.NetClient, f.Engine, f.ModManager)
}

// RunUI launches Cobalt's native Gio desktop browser window.
// If initialURL is non-empty and differs from HomeURL, the first tab navigates to it on startup.
func (f *Frame) RunUI(initialURL string) error {
	browserApp := f.NewUIApp()
	defer browserApp.Close()

	initial := strings.TrimSpace(initialURL)
	if initial != "" && !strings.EqualFold(initial, f.Config.UI.HomeURL) {
		browserApp.Navigate(initial)
	}
	return browserApp.Run()
}

// Close shuts down Frame's owned networking, poisoning, and background resources idempotently.
func (f *Frame) Close() error {
	var err error
	f.closeOnce.Do(func() {
		if f.ownsNetClient && f.NetClient != nil {
			err = f.NetClient.Close()
		}
	})
	return err
}

func (f *Frame) prefetchSubresources(ctx context.Context, bf subresourceBatchFetcher, htmlBytes []byte, baseURL string) {
	subs := cnet.PreScanSubresources(htmlBytes, baseURL)
	if len(subs) == 0 {
		return
	}
	reqs := make([]*types.FetchRequest, 0, len(subs))
	for _, s := range subs {
		target := s.URL
		headers := make(http.Header)
		resType := "image"
		accept := "image/avif,image/webp,image/png,image/svg+xml,image/*;q=0.8,*/*;q=0.5"
		if s.Kind == cnet.ResourceStylesheet {
			resType = "stylesheet"
			accept = "text/css,*/*;q=0.1"
		}
		if f.ModManager != nil {
			subHook := &types.ModHookContext{
				URL:      target,
				Method:   http.MethodGet,
				Headers:  headers,
				Metadata: map[string]string{"resource_type": resType, "page_url": baseURL},
			}
			_ = f.ModManager.RunRequestHooks(subHook)
			if subHook.Cancel {
				continue
			}
			if subHook.URL != "" {
				target = subHook.URL
			}
			if subHook.Headers != nil {
				headers = subHook.Headers
			}
		}
		reqs = append(reqs, &types.FetchRequest{
			URL:           target,
			Method:        http.MethodGet,
			Headers:       headers,
			Referer:       baseURL,
			Accept:        accept,
			IsSubresource: true,
		})
	}
	if len(reqs) > 0 {
		bf.FetchBatch(ctx, reqs)
	}
}

func elapsedMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}
