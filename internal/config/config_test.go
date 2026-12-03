package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := Default()

	if !strings.Contains(cfg.Firefox.UserAgent, "Firefox/133.0") {
		t.Fatalf("expected Firefox 133 user agent, got %q", cfg.Firefox.UserAgent)
	}
	if !strings.Contains(cfg.Firefox.UserAgent, "Linux x86_64") {
		t.Fatalf("expected Linux x86_64 user agent, got %q", cfg.Firefox.UserAgent)
	}
	if cfg.Firefox.Platform != DefaultFirefoxPlatform {
		t.Fatalf("expected platform %q, got %q", DefaultFirefoxPlatform, cfg.Firefox.Platform)
	}

	id := cfg.Firefox.ToIdentity()
	if id.UserAgent != cfg.Firefox.UserAgent || id.DoNotTrack != "1" || id.SecGPC != "1" {
		t.Fatalf("unexpected FirefoxIdentity conversion: %+v", id)
	}

	if !cfg.Poisoning.Enabled {
		t.Fatalf("expected data poisoning to be enabled by default")
	}
	if !cfg.Poisoning.TrackerParamPoisoning || !cfg.Poisoning.CookiePoisoning || !cfg.Poisoning.BeaconSpoofing {
		t.Fatalf("expected core poisoning features enabled by default: %+v", cfg.Poisoning)
	}
	if len(cfg.Poisoning.DecoyURLPools) == 0 {
		t.Fatalf("expected non-empty default decoy URL pool")
	}
	if cfg.Poisoning.DecoyInterval <= 0 || cfg.Poisoning.MaxDecoyConcurrency <= 0 {
		t.Fatalf("expected positive decoy interval and concurrency: %+v", cfg.Poisoning)
	}

	if !cfg.Mods.Enabled {
		t.Fatalf("expected mods enabled by default")
	}
	if len(cfg.Mods.Dirs) < 2 || cfg.Mods.Dirs[len(cfg.Mods.Dirs)-1] != "./mods" {
		t.Fatalf("expected user config mod dir + ./mods, got %v", cfg.Mods.Dirs)
	}

	if cfg.UI.Engine != DefaultEngine {
		t.Fatalf("expected Engine %q, got %q", DefaultEngine, cfg.UI.Engine)
	}
	if cfg.UI.Engine != "webkit" {
		t.Fatalf("expected default Engine to be %q, got %q", "webkit", cfg.UI.Engine)
	}
	if cfg.UI.HomeURL != DefaultHomeURL {
		t.Fatalf("expected HomeURL %q, got %q", DefaultHomeURL, cfg.UI.HomeURL)
	}
	if cfg.UI.Theme != "dark" {
		t.Fatalf("expected dark theme by default, got %q", cfg.UI.Theme)
	}
	if cfg.UI.SearchURL != DefaultSearchURL || !strings.Contains(cfg.UI.SearchURL, "search.brave.com") || !strings.Contains(cfg.UI.SearchURL, "%s") {
		t.Fatalf("expected Brave Search DefaultSearchURL with %%s, got %q", cfg.UI.SearchURL)
	}

	if !cfg.JS.Enabled || cfg.JS.PageBudgetMs != 150 || cfg.JS.ScriptTimeoutMs != 50 || cfg.JS.MaxExternalScripts != 16 {
		t.Fatalf("unexpected JSConfig defaults: %+v", cfg.JS)
	}
	if cfg.Media.PlayerCommand != "mpv" || !cfg.Media.EnableExternalPlayer {
		t.Fatalf("unexpected MediaConfig defaults: %+v", cfg.Media)
	}
}

func TestSaveAndLoadConfig(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "cobalt", "config.json")

	// Missing file falls back cleanly to Default().
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load on missing file failed: %v", err)
	}
	if !loaded.Poisoning.Enabled {
		t.Fatalf("expected fallback default config to have poisoning enabled")
	}

	// Mutate, save, and reload.
	loaded.UI.Engine = EngineCobalt
	loaded.UI.Theme = "light"
	loaded.Poisoning.MaxDecoyConcurrency = 4
	loaded.JS.PageBudgetMs = 250
	loaded.Media.PlayerCommand = "vlc"
	if err := loaded.Save(path); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load after Save failed: %v", err)
	}
	if reloaded.UI.Engine != EngineCobalt {
		t.Fatalf("expected reloaded engine %q, got %q", EngineCobalt, reloaded.UI.Engine)
	}
	if reloaded.UI.Theme != "light" {
		t.Fatalf("expected reloaded theme 'light', got %q", reloaded.UI.Theme)
	}
	if reloaded.Poisoning.MaxDecoyConcurrency != 4 {
		t.Fatalf("expected MaxDecoyConcurrency 4, got %d", reloaded.Poisoning.MaxDecoyConcurrency)
	}
	if reloaded.JS.PageBudgetMs != 250 {
		t.Fatalf("expected JS.PageBudgetMs 250, got %d", reloaded.JS.PageBudgetMs)
	}
	if reloaded.Media.PlayerCommand != "vlc" {
		t.Fatalf("expected Media.PlayerCommand 'vlc', got %q", reloaded.Media.PlayerCommand)
	}
}
