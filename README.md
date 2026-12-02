# Cobalt

Cobalt is a lightweight, moddable, privacy-first web browser and rendering engine built from scratch in Go, featuring a Firefox network/TLS identity and active data poisoning enabled by default.

## Core Pillars

- **Firefox Identity by Default**: Emulates Firefox 133 (Linux x86_64) TLS fingerprints (`utls`), header ordering, and encoding support (`gzip`, `deflate`, `br`, `zstd`).
- **Active Data Poisoning (On by Default)**: Continuously dilutes tracking profiles via decoy traffic, tracker parameter poisoning, cookie poisoning, and beacon spoofing — visible in real time in the browser HUD.
- **Built-in Modding**: Pure-Go JavaScript (`goja`) and CSS modding runtime with request, response, DOM, and stylesheet hooks loaded from `~/.config/cobalt/mods` and `./mods`.
- **From-Scratch Go Engine & Native UI**: Custom HTML/CSS layout engine producing display lists rendered natively with [Gio](https://gioui.org) on Wayland and X11.

## Development Setup

Enter the Nix development shell (provides Go, GCC, `pkg-config`, and all Wayland/X11/OpenGL/Vulkan/font native dependencies):

```bash
nix-shell
```

Or run commands directly via `nix-shell --run`:

```bash
nix-shell --run "make build"
nix-shell --run "make test"
nix-shell --run "make run"
```

## Architecture

| Package | Responsibility |
| --- | --- |
| `cmd/cobalt` | Application entrypoint and wiring |
| `internal/config` | Default and persisted configuration (Firefox identity, data poisoning, modding, UI) |
| `internal/types` | Shared interfaces and data contracts across networking, engine, mods, and UI |
| `internal/net` | Firefox-fingerprinted HTTP/TLS client and active data poisoning engine |
| `internal/engine` | HTML/CSS parser, cascade, layout engine, and display list generator |
| `internal/mods` | Pure-Go JS/CSS mod loader, sandbox, and hook pipeline |
| `internal/ui` | Gio native browser UI, display list renderer, and live privacy/poison HUD |
