# Cobalt

Cobalt is a lightweight, ultra-fast, moddable, privacy-first hybrid web browser built in Go with:
- **Hybrid WebKit Engine (`--engine=webkit`, default)**: Native Wayland translucent frosted-glass **GTK4 + WebKitGTK 6.0** browser shell with full GStreamer inline H.264/VP9/AV1/Opus/AAC video & audio playback, routed through Cobalt's loopback-only **Firefox 133 uTLS + uBlock Origin + Active Data Poisoning + Clean Links MITM privacy proxy** (`internal/proxy`).
- **From-Scratch Cobalt Engine (`--engine=cobalt`)**: Native [Gio](https://gioui.org) desktop UI backed by Cobalt's from-scratch HTML5/CSS/SVG layout & GPU rendering engine, sandboxed `goja` per-page JavaScript + DOM bridge, and native `mpv` video playback.

## Quickstart

Enter the Nix development shell (provides Go, GCC, `pkg-config`, GTK4, WebKitGTK 6.0, GStreamer codecs, `mpv`, `yt-dlp`, and Wayland/X11/OpenGL/Vulkan/font native dependencies):

```bash
nix-shell
```

Run Cobalt directly via `nix-shell --run`:

```bash
# Launch Hybrid Cobalt (default: Wayland frosted-glass GTK4 + WebKitGTK 6.0 + local privacy proxy)
nix-shell --run "go run ./cmd/cobalt"

# Open a specific URL on startup (e.g. inline WebKitGTK + GStreamer YouTube playback)
nix-shell --run "go run ./cmd/cobalt --url https://www.youtube.com/"

# Launch with the from-scratch Go + Gio rendering engine
nix-shell --run "go run ./cmd/cobalt --engine=cobalt"

# Headless benchmark mode (DNS / TLS / TTFB / Parse / JS / Style / Layout / Paint breakdown)
nix-shell --run "go run ./cmd/cobalt --bench https://example.com"

# Run the full test suite with the race detector
nix-shell --run "go test -race ./..."
```

CLI flags:
- `--engine <webkit|cobalt>`: browser engine (`webkit` default for GTK4 + WebKitGTK 6.0 + local privacy proxy; `cobalt` for the from-scratch Go + Gio engine)
- `--url <url>`: initial URL to open (defaults to `cobalt://home`)
- `--bench <url>`: headless benchmark mode printing per-stage timings (including JS execution), poisoning telemetry, and active mods
- `--no-decoys`: disable background decoy traffic (for offline or deterministic benchmark runs)
- `--width <px>`: viewport width in CSS pixels for `--bench` (default `1280`)
- `--version`: print Cobalt version and exit

## Highlights & Engine Capabilities

- **Wayland Translucent Frosted-Glass Shell (`internal/webkit`)**:
  - True Wayland ARGB translucency (`rgba(16, 22, 32, 0.72)`) so compositor blur (e.g. Hyprland) shines through the collapsible `216px` sidebar and built-in `cobalt://` pages (`cobalt://home`, `cobalt://about`, `cobalt://mods`, `cobalt://poison`).
  - Domain-only omnibox (expands to full URL on focus/Ctrl+L, reverts to clean host on blur), Move-Not-Copy 3-column pinned tabs grid persisted to `~/.config/cobalt/pins.json`, crisp HiDPI native favicons, always-accessible bottom dock, and left-side frosted slide-over Mods & Data Poisoning drawers.
  - Full WebKitGTK 6.0 + GStreamer hardware-accelerated inline video/audio (`MediaSource`, WebAudio, WebGL), Firefox 133 `navigator` stealth injection at document-start, and live per-tab mod CSS injection.
- **Loopback-Only Firefox 133 Privacy & Mod Proxy (`internal/proxy`)**:
  - Ephemeral in-memory ECDSA P-256 CA + bounded LRU leaf cert cache (`127.0.0.1:0`, loopback-only with SSRF/private-network/bad-port guards).
  - Routes WebKitGTK traffic through Cobalt's `FirefoxTransport` (`uTLS` Firefox 133 TLS ClientHello + header ordering + `Sec-CH-UA*` stripping), `ublock-origin` network blocking, `clean-links` redirect unwrapping, and active Data Poisoning (sub-4µs tracker short-circuiting, tracking parameter mutation, tracker cookie poisoning, and background decoy traffic).
- **From-Scratch Visual & Layout Engine (`internal/svg`, `internal/css`, `internal/layout`, `internal/ui`)**:
  - Pure-Go bounded SVG rasterization (`inline <svg>`, `<img src="...svg">`, `background-image: url(...svg)`, and `data:image/svg+xml`).
  - CSS Grid (`repeat()`, `auto-fill`/`auto-fit`, `minmax()`, `fr`, spans, gaps), Flexbox, CSS Floats & `clear`, `-webkit-line-clamp`, tables, and forms.
  - GPU-accelerated bilinear-filtered angled multi-stop `linear-gradient()` textures, soft layered outer & inset `box-shadow`, `object-fit` / `background-size` / `background-repeat` / `background-position`, and `border-radius` clipping.
- **Sandboxed Webpage JavaScript + DOM Engine (`internal/js`)**:
  - Fresh isolated `goja` ECMAScript runtime per page load with strict per-script (`50 ms`) and total page (`150 ms`) execution budgets, call-stack and 250k DOM node caps, and zero host Go exposure.
  - Live DOM bridge with mod-gated `fetch()` and strict `http(s)`-only navigation/redirect guards (`cobalt://`, `file:`, `javascript:`, `data:` always blocked).
- **Privacy-First Search & Identity by Default**:
  - Default search engine: **Brave Search** (`https://search.brave.com/search?q=%s`).
  - **Firefox 133 Identity**: Presents `Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0`, authentic `uTLS` Firefox ClientHello fingerprints, `gzip, deflate, br, zstd` decompression, and first-party partitioned cookies.
  - **Active Data Poisoning (Locked Core Module)**: Rewrites tracking parameters (`utm_*`, `fbclid`, `gclid`, `msclkid`, etc.) with plausible noise, short-circuits known tracker/adtech beacons in microseconds, poisons tracker cookies, and runs bounded low-priority decoy traffic off the critical path.

## Architecture: Microkernel Frame + Deep-Access Mod API

Cobalt is structured as a lean **Microkernel Frame** (`internal/app/frame.go`) where **every core engine component and every user/built-in mod runs on the exact same deep-access Mod API** (`internal/mod/`):

- **Locked Core Modules (`core: true`, always ON)**:
  - `core-firefox-identity`: Firefox 133 Linux x86_64 TLS fingerprint (`uTLS`), HTTP/2 + HTTP/1.1 transport, and authentic header ordering (`engine.net`, `engine.transport`).
  - `core-render-engine`: From-scratch Arena DOM, HTML5 tokenizer/tree builder, CSS Grid/Flex/Float/SVG/Gradient/Shadow cascade, and single-pass layout engine (`engine.dom`, `engine.css`, `engine.layout`, `engine.displaylist`).
  - `core-js-runtime`: Sandboxed per-page ECMAScript + DOM bridge (`goja`) with strict execution budgets and mod-gated `fetch()` (`engine.js`, `engine.dom`).
  - `core-media-player`: Native external video playback (`mpv` + `yt-dlp`) and live YouTube InnerTube feed/watch enhancer (`engine.media`, `engine.net`).
  - `data-poisoning`: Unified core Data Poisoning engine (`internal/poison` + `mods/data-poisoning`) controlling tracking-parameter rewriting, tracker short-circuiting, cookie poisoning, spoofed beacons, and background decoy traffic (`engine.net`, `engine.transport`, `engine.background`).
- **Built-in Toggleable Mods (embedded via `mods/embed.go`)**:
  - `ublock-origin` *(enabled by default)*: uBlock Origin / EasyList-compatible network + cosmetic filter engine (`filters.txt`, `mod.css`, `mod.js`).
  - `clean-links` *(enabled by default)*: unwraps redirect relays/link shims and strips tracking query parameters from URLs and DOM links.
  - `youtube-native` *(disabled by default)*: optional ad-free semantic HTML5 YouTube renderer fallback for `--engine=cobalt`.
  - `cobalt-reader` *(disabled by default)*: distraction-free typography reader mode.
- **User Mods**: Drop custom JS (`goja`) / CSS / filter mods into `~/.config/cobalt/mods` or `./mods`. See [mods/README.md](mods/README.md) for the quickstart and deep-access API reference.

### Package Map

| Package | Responsibility |
| --- | --- |
| `cmd/cobalt` | CLI entrypoint (`--engine`, `--url`, `--bench`, `--no-decoys`, `--width`, `--version`) |
| `internal/app` | Microkernel `Frame` mounting all 5 core modules, hybrid `RunWebKitUI` + `RunUI` routing, unified pipeline orchestration (`LoadPage`), and media lifecycle |
| `internal/webkit` | Native Wayland translucent frosted-glass GTK4 + WebKitGTK 6.0 browser shell (CGo), `cobalt://` pages, Firefox 133 stealth script, and live mod CSS injection |
| `internal/proxy` | Loopback-only (`127.0.0.1:0`) HTTP + HTTPS `CONNECT` MITM privacy proxy wiring WebKitGTK through `FirefoxTransport`, `ublock-origin`, `clean-links`, and `data-poisoning` |
| `internal/config` | Default and persisted configuration (engine selection, Firefox identity, Brave Search default, data poisoning, network cache, modding, JS budgets, media player, UI) |
| `internal/types` | Shared contracts (`NetClient`, `Engine`, `ModManager`, `DisplayList`, `HitRegion`, `PageTimings`, `PoisonStats`) |
| `internal/net` | Firefox 133 `uTLS` HTTP/2 + HTTP/1.1 client, DNS/HTTP cache, partitioned cookie jar, streaming subresource pre-scanner |
| `internal/poison` | Active data poisoning engine (tracking param mutation, cookie/beacon poisoning, tracker short-circuiting, decoy traffic) |
| `internal/dom` | Arena-allocated DOM with interned tag atoms and CSS selector queries |
| `internal/html` | From-scratch HTML5 tokenizer and tree builder (zero external HTML parser dependencies) |
| `internal/svg` | Pure-Go bounded SVG rasterizer (`oksvg` + `rasterx`) and `data:` URI image decoder with XXE/SSRF protection |
| `internal/css` | Pure-Go CSS parser, hash-indexed selector matcher, specificity cascade, `@media` queries, Grid/Flex/Float/Gradient/Shadow properties, UA stylesheet |
| `internal/layout` | Single-pass block/inline/flexbox/grid/float/table/form/video/SVG layout engine and `DisplayList` / `HitRegion` painter |
| `internal/js` | Sandboxed per-page ECMAScript + DOM bridge (`goja`) with strict timeouts, DOM quotas, and mod-gated `fetch()` |
| `internal/media` | Secure native `mpv` launcher (`ValidateMediaURL`, argument-injection safe) and live YouTube InnerTube feed/search/watch enhancer |
| `internal/mod` | Deep-access Mod runtime (`goja` sandbox, native Go modules, uBlock/EasyList filter engine, `SyntheticResponse`, `OnDisplayList`, `OnUIPage`) |
| `internal/ui` | Native Gio desktop browser UI (`--engine=cobalt`: collapsible frosted sidebar, tabs, omnibox, GPU viewport, unified page pipeline, left-side Poison/Mods drawers) |

## Verified Benchmarks

Measured on Linux x86_64 (non-race `go test -bench=. -benchmem`):

| Layer | Benchmark | Result |
| --- | --- | --- |
| **HTML5 Parser** | `internal/html.BenchmarkParseHTML` (~50 KB real-world HTML5) | **482.7 µs/op** (`0.48 ms`, `103.8 MB/s`) |
| **CSS Parser** | `internal/css.BenchmarkParseCSS` (~170-rule sheet) | **100.7 µs/op** (`75.8 MB/s`) |
| **CSS Cascade** | `internal/css.BenchmarkCascadeCSS` (663 nodes × 170 rules) | **588.9 µs/op** (`0.59 ms`) |
| **Full Page Layout** | `internal/layout.BenchmarkFullPageLayout` (parse + cascade + layout + paint) | **389 µs/op** (`0.39 ms`) |
| **JS No-Script Fast Path** | `internal/js.BenchmarkExecuteNoScripts` | **227 ns/op** |
| **JS DOM Hydration** | `internal/js.BenchmarkExecuteSimpleDOMHydration` | **441 µs/op** (`0.44 ms`) |
| **uBlock Filter Engine** | `internal/mod.BenchmarkFilterEngineMatchRequest` (553 rules) | **187 ns/op (miss) / 194 ns/op (hit)**, 0 allocs |
| **Mod Fast-Path Skip** | `internal/mod.BenchmarkFastPathSkip` | **12.6 ns/op**, 0 allocs |
| **Tracker Short-Circuit** | `internal/net.BenchmarkTrackerShortCircuit` | **4.15 µs/op** (`0.004 ms`) |
| **HTTP Cache Hit** | `internal/net.BenchmarkHTTPCacheHit` | **5.18 µs/op** |
| **Subresource Pre-Scan** | `internal/net.BenchmarkPreScanSubresources` (70 subresources) | **251.5 µs/op** |
