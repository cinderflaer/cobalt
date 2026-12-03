package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/cinderflaer/cobalt/internal/types"
)

const (
	DefaultFirefoxUA             = "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"
	DefaultFirefoxAcceptLanguage = "en-US,en;q=0.5"
	DefaultFirefoxAcceptEncoding = "gzip, deflate, br, zstd"
	DefaultFirefoxPlatform       = "Linux x86_64"
	DefaultFirefoxAppVersion     = "5.0 (X11)"
	DefaultFirefoxTLSProfile     = "Firefox_133"
	DefaultHomeURL               = "cobalt://home"
	DefaultSearchURL             = "https://search.brave.com/search?q=%s"
	DefaultEngine                = "webkit"
	EngineWebKit                 = "webkit"
	EngineCobalt                 = "cobalt"
)

// Config is the root configuration for Cobalt.
type Config struct {
	Firefox   FirefoxConfig   `json:"firefox"`
	Poisoning PoisoningConfig `json:"poisoning"`
	Net       NetConfig       `json:"net"`
	Mods      ModsConfig      `json:"mods"`
	UI        UIConfig        `json:"ui"`
	JS        JSConfig        `json:"js"`
	Media     MediaConfig     `json:"media"`
}

// FirefoxConfig controls the Firefox identity presented on the wire and to pages.
type FirefoxConfig struct {
	UserAgent      string `json:"user_agent"`
	AcceptLanguage string `json:"accept_language"`
	AcceptEncoding string `json:"accept_encoding"`
	Platform       string `json:"platform"`
	AppVersion     string `json:"app_version"`
	TLSProfile     string `json:"tls_profile"`
	SendDNT        bool   `json:"send_dnt"`
	SendGPC        bool   `json:"send_gpc"`
}

// ToIdentity converts FirefoxConfig into the shared types.FirefoxIdentity contract.
func (f FirefoxConfig) ToIdentity() types.FirefoxIdentity {
	dnt := ""
	if f.SendDNT {
		dnt = "1"
	}
	gpc := ""
	if f.SendGPC {
		gpc = "1"
	}
	return types.FirefoxIdentity{
		UserAgent:      f.UserAgent,
		AcceptLanguage: f.AcceptLanguage,
		AcceptEncoding: f.AcceptEncoding,
		Platform:       f.Platform,
		AppVersion:     f.AppVersion,
		TLSProfile:     f.TLSProfile,
		DoNotTrack:     dnt,
		SecGPC:         gpc,
	}
}

// PoisoningConfig controls active privacy data poisoning (enabled by default).
type PoisoningConfig struct {
	Enabled               bool          `json:"enabled"`
	DecoyInterval         time.Duration `json:"decoy_interval"`
	MaxDecoyConcurrency   int           `json:"max_decoy_concurrency"`
	TrackerParamPoisoning bool          `json:"tracker_param_poisoning"`
	CookiePoisoning       bool          `json:"cookie_poisoning"`
	BeaconSpoofing        bool          `json:"beacon_spoofing"`
	ShortCircuitTrackers  bool          `json:"short_circuit_trackers"`
	EventHistorySize      int           `json:"event_history_size"`
	DecoyURLPools         []string      `json:"decoy_url_pools"`
}

// NetConfig controls HTTP connection pooling, caching, and request budgets.
type NetConfig struct {
	RequestTimeout            time.Duration `json:"request_timeout"`
	MaxIdleConnsPerHost       int           `json:"max_idle_conns_per_host"`
	EnableHTTPCache           bool          `json:"enable_http_cache"`
	CacheMaxEntries           int           `json:"cache_max_entries"`
	CacheMaxBytes             int64         `json:"cache_max_bytes"`
	MaxSubresourceConcurrency int           `json:"max_subresource_concurrency"`
}

// ModsConfig controls discovery and execution of JS/CSS user mods.
type ModsConfig struct {
	Enabled       bool          `json:"enabled"`
	Dirs          []string      `json:"dirs"`
	DisabledMods  []string      `json:"disabled_mods"`
	ScriptTimeout time.Duration `json:"script_timeout"`
}

// UIConfig controls Cobalt's native UI appearance, browser engine selection, and defaults.
type UIConfig struct {
	Engine        string `json:"engine"`
	Theme         string `json:"theme"`
	HomeURL       string `json:"home_url"`
	SearchURL     string `json:"search_url"`
	WindowWidth   int    `json:"window_width"`
	WindowHeight  int    `json:"window_height"`
	ShowPerfHUD   bool   `json:"show_perf_hud"`
	ShowPoisonHUD bool   `json:"show_poison_hud"`
}

// JSConfig controls webpage JavaScript DOM execution and resource budgets.
type JSConfig struct {
	Enabled            bool `json:"enabled"`
	PageBudgetMs       int  `json:"page_budget_ms"`
	ScriptTimeoutMs    int  `json:"script_timeout_ms"`
	MaxExternalScripts int  `json:"max_external_scripts"`
}

// MediaConfig controls external native video/media playback (e.g., mpv + yt-dlp).
type MediaConfig struct {
	PlayerCommand        string `json:"player_command"`
	EnableExternalPlayer bool   `json:"enable_external_player"`
}

// DefaultDecoyURLPools returns a curated set of diverse, public, read-only URLs
// used to generate background decoy traffic and dilute browsing profiles.
func DefaultDecoyURLPools() []string {
	return []string{
		"https://example.com/",
		"https://en.wikipedia.org/wiki/Main_Page",
		"https://en.wikipedia.org/wiki/Botany",
		"https://en.wikipedia.org/wiki/Astronomy",
		"https://en.wikipedia.org/wiki/Architecture",
		"https://en.wikipedia.org/wiki/Marine_biology",
		"https://en.wikipedia.org/wiki/Typography",
		"https://en.wikipedia.org/wiki/Cryptography",
		"https://www.rfc-editor.org/rfc/rfc9110.txt",
		"https://httpbin.org/get",
		"https://news.ycombinator.com/",
		"https://lobste.rs/",
	}
}

// DefaultModDirs returns the standard user and workspace mod directories:
// ~/.config/cobalt/mods and ./mods.
func DefaultModDirs() []string {
	userModDir := filepath.Join(".config", "cobalt", "mods")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		userModDir = filepath.Join(home, ".config", "cobalt", "mods")
	}
	return []string{
		userModDir,
		"./mods",
	}
}

// DefaultConfigPath returns ~/.config/cobalt/config.json (or a relative fallback).
func DefaultConfigPath() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "cobalt", "config.json")
	}
	return filepath.Join(".config", "cobalt", "config.json")
}

// Default returns Cobalt's privacy-first, high-performance default configuration.
func Default() *Config {
	return &Config{
		Firefox: FirefoxConfig{
			UserAgent:      DefaultFirefoxUA,
			AcceptLanguage: DefaultFirefoxAcceptLanguage,
			AcceptEncoding: DefaultFirefoxAcceptEncoding,
			Platform:       DefaultFirefoxPlatform,
			AppVersion:     DefaultFirefoxAppVersion,
			TLSProfile:     DefaultFirefoxTLSProfile,
			SendDNT:        true,
			SendGPC:        true,
		},
		Poisoning: PoisoningConfig{
			Enabled:               true,
			DecoyInterval:         12 * time.Second,
			MaxDecoyConcurrency:   2,
			TrackerParamPoisoning: true,
			CookiePoisoning:       true,
			BeaconSpoofing:        true,
			ShortCircuitTrackers:  true,
			EventHistorySize:      200,
			DecoyURLPools:         DefaultDecoyURLPools(),
		},
		Net: NetConfig{
			RequestTimeout:            10 * time.Second,
			MaxIdleConnsPerHost:       16,
			EnableHTTPCache:           true,
			CacheMaxEntries:           256,
			CacheMaxBytes:             64 * 1024 * 1024,
			MaxSubresourceConcurrency: 8,
		},
		Mods: ModsConfig{
			Enabled:       true,
			Dirs:          DefaultModDirs(),
			DisabledMods:  []string{},
			ScriptTimeout: 500 * time.Millisecond,
		},
		UI: UIConfig{
			Engine:        DefaultEngine,
			Theme:         "dark",
			HomeURL:       DefaultHomeURL,
			SearchURL:     DefaultSearchURL,
			WindowWidth:   1280,
			WindowHeight:  840,
			ShowPerfHUD:   true,
			ShowPoisonHUD: true,
		},
		JS: JSConfig{
			Enabled:            true,
			PageBudgetMs:       150,
			ScriptTimeoutMs:    50,
			MaxExternalScripts: 16,
		},
		Media: MediaConfig{
			PlayerCommand:        "mpv",
			EnableExternalPlayer: true,
		},
	}
}

// Load reads a JSON config file on top of Default(). If the file does not exist,
// it returns Default() with a nil error.
func Load(path string) (*Config, error) {
	cfg := Default()
	if path == "" {
		path = DefaultConfigPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Save writes cfg as indented JSON to path, creating parent directories if needed.
func (c *Config) Save(path string) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
