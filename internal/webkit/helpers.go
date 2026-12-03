package webkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

const maxPinnedTabs = 12

// PinnedTab is the JSON persistence record for one pinned tab in ~/.config/cobalt/pins.json.
type PinnedTab struct {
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

// NormalizeCobaltRoute maps built-in internal URL aliases to their canonical cobalt:// route.
// Returns "" if rawURL is not a recognized built-in cobalt:// route.
func NormalizeCobaltRoute(rawURL string) string {
	trimmed := strings.ToLower(strings.TrimSpace(rawURL))
	trimmed = strings.TrimRight(trimmed, "/")
	switch trimmed {
	case "", "cobalt://home", "about:home", "about:blank", "cobalt://newtab":
		return "cobalt://home"
	case "cobalt://about":
		return "cobalt://about"
	case "cobalt://mods":
		return "cobalt://mods"
	case "cobalt://poison", "cobalt://poisoning":
		return "cobalt://poison"
	default:
		return ""
	}
}

// RouteDefaultTitle returns the clean tab title for a built-in cobalt:// route.
func RouteDefaultTitle(rawURL string) string {
	switch NormalizeCobaltRoute(rawURL) {
	case "cobalt://home":
		return "Cobalt Home"
	case "cobalt://about":
		return "About Cobalt"
	case "cobalt://mods":
		return "Mods"
	case "cobalt://poison":
		return "Data Poisoning"
	default:
		return "New Tab"
	}
}

// IsInternalURL reports whether raw addresses a built-in cobalt:// or about: page.
func IsInternalURL(raw string) bool {
	l := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(l, "cobalt:") || strings.HasPrefix(l, "about:")
}

// IsWebURL reports whether raw is an absolute http(s) URL with a non-empty host.
func IsWebURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	s := strings.ToLower(u.Scheme)
	return (s == "http" || s == "https") && u.Host != ""
}

// AllowWebNavigation enforces that untrusted web pages may only navigate to http(s) URLs,
// whereas internal cobalt:// pages may navigate to either web or cobalt:// routes.
func AllowWebNavigation(fromURL, targetURL string) bool {
	if IsWebURL(targetURL) {
		return true
	}
	return IsInternalURL(fromURL) && IsInternalURL(targetURL)
}

// DisplayHost returns the concise domain (or short internal route name) shown in the
// unfocused sidebar omnibox:
//   - cobalt://home or empty: "" (shows placeholder "Search or URL")
//   - other cobalt://<route>: short route name ("about", "mods", "poison")
//   - http(s) URLs: lowercase hostname without leading "www.", preserving non-default ports
func DisplayHost(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	switch NormalizeCobaltRoute(trimmed) {
	case "cobalt://home":
		return ""
	case "cobalt://about":
		return "about"
	case "cobalt://mods":
		return "mods"
	case "cobalt://poison":
		return "poison"
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "cobalt" {
		if h := strings.ToLower(strings.TrimSpace(u.Host)); h != "" {
			return h
		}
		return strings.TrimLeft(strings.ToLower(strings.TrimSpace(u.Path)), "/")
	}
	if scheme == "http" || scheme == "https" {
		host := strings.ToLower(u.Hostname())
		if host == "" {
			return trimmed
		}
		if strings.HasPrefix(host, "www.") && strings.Count(host, ".") >= 2 {
			host = strings.TrimPrefix(host, "www.")
		}
		port := u.Port()
		if port != "" && !(scheme == "http" && port == "80") && !(scheme == "https" && port == "443") {
			return net.JoinHostPort(host, port)
		}
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	return trimmed
}

// EditableOmniboxURL returns the full editable URL displayed when the omnibox is focused.
// For cobalt://home it returns "" so users can type immediately.
func EditableOmniboxURL(rawURL string) string {
	if NormalizeCobaltRoute(rawURL) == "cobalt://home" {
		return ""
	}
	return strings.TrimSpace(rawURL)
}

// ResolveNavigation converts raw omnibox or home search bar input into a navigable URL.
// Built-in cobalt:// routes, explicit http(s) schemes, bare domains, localhost, and IPs are
// resolved directly; freeform search terms are routed through searchURL (default Brave Search).
func ResolveNavigation(input, searchURL string) string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return config.DefaultHomeURL
	}
	if route := NormalizeCobaltRoute(trimmed); route != "" {
		return route
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "cobalt://") {
		return trimmed
	}

	if !strings.ContainsAny(trimmed, " \t\n\r") {
		if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(trimmed, "127.") || strings.HasPrefix(trimmed, "[::1]") {
			return "http://" + trimmed
		}
		if looksLikeHostOrURL(trimmed) {
			return "https://" + trimmed
		}
	}

	if strings.TrimSpace(searchURL) == "" {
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
	if idx := strings.IndexByte(hostPort, '#'); idx >= 0 {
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

// LoadPins reads persisted pinned tabs from path.
// If path does not exist, it returns an empty slice and nil error (zero pre-pinned sites).
func LoadPins(path string) ([]PinnedTab, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var raw []PinnedTab
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make([]PinnedTab, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, p := range raw {
		p.URL = strings.TrimSpace(p.URL)
		if !IsWebURL(p.URL) {
			continue
		}
		key := canonicalPinKey(p.URL)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		p.Title = strings.TrimSpace(p.Title)
		if p.Title == "" {
			p.Title = DisplayHost(p.URL)
		}
		p.FaviconURL = strings.TrimSpace(p.FaviconURL)
		out = append(out, p)
		if len(out) >= maxPinnedTabs {
			break
		}
	}
	return out, nil
}

// SavePins writes pinned web tabs as formatted JSON to path, creating parent directories as needed.
func SavePins(path string, pins []PinnedTab) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	clean := make([]PinnedTab, 0, len(pins))
	seen := make(map[string]struct{}, len(pins))
	for _, p := range pins {
		p.URL = strings.TrimSpace(p.URL)
		if !IsWebURL(p.URL) {
			continue
		}
		key := canonicalPinKey(p.URL)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		p.Title = strings.TrimSpace(p.Title)
		if p.Title == "" {
			p.Title = DisplayHost(p.URL)
		}
		p.FaviconURL = strings.TrimSpace(p.FaviconURL)
		clean = append(clean, p)
		if len(clean) >= maxPinnedTabs {
			break
		}
	}
	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// FirefoxStealthScript returns a document-start JavaScript snippet that aligns the DOM
// navigator fingerprint with Cobalt's Firefox 133 Linux x86_64 identity.
func FirefoxStealthScript(id types.FirefoxIdentity) string {
	ua := id.UserAgent
	if strings.TrimSpace(ua) == "" {
		ua = config.DefaultFirefoxUA
	}
	platform := id.Platform
	if strings.TrimSpace(platform) == "" {
		platform = config.DefaultFirefoxPlatform
	}
	appVersion := id.AppVersion
	if strings.TrimSpace(appVersion) == "" {
		appVersion = config.DefaultFirefoxAppVersion
	}
	dnt := id.DoNotTrack
	if strings.TrimSpace(dnt) == "" {
		dnt = "1"
	}

	jsQuote := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}

	return fmt.Sprintf(`(function() {
  'use strict';
  const proto = Object.getPrototypeOf(navigator);
  const define = function(prop, val) {
    try {
      Object.defineProperty(proto, prop, {
        get: function() { return val; },
        configurable: true,
        enumerable: true
      });
    } catch (_) {
      try {
        Object.defineProperty(navigator, prop, {
          get: function() { return val; },
          configurable: true,
          enumerable: true
        });
      } catch (__) {}
    }
  };
  define('userAgent', %s);
  define('platform', %s);
  define('appVersion', %s);
  define('vendor', "");
  define('product', "Gecko");
  define('webdriver', false);
  define('doNotTrack', %s);
})();`, jsQuote(ua), jsQuote(platform), jsQuote(appVersion), jsQuote(dnt))
}

// IsCoreMod reports whether mod is a locked core Cobalt engine module.
func IsCoreMod(mod types.ModInfo, isCoreFn func(string) bool) bool {
	if isCoreFn != nil && isCoreFn(mod.ID) {
		return true
	}
	for _, h := range mod.Hooks {
		if strings.EqualFold(strings.TrimSpace(h), "core") {
			return true
		}
	}
	switch mod.ID {
	case "core-firefox-identity", "core-render-engine", "core-js-runtime", "core-media-player", "data-poisoning":
		return true
	}
	return false
}

// FormatSpeedLabel formats the concise bottom dock speed badge ("FF 133" or "FF 133 · 42ms").
func FormatSpeedLabel(loadMs float64) string {
	if loadMs <= 0 {
		return "FF 133"
	}
	if loadMs < 10 {
		return fmt.Sprintf("FF 133 · %.1fms", loadMs)
	}
	return fmt.Sprintf("FF 133 · %.0fms", loadMs)
}
