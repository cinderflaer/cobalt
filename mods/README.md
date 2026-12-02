# Cobalt Mods

A mod is a folder with a `manifest.json` plus optional `mod.js` / `mod.css`.

**Install locations:** `~/.config/cobalt/mods/<id>/` and `./mods/<id>/`. Built-ins are embedded in the binary.

## A mod in 10 lines

`manifest.json`:
```json
{"id":"hello","name":"Hello","version":"1.0.0","author":"me","description":"Demo",
 "enabled_by_default":true,"permissions":["css","dom"],"matches":["*://*/*"],
 "script":"mod.js","style":"mod.css"}
```
`mod.js`:
```js
cobalt.registerHook("onDOM", function (doc) { doc.title = "★ " + doc.title; });
```
`mod.css`: `img { filter: grayscale(1); }`

## Manifest fields

`id`, `name`, `version`, `author`, `description`, `enabled_by_default` (bool), `permissions`, `matches` (URL globs, `*` and `?`), `script` (optional), `style` (optional), `filters` (optional list of filter-list files, e.g. `["filters.txt"]`).

Permissions: `network` (request/response hooks), `css`, `dom`, `poison`, `ui`.

## `cobalt` API

Scripts run in a goja VM with a 50ms timeout — keep them fast.

- `cobalt.log(...args)`
- `cobalt.urlMatch(pattern, url)` → bool
- `cobalt.storage.get(key)` → string or `null`; `.set(key, val)`; `.delete(key)`
- `cobalt.registerHook("onRequest"|"onResponse"|"onDOM", fn)`
- `cobalt.injectCSS(css)`

## Hooks

- `onRequest(req)`: `url`, `method`, `headers`, `cancel`, `metadata`, `block()`, `redirect(url)`, `getHeader(k)`, `setHeader(k,v)`, `deleteHeader(k)`, `addPoisonAction(detail)`
- `onResponse(res)`: `url`, `statusCode`, `headers`, `html`, `css`, `cancel`, `metadata`, `getHeader`, `setHeader`, `deleteHeader`, `injectCSS(css)`
- `onDOM(doc)`: `url`, `html`, `css`, `title` (get/set), `metadata`, `injectCSS(css)`, `replaceHTML(old, new)`

## Built-in mods

| Mod | Default | What it does |
|---|---|---|
| `clean-links` | on | **Clean Links & Anti-Relay**: unwraps redirect relays & link shims (Google, Facebook, YouTube, Outlook SafeLinks, Bing, Proofpoint, download relays, up to 5 chained hops) and strips tracking parameters from requests and `<a href>` DOM links |
| `ublock-origin` | on | uBlock Origin / EasyList compatible filtering (`filters.txt`) |
| `data-poisoning` | on | Swaps tracking params for decoys, spoofs beacons, poisons tracker cookies; counters in storage |
| `cobalt-reader` | off | Reader-mode typography; removes `<aside>` and clutter |
| `youtube-native` | on | **YouTube Native Renderer**: extracts embedded `ytInitialData` / `ytInitialPlayerResponse` JSON on YouTube home, search, and watch pages and renders fast, ad-free semantic HTML5 in a dark CSS Grid layout, with a native `mpv` Play button on watch pages |

## Filter lists (uBlock Origin / EasyList)

Add `"filters": ["filters.txt"]` to `manifest.json`. Network rules (`||host^`, `@@` exceptions, `$third-party`, `$script`, `$image`, `$domain=`) and cosmetic rules (`##`, `#@#`) are supported.
Drop any standard uBlock Origin / EasyList `.txt` list into `mods/ublock-origin/` or `~/.config/cobalt/mods/ublock-origin/` and list it in `filters`.

## Frame + Core Modules Architecture

Cobalt is a lean **Frame**. Every engine subsystem (Firefox Identity, HTML/CSS/Layout Engine, Data Poisoning) and every optional or user mod (`ublock-origin`, `cobalt-reader`, anything in `~/.config/cobalt/mods`) plugs into the exact same deep-access Mod API. Mods are not sandboxed extensions: they have deep access to the engine itself.

- **Core modules** set `"core": true` in `manifest.json` (or use `mod.RegisterCoreModule` for native mods). They are locked ON and cannot be disabled, but stay extensible through their `mod.js`. `data-poisoning` is a core module.
- Deep permissions: `engine.net`, `engine.transport`, `engine.dom`, `engine.css`, `engine.layout`, `engine.displaylist`, `engine.ui`, `engine.background` (short names like `network`, `css`, `dom`, `poison`, `ui` still work).
- `onRequest(req)` also supports `req.respond(statusCode, contentType, body)` to return a full synthetic response.
- Native Go mods (`mod.NativeMod`) additionally support `OnToggle`, `OnDisplayList`, and `OnUIPage` (custom `cobalt://` pages).
