# Cobalt

Cobalt is a lightweight, ultra-fast, moddable, privacy-first web browser and rendering engine built from scratch in Go with a native [Gio](https://gioui.org) desktop UI, modern CSS/SVG layout & GPU rendering, a sandboxed per-page JavaScript + DOM engine, native `mpv` video playback + live YouTube InnerTube feeds, Firefox 133 network/TLS identity, and active data poisoning enabled by default.

## Quickstart

Enter the Nix development shell (provides Go, GCC, `pkg-config`, `mpv`, `yt-dlp`, and all Wayland/X11/OpenGL/Vulkan/font native dependencies):

```bash
nix-shell
```

Run Cobalt directly via `nix-shell --run`:

```bash
# Launch the native Gio desktop browser
nix-shell --run "go run ./cmd/cobalt"

# Open a specific URL on startup
nix-shell --run "go run ./cmd/cobalt --url https://www.youtube.com/"

# Headless benchmark mode (DNS / TLS / TTFB / Parse / JS / Style / Layout / Paint breakdown)
nix-shell --run "go run ./cmd/cobalt --bench https://example.com"

# Run the full test suite with the race detector
nix-shell --run "go test -race ./..."
```

CLI flags:
- `--url <url>`: initial URL to open (defaults to `cobalt://home`)
- `--bench <url>`: headless benchmark mode printing per-stage timings (including JS execution), poisoning telemetry, and active mods
- `--no-decoys`: disable background decoy traffic (for offline or deterministic benchmark runs)
- `--width <px>`: viewport width in CSS pixels for `--bench` (default `1280`)
- `--version`: print Cobalt version and exit

## Highlights & Engine Capabilities

- **Modern Visual & Layout Engine (`internal/svg`, `internal/css`, `internal/layout`, `internal/ui`)**:
  - Pure-Go bounded SVG rasterization (`inline <svg>`, `<img src="...svg">`, `background-image: url(...svg)`, and `data:image/svg+xml`).
  - CSS Grid (`repeat()`, `auto-fill`/`auto-fit`, `minmax()`, `fr`, spans, gaps), Flexbox, CSS Floats & `clear`, tables, and forms.
  - GPU-accelerated bilinear-filtered angled multi-stop `linear-gradient()` textures (cached for 60fps scrolling), soft layered outer & inset `box-shadow`, `object-fit` / `background-size` / `background-repeat` / `background-position`, and `border-radius` clipping.
- **Sandboxed Webpage JavaScript + DOM Engine (`internal/js`)**:
  - Fresh isolated `goja` ECMAScript runtime per page load with strict per-script (`50 ms`) and total page (`150 ms`) execution budgets, call-stack and 250k DOM node caps, and zero host Go exposure.
  - Live DOM bridge (`querySelector*`, `getElementById`, `innerHTML`, `textContent`, `classList`, `dataset`, `style`, `addEventListener`, `DOMContentLoaded`/`load`, timers, `URL`/`URLSearchParams`, `localStorage`/`sessionStorage`, Firefox 133 `navigator`).
  - Mod-gated `fetch()` (passes through `ublock-origin`, `clean-links`, and `data-poisoning`) and strict `http(s)`-only navigation/redirect guards (`cobalt://`, `file:`, `javascript:`, `data:` always blocked).
- **Native `mpv` Video Playback & Live YouTube Feed (`internal/media`)**:
  - Live YouTube Home feed, Search, and Watch pages powered by YouTube's InnerTube API + embedded JSON extraction, rendered in a crisp multi-column CSS Grid with real thumbnails and zero ad clutter.
  - `<video>` and `data-cobalt-play` controls produce interactive `HitVideo` regions with hover preview (`▶ Play in mpv: <url>`) and safe one-click native `mpv` (+ `yt-dlp`) playback.
- **Privacy-First Search & Identity by Default**:
  - Default search engine: **Brave Search** (`https://search.brave.com/search?q=%s`) — clean server-rendered results with zero CAPTCHAs and zero click-relays.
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
  - `youtube-native` *(enabled by default)*: ad-free semantic HTML5 YouTube renderer fallback from embedded `ytInitialData`.
  - `cobalt-reader` *(disabled by default)*: distraction-free typography reader mode.
- **User Mods**: Drop custom JS (`goja`) / CSS / filter mods into `~/.config/cobalt/mods` or `./mods`. See [mods/README.md](mods/README.md) for the quickstart and deep-access API reference.

### Package Map

| Package | Responsibility |
| --- | --- |
| `cmd/cobalt` | CLI entrypoint (`--url`, `--bench`, `--no-decoys`, `--version`) |
| `internal/app` | Microkernel `Frame` mounting all 5 core modules, unified pipeline orchestration (`LoadPage`), media lifecycle, and UI bootstrap |
| `internal/config` | Default and persisted configuration (Firefox identity, Brave Search default, data poisoning, network cache, modding, JS budgets, media player, UI) |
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
| `internal/ui` | Native Gio desktop browser UI (collapsible frosted sidebar, tabs, omnibox, GPU viewport with gradients/shadows/SVG/video playback, unified page pipeline, live Poison/Mods/About drawers) |

## Verified Benchmarks

Measured on Linux x86_64 (non-race `go test -bench=. -benchmem`):

| Layer | Benchmark | Result |
| --- | --- | --- |
| **HTML5 Parser** | `internal/html.BenchmarkParseHTML` (~50 KB real-world HTML5) | **482.7 µs/op** (`0.48 ms`, `103.8 MB/s`) |
| **CSS Parser** | `internal/css.BenchmarkParseCSS` (~170-rule sheet) | **100.7 µs/op** (`75.8 MB/s`) |
| **CSS Cascade** | `internal/css.BenchmarkCascadeCSS` (663 nodes × 170 rules) | **588.9 µs/op** (`0.59 ms`) |
| **Full Page Layout** | `internal/layout.BenchmarkFullPageLayout` (parse + cascade + layout + paint) | **385 µs/op** (`0.39 ms`) |
| **JS No-Script Fast Path** | `internal/js.BenchmarkExecuteNoScripts` | **227 ns/op** |
| **JS DOM Hydration** | `internal/js.BenchmarkExecuteSimpleDOMHydration` | **441 µs/op** (`0.44 ms`) |
| **uBlock Filter Engine** | `internal/mod.BenchmarkFilterEngineMatchRequest` (553 rules) | **187 ns/op (miss) / 194 ns/op (hit)**, 0 allocs |
| **Mod Fast-Path Skip** | `internal/mod.BenchmarkFastPathSkip` | **12.6 ns/op**, 0 allocs |
| **Tracker Short-Circuit** | `internal/net.BenchmarkTrackerShortCircuit` | **4.15 µs/op** (`0.004 ms`) |
| **HTTP Cache Hit** | `internal/net.BenchmarkHTTPCacheHit` | **5.18 µs/op** |
| **Subresource Pre-Scan** | `internal/net.BenchmarkPreScanSubresources` (70 subresources) | **251.5 µs/op** |
