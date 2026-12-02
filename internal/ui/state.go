package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

// InternalRoute classifies whether a URL targets a built-in cobalt:// page or the web.
type InternalRoute uint8

const (
	RouteWeb InternalRoute = iota
	RouteHome
	RoutePoison
	RouteMods
	RouteAbout
)

// ParseInternalRoute identifies built-in cobalt:// pages.
func ParseInternalRoute(rawURL string) InternalRoute {
	trimmed := strings.ToLower(strings.TrimSpace(rawURL))
	trimmed = strings.TrimRight(trimmed, "/")
	switch trimmed {
	case "", "cobalt://home", "about:home", "about:blank", "cobalt://newtab":
		return RouteHome
	case "cobalt://poison", "cobalt://poisoning":
		return RoutePoison
	case "cobalt://mods":
		return RouteMods
	case "cobalt://about":
		return RouteAbout
	default:
		return RouteWeb
	}
}

// CanonicalRouteURL returns the normalized URL string for a built-in route.
func CanonicalRouteURL(route InternalRoute) string {
	switch route {
	case RouteHome:
		return "cobalt://home"
	case RoutePoison:
		return "cobalt://poison"
	case RouteMods:
		return "cobalt://mods"
	case RouteAbout:
		return "cobalt://about"
	default:
		return ""
	}
}

// RouteDefaultTitle returns the default tab title for a built-in route.
func RouteDefaultTitle(route InternalRoute) string {
	switch route {
	case RouteHome:
		return "Cobalt Home"
	case RoutePoison:
		return "Data Poisoning"
	case RouteMods:
		return "Mods"
	case RouteAbout:
		return "About Cobalt"
	default:
		return "New Tab"
	}
}

// NormalizeInput converts raw omnibox input into a navigable URL.
// Built-in cobalt:// routes, explicit schemes, hostnames, localhost, and IPs are preserved;
// freeform queries are formatted using searchURL.
func NormalizeInput(input, searchURL string) string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return config.DefaultHomeURL
	}

	if route := ParseInternalRoute(trimmed); route != RouteWeb {
		return CanonicalRouteURL(route)
	}

	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "cobalt://") {
		return trimmed
	}

	// Detect URL-like inputs (no whitespace, contains a dot or localhost or port).
	if !strings.ContainsAny(trimmed, " \t\n\r") {
		if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(trimmed, "127.") || strings.HasPrefix(trimmed, "[::1]") {
			return "http://" + trimmed
		}
		if looksLikeHostOrURL(trimmed) {
			return "https://" + trimmed
		}
	}

	if searchURL == "" {
		searchURL = config.DefaultSearchURL
	}
	escaped := url.QueryEscape(trimmed)
	if strings.Contains(searchURL, "%s") {
		return fmt.Sprintf(searchURL, escaped)
	}
	return searchURL + escaped
}

func looksLikeHostOrURL(s string) bool {
	hostPort := s
	if idx := strings.IndexByte(hostPort, '/'); idx >= 0 {
		hostPort = hostPort[:idx]
	}
	if idx := strings.IndexByte(hostPort, '?'); idx >= 0 {
		hostPort = hostPort[:idx]
	}
	if hostPort == "" || strings.HasPrefix(hostPort, ".") || strings.HasSuffix(hostPort, ".") {
		return false
	}
	if strings.Contains(hostPort, ".") {
		parts := strings.Split(hostPort, ".")
		tld := parts[len(parts)-1]
		if colon := strings.IndexByte(tld, ':'); colon >= 0 {
			tld = tld[:colon]
		}
		return len(tld) >= 2
	}
	return false
}

// ResolveRelativeURL resolves href against baseURL cleanly.
func ResolveRelativeURL(baseURL, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return baseURL
	}
	if route := ParseInternalRoute(href); route != RouteWeb {
		return CanonicalRouteURL(route)
	}
	ref, err := url.Parse(href)
	if err != nil {
		return href
	}
	if ref.IsAbs() {
		return ref.String()
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return href
	}
	return base.ResolveReference(ref).String()
}

// DrawerKind identifies which slide-over inspector drawer is currently open.
type DrawerKind uint8

const (
	DrawerNone DrawerKind = iota
	DrawerPoison
	DrawerMods
)

const maxPinnedSites = 12

// QuickTile defines one user-pinned site in the sidebar's compact icon-only tile grid.
type QuickTile struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	FaviconURL string `json:"favicon_url,omitempty"`
}

// DefaultPinsPath returns ~/.config/cobalt/pins.json (or a relative fallback).
func DefaultPinsPath() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "cobalt", "pins.json")
	}
	return filepath.Join(".config", "cobalt", "pins.json")
}

// Tab holds a single browser tab's navigation history, page state, and active load tracking.
type Tab struct {
	ID           int
	Page         types.PageState
	History      []string
	HistoryIndex int
	LoadProgress float32
	HoverURL     string

	// Cached document source for fast debounced re-layout on window resize / sidebar toggle.
	RawHTML  []byte
	BaseURL  string
	CSSCache map[string][]byte

	// Async load coordination.
	LoadSeq    uint64
	CancelLoad context.CancelFunc
}

// CanGoBack reports whether the tab has a previous history entry.
func (t *Tab) CanGoBack() bool {
	return t != nil && t.HistoryIndex > 0 && len(t.History) > 0
}

// CanGoForward reports whether the tab has a next history entry.
func (t *Tab) CanGoForward() bool {
	return t != nil && t.HistoryIndex >= 0 && t.HistoryIndex < len(t.History)-1
}

// Route returns the InternalRoute of the tab's current URL.
func (t *Tab) Route() InternalRoute {
	if t == nil {
		return RouteHome
	}
	return ParseInternalRoute(t.Page.URL)
}

// DisplayTitle returns a concise, non-empty tab title.
func (t *Tab) DisplayTitle() string {
	if t == nil {
		return "Cobalt Home"
	}
	if title := strings.TrimSpace(t.Page.Title); title != "" {
		return title
	}
	if route := t.Route(); route != RouteWeb {
		return RouteDefaultTitle(route)
	}
	if u, err := url.Parse(t.Page.URL); err == nil && u.Host != "" {
		return u.Host
	}
	if t.Page.URL != "" {
		return t.Page.URL
	}
	return "Cobalt Home"
}

// CancelActiveLoad cancels any in-flight network/engine goroutine for this tab.
func (t *Tab) CancelActiveLoad() {
	if t != nil && t.CancelLoad != nil {
		t.CancelLoad()
		t.CancelLoad = nil
	}
}

// ShortcutAction enumerates global keyboard shortcut actions.
type ShortcutAction uint8

const (
	ShortcutNone ShortcutAction = iota
	ShortcutToggleSidebar
	ShortcutFocusOmnibox
	ShortcutNewTab
	ShortcutCloseTab
	ShortcutReload
	ShortcutTogglePoisonDrawer
	ShortcutToggleModsDrawer
	ShortcutCloseDrawer
	ShortcutGoBack
	ShortcutGoForward
)

// ResolveShortcut maps a key name and modifier flags to a browser shortcut action.
func ResolveShortcut(keyName string, ctrl, shift, alt bool) ShortcutAction {
	k := strings.ToUpper(strings.TrimSpace(keyName))
	if k == "ESCAPE" || k == "⎋" {
		return ShortcutCloseDrawer
	}
	if alt && !ctrl && !shift {
		switch k {
		case "LEFT", "←":
			return ShortcutGoBack
		case "RIGHT", "→":
			return ShortcutGoForward
		}
	}
	if ctrl && shift {
		switch k {
		case "P":
			return ShortcutTogglePoisonDrawer
		case "M":
			return ShortcutToggleModsDrawer
		}
	}
	if ctrl && !shift {
		switch k {
		case "B":
			return ShortcutToggleSidebar
		case "L":
			return ShortcutFocusOmnibox
		case "T":
			return ShortcutNewTab
		case "W":
			return ShortcutCloseTab
		case "R":
			return ShortcutReload
		}
	}
	return ShortcutNone
}

// BrowserState encapsulates all pure UI state (tabs, history, chrome visibility, drawers).
// It is intentionally independent of any OS window so it can be thoroughly unit-tested headlessly.
type BrowserState struct {
	HomeURL   string
	SearchURL string

	Tabs      []*Tab
	ActiveTab int
	NextTabID int

	SidebarOpen         bool
	FooterHover         bool
	ActiveDrawer        DrawerKind
	QuickTiles          []QuickTile
	PinsPath            string
	FocusOmniboxPending bool
	OmniboxNeedsSync    bool

	LastTimings types.PageTimings
	LastLoadAt  time.Time
}

// NewBrowserState creates a fresh browser state with one initial tab open to cfg.UI.HomeURL.
// QuickTiles (pinned sites) always starts empty by default — nothing is pre-pinned.
func NewBrowserState(cfg *config.Config) *BrowserState {
	home := config.DefaultHomeURL
	search := config.DefaultSearchURL
	if cfg != nil {
		if cfg.UI.HomeURL != "" {
			home = cfg.UI.HomeURL
		}
		if cfg.UI.SearchURL != "" {
			search = cfg.UI.SearchURL
		}
	}
	s := &BrowserState{
		HomeURL:     home,
		SearchURL:   search,
		SidebarOpen: true,
		QuickTiles:  nil,
		NextTabID:   1,
	}
	s.NewTab(home)
	return s
}

func canonicalPinKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return strings.TrimSpace(rawURL)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	if u.Path == "/" {
		u.Path = ""
	}
	return u.String()
}

func (s *BrowserState) persistPinsIfConfigured() {
	if s.PinsPath != "" {
		_ = s.SavePins(s.PinsPath)
	}
}

// IsPinned reports whether rawURL is currently pinned in QuickTiles.
func (s *BrowserState) IsPinned(rawURL string) bool {
	if !IsWebURL(rawURL) {
		return false
	}
	key := canonicalPinKey(rawURL)
	for _, tile := range s.QuickTiles {
		if canonicalPinKey(tile.URL) == key {
			return true
		}
	}
	return false
}

// PinSite pins a web URL (http/https only) into QuickTiles.
// Returns true if a new pin was added, false if invalid, already pinned, or at capacity.
func (s *BrowserState) PinSite(rawURL, title, faviconURL string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if !IsWebURL(rawURL) {
		return false
	}
	key := canonicalPinKey(rawURL)
	title = strings.TrimSpace(title)
	faviconURL = strings.TrimSpace(faviconURL)
	if !IsWebURL(faviconURL) {
		faviconURL = OriginFaviconURL(rawURL)
	}
	for i := range s.QuickTiles {
		if canonicalPinKey(s.QuickTiles[i].URL) == key {
			if title != "" {
				s.QuickTiles[i].Title = title
			}
			if faviconURL != "" {
				s.QuickTiles[i].FaviconURL = faviconURL
			}
			s.persistPinsIfConfigured()
			return false
		}
	}
	if len(s.QuickTiles) >= maxPinnedSites {
		return false
	}
	if title == "" {
		if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
			title = u.Host
		} else {
			title = rawURL
		}
	}
	s.QuickTiles = append(s.QuickTiles, QuickTile{
		URL:        rawURL,
		Title:      title,
		FaviconURL: faviconURL,
	})
	s.persistPinsIfConfigured()
	return true
}

// UnpinSite removes rawURL from QuickTiles if present.
func (s *BrowserState) UnpinSite(rawURL string) bool {
	key := canonicalPinKey(rawURL)
	for i := range s.QuickTiles {
		if canonicalPinKey(s.QuickTiles[i].URL) == key {
			return s.UnpinAt(i)
		}
	}
	return false
}

// UnpinAt removes the pinned site at index if valid.
func (s *BrowserState) UnpinAt(index int) bool {
	if index < 0 || index >= len(s.QuickTiles) {
		return false
	}
	s.QuickTiles = append(s.QuickTiles[:index], s.QuickTiles[index+1:]...)
	if len(s.QuickTiles) == 0 {
		s.QuickTiles = nil
	}
	s.persistPinsIfConfigured()
	return true
}

// TogglePinSite pins rawURL if not pinned, or unpins it if already pinned.
// Returns true if the site is pinned after the toggle.
func (s *BrowserState) TogglePinSite(rawURL, title, faviconURL string) bool {
	if !IsWebURL(rawURL) {
		return false
	}
	if s.IsPinned(rawURL) {
		s.UnpinSite(rawURL)
		return false
	}
	return s.PinSite(rawURL, title, faviconURL)
}

// TogglePinTab pins or unpins the web tab at index.
func (s *BrowserState) TogglePinTab(index int) bool {
	if index < 0 || index >= len(s.Tabs) {
		return false
	}
	tab := s.Tabs[index]
	if tab == nil || !IsWebURL(tab.Page.URL) {
		return false
	}
	return s.TogglePinSite(tab.Page.URL, tab.DisplayTitle(), tab.Page.FaviconURL)
}

// UpdatePinnedMetadata refreshes a pinned site's title or favicon URL once a page finishes loading.
func (s *BrowserState) UpdatePinnedMetadata(rawURL, title, faviconURL string) {
	if !IsWebURL(rawURL) {
		return
	}
	key := canonicalPinKey(rawURL)
	title = strings.TrimSpace(title)
	faviconURL = strings.TrimSpace(faviconURL)
	for i := range s.QuickTiles {
		if canonicalPinKey(s.QuickTiles[i].URL) != key {
			continue
		}
		changed := false
		if title != "" && s.QuickTiles[i].Title != title {
			s.QuickTiles[i].Title = title
			changed = true
		}
		if IsWebURL(faviconURL) && s.QuickTiles[i].FaviconURL != faviconURL {
			s.QuickTiles[i].FaviconURL = faviconURL
			changed = true
		}
		if changed {
			s.persistPinsIfConfigured()
		}
		return
	}
}

// LoadPins reads user-pinned sites from path (a missing file leaves QuickTiles empty with nil error).
func (s *BrowserState) LoadPins(path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.QuickTiles = nil
			return nil
		}
		return err
	}
	var loaded []QuickTile
	if err := json.Unmarshal(data, &loaded); err != nil {
		return err
	}
	cleaned := make([]QuickTile, 0, len(loaded))
	seen := make(map[string]struct{}, len(loaded))
	for _, tile := range loaded {
		tile.URL = strings.TrimSpace(tile.URL)
		if !IsWebURL(tile.URL) {
			continue
		}
		key := canonicalPinKey(tile.URL)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		tile.Title = strings.TrimSpace(tile.Title)
		tile.FaviconURL = strings.TrimSpace(tile.FaviconURL)
		if !IsWebURL(tile.FaviconURL) {
			tile.FaviconURL = OriginFaviconURL(tile.URL)
		}
		cleaned = append(cleaned, tile)
		if len(cleaned) >= maxPinnedSites {
			break
		}
	}
	if len(cleaned) == 0 {
		s.QuickTiles = nil
	} else {
		s.QuickTiles = cleaned
	}
	return nil
}

// SavePins writes user-pinned sites as indented JSON to path.
func (s *BrowserState) SavePins(path string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tiles := s.QuickTiles
	if tiles == nil {
		tiles = []QuickTile{}
	}
	data, err := json.MarshalIndent(tiles, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// CurrentTab returns the active tab, creating one if none exists.
func (s *BrowserState) CurrentTab() *Tab {
	if len(s.Tabs) == 0 {
		return s.NewTab(s.HomeURL)
	}
	if s.ActiveTab < 0 {
		s.ActiveTab = 0
	}
	if s.ActiveTab >= len(s.Tabs) {
		s.ActiveTab = len(s.Tabs) - 1
	}
	return s.Tabs[s.ActiveTab]
}

// TabByID locates a tab by its immutable ID.
func (s *BrowserState) TabByID(id int) *Tab {
	for _, t := range s.Tabs {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// NewTab opens a new tab at rawURL (defaulting to HomeURL) and selects it.
func (s *BrowserState) NewTab(rawURL string) *Tab {
	target := rawURL
	if strings.TrimSpace(target) == "" {
		target = s.HomeURL
	}
	target = NormalizeInput(target, s.SearchURL)
	route := ParseInternalRoute(target)

	tab := &Tab{
		ID: s.NextTabID,
		Page: types.PageState{
			URL:        target,
			Title:      RouteDefaultTitle(route),
			FormValues: make(map[string]string),
		},
		History:      []string{target},
		HistoryIndex: 0,
		CSSCache:     make(map[string][]byte),
	}
	s.NextTabID++
	s.Tabs = append(s.Tabs, tab)
	s.ActiveTab = len(s.Tabs) - 1
	s.OmniboxNeedsSync = true
	return tab
}

// SelectTab activates the tab at index if valid.
func (s *BrowserState) SelectTab(index int) bool {
	if index < 0 || index >= len(s.Tabs) {
		return false
	}
	if s.ActiveTab != index {
		s.ActiveTab = index
		s.OmniboxNeedsSync = true
	}
	return true
}

// CloseTab closes the tab at index. If it was the last tab, a fresh home tab is opened.
func (s *BrowserState) CloseTab(index int) bool {
	if index < 0 || index >= len(s.Tabs) {
		return false
	}
	s.Tabs[index].CancelActiveLoad()
	s.Tabs = append(s.Tabs[:index], s.Tabs[index+1:]...)
	if len(s.Tabs) == 0 {
		s.NewTab(s.HomeURL)
		return true
	}
	if s.ActiveTab >= len(s.Tabs) {
		s.ActiveTab = len(s.Tabs) - 1
	} else if index < s.ActiveTab {
		s.ActiveTab--
	}
	s.OmniboxNeedsSync = true
	return true
}

// NavigateActive normalizes rawInput and navigates the currently active tab.
func (s *BrowserState) NavigateActive(rawInput string) (string, InternalRoute) {
	return s.NavigateTab(s.CurrentTab(), rawInput, true)
}

// NavigateTab updates tab's URL, history stack, and loading state.
func (s *BrowserState) NavigateTab(tab *Tab, rawInput string, pushHistory bool) (string, InternalRoute) {
	if tab == nil {
		tab = s.CurrentTab()
	}
	target := NormalizeInput(rawInput, s.SearchURL)
	route := ParseInternalRoute(target)

	prevOrigin := OriginFaviconURL(tab.Page.URL)
	tab.CancelActiveLoad()
	tab.LoadSeq++
	tab.HoverURL = ""
	tab.Page.URL = target
	if route != RouteWeb || prevOrigin != OriginFaviconURL(target) {
		tab.Page.FaviconURL = ""
	}
	tab.Page.Error = ""
	tab.Page.ScrollX = 0
	tab.Page.ScrollY = 0
	tab.Page.FocusedInputID = ""
	if tab.Page.FormValues == nil {
		tab.Page.FormValues = make(map[string]string)
	}

	if pushHistory {
		if tab.HistoryIndex < len(tab.History)-1 {
			tab.History = tab.History[:tab.HistoryIndex+1]
		}
		if len(tab.History) == 0 || tab.History[len(tab.History)-1] != target {
			tab.History = append(tab.History, target)
			tab.HistoryIndex = len(tab.History) - 1
		}
	}

	if route != RouteWeb {
		tab.Page.Title = RouteDefaultTitle(route)
		tab.Page.Loading = false
		tab.LoadProgress = 0
		tab.RawHTML = nil
		tab.BaseURL = target
	} else {
		tab.Page.Loading = true
		tab.LoadProgress = 0.15
	}

	if tab == s.CurrentTab() {
		s.OmniboxNeedsSync = true
	}
	return target, route
}

// GoBack moves the active tab back one history entry if possible.
func (s *BrowserState) GoBack() (string, InternalRoute, bool) {
	tab := s.CurrentTab()
	if !tab.CanGoBack() {
		return "", RouteHome, false
	}
	tab.HistoryIndex--
	target := tab.History[tab.HistoryIndex]
	u, route := s.NavigateTab(tab, target, false)
	return u, route, true
}

// GoForward moves the active tab forward one history entry if possible.
func (s *BrowserState) GoForward() (string, InternalRoute, bool) {
	tab := s.CurrentTab()
	if !tab.CanGoForward() {
		return "", RouteHome, false
	}
	tab.HistoryIndex++
	target := tab.History[tab.HistoryIndex]
	u, route := s.NavigateTab(tab, target, false)
	return u, route, true
}

// ToggleSidebar collapses or expands the left vertical sidebar.
func (s *BrowserState) ToggleSidebar() {
	s.SidebarOpen = !s.SidebarOpen
}

// ToggleDrawer opens the requested drawer or closes it if already open.
func (s *BrowserState) ToggleDrawer(kind DrawerKind) {
	if s.ActiveDrawer == kind {
		s.ActiveDrawer = DrawerNone
	} else {
		s.ActiveDrawer = kind
	}
}

// CloseDrawer dismisses any open slide-over drawer.
func (s *BrowserState) CloseDrawer() {
	s.ActiveDrawer = DrawerNone
}

// SetFooterHover updates whether the pointer is currently hovering the sidebar's bottom reveal zone.
func (s *BrowserState) SetFooterHover(hovered bool) {
	s.FooterHover = hovered
}

// ShouldShowFooter reports whether the sidebar bottom controls should currently be visible.
// By default the bottom area stays completely empty and serene; controls appear ONLY on hover
// or while a slide-over drawer is open.
func (s *BrowserState) ShouldShowFooter() bool {
	return s.FooterHover || s.ActiveDrawer != DrawerNone
}

// FormatSpeedPill formats the concise Firefox 133 + load speed micro-pill text.
func FormatSpeedPill(timings types.PageTimings) string {
	if timings.TotalMs <= 0 {
		return "FF 133 · ready"
	}
	if timings.TotalMs < 1.0 {
		return fmt.Sprintf("FF 133 · %.2f ms", timings.TotalMs)
	}
	if timings.TotalMs < 10.0 {
		return fmt.Sprintf("FF 133 · %.1f ms", timings.TotalMs)
	}
	return fmt.Sprintf("FF 133 · %.0f ms", timings.TotalMs)
}

// IsCoreMod reports whether mod is a locked core Cobalt engine module.
// It checks both an optional ModManager IsCore(id) checker and the "core" tag in ModInfo.Hooks.
func IsCoreMod(mod types.ModInfo, isCoreFn func(string) bool) bool {
	if isCoreFn != nil && isCoreFn(mod.ID) {
		return true
	}
	for _, h := range mod.Hooks {
		if strings.EqualFold(strings.TrimSpace(h), "core") {
			return true
		}
	}
	return false
}

// IsWebURL reports whether raw is an absolute http(s) URL.
func IsWebURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	s := strings.ToLower(u.Scheme)
	return (s == "http" || s == "https") && u.Host != ""
}

// IsInternalURL reports whether raw addresses a privileged cobalt:// / about: page.
func IsInternalURL(raw string) bool {
	l := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(l, "cobalt:") || strings.HasPrefix(l, "about:")
}

// AllowPageInitiatedNavigation decides whether content on the page at fromURL may
// navigate to target (link click, form submission). Untrusted web pages may only
// reach http(s) URLs; privileged cobalt:// pages are only reachable from the
// omnibox/UI chrome or from other internal pages.
func AllowPageInitiatedNavigation(fromURL, target string) bool {
	if IsWebURL(target) {
		return true
	}
	return IsInternalURL(fromURL) && IsInternalURL(target)
}
