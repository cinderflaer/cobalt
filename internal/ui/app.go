package ui

import (
	"context"
	"fmt"
	"image"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/media"
	"github.com/cinderflaer/cobalt/internal/types"
)

// Optional deep-access ModManager interfaces (structural typing, zero edits to internal/types).
type coreModChecker interface {
	IsCore(id string) bool
}

type displayListHookRunner interface {
	RunDisplayListHooks(dl *types.DisplayList, pageURL string) error
}

type modPageResolver interface {
	ResolveModPage(route string) (string, bool)
}

// uiEvent delivers async background results safely back to the UI goroutine.
type uiEvent struct {
	tabID          int
	loadSeq        uint64
	finalURL       string
	rendered       *types.RenderedPage
	rawHTML        []byte
	doc            *dom.Document
	cssCache       map[string][]byte
	timings        types.PageTimings
	err            error
	isRelayout     bool
	refreshDisplay bool
	mediaStatus    string
	mediaStatusErr bool
}

// AppOption customizes optional BrowserApp integrations while keeping NewApp
// backwards-compatible with existing 4-argument callers.
type AppOption func(*BrowserApp)

// WithMediaPlayer attaches a native media player (e.g. mpv) for HitVideo clicks.
func WithMediaPlayer(p *media.Player) AppOption {
	return func(a *BrowserApp) { a.mediaPlayer = p }
}

// WithJSConfig overrides the webpage JS execution configuration for page loads.
func WithJSConfig(jsCfg config.JSConfig) AppOption {
	return func(a *BrowserApp) { a.jsCfg = jsCfg }
}

// WithPipelineHooks attaches optional host pipeline hooks (SyntheticResponse, subresource prefetch).
func WithPipelineHooks(h PipelineHooks) AppOption {
	return func(a *BrowserApp) { a.pipelineHooks = h }
}

// BrowserApp is the top-level native Gio browser application.
type BrowserApp struct {
	cfg           *config.Config
	netClient     types.NetClient
	engine        types.Engine
	mods          types.ModManager
	mediaPlayer   *media.Player
	ownsPlayer    bool
	jsCfg         config.JSConfig
	pipelineHooks PipelineHooks

	theme    *UITheme
	state    *BrowserState
	sidebar  *SidebarWidget
	viewport *ViewportWidget
	pages    *PagesWidget
	drawers  *DrawerWidget
	imgCache *ImageCache

	events chan uiEvent

	winMu  sync.Mutex
	window *app.Window

	lastViewportWidthDp float32
	pendingRelayoutAt   time.Time
	relayoutScheduled   bool
	relayoutWidthDp     float32
	relayoutTabID       int

	shortcutTag struct{}
	closed      atomic.Bool
	stopTicker  chan struct{}
}

// NewApp constructs a decoupled Cobalt native Gio UI wired to the shared subsystem interfaces.
func NewApp(cfg *config.Config, netClient types.NetClient, engine types.Engine, mods types.ModManager, opts ...AppOption) *BrowserApp {
	if cfg == nil {
		cfg = config.Default()
	}
	a := &BrowserApp{
		cfg:        cfg,
		netClient:  netClient,
		engine:     engine,
		mods:       mods,
		jsCfg:      cfg.JS,
		theme:      NewUITheme(),
		state:      NewBrowserState(cfg),
		pages:      NewPagesWidget(),
		drawers:    NewDrawerWidget(),
		events:     make(chan uiEvent, 64),
		stopTicker: make(chan struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}
	a.imgCache = NewImageCache(netClient, a.invalidate)
	a.sidebar = NewSidebarWidget(a.imgCache)
	a.viewport = NewViewportWidget(a.imgCache)
	a.lastViewportWidthDp = float32(cfg.UI.WindowWidth - SidebarWidthDp - ViewportInsetDp*2)
	if a.lastViewportWidthDp < 320 {
		a.lastViewportWidthDp = 960
	}
	a.sidebar.SyncOmnibox(a.state.CurrentTab().Page.URL)
	return a
}

// State exposes the underlying headless BrowserState (primarily for testing and inspection).
func (a *BrowserApp) State() *BrowserState {
	return a.state
}

// ImageCache exposes the application's bounded image & favicon cache.
func (a *BrowserApp) ImageCache() *ImageCache {
	return a.imgCache
}

// SetPinsPath configures the JSON file used to persist user-pinned tabs and loads any existing pins.
func (a *BrowserApp) SetPinsPath(path string) error {
	a.state.PinsPath = path
	if err := a.state.LoadPins(path); err != nil {
		return err
	}
	for _, tab := range a.state.Tabs {
		if tab != nil && tab.Pinned {
			a.prefetchFavicon(tab.Page.FaviconURL, tab.Page.URL)
		}
	}
	return nil
}

func (a *BrowserApp) prefetchFavicon(faviconURL, pageURL string) {
	if a.imgCache == nil {
		return
	}
	a.imgCache.GetOrFetchFavicon(context.Background(), faviconURL, pageURL)
}

// Run launches the native Gio window and blocks until the window is closed.
func (a *BrowserApp) Run() error {
	if a.state.PinsPath == "" {
		_ = a.SetPinsPath(DefaultPinsPath())
	}
	go a.runPoisonRefreshLoop()

	errCh := make(chan error, 1)
	go func() {
		err := a.runWindow()
		a.Close()
		errCh <- err
		if err != nil {
			fmt.Fprintf(os.Stderr, "cobalt ui error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}()

	app.Main()
	return <-errCh
}

// Close cancels active tab loads and stops background UI helpers.
func (a *BrowserApp) Close() {
	if a.closed.CompareAndSwap(false, true) {
		close(a.stopTicker)
		for _, tab := range a.state.Tabs {
			tab.CancelActiveLoad()
		}
		if a.imgCache != nil {
			a.imgCache.Clear()
		}
		if a.ownsPlayer && a.mediaPlayer != nil {
			_ = a.mediaPlayer.Close()
		}
	}
}

func (a *BrowserApp) runWindow() error {
	w := new(app.Window)
	width := a.cfg.UI.WindowWidth
	height := a.cfg.UI.WindowHeight
	if width < 640 {
		width = 1280
	}
	if height < 480 {
		height = 840
	}
	w.Option(
		app.Title("Cobalt"),
		app.Size(unit.Dp(width), unit.Dp(height)),
	)

	a.winMu.Lock()
	a.window = w
	a.winMu.Unlock()

	defer func() {
		a.winMu.Lock()
		a.window = nil
		a.winMu.Unlock()
	}()

	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			return e.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			a.LayoutFrame(gtx)
			e.Frame(gtx.Ops)
		}
	}
}

func (a *BrowserApp) invalidate() {
	a.winMu.Lock()
	w := a.window
	a.winMu.Unlock()
	if w != nil {
		w.Invalidate()
	}
}

func (a *BrowserApp) runPoisonRefreshLoop() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.stopTicker:
			return
		case <-ticker.C:
			// Only repaint periodically when live poisoning feed is likely visible.
			a.invalidate()
		}
	}
}

// DrainEvents applies all pending async background load/relayout results to BrowserState.
// It is safe to call from headless tests as well as every Gio frame.
func (a *BrowserApp) DrainEvents() int {
	applied := 0
	for {
		select {
		case ev := <-a.events:
			a.applyEvent(ev)
			applied++
		default:
			return applied
		}
	}
}

func (a *BrowserApp) applyEvent(ev uiEvent) {
	if ev.refreshDisplay {
		return
	}
	if ev.mediaStatus != "" {
		tab := a.state.TabByID(ev.tabID)
		if tab == nil {
			tab = a.state.CurrentTab()
		}
		if tab != nil {
			tab.MediaStatus = ev.mediaStatus
			tab.MediaStatusErr = ev.mediaStatusErr
			dur := 3500 * time.Millisecond
			if ev.mediaStatusErr {
				dur = 6 * time.Second
			}
			tab.MediaStatusUntil = time.Now().Add(dur)
		}
		return
	}
	tab := a.state.TabByID(ev.tabID)
	if tab == nil || tab.LoadSeq != ev.loadSeq {
		// Stale result from a cancelled or superseded navigation; discard cleanly.
		return
	}

	tab.Page.Loading = false
	tab.LoadProgress = 0
	tab.CancelLoad = nil

	if ev.err != nil {
		tab.Page.Error = ev.err.Error()
		tab.Page.LastUpdated = time.Now()
		return
	}

	if ev.finalURL != "" {
		tab.Page.URL = ev.finalURL
		tab.BaseURL = ev.finalURL
		if !ev.isRelayout && tab.HistoryIndex >= 0 && tab.HistoryIndex < len(tab.History) {
			tab.History[tab.HistoryIndex] = ev.finalURL
		}
	}
	if !ev.isRelayout {
		if len(ev.rawHTML) > 0 {
			tab.RawHTML = ev.rawHTML
		}
		tab.ParsedDoc = ev.doc
	}
	if len(ev.cssCache) > 0 {
		if tab.CSSCache == nil {
			tab.CSSCache = make(map[string][]byte, len(ev.cssCache))
		}
		for k, v := range ev.cssCache {
			tab.CSSCache[k] = v
		}
	}

	if ev.rendered != nil {
		tab.Page.DisplayList = ev.rendered.DisplayList
		if strings.TrimSpace(ev.rendered.Title) != "" {
			tab.Page.Title = ev.rendered.Title
		}
		tab.Page.FaviconURL = ev.rendered.FaviconURL
		tab.Page.Timings = ev.timings
		tab.Page.Error = ""
		tab.Page.LastUpdated = time.Now()
		if !ev.isRelayout {
			a.state.LastTimings = ev.timings
			a.state.LastLoadAt = time.Now()
		}
		if IsWebURL(tab.Page.URL) {
			if tab.Pinned {
				a.state.PersistPins()
			}
			a.prefetchFavicon(tab.Page.FaviconURL, tab.Page.URL)
		}
	}

	if tab == a.state.CurrentTab() {
		a.state.OmniboxNeedsSync = true
	}
}

// Navigate navigates the active tab to rawInput and kicks off an async fetch/layout if it is a web URL.
func (a *BrowserApp) Navigate(rawInput string) {
	target, route := a.state.NavigateActive(rawInput)
	tab := a.state.CurrentTab()
	if route == RouteWeb {
		a.startAsyncLoad(tab, target, http.MethodGet, nil)
	}
	a.invalidate()
}

// navigateFromPage enforces page-initiated navigation privilege boundaries (e.g.
// untrusted web pages may not navigate to cobalt://, file:, or javascript:).
func (a *BrowserApp) navigateFromPage(rawTarget string) {
	tab := a.state.CurrentTab()
	if tab == nil || !AllowPageInitiatedNavigation(tab.Page.URL, rawTarget) {
		return
	}
	a.Navigate(rawTarget)
}

// Reload reloads the active tab (or stops loading if currently fetching).
func (a *BrowserApp) ReloadOrStop() {
	tab := a.state.CurrentTab()
	if tab.Page.Loading {
		tab.CancelActiveLoad()
		tab.LoadSeq++
		tab.Page.Loading = false
		tab.LoadProgress = 0
		a.invalidate()
		return
	}
	if tab.Route() == RouteWeb {
		tab.LoadSeq++
		tab.Page.Loading = true
		tab.LoadProgress = 0.15
		tab.Page.Error = ""
		a.startAsyncLoad(tab, tab.Page.URL, http.MethodGet, nil)
		a.invalidate()
	}
}

func (a *BrowserApp) goBack() {
	if target, route, ok := a.state.GoBack(); ok {
		if route == RouteWeb {
			a.startAsyncLoad(a.state.CurrentTab(), target, http.MethodGet, nil)
		}
		a.invalidate()
	}
}

func (a *BrowserApp) goForward() {
	if target, route, ok := a.state.GoForward(); ok {
		if route == RouteWeb {
			a.startAsyncLoad(a.state.CurrentTab(), target, http.MethodGet, nil)
		}
		a.invalidate()
	}
}

func (a *BrowserApp) submitForm(action, method string, values map[string]string) {
	tab := a.state.CurrentTab()
	targetURL, postBody, isPost := BuildFormSubmissionURL(tab.Page.URL, action, method, values)
	if !AllowPageInitiatedNavigation(tab.Page.URL, targetURL) {
		return // untrusted page must not reach cobalt://, file:, javascript:, etc.
	}
	target, route := a.state.NavigateTab(tab, targetURL, true)
	if route == RouteWeb {
		reqMethod := http.MethodGet
		if isPost {
			reqMethod = http.MethodPost
		}
		a.startAsyncLoad(tab, target, reqMethod, postBody)
	}
	a.invalidate()
}

func (a *BrowserApp) startAsyncLoad(tab *Tab, targetURL, method string, body []byte) {
	if tab == nil {
		return
	}
	tab.CancelActiveLoad()
	timeout := a.cfg.Net.RequestTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	tab.CancelLoad = cancel

	tabID := tab.ID
	seq := tab.LoadSeq
	viewportW := a.lastViewportWidthDp
	if viewportW < 320 {
		viewportW = 960
	}
	referer := tab.BaseURL
	jsCfg := a.jsCfg
	hooks := a.pipelineHooks

	go func() {
		defer cancel()
		res, err := RunPagePipeline(ctx, a.cfg, a.netClient, a.engine, a.mods, PageRequest{
			URL:           targetURL,
			Method:        method,
			Body:          body,
			Referer:       referer,
			ViewportWidth: viewportW,
			JSConfig:      jsCfg,
		}, hooks)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.postEvent(uiEvent{tabID: tabID, loadSeq: seq, err: err})
			return
		}
		a.postEvent(uiEvent{
			tabID:    tabID,
			loadSeq:  seq,
			finalURL: res.FinalURL,
			rendered: res.Rendered,
			rawHTML:  res.RawHTML,
			doc:      res.Doc,
			cssCache: res.CSSCache,
			timings:  res.Timings,
		})
	}()
}

func (a *BrowserApp) startAsyncRelayout(tab *Tab, viewportW float32) {
	if tab == nil || (len(tab.RawHTML) == 0 && tab.ParsedDoc == nil) || a.engine == nil || tab.Page.Loading {
		return
	}
	tabID := tab.ID
	seq := tab.LoadSeq
	rawHTML := tab.RawHTML
	parsedDoc := tab.ParsedDoc
	baseURL := tab.BaseURL
	if baseURL == "" {
		baseURL = tab.Page.URL
	}
	cachedCSS := make(map[string][]byte, len(tab.CSSCache))
	for k, v := range tab.CSSCache {
		cachedCSS[k] = v
	}
	prevTimings := tab.Page.Timings

	go func() {
		var injectedCSS []string
		if a.mods != nil {
			injectedCSS = a.mods.CollectInjectedCSS(baseURL)
		}
		cssFetcher := func(rawCSSURL string) ([]byte, error) {
			resolved := ResolveRelativeURL(baseURL, rawCSSURL)
			if data, ok := cachedCSS[resolved]; ok {
				return data, nil
			}
			return nil, nil
		}
		var (
			rendered *types.RenderedPage
			err      error
		)
		if docEngine, ok := a.engine.(DocumentLayouter); ok && parsedDoc != nil {
			rendered, err = docEngine.LayoutDocument(parsedDoc, baseURL, cssFetcher, viewportW, injectedCSS)
		} else {
			rendered, err = a.engine.ParseAndLayout(rawHTML, baseURL, cssFetcher, viewportW, injectedCSS)
		}
		if err != nil {
			return
		}
		if dlRunner, ok := a.mods.(displayListHookRunner); ok {
			_ = dlRunner.RunDisplayListHooks(&rendered.DisplayList, baseURL)
		}
		timings := prevTimings
		if rendered.Timings.ParseUs > 0 {
			timings.ParseUs = rendered.Timings.ParseUs
		}
		timings.StyleUs = rendered.Timings.StyleUs
		timings.LayoutUs = rendered.Timings.LayoutUs
		timings.PaintUs = rendered.Timings.PaintUs
		a.postEvent(uiEvent{
			tabID:      tabID,
			loadSeq:    seq,
			finalURL:   baseURL,
			rendered:   rendered,
			timings:    timings,
			isRelayout: true,
		})
	}()
}

func (a *BrowserApp) playMedia(mediaURL, title string) {
	tab := a.state.CurrentTab()
	tabID := 0
	if tab != nil {
		tabID = tab.ID
	}
	if err := media.ValidateMediaURL(mediaURL); err != nil {
		a.postEvent(uiEvent{tabID: tabID, mediaStatus: "Media blocked: " + err.Error(), mediaStatusErr: true})
		return
	}
	player := a.mediaPlayer
	if player == nil {
		player = media.NewPlayer(a.cfg.Media)
		a.mediaPlayer = player
		a.ownsPlayer = true
	}
	go func() {
		if err := player.Play(context.Background(), mediaURL, title); err != nil {
			a.postEvent(uiEvent{tabID: tabID, mediaStatus: "Media error: " + err.Error(), mediaStatusErr: true})
			return
		}
		label := title
		if label == "" {
			label = mediaURL
		}
		a.postEvent(uiEvent{tabID: tabID, mediaStatus: "▶ Playing in mpv: " + label, mediaStatusErr: false})
	}()
}

func (a *BrowserApp) postEvent(ev uiEvent) {
	select {
	case a.events <- ev:
	default:
		// Drop oldest if saturated so UI never deadlocks.
		select {
		case <-a.events:
		default:
		}
		select {
		case a.events <- ev:
		default:
		}
	}
	a.invalidate()
}

// LayoutFrame renders one complete Cobalt UI frame (sidebar + rounded frosted viewport + drawers).
func (a *BrowserApp) LayoutFrame(gtx layout.Context) layout.Dimensions {
	a.DrainEvents()
	a.handleGlobalShortcuts(gtx)

	tab := a.state.CurrentTab()
	if !a.state.SidebarOpen {
		a.sidebar.ClearOmniboxFocus()
		if a.state.OmniboxNeedsSync {
			a.sidebar.SyncOmnibox(tab.Page.URL)
			a.state.OmniboxNeedsSync = false
		}
	}

	// Paint seamless outer frosted window backdrop.
	FillGradientRRect(gtx.Ops, image.Rectangle{Max: gtx.Constraints.Max}, 0, ColorSidebarTop, ColorSidebarBottom)

	poisonStats := a.currentPoisonStats()
	modsList := a.currentMods()
	identity := a.currentIdentity()

	sidebarCB := SidebarCallbacks{
		OnToggleSidebar: func() {
			a.state.ToggleSidebar()
			a.invalidate()
		},
		OnBack:         a.goBack,
		OnForward:      a.goForward,
		OnReloadOrStop: a.ReloadOrStop,
		OnNavigate:     a.Navigate,
		OnSelectTab: func(index int) {
			if a.state.SelectTab(index) {
				if cur := a.state.CurrentTab(); cur != nil && cur.Route() == RouteWeb &&
					!cur.Page.Loading && len(cur.RawHTML) == 0 && len(cur.Page.DisplayList.Commands) == 0 && cur.Page.Error == "" {
					cur.LoadSeq++
					cur.Page.Loading = true
					cur.LoadProgress = 0.15
					a.startAsyncLoad(cur, cur.Page.URL, http.MethodGet, nil)
				}
				a.invalidate()
			}
		},
		OnCloseTab: func(index int) {
			if a.state.CloseTab(index) {
				a.invalidate()
			}
		},
		OnTogglePinTab: func(index int) {
			if a.state.TogglePinTab(index) && index >= 0 && index < len(a.state.Tabs) {
				t := a.state.Tabs[index]
				a.prefetchFavicon(t.Page.FaviconURL, t.Page.URL)
			}
			a.invalidate()
		},
		OnNewTab: func() {
			a.state.NewTab(a.state.HomeURL)
			a.state.FocusOmniboxPending = true
			a.invalidate()
		},
		OnTogglePoisonDrawer: func() {
			a.state.ToggleDrawer(DrawerPoison)
			a.invalidate()
		},
		OnToggleModsDrawer: func() {
			a.state.ToggleDrawer(DrawerMods)
			a.invalidate()
		},
		OnOpenAbout: func() {
			a.state.CloseDrawer()
			a.Navigate("cobalt://about")
		},
	}

	pagesCB := PagesCallbacks{
		OnSetPoisoning:      a.setPoisoningEnabled,
		OnTriggerDecoyBurst: a.triggerDecoyBurst,
		OnSetModEnabled:     a.setModEnabled,
		OnReloadMods:        a.reloadMods,
		OnNavigate:          a.Navigate,
		IsCoreMod:           a.isCoreMod,
	}

	drawerCB := DrawerCallbacks{
		OnClose: func() {
			a.state.CloseDrawer()
			a.invalidate()
		},
		OnSetPoisoning:      a.setPoisoningEnabled,
		OnTriggerDecoyBurst: a.triggerDecoyBurst,
		OnSetModEnabled:     a.setModEnabled,
		OnReloadMods:        a.reloadMods,
		OnNavigate: func(u string) {
			a.state.CloseDrawer()
			a.Navigate(u)
		},
		IsCoreMod: a.isCoreMod,
	}

	viewportCB := ViewportCallbacks{
		OnNavigate:   a.navigateFromPage,
		OnSubmitForm: a.submitForm,
		OnPlayMedia:  a.playMedia,
		OnReload:     a.ReloadOrStop,
		OnInvalidate: a.invalidate,
	}

	return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
		// Collapsible Left Vertical Sidebar.
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if !a.state.SidebarOpen {
				return layout.Dimensions{}
			}
			sidebarPx := gtx.Dp(unit.Dp(SidebarWidthDp))
			if sidebarPx > gtx.Constraints.Max.X/2 {
				sidebarPx = gtx.Constraints.Max.X / 2
			}
			gtx.Constraints = layout.Exact(image.Pt(sidebarPx, gtx.Constraints.Max.Y))
			return a.sidebar.Layout(gtx, a.theme, a.state, poisonStats, modsList, sidebarCB)
		}),
		// Spacious Rounded Frosted Main Viewport.
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			leftInset := unit.Dp(ViewportInsetDp)
			if a.state.SidebarOpen {
				leftInset = unit.Dp(2)
			}
			vpInset := layout.Inset{
				Top:    unit.Dp(ViewportInsetDp),
				Bottom: unit.Dp(ViewportInsetDp),
				Right:  unit.Dp(ViewportInsetDp),
				Left:   leftInset,
			}
			return vpInset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				size := gtx.Constraints.Max
				if size.X <= 0 || size.Y <= 0 {
					return layout.Dimensions{Size: size}
				}

				// Debounced re-layout check when viewport width changes (window resize or sidebar toggle).
				a.checkDebouncedRelayout(gtx, tab, size.X)

				radius := gtx.Dp(unit.Dp(CornerRadiusDp))
				frameRect := image.Rectangle{Max: size}

				// Rounded viewport clip & frosted ambient backdrop.
				rrStack := clip.UniformRRect(frameRect, radius).Push(gtx.Ops)
				FillGradientRRect(gtx.Ops, frameRect, 0, ColorViewportTop, ColorViewportBottom)

				// Active page content (cobalt:// internal page or DisplayList web viewport).
				route := tab.Route()
				if route != RouteWeb {
					a.pages.Layout(gtx, a.theme, route, identity, poisonStats, modsList, a.cfg.Mods.Dirs, a.state.LastTimings, pagesCB)
				} else {
					a.viewport.Layout(gtx, a.theme, tab, viewportCB)
				}

				// Floating compact sidebar reopen button when collapsed.
				if !a.state.SidebarOpen {
					layout.Inset{Top: unit.Dp(10), Left: unit.Dp(10)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min = image.Point{}
						return a.sidebar.LayoutCollapsedToggle(gtx, a.theme, sidebarCB)
					})
				}

				// Slide-over drawer (Poisoning or Mods) inside the viewport without leaving the website.
				if a.state.ActiveDrawer != DrawerNone {
					a.drawers.Layout(gtx, a.theme, a.state.ActiveDrawer, poisonStats, modsList, drawerCB)
				}

				rrStack.Pop()

				// Crisp 1px frosted border framing the rounded viewport.
				StrokeRRect(gtx.Ops, frameRect, radius, 1, ColorViewportBorder)

				return layout.Dimensions{Size: size}
			})
		}),
	)
}

func (a *BrowserApp) checkDebouncedRelayout(gtx layout.Context, tab *Tab, widthPx int) {
	pxPerDp := gtx.Metric.PxPerDp
	if pxPerDp <= 0 {
		pxPerDp = 1
	}
	widthDp := float32(widthPx) / pxPerDp
	if widthDp < 240 {
		widthDp = 240
	}
	diff := widthDp - a.lastViewportWidthDp
	if diff < 0 {
		diff = -diff
	}
	if diff >= 8 {
		a.lastViewportWidthDp = widthDp
		if tab != nil && tab.Route() == RouteWeb && (len(tab.RawHTML) > 0 || tab.ParsedDoc != nil) && !tab.Page.Loading {
			a.relayoutScheduled = true
			a.relayoutWidthDp = widthDp
			a.relayoutTabID = tab.ID
			a.pendingRelayoutAt = gtx.Now.Add(65 * time.Millisecond)
			gtx.Execute(op.InvalidateCmd{At: a.pendingRelayoutAt})
		}
	}
	if a.relayoutScheduled && !gtx.Now.Before(a.pendingRelayoutAt) {
		a.relayoutScheduled = false
		if targetTab := a.state.TabByID(a.relayoutTabID); targetTab != nil {
			a.startAsyncRelayout(targetTab, a.relayoutWidthDp)
		}
	}
}

func (a *BrowserApp) handleGlobalShortcuts(gtx layout.Context) {
	event.Op(gtx.Ops, &a.shortcutTag)
	filters := []event.Filter{
		key.Filter{Name: "B", Required: key.ModShortcut},
		key.Filter{Name: "L", Required: key.ModShortcut},
		key.Filter{Name: "T", Required: key.ModShortcut},
		key.Filter{Name: "W", Required: key.ModShortcut},
		key.Filter{Name: "R", Required: key.ModShortcut},
		key.Filter{Name: "P", Required: key.ModShortcut | key.ModShift},
		key.Filter{Name: "M", Required: key.ModShortcut | key.ModShift},
		key.Filter{Name: key.NameEscape},
		key.Filter{Name: key.NameLeftArrow, Required: key.ModAlt},
		key.Filter{Name: key.NameRightArrow, Required: key.ModAlt},
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			break
		}
		ke, ok := ev.(key.Event)
		if !ok || ke.State != key.Press {
			continue
		}
		ctrl := ke.Modifiers.Contain(key.ModShortcut) || ke.Modifiers.Contain(key.ModCtrl)
		shift := ke.Modifiers.Contain(key.ModShift)
		alt := ke.Modifiers.Contain(key.ModAlt)
		switch ResolveShortcut(string(ke.Name), ctrl, shift, alt) {
		case ShortcutToggleSidebar:
			a.state.ToggleSidebar()
		case ShortcutFocusOmnibox:
			if !a.state.SidebarOpen {
				a.state.SidebarOpen = true
			}
			a.state.FocusOmniboxPending = true
		case ShortcutNewTab:
			a.state.NewTab(a.state.HomeURL)
			if !a.state.SidebarOpen {
				a.state.SidebarOpen = true
			}
			a.state.FocusOmniboxPending = true
		case ShortcutCloseTab:
			a.state.CloseTab(a.state.ActiveTab)
		case ShortcutReload:
			a.ReloadOrStop()
		case ShortcutTogglePoisonDrawer:
			a.state.ToggleDrawer(DrawerPoison)
		case ShortcutToggleModsDrawer:
			a.state.ToggleDrawer(DrawerMods)
		case ShortcutCloseDrawer:
			a.state.CloseDrawer()
		case ShortcutGoBack:
			a.goBack()
		case ShortcutGoForward:
			a.goForward()
		}
	}
}

func (a *BrowserApp) currentPoisonStats() types.PoisonStats {
	if a.netClient != nil {
		return a.netClient.PoisonStats()
	}
	return types.PoisonStats{Enabled: a.cfg.Poisoning.Enabled}
}

func (a *BrowserApp) currentIdentity() types.FirefoxIdentity {
	if a.netClient != nil {
		return a.netClient.Identity()
	}
	return a.cfg.Firefox.ToIdentity()
}

func (a *BrowserApp) currentMods() []types.ModInfo {
	if a.mods != nil {
		return a.mods.ListMods()
	}
	return nil
}

func (a *BrowserApp) setPoisoningEnabled(enabled bool) {
	if a.netClient != nil {
		a.netClient.SetPoisoningEnabled(enabled)
	}
	a.invalidate()
}

func (a *BrowserApp) triggerDecoyBurst() {
	if a.netClient == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = a.netClient.TriggerDecoyBurst(ctx)
		a.postEvent(uiEvent{refreshDisplay: true})
	}()
}

func (a *BrowserApp) isCoreMod(id string) bool {
	if checker, ok := a.mods.(coreModChecker); ok {
		return checker.IsCore(id)
	}
	return false
}

func (a *BrowserApp) setModEnabled(id string, enabled bool) {
	if a.mods != nil {
		if !enabled && a.isCoreMod(id) {
			return
		}
		_ = a.mods.SetEnabled(id, enabled)
		// Re-layout current web tab if cached so CSS mod toggles apply immediately!
		tab := a.state.CurrentTab()
		if tab != nil && tab.Route() == RouteWeb && len(tab.RawHTML) > 0 {
			a.startAsyncRelayout(tab, a.lastViewportWidthDp)
		}
	}
	a.invalidate()
}

func (a *BrowserApp) reloadMods() {
	if a.mods != nil {
		_ = a.mods.Reload()
	}
	a.invalidate()
}
