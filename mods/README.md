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

`id`, `name`, `version`, `author`, `description`, `enabled_by_default` (bool), `permissions`, `matches` (URL globs, `*` and `?`), `script` (optional), `style` (optional).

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
| `ad-bloat-stripper` | on | Blocks ad/tracker requests; hides ads, cookie banners, promo overlays |
| `poison-boost` | on | Swaps tracking params (`utm_*`, `fbclid`, `gclid`…) for decoys; adds noise headers |
| `cobalt-reader` | off | Reader-mode typography; removes `<aside>` and clutter |
