// Package app assembles Cobalt's Microkernel Frame, mounting every core engine
// subsystem and built-in/user mod onto the single unified deep-access Mod API.
package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/layout"
	"github.com/cinderflaer/cobalt/internal/media"
	"github.com/cinderflaer/cobalt/internal/mod"
	cnet "github.com/cinderflaer/cobalt/internal/net"
	"github.com/cinderflaer/cobalt/internal/proxy"
	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/cinderflaer/cobalt/internal/ui"
	"github.com/cinderflaer/cobalt/internal/webkit"
)

const (
	// Version is the current Cobalt build version.
	Version = "0.1.0-dev"

	// Core module identifiers mounted onto the unified Mod API.
	CoreModFirefoxIdentity = "core-firefox-identity"
	CoreModRenderEngine    = "core-render-engine"
	CoreModJSRuntime       = "core-js-runtime"
	CoreModMediaPlayer     = "core-media-player"
	CoreModDataPoisoning   = "data-poisoning"
)

type subresourceBatchFetcher interface {
	FetchBatch(ctx context.Context, reqs []*types.FetchRequest) ([]*types.FetchResponse, []error)
}

// Frame is Cobalt's microkernel host connecting networking, data poisoning,
// the from-scratch HTML/CSS/layout engine, sandboxed JS runtime, native media player,
// deep-access mods, and the native Gio UI.
type Frame struct {
	Config      *config.Config
	NetClient   types.NetClient
	Engine      types.Engine
	ModManager  *mod.Manager
	MediaPlayer *media.Player

	ownsNetClient bool
	ownsPlayer    bool
	closeOnce     sync.Once
}

type frameOptions struct {
	netClient   types.NetClient
	netOpts     []cnet.ClientOption
	engine      types.Engine
	modOpts     []mod.Option
	mediaPlayer *media.Player
	noDecoys    bool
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

// WithMediaPlayer injects a custom native media player instance.
func WithMediaPlayer(player *media.Player) Option {
	return func(o *frameOptions) { o.mediaPlayer = player }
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

	player := o.mediaPlayer
	ownsPlayer := false
	if player == nil {
		player = media.NewPlayer(cfg.Media)
		ownsPlayer = true
	}

	cleanupOnErr := func() {
		if ownsPlayer && player != nil {
			_ = player.Close()
		}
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
		Description: "From-scratch Arena DOM, HTML5 tokenizer/tree builder, CSS Grid/Flex/Float/SVG/Gradient/Shadow cascade, and single-pass layout engine.",
		Permissions: []string{"engine.dom", "engine.css", "engine.layout", "engine.displaylist", mod.PermCore},
		Matches:     []string{"*"},
	}); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("frame: register %s: %w", CoreModRenderEngine, err)
	}

	if err := modMgr.RegisterCoreModule(mod.NativeMod{
		ID:          CoreModJSRuntime,
		Name:        "Cobalt JS Runtime",
		Version:     "1.0.0",
		Author:      "Cobalt",
		Description: "Sandboxed per-page ECMAScript + DOM bridge (goja) with strict execution budgets and mod-gated fetch().",
		Permissions: []string{"engine.js", "engine.dom", mod.PermCore},
		Matches:     []string{"*"},
	}); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("frame: register %s: %w", CoreModJSRuntime, err)
	}

	if err := modMgr.RegisterCoreModule(mod.NativeMod{
		ID:          CoreModMediaPlayer,
		Name:        "Cobalt Native Media Player",
		Version:     "1.0.0",
		Author:      "Cobalt",
		Description: "Native external video playback (mpv + yt-dlp) and live YouTube InnerTube feed/watch enhancer.",
		Permissions: []string{"engine.media", "engine.net", mod.PermCore},
		Matches:     []string{"*"},
	}); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("frame: register %s: %w", CoreModMediaPlayer, err)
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
		MediaPlayer:   player,
		ownsNetClient: ownsNet,
		ownsPlayer:    ownsPlayer,
	}, nil
}

func (f *Frame) pipelineHooks() ui.PipelineHooks {
	hooks := ui.PipelineHooks{
		GetSyntheticResponse: func(ctx *types.ModHookContext) (ui.SyntheticResponse, bool) {
			syn, ok := mod.GetSyntheticResponse(ctx)
			if !ok {
				return ui.SyntheticResponse{}, false
			}
			return ui.SyntheticResponse{
				StatusCode:  syn.StatusCode,
				ContentType: syn.ContentType,
				Body:        syn.Body,
				Headers:     syn.Headers,
			}, true
		},
	}
	if bf, ok := f.NetClient.(subresourceBatchFetcher); ok && f.Config != nil && f.Config.Net.EnableHTTPCache {
		hooks.PrefetchSubresources = func(ctx context.Context, htmlBytes []byte, baseURL string) {
			f.prefetchSubresources(ctx, bf, htmlBytes, baseURL)
		}
	}
	return hooks
}

// LoadPage runs Cobalt's complete high-speed fetch -> YouTube enhancer -> mod -> JS -> engine -> display-list
// pipeline for rawURL and returns the rendered page with full per-stage PageTimings.
func (f *Frame) LoadPage(ctx context.Context, rawURL string, viewportWidth float32) (*types.RenderedPage, error) {
	res, err := ui.RunPagePipeline(ctx, f.Config, f.NetClient, f.Engine, f.ModManager, ui.PageRequest{
		URL:           rawURL,
		Method:        http.MethodGet,
		ViewportWidth: viewportWidth,
		JSConfig:      f.Config.JS,
	}, f.pipelineHooks())
	if err != nil {
		return nil, err
	}
	return res.Rendered, nil
}

// NewUIApp constructs Cobalt's native Gio BrowserApp wired directly to Frame's subsystems.
func (f *Frame) NewUIApp() *ui.BrowserApp {
	return ui.NewApp(
		f.Config, f.NetClient, f.Engine, f.ModManager,
		ui.WithMediaPlayer(f.MediaPlayer),
		ui.WithJSConfig(f.Config.JS),
		ui.WithPipelineHooks(f.pipelineHooks()),
	)
}

// RunWebKitUI starts Cobalt's loopback-only Firefox 133/uBlock/Data-Poisoning/Clean-Links
// privacy proxy and launches Cobalt's Wayland translucent frosted-glass GTK4 + WebKitGTK 6.0 shell.
func (f *Frame) RunWebKitUI(initialURL string) error {
	proxySrv, err := proxy.New(f.NetClient, f.ModManager, proxy.WithConfig(f.Config))
	if err != nil {
		return fmt.Errorf("frame: start local privacy proxy: %w", err)
	}
	defer func() { _ = proxySrv.Close() }()

	wkApp := webkit.NewApp(f.Config, f.NetClient, f.ModManager, proxySrv.ProxyURL())
	defer wkApp.Close()

	return wkApp.Run(initialURL)
}

// RunUI launches Cobalt's desktop browser window using the configured engine
// ("webkit" default: GTK4 + WebKitGTK 6.0 + local privacy proxy; "cobalt": from-scratch Go/Gio engine).
// If initialURL is non-empty and differs from HomeURL, the first tab navigates to it on startup.
func (f *Frame) RunUI(initialURL string) error {
	if f.Config != nil && strings.EqualFold(strings.TrimSpace(f.Config.UI.Engine), config.EngineCobalt) {
		browserApp := f.NewUIApp()
		defer browserApp.Close()

		initial := strings.TrimSpace(initialURL)
		if initial != "" && !strings.EqualFold(initial, f.Config.UI.HomeURL) {
			browserApp.Navigate(initial)
		}
		return browserApp.Run()
	}
	return f.RunWebKitUI(initialURL)
}

// Close shuts down Frame's owned networking, poisoning, media player, and background resources idempotently.
func (f *Frame) Close() error {
	var err error
	f.closeOnce.Do(func() {
		var errs []error
		if f.ownsPlayer && f.MediaPlayer != nil {
			if perr := f.MediaPlayer.Close(); perr != nil {
				errs = append(errs, perr)
			}
		}
		if f.ownsNetClient && f.NetClient != nil {
			if nerr := f.NetClient.Close(); nerr != nil {
				errs = append(errs, nerr)
			}
		}
		err = errors.Join(errs...)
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
