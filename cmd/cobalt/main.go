package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cinderflaer/cobalt/internal/app"
	"github.com/cinderflaer/cobalt/internal/config"
)

func main() {
	engineFlag := flag.String("engine", "", "Browser engine: webkit (default, GTK4 + WebKitGTK 6.0) or cobalt (from-scratch Go engine)")
	urlFlag := flag.String("url", "", "Initial URL to open (defaults to cobalt://home)")
	benchURL := flag.String("bench", "", "Headless benchmark mode: load URL and print per-stage timing breakdown")
	noDecoys := flag.Bool("no-decoys", false, "Disable background decoy traffic (useful for offline or benchmark runs)")
	widthFlag := flag.Float64("width", 1280, "Viewport width in CSS pixels for --bench mode")
	showVersion := flag.Bool("version", false, "Print Cobalt version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("Cobalt %s\n", app.Version)
		return
	}

	cfg, err := config.Load("")
	if err != nil {
		log.Fatalf("cobalt: failed to load config: %v", err)
	}

	if eng := strings.ToLower(strings.TrimSpace(*engineFlag)); eng != "" {
		switch eng {
		case config.EngineWebKit, config.EngineCobalt:
			cfg.UI.Engine = eng
		default:
			log.Fatalf("cobalt: unsupported --engine %q (expected %q or %q)", eng, config.EngineWebKit, config.EngineCobalt)
		}
	}

	var frameOpts []app.Option
	if *noDecoys || *benchURL != "" {
		frameOpts = append(frameOpts, app.WithDisableBackgroundDecoys())
	}

	frame, err := app.NewFrame(cfg, frameOpts...)
	if err != nil {
		log.Fatalf("cobalt: failed to initialize frame: %v", err)
	}
	defer func() { _ = frame.Close() }()

	if strings.TrimSpace(*benchURL) != "" {
		if err := runBench(frame, strings.TrimSpace(*benchURL), float32(*widthFlag)); err != nil {
			fmt.Fprintf(os.Stderr, "cobalt bench error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	initialURL := strings.TrimSpace(*urlFlag)
	if initialURL == "" && flag.NArg() > 0 {
		initialURL = strings.TrimSpace(flag.Arg(0))
	}

	if err := frame.RunUI(initialURL); err != nil {
		log.Fatalf("cobalt: ui exited with error: %v", err)
	}
}

func runBench(frame *app.Frame, rawURL string, viewportWidth float32) error {
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	page, err := frame.LoadPage(ctx, rawURL, viewportWidth)
	if err != nil {
		return err
	}

	id := frame.NetClient.Identity()
	tm := page.Timings
	ps := frame.NetClient.PoisonStats()

	fmt.Printf("Cobalt %s — Headless Benchmark\n", app.Version)
	fmt.Printf("  URL:          %s\n", page.URL)
	fmt.Printf("  Title:        %s\n", page.Title)
	fmt.Printf("  Identity:     %s (%s)\n", id.UserAgent, id.TLSProfile)
	fmt.Printf("  DOM/Layout:   nodes=%d stylesheets=%d draw_cmds=%d hit_regions=%d size=%.0fx%.0f\n",
		page.NodeCount, page.StylesheetCount, len(page.DisplayList.Commands), len(page.DisplayList.HitRegions),
		page.DisplayList.ContentWidth, page.DisplayList.ContentHeight)
	fmt.Printf("  Timings:\n")
	fmt.Printf("    DNS:        %.2f ms\n", tm.DNSMs)
	fmt.Printf("    TLS:        %.2f ms\n", tm.TLSMs)
	fmt.Printf("    TTFB:       %.2f ms\n", tm.TTFBMs)
	fmt.Printf("    Parse:      %d us (%.3f ms)\n", tm.ParseUs, float64(tm.ParseUs)/1000.0)
	fmt.Printf("    JS:         %d us (%.3f ms, %d scripts)\n", tm.ScriptUs, float64(tm.ScriptUs)/1000.0, tm.ScriptsExecuted)
	fmt.Printf("    Style:      %d us (%.3f ms)\n", tm.StyleUs, float64(tm.StyleUs)/1000.0)
	fmt.Printf("    Layout:     %d us (%.3f ms)\n", tm.LayoutUs, float64(tm.LayoutUs)/1000.0)
	fmt.Printf("    Paint:      %d us (%.3f ms)\n", tm.PaintUs, float64(tm.PaintUs)/1000.0)
	fmt.Printf("    Total:      %.2f ms (subresources=%d cache_hits=%d trackers_short_circuited=%d)\n",
		tm.TotalMs, tm.SubresourcesFetched, tm.CacheHits, tm.TrackersShortCircuited)
	fmt.Printf("  Poisoning:    enabled=%v total_events=%d params=%d cookies=%d beacons=%d short_circuited=%d decoys=%d\n",
		ps.Enabled, ps.TotalEvents, ps.TrackerParamsPoisoned, ps.CookiesPoisoned,
		ps.BeaconsSpoofed, ps.TrackersShortCircuited, ps.DecoysSent)

	mods := frame.ModManager.ListMods()
	var active []string
	for _, m := range mods {
		if m.Enabled {
			tag := m.ID
			if frame.ModManager.IsCore(m.ID) {
				tag += " [CORE]"
			}
			active = append(active, tag)
		}
	}
	fmt.Printf("  Active Mods:  %s\n", strings.Join(active, ", "))
	return nil
}
