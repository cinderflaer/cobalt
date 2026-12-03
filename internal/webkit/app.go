package webkit

/*
#cgo pkg-config: gtk4 webkitgtk-6.0
#include "bridge.h"
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

type drawerKind uint8

const (
	drawerNone drawerKind = iota
	drawerPoison
	drawerMods
)

type browserTab struct {
	id               int64
	stackName        string
	url              string
	title            string
	pinned           bool
	loading          bool
	progress         float64
	loadStart        time.Time
	chromeNavPending bool

	webview     *C.GtkWidget
	rowWidget   *C.GtkWidget
	titleLabel  *C.GtkWidget
	tabFavicon  *C.GtkWidget
	pinTile     *C.GtkWidget
	pinFavicon  *C.GtkWidget
}

// App is Cobalt's native Wayland frosted-glass GTK4 + WebKitGTK 6.0 browser shell.
type App struct {
	cfg       *config.Config
	netClient types.NetClient
	mods      types.ModManager
	proxyURL  string
	pinsPath  string

	appID      int64
	initialURL string
	shell      C.CobaltShell

	sidebarOpen  bool
	activeDrawer drawerKind
	tabs         []*browserTab
	activeTabID  int64
	nextTabID    int64
	lastLoadMs   float64
	lastPoisonEv uint64

	textures map[string]*C.GdkTexture

	mu      sync.Mutex
	running bool
	closed  atomic.Bool
}

// NewApp constructs a Cobalt WebKitGTK 6.0 browser shell wired to cfg, netClient, mods,
// and an optional local HTTP/HTTPS proxyURL (Cobalt's Firefox uTLS + poisoning + mods proxy).
func NewApp(cfg *config.Config, netClient types.NetClient, mods types.ModManager, proxyURL string) *App {
	if cfg == nil {
		cfg = config.Default()
	}
	return &App{
		cfg:         cfg,
		netClient:   netClient,
		mods:        mods,
		proxyURL:    strings.TrimSpace(proxyURL),
		pinsPath:    DefaultPinsPath(),
		sidebarOpen: true,
		textures:    make(map[string]*C.GdkTexture, 16),
	}
}

// Run starts the GTK4 application event loop on the current OS thread, opening initialURL
// (defaulting to cobalt://home if empty). It blocks until the browser window closes.
func (a *App) Run(initialURL string) error {
	if a == nil {
		return errors.New("webkit: nil App")
	}
	if a.closed.Load() {
		return errors.New("webkit: app already closed")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Avoid JavaScriptCore overriding Go's SIGUSR1 (signal 10) preemption handler.
	if os.Getenv("JSC_SIGNAL_FOR_GC") == "" {
		_ = os.Setenv("JSC_SIGNAL_FOR_GC", "36")
	}

	a.initialURL = strings.TrimSpace(initialURL)
	if a.initialURL == "" {
		a.initialURL = a.homeURL()
	}

	a.appID = registerApp(a)
	defer func() {
		a.mu.Lock()
		a.running = false
		a.mu.Unlock()
		a.freeTextures()
		unregisterApp(a.appID)
	}()

	a.mu.Lock()
	a.running = true
	a.mu.Unlock()

	status := C.cobalt_run_gtk_app(C.int64_t(a.appID), &a.shell)
	if status != 0 {
		return fmt.Errorf("webkit: gtk application exited with status %d", int(status))
	}
	return nil
}

// Close requests a graceful shutdown of the GTK4 browser window from any goroutine.
func (a *App) Close() {
	if a == nil || a.closed.Swap(true) {
		return
	}
	a.mu.Lock()
	running := a.running
	id := a.appID
	a.mu.Unlock()
	if running && id > 0 {
		C.cobalt_schedule_idle(C.int64_t(id), C.COBALT_IDLE_QUIT)
	}
}

func (a *App) homeURL() string {
	if a.cfg != nil && strings.TrimSpace(a.cfg.UI.HomeURL) != "" {
		return strings.TrimSpace(a.cfg.UI.HomeURL)
	}
	return config.DefaultHomeURL
}

func (a *App) searchURL() string {
	if a.cfg != nil && strings.TrimSpace(a.cfg.UI.SearchURL) != "" {
		return strings.TrimSpace(a.cfg.UI.SearchURL)
	}
	return config.DefaultSearchURL
}

func (a *App) identity() types.FirefoxIdentity {
	if a.netClient != nil {
		id := a.netClient.Identity()
		if strings.TrimSpace(id.UserAgent) != "" {
			return id
		}
	}
	if a.cfg != nil {
		return a.cfg.Firefox.ToIdentity()
	}
	return config.Default().Firefox.ToIdentity()
}

func (a *App) poisonStats() types.PoisonStats {
	if a.netClient != nil {
		return a.netClient.PoisonStats()
	}
	return types.PoisonStats{Enabled: a.cfg != nil && a.cfg.Poisoning.Enabled}
}

func (a *App) isCoreModFn() func(string) bool {
	type coreChecker interface {
		IsCore(id string) bool
	}
	if cc, ok := a.mods.(coreChecker); ok {
		return cc.IsCore
	}
	return nil
}

func (a *App) getTexture(name IconName, col color.NRGBA) *C.GdkTexture {
	key := fmt.Sprintf("%s#%02x%02x%02x%02x", name, col.R, col.G, col.B, col.A)
	if tex, ok := a.textures[key]; ok {
		return tex
	}
	pngBytes, ok := TintedIconPNG(name, col)
	if !ok || len(pngBytes) == 0 {
		return nil
	}
	tex := C.cobalt_texture_from_png(unsafe.Pointer(&pngBytes[0]), C.size_t(len(pngBytes)))
	if tex != nil {
		a.textures[key] = tex
	}
	return tex
}

func (a *App) freeTextures() {
	for k, tex := range a.textures {
		if tex != nil {
			C.cobalt_texture_unref(tex)
		}
		delete(a.textures, k)
	}
}

func (a *App) onActivate() {
	w, h := 1280, 840
	if a.cfg != nil {
		if a.cfg.UI.WindowWidth > 0 {
			w = a.cfg.UI.WindowWidth
		}
		if a.cfg.UI.WindowHeight > 0 {
			h = a.cfg.UI.WindowHeight
		}
	}

	cCSS := C.CString(cobaltGTKCSS)
	defer C.free(unsafe.Pointer(cCSS))
	cProxy := C.CString(a.proxyURL)
	defer C.free(unsafe.Pointer(cProxy))

	C.cobalt_shell_build(C.int64_t(a.appID), &a.shell, cCSS, cProxy, C.int(w), C.int(h))

	cSpeed := C.CString(FormatSpeedLabel(0))
	defer C.free(unsafe.Pointer(cSpeed))
	C.cobalt_shell_apply_chrome_icons(
		&a.shell,
		a.getTexture(IconSidebar, IconColorMuted),
		a.getTexture(IconBack, IconColorMuted),
		a.getTexture(IconForward, IconColorMuted),
		a.getTexture(IconReload, IconColorMuted),
		a.getTexture(IconPlus, IconColorMuted),
		a.getTexture(IconPoison, IconColorMuted),
		a.getTexture(IconMods, IconColorMuted),
		a.getTexture(IconSpeed, IconColorMuted),
		cSpeed,
	)

	// Restore persisted pinned tabs (zero pre-pinned sites by default).
	if pins, err := LoadPins(a.pinsPath); err == nil {
		for _, p := range pins {
			tab := a.createTab(p.URL, p.Title, true, false, nil)
			_ = tab
		}
	}

	// Open the initial active tab.
	startURL := ResolveNavigation(a.initialURL, a.searchURL())
	a.createTab(startURL, RouteDefaultTitle(startURL), false, true, nil)

	a.rebuildSidebarTabs()
	a.syncActiveTabChrome()
	a.syncDockState()
}

func (a *App) tabByID(id int64) *browserTab {
	for _, t := range a.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (a *App) activeTab() *browserTab {
	if t := a.tabByID(a.activeTabID); t != nil {
		return t
	}
	if len(a.tabs) > 0 {
		a.activeTabID = a.tabs[0].id
		return a.tabs[0]
	}
	return nil
}

func (a *App) fallbackTextureForTab(tab *browserTab) *C.GdkTexture {
	if tab == nil {
		return a.getTexture(IconHome, IconColorMuted)
	}
	switch NormalizeCobaltRoute(tab.url) {
	case "cobalt://home":
		return a.getTexture(IconHome, IconColorMuted)
	case "cobalt://poison":
		return a.getTexture(IconPoison, IconColorCyan)
	case "cobalt://mods":
		return a.getTexture(IconMods, IconColorMuted)
	case "cobalt://about":
		return a.getTexture(IconSpeed, IconColorMuted)
	default:
		return a.getTexture(IconSearch, IconColorSubtle)
	}
}

func (a *App) createTab(targetURL, title string, pinned, activate bool, relatedView *C.GtkWidget) *browserTab {
	a.nextTabID++
	id := a.nextTabID
	stackName := fmt.Sprintf("tab-%d", id)

	if strings.TrimSpace(title) == "" {
		if r := NormalizeCobaltRoute(targetURL); r != "" {
			title = RouteDefaultTitle(r)
		} else if host := DisplayHost(targetURL); host != "" {
			title = host
		} else {
			title = "New Tab"
		}
	}

	idProfile := a.identity()
	cUA := C.CString(idProfile.UserAgent)
	defer C.free(unsafe.Pointer(cUA))
	cStealth := C.CString(FirefoxStealthScript(idProfile))
	defer C.free(unsafe.Pointer(cStealth))

	wv := C.cobalt_create_webview(C.int64_t(a.appID), &a.shell, C.int64_t(id), cUA, cStealth, relatedView)
	cName := C.CString(stackName)
	defer C.free(unsafe.Pointer(cName))
	C.cobalt_stack_add_webview(&a.shell, wv, cName)

	tab := &browserTab{
		id:        id,
		stackName: stackName,
		url:       targetURL,
		title:     title,
		pinned:    pinned,
		webview:   wv,
	}
	a.tabs = append(a.tabs, tab)

	if targetURL != "" {
		a.loadTabURL(tab, targetURL)
	} else {
		C.cobalt_webview_set_transparent(wv, 0)
	}

	if activate {
		a.activeTabID = tab.id
		C.cobalt_stack_show_webview(&a.shell, cName)
	}
	return tab
}

func (a *App) loadTabURL(tab *browserTab, rawURL string) {
	if tab == nil || tab.webview == nil {
		return
	}
	target := ResolveNavigation(rawURL, a.searchURL())
	tab.url = target
	tab.chromeNavPending = true
	tab.loadStart = time.Now()

	a.applyWebViewBackground(tab, target)
	a.applyModStylesheets(tab, target)

	cURI := C.CString(target)
	defer C.free(unsafe.Pointer(cURI))
	C.cobalt_webview_load_uri(tab.webview, cURI)
}

func (a *App) applyWebViewBackground(tab *browserTab, uri string) {
	if tab == nil || tab.webview == nil {
		return
	}
	if IsInternalURL(uri) {
		C.cobalt_webview_set_transparent(tab.webview, 1)
	} else {
		C.cobalt_webview_set_transparent(tab.webview, 0)
	}
}

func (a *App) applyModStylesheets(tab *browserTab, uri string) {
	if tab == nil || tab.webview == nil {
		return
	}
	C.cobalt_webview_clear_stylesheets(tab.webview)
	if a.mods == nil || !IsWebURL(uri) {
		return
	}
	for _, css := range a.mods.CollectInjectedCSS(uri) {
		css = strings.TrimSpace(css)
		if css == "" {
			continue
		}
		cCSS := C.CString(css)
		C.cobalt_webview_add_stylesheet(tab.webview, cCSS)
		C.free(unsafe.Pointer(cCSS))
	}
}

func (a *App) refreshAllWebViewStylesheets() {
	for _, tab := range a.tabs {
		a.applyModStylesheets(tab, tab.url)
	}
}

func (a *App) selectTab(id int64) {
	tab := a.tabByID(id)
	if tab == nil {
		return
	}
	old := a.tabByID(a.activeTabID)
	a.activeTabID = tab.id

	if old != nil && old != tab {
		if old.rowWidget != nil {
			cCls := C.CString("active")
			C.cobalt_widget_set_class(old.rowWidget, cCls, 0)
			C.free(unsafe.Pointer(cCls))
		}
		if old.pinTile != nil {
			cCls := C.CString("active")
			C.cobalt_widget_set_class(old.pinTile, cCls, 0)
			C.free(unsafe.Pointer(cCls))
		}
	}

	cCls := C.CString("active")
	if tab.rowWidget != nil {
		C.cobalt_widget_set_class(tab.rowWidget, cCls, 1)
	}
	if tab.pinTile != nil {
		C.cobalt_widget_set_class(tab.pinTile, cCls, 1)
	}
	C.free(unsafe.Pointer(cCls))

	cName := C.CString(tab.stackName)
	C.cobalt_stack_show_webview(&a.shell, cName)
	C.free(unsafe.Pointer(cName))

	a.syncActiveTabChrome()
}

func (a *App) closeTab(id int64) {
	idx := -1
	for i, t := range a.tabs {
		if t.id == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	tab := a.tabs[idx]
	wasPinned := tab.pinned
	if tab.webview != nil {
		C.cobalt_stack_remove_webview(&a.shell, tab.webview)
		tab.webview = nil
	}
	a.tabs = append(a.tabs[:idx], a.tabs[idx+1:]...)

	if len(a.tabs) == 0 {
		a.createTab(a.homeURL(), RouteDefaultTitle(a.homeURL()), false, true, nil)
	} else if a.activeTabID == id {
		nextIdx := idx
		if nextIdx >= len(a.tabs) {
			nextIdx = len(a.tabs) - 1
		}
		a.activeTabID = a.tabs[nextIdx].id
		cName := C.CString(a.tabs[nextIdx].stackName)
		C.cobalt_stack_show_webview(&a.shell, cName)
		C.free(unsafe.Pointer(cName))
	}

	if wasPinned {
		a.persistPins()
	}
	a.rebuildSidebarTabs()
	a.syncActiveTabChrome()
}

func (a *App) pinTab(id int64) {
	tab := a.tabByID(id)
	if tab == nil || tab.pinned || !IsWebURL(tab.url) {
		return
	}
	pinnedCount := 0
	for _, t := range a.tabs {
		if t.pinned {
			pinnedCount++
		}
	}
	if pinnedCount >= maxPinnedTabs {
		return
	}
	tab.pinned = true
	a.persistPins()
	a.rebuildSidebarTabs()
}

func (a *App) unpinTab(id int64) {
	tab := a.tabByID(id)
	if tab == nil || !tab.pinned {
		return
	}
	tab.pinned = false
	a.persistPins()
	a.rebuildSidebarTabs()
}

func (a *App) persistPins() {
	if a.pinsPath == "" {
		return
	}
	var pins []PinnedTab
	for _, t := range a.tabs {
		if t.pinned && IsWebURL(t.url) {
			pins = append(pins, PinnedTab{
				URL:   t.url,
				Title: t.displayTitle(),
			})
		}
	}
	_ = SavePins(a.pinsPath, pins)
}

func (t *browserTab) displayTitle() string {
	if s := strings.TrimSpace(t.title); s != "" {
		return s
	}
	if r := NormalizeCobaltRoute(t.url); r != "" {
		return RouteDefaultTitle(r)
	}
	if h := DisplayHost(t.url); h != "" {
		return h
	}
	return "New Tab"
}

func (a *App) rebuildSidebarTabs() {
	C.cobalt_flowbox_clear(a.shell.pin_grid)
	C.cobalt_box_clear(a.shell.tab_list_box)

	pinTex := a.getTexture(IconPin, IconColorMuted)
	closeTex := a.getTexture(IconClose, IconColorMuted)

	pinnedCount := 0
	for _, tab := range a.tabs {
		tab.rowWidget = nil
		tab.titleLabel = nil
		tab.tabFavicon = nil
		tab.pinTile = nil
		tab.pinFavicon = nil

		isActive := 0
		if tab.id == a.activeTabID {
			isActive = 1
		}
		fallbackTex := a.fallbackTextureForTab(tab)

		if tab.pinned {
			pinnedCount++
			tip := tab.displayTitle()
			if host := DisplayHost(tab.url); host != "" && !strings.EqualFold(tip, host) {
				tip = tip + " — " + host
			}
			cTip := C.CString(tip)
			var favImg *C.GtkWidget
			tile := C.cobalt_add_pin_tile(
				C.int64_t(a.appID), &a.shell, C.int64_t(tab.id),
				cTip, C.int(isActive), fallbackTex, closeTex, &favImg,
			)
			C.free(unsafe.Pointer(cTip))
			tab.pinTile = tile
			tab.pinFavicon = favImg
			if tab.webview != nil && !IsInternalURL(tab.url) {
				C.cobalt_webview_apply_favicon(tab.webview, favImg, 20)
			}
		} else {
			canPin := 0
			if IsWebURL(tab.url) {
				canPin = 1
			}
			cTitle := C.CString(tab.displayTitle())
			var lbl, favImg *C.GtkWidget
			row := C.cobalt_add_tab_row(
				C.int64_t(a.appID), &a.shell, C.int64_t(tab.id),
				cTitle, C.int(isActive), C.int(canPin),
				fallbackTex, pinTex, closeTex, &lbl, &favImg,
			)
			C.free(unsafe.Pointer(cTitle))
			tab.rowWidget = row
			tab.titleLabel = lbl
			tab.tabFavicon = favImg
			if tab.webview != nil && !IsInternalURL(tab.url) {
				C.cobalt_webview_apply_favicon(tab.webview, favImg, 16)
			}
		}
	}

	showPins := 0
	if pinnedCount > 0 {
		showPins = 1
	}
	C.cobalt_widget_set_visible(a.shell.pin_grid, C.int(showPins))
	C.cobalt_widget_set_visible(a.shell.pin_divider, C.int(showPins))
}

func (a *App) syncActiveTabChrome() {
	tab := a.activeTab()
	if tab == nil {
		return
	}
	canBack := C.cobalt_webview_can_go_back(tab.webview)
	canFwd := C.cobalt_webview_can_go_forward(tab.webview)
	loading := C.cobalt_webview_is_loading(tab.webview)
	C.cobalt_set_nav_state(
		&a.shell, canBack, canFwd, loading,
		a.getTexture(IconReload, IconColorMuted),
		a.getTexture(IconClose, IconColorBright),
	)

	showProg := 0
	if tab.loading && tab.progress > 0 && tab.progress < 1.0 && !IsInternalURL(tab.url) {
		showProg = 1
	}
	C.cobalt_set_progress(&a.shell, C.double(tab.progress), C.int(showProg))

	if C.cobalt_omnibox_has_focus(&a.shell) == 0 {
		a.syncOmniboxDisplay(false)
	}
}

func (a *App) syncOmniboxDisplay(focused bool) {
	tab := a.activeTab()
	var txt string
	if tab != nil {
		if focused {
			txt = EditableOmniboxURL(tab.url)
		} else {
			txt = DisplayHost(tab.url)
		}
	}
	cTxt := C.CString(txt)
	C.cobalt_set_omnibox_text(&a.shell, cTxt)
	C.free(unsafe.Pointer(cTxt))
}

func (a *App) syncDockState() {
	st := a.poisonStats()
	pEnabled := 0
	if st.Enabled {
		pEnabled = 1
	}
	pOpen, mOpen := 0, 0
	if a.activeDrawer == drawerPoison {
		pOpen = 1
	} else if a.activeDrawer == drawerMods {
		mOpen = 1
	}
	cSpeed := C.CString(FormatSpeedLabel(a.lastLoadMs))
	C.cobalt_set_dock_state(&a.shell, C.int(pEnabled), C.int(pOpen), C.int(mOpen), cSpeed)
	C.free(unsafe.Pointer(cSpeed))
}

func (a *App) toggleDrawer(kind drawerKind) {
	if a.activeDrawer == kind {
		a.closeDrawer()
		return
	}
	a.activeDrawer = kind
	a.rebuildDrawer()
	C.cobalt_drawer_set_revealed(&a.shell, 1)
	a.syncDockState()
}

func (a *App) closeDrawer() {
	if a.activeDrawer == drawerNone {
		return
	}
	a.activeDrawer = drawerNone
	C.cobalt_drawer_set_revealed(&a.shell, 0)
	a.syncDockState()
}

func (a *App) rebuildDrawer() {
	C.cobalt_box_clear(a.shell.drawer_box)
	closeTex := a.getTexture(IconClose, IconColorMuted)

	switch a.activeDrawer {
	case drawerMods:
		cTitle := C.CString("Mods")
		cAct := C.CString("Reload")
		C.cobalt_drawer_build_header(C.int64_t(a.appID), a.shell.drawer_box, cTitle, cAct, C.COBALT_ACT_RELOAD_MODS, 0, closeTex)
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cAct))

		listBox := C.cobalt_drawer_add_scroll_box(a.shell.drawer_box)
		var mods []types.ModInfo
		if a.mods != nil {
			mods = a.mods.ListMods()
		}
		coreFn := a.isCoreModFn()
		if len(mods) == 0 {
			cEmpty := C.CString("No mods discovered.")
			C.cobalt_drawer_add_empty_label(listBox, cEmpty)
			C.free(unsafe.Pointer(cEmpty))
		} else {
			for _, m := range mods {
				cID := C.CString(m.ID)
				cName := C.CString(m.Name)
				cDesc := C.CString(m.Description)
				en := 0
				if m.Enabled {
					en = 1
				}
				core := 0
				if IsCoreMod(m, coreFn) {
					core = 1
				}
				C.cobalt_drawer_add_mod_row(C.int64_t(a.appID), listBox, cID, cName, cDesc, C.int(en), C.int(core))
				C.free(unsafe.Pointer(cID))
				C.free(unsafe.Pointer(cName))
				C.free(unsafe.Pointer(cDesc))
			}
		}

		cFooter := C.CString("Open Mod Manager →")
		C.cobalt_drawer_add_footer_link(C.int64_t(a.appID), a.shell.drawer_box, cFooter, C.COBALT_ACT_OPEN_MODS_PAGE)
		C.free(unsafe.Pointer(cFooter))

	case drawerPoison:
		st := a.poisonStats()
		a.lastPoisonEv = st.TotalEvents

		cTitle := C.CString("Data Poisoning")
		C.cobalt_drawer_build_header(C.int64_t(a.appID), a.shell.drawer_box, cTitle, nil, 0, 0, closeTex)
		C.free(unsafe.Pointer(cTitle))

		en := 0
		if st.Enabled {
			en = 1
		}
		C.cobalt_drawer_add_poison_controls(C.int64_t(a.appID), a.shell.drawer_box, C.int(en))
		C.cobalt_drawer_add_poison_metrics(
			a.shell.drawer_box,
			C.uint64_t(st.TotalEvents),
			C.uint64_t(st.DecoysSent),
			C.uint64_t(st.TrackerParamsPoisoned),
			C.uint64_t(st.CookiesPoisoned),
			C.uint64_t(st.TrackersShortCircuited),
		)

		listBox := C.cobalt_drawer_add_scroll_box(a.shell.drawer_box)
		if len(st.RecentEvents) == 0 {
			cEmpty := C.CString("All quiet. Live poisoning events will appear here.")
			C.cobalt_drawer_add_empty_label(listBox, cEmpty)
			C.free(unsafe.Pointer(cEmpty))
		} else {
			limit := len(st.RecentEvents)
			if limit > 20 {
				limit = 20
			}
			for _, ev := range st.RecentEvents[:limit] {
				cTS := C.CString(ev.Timestamp.Format("15:04:05"))
				cKind := C.CString(strings.ReplaceAll(string(ev.Kind), "_", " "))
				cTarget := C.CString(ev.Target)
				detail := ev.Detail
				if ev.StatusCode > 0 {
					detail = strings.TrimSpace(fmt.Sprintf("%s · %d", detail, ev.StatusCode))
				}
				cDetail := C.CString(detail)
				C.cobalt_drawer_add_poison_event(listBox, cTS, cKind, cTarget, cDetail)
				C.free(unsafe.Pointer(cTS))
				C.free(unsafe.Pointer(cKind))
				C.free(unsafe.Pointer(cTarget))
				C.free(unsafe.Pointer(cDetail))
			}
		}

		cFooter := C.CString("Open Full Dashboard →")
		C.cobalt_drawer_add_footer_link(C.int64_t(a.appID), a.shell.drawer_box, cFooter, C.COBALT_ACT_OPEN_POISON_PAGE)
		C.free(unsafe.Pointer(cFooter))
	}
}

func (a *App) triggerDecoyBurstAsync() {
	if a.netClient == nil {
		return
	}
	id := a.appID
	nc := a.netClient
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = nc.TriggerDecoyBurst(ctx)
		C.cobalt_schedule_idle(C.int64_t(id), C.COBALT_IDLE_REFRESH_POISON)
	}()
}

func (a *App) reloadInternalRouteTabs(route string) {
	canon := NormalizeCobaltRoute(route)
	for _, tab := range a.tabs {
		if NormalizeCobaltRoute(tab.url) == canon && tab.webview != nil {
			C.cobalt_webview_reload(tab.webview)
		}
	}
}

func (a *App) onAction(action int, arg1 int64, arg2 string) {
	switch action {
	case C.COBALT_ACT_TOGGLE_SIDEBAR:
		a.sidebarOpen = !a.sidebarOpen
		v := 0
		if a.sidebarOpen {
			v = 1
		}
		C.cobalt_set_sidebar_visible(&a.shell, C.int(v))

	case C.COBALT_ACT_BACK:
		if tab := a.activeTab(); tab != nil {
			C.cobalt_webview_go_back(tab.webview)
		}

	case C.COBALT_ACT_FORWARD:
		if tab := a.activeTab(); tab != nil {
			C.cobalt_webview_go_forward(tab.webview)
		}

	case C.COBALT_ACT_RELOAD_OR_STOP:
		if tab := a.activeTab(); tab != nil {
			if C.cobalt_webview_is_loading(tab.webview) != 0 {
				C.cobalt_webview_stop(tab.webview)
			} else {
				a.applyModStylesheets(tab, tab.url)
				C.cobalt_webview_reload(tab.webview)
			}
		}

	case C.COBALT_ACT_NEW_TAB:
		a.createTab(a.homeURL(), RouteDefaultTitle(a.homeURL()), false, true, nil)
		a.rebuildSidebarTabs()
		a.syncActiveTabChrome()

	case C.COBALT_ACT_SELECT_TAB:
		a.selectTab(arg1)

	case C.COBALT_ACT_PIN_TAB:
		a.pinTab(arg1)

	case C.COBALT_ACT_UNPIN_TAB:
		a.unpinTab(arg1)

	case C.COBALT_ACT_CLOSE_TAB:
		a.closeTab(arg1)

	case C.COBALT_ACT_OMNIBOX_ACTIVATE:
		if tab := a.activeTab(); tab != nil {
			a.loadTabURL(tab, arg2)
			C.cobalt_webview_grab_focus(tab.webview)
			a.syncOmniboxDisplay(false)
		}

	case C.COBALT_ACT_OMNIBOX_FOCUS_IN:
		a.syncOmniboxDisplay(true)

	case C.COBALT_ACT_OMNIBOX_FOCUS_OUT:
		a.syncOmniboxDisplay(false)

	case C.COBALT_ACT_TOGGLE_POISON_DRAWER:
		a.toggleDrawer(drawerPoison)

	case C.COBALT_ACT_TOGGLE_MODS_DRAWER:
		a.toggleDrawer(drawerMods)

	case C.COBALT_ACT_CLOSE_DRAWER:
		a.closeDrawer()

	case C.COBALT_ACT_OPEN_ABOUT:
		a.closeDrawer()
		if tab := a.activeTab(); tab != nil {
			a.loadTabURL(tab, "cobalt://about")
		}

	case C.COBALT_ACT_OPEN_MODS_PAGE:
		a.closeDrawer()
		if tab := a.activeTab(); tab != nil {
			a.loadTabURL(tab, "cobalt://mods")
		}

	case C.COBALT_ACT_OPEN_POISON_PAGE:
		a.closeDrawer()
		if tab := a.activeTab(); tab != nil {
			a.loadTabURL(tab, "cobalt://poison")
		}

	case C.COBALT_ACT_RELOAD_MODS:
		if a.mods != nil {
			_ = a.mods.Reload()
			a.refreshAllWebViewStylesheets()
			if a.activeDrawer == drawerMods {
				a.rebuildDrawer()
			}
			a.reloadInternalRouteTabs("cobalt://mods")
		}

	case C.COBALT_ACT_TOGGLE_MOD:
		if a.mods != nil && arg2 != "" {
			_ = a.mods.SetEnabled(arg2, arg1 != 0)
			a.refreshAllWebViewStylesheets()
			a.reloadInternalRouteTabs("cobalt://mods")
		}

	case C.COBALT_ACT_SET_POISONING:
		if a.netClient != nil {
			a.netClient.SetPoisoningEnabled(arg1 != 0)
		}
		a.syncDockState()
		if a.activeDrawer == drawerPoison {
			a.rebuildDrawer()
		}
		a.reloadInternalRouteTabs("cobalt://poison")

	case C.COBALT_ACT_DECOY_BURST:
		a.triggerDecoyBurstAsync()
	}
}

func (a *App) onKeyPressed(keyval, state uint) bool {
	ctrl := (state & C.GDK_CONTROL_MASK) != 0
	shift := (state & C.GDK_SHIFT_MASK) != 0
	alt := (state & C.GDK_ALT_MASK) != 0
	lower := uint(C.gdk_keyval_to_lower(C.guint(keyval)))

	if keyval == C.GDK_KEY_Escape {
		if a.activeDrawer != drawerNone {
			a.closeDrawer()
			return true
		}
		if C.cobalt_omnibox_has_focus(&a.shell) != 0 {
			if tab := a.activeTab(); tab != nil {
				C.cobalt_webview_grab_focus(tab.webview)
			}
			a.syncOmniboxDisplay(false)
			return true
		}
		return false
	}

	if alt && !ctrl && !shift {
		switch keyval {
		case C.GDK_KEY_Left:
			a.onAction(C.COBALT_ACT_BACK, 0, "")
			return true
		case C.GDK_KEY_Right:
			a.onAction(C.COBALT_ACT_FORWARD, 0, "")
			return true
		}
	}

	if ctrl && shift && !alt {
		switch lower {
		case C.GDK_KEY_p:
			a.onAction(C.COBALT_ACT_TOGGLE_POISON_DRAWER, 0, "")
			return true
		case C.GDK_KEY_m:
			a.onAction(C.COBALT_ACT_TOGGLE_MODS_DRAWER, 0, "")
			return true
		}
	}

	if ctrl && !shift && !alt {
		switch lower {
		case C.GDK_KEY_l:
			if !a.sidebarOpen {
				a.onAction(C.COBALT_ACT_TOGGLE_SIDEBAR, 0, "")
			}
			a.syncOmniboxDisplay(true)
			C.cobalt_focus_omnibox(&a.shell)
			return true
		case C.GDK_KEY_t:
			a.onAction(C.COBALT_ACT_NEW_TAB, 0, "")
			return true
		case C.GDK_KEY_w:
			if tab := a.activeTab(); tab != nil {
				a.closeTab(tab.id)
			}
			return true
		case C.GDK_KEY_b:
			a.onAction(C.COBALT_ACT_TOGGLE_SIDEBAR, 0, "")
			return true
		case C.GDK_KEY_r:
			a.onAction(C.COBALT_ACT_RELOAD_OR_STOP, 0, "")
			return true
		}
	}

	return false
}

func (a *App) renderCobaltURI(rawURI string) string {
	var modsList []types.ModInfo
	if a.mods != nil {
		modsList = a.mods.ListMods()
	}
	var modDirs []string
	if a.cfg != nil {
		modDirs = a.cfg.Mods.Dirs
	}
	return BuildCobaltPageHTML(rawURI, CobaltPageData{
		Identity:    a.identity(),
		PoisonStats: a.poisonStats(),
		Mods:        modsList,
		ModDirs:     modDirs,
		LastLoadMs:  a.lastLoadMs,
		ProxyURL:    a.proxyURL,
		IsCoreMod:   a.isCoreModFn(),
	})
}

func (a *App) onWebViewEvent(tabID int64, event int, strVal string, numVal float64) {
	tab := a.tabByID(tabID)
	if tab == nil {
		return
	}

	switch event {
	case C.COBALT_WV_URI_CHANGED:
		if strVal != "" {
			wasWeb := IsWebURL(tab.url)
			tab.url = strVal
			a.applyWebViewBackground(tab, strVal)
			if IsWebURL(strVal) != wasWeb && !tab.pinned {
				a.rebuildSidebarTabs()
			} else if tab.pinned {
				a.persistPins()
			}
			if tab.id == a.activeTabID {
				a.syncActiveTabChrome()
			}
		}

	case C.COBALT_WV_TITLE_CHANGED:
		tab.title = strings.TrimSpace(strVal)
		title := tab.displayTitle()
		if tab.titleLabel != nil {
			cTitle := C.CString(title)
			C.cobalt_label_set_text(tab.titleLabel, cTitle)
			C.free(unsafe.Pointer(cTitle))
		}
		if tab.pinTile != nil {
			tip := title
			if host := DisplayHost(tab.url); host != "" && !strings.EqualFold(tip, host) {
				tip = tip + " — " + host
			}
			cTip := C.CString(tip)
			C.cobalt_widget_set_tooltip(tab.pinTile, cTip)
			C.free(unsafe.Pointer(cTip))
			a.persistPins()
		}

	case C.COBALT_WV_LOADING_CHANGED:
		tab.loading = numVal > 0.5
		if tab.id == a.activeTabID {
			a.syncActiveTabChrome()
		}

	case C.COBALT_WV_PROGRESS_CHANGED:
		tab.progress = numVal
		if tab.id == a.activeTabID {
			a.syncActiveTabChrome()
		}

	case C.COBALT_WV_FAVICON_CHANGED:
		if tab.tabFavicon != nil {
			if IsInternalURL(tab.url) || C.cobalt_webview_apply_favicon(tab.webview, tab.tabFavicon, 16) == 0 {
				C.cobalt_image_set_texture(tab.tabFavicon, a.fallbackTextureForTab(tab), 16)
			}
		}
		if tab.pinFavicon != nil {
			if IsInternalURL(tab.url) || C.cobalt_webview_apply_favicon(tab.webview, tab.pinFavicon, 20) == 0 {
				C.cobalt_image_set_texture(tab.pinFavicon, a.fallbackTextureForTab(tab), 20)
			}
		}

	case C.COBALT_WV_LOAD_STARTED:
		tab.loadStart = time.Now()
		if strVal != "" {
			tab.url = strVal
			a.applyWebViewBackground(tab, strVal)
			a.applyModStylesheets(tab, strVal)
		}

	case C.COBALT_WV_LOAD_COMMITTED:
		tab.chromeNavPending = false
		if strVal != "" {
			tab.url = strVal
			a.applyWebViewBackground(tab, strVal)
			a.applyModStylesheets(tab, strVal)
		}
		if tab.tabFavicon != nil && IsInternalURL(tab.url) {
			C.cobalt_image_set_texture(tab.tabFavicon, a.fallbackTextureForTab(tab), 16)
		}
		if tab.id == a.activeTabID {
			a.syncActiveTabChrome()
		}

	case C.COBALT_WV_LOAD_FINISHED:
		tab.chromeNavPending = false
		tab.loading = false
		tab.progress = 1.0
		if !tab.loadStart.IsZero() && IsWebURL(tab.url) {
			a.lastLoadMs = float64(time.Since(tab.loadStart).Microseconds()) / 1000.0
			a.syncDockState()
		}
		if tab.id == a.activeTabID {
			a.syncActiveTabChrome()
		}

	case C.COBALT_WV_SCRIPT_MESSAGE:
		a.handleScriptMessage(tab, strVal)
	}
}

type scriptMessage struct {
	Action  string `json:"action"`
	URL     string `json:"url,omitempty"`
	ID      string `json:"id,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
}

func (a *App) handleScriptMessage(tab *browserTab, payload string) {
	// Security boundary: ONLY honor privileged cobalt bridge messages from cobalt:// pages!
	if tab == nil || !IsInternalURL(tab.url) {
		return
	}
	var msg scriptMessage
	if err := json.Unmarshal([]byte(payload), &msg); err != nil {
		return
	}
	switch msg.Action {
	case "navigate":
		if strings.TrimSpace(msg.URL) != "" {
			a.loadTabURL(tab, msg.URL)
		}
	case "toggle_mod":
		if a.mods != nil && msg.ID != "" {
			_ = a.mods.SetEnabled(msg.ID, msg.Enabled)
			a.refreshAllWebViewStylesheets()
			if a.activeDrawer == drawerMods {
				a.rebuildDrawer()
			}
			a.reloadInternalRouteTabs("cobalt://mods")
		}
	case "reload_mods":
		a.onAction(C.COBALT_ACT_RELOAD_MODS, 0, "")
	case "set_poisoning":
		v := int64(0)
		if msg.Enabled {
			v = 1
		}
		a.onAction(C.COBALT_ACT_SET_POISONING, v, "")
	case "decoy_burst":
		a.triggerDecoyBurstAsync()
	}
}

func (a *App) onWebViewCreate(parentTabID int64, targetURI string) *C.GtkWidget {
	parent := a.tabByID(parentTabID)
	var related *C.GtkWidget
	if parent != nil {
		related = parent.webview
	}

	target := strings.TrimSpace(targetURI)
	if target != "" && target != "about:blank" {
		// Enforce navigation policy before opening a popup/target="_blank" tab.
		if parent != nil && !AllowWebNavigation(parent.url, target) {
			return nil
		}
		a.createTab(target, DisplayHost(target), false, true, nil)
		a.rebuildSidebarTabs()
		a.syncActiveTabChrome()
		return nil
	}

	// Empty window.open(): create a related WebView in a new tab and hand it back to WebKit.
	tab := a.createTab("", "New Tab", false, true, related)
	a.rebuildSidebarTabs()
	a.syncActiveTabChrome()
	return tab.webview
}

func (a *App) onDecideNavigation(tabID int64, targetURI string) bool {
	tab := a.tabByID(tabID)
	if tab == nil {
		return true
	}
	if tab.chromeNavPending {
		if IsInternalURL(targetURI) {
			tab.chromeNavPending = false
		}
		return true
	}
	// Block untrusted web pages from navigating to privileged cobalt:// pages.
	if !IsInternalURL(tab.url) && IsInternalURL(targetURI) {
		return false
	}
	return true
}

func (a *App) onTick() bool {
	if a.closed.Load() {
		return false
	}
	st := a.poisonStats()
	if a.activeDrawer == drawerPoison && st.TotalEvents != a.lastPoisonEv {
		a.rebuildDrawer()
	}
	a.syncDockState()
	return true
}

func (a *App) onIdle(op int) {
	switch op {
	case C.COBALT_IDLE_QUIT:
		C.cobalt_quit_app(&a.shell)
	case C.COBALT_IDLE_REFRESH_POISON:
		if a.activeDrawer == drawerPoison {
			a.rebuildDrawer()
		}
		a.syncDockState()
		a.reloadInternalRouteTabs("cobalt://poison")
	}
}
