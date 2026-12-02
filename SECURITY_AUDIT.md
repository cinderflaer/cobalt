# Cobalt Security Audit & Hardening Report

This document records the defensive security audit performed across Cobalt's core runtime (`internal/mod`, `mods`, `internal/net`, `internal/poison`, `internal/html`, `internal/dom`, `internal/css`, `internal/layout`, `internal/ui`, `internal/app`, `internal/config`, `cmd/cobalt`).

Every finding below reflects a genuine vulnerability verified directly in the codebase, fixed at its root cause, and locked down with automated Go defensive regression tests (`TestSecurity_*`) verified under `go test -race -count=1 ./...` and `go vet ./...`.

---

## Executive Summary

| ID | Severity | Component | Summary | Status |
| :--- | :---: | :--- | :--- | :---: |
| **COBALT-SEC-001** | **High** | `internal/ui`, `internal/layout`, `internal/app` | Untrusted webpage navigation & subresource bypass to privileged `cobalt://` / `file://` / `javascript:` schemes | Fixed |
| **COBALT-SEC-002** | **High** | `internal/mod` | Untrusted disk mod core-privilege escalation (`"core": true`) & shadowing of locked core modules (`data-poisoning`) | Fixed |
| **COBALT-SEC-003** | **High** | `internal/ui` | Unchecked image dimensions before decode allowing 65535×65535 pixel-bomb OOM & unbounded cache memory | Fixed |
| **COBALT-SEC-004** | **High** | `internal/net` | Cross-origin credential header (`Authorization`/`Cookie`/`Proxy-Authorization`) leakage across HTTP redirects | Fixed |
| **COBALT-SEC-005** | **High** | `internal/css` | Exponential CSS custom property (`var()`) "billion laughs" CPU/memory amplification | Fixed |
| **COBALT-SEC-006** | **High** | `internal/html`, `internal/layout` | Unbounded DOM nesting depth, node count, and quadratic attribute parsing DoS | Fixed |
| **COBALT-SEC-007** | **Medium** | `internal/mod` | Mod directory symlink escape (`os.DirFS`) & unbounded mod file reads | Fixed |
| **COBALT-SEC-008** | **Medium** | `internal/mod` | `goja` sandbox runtime `cobalt.registerHook` permission bypass & `replaceHTML`/storage/recursion resource exhaustion | Fixed |
| **COBALT-SEC-009** | **Medium** | `internal/mod` | uBlock filter engine ReDoS (`*` backtracking), unbounded rule lists, and cosmetic selector CSS breakout | Fixed |
| **COBALT-SEC-010** | **Medium** | `internal/net` | Cross-site HTTP cache sharing/poisoning & caching of authenticated / `Set-Cookie` / `Vary: Cookie` responses | Fixed |
| **COBALT-SEC-011** | **Medium** | `internal/css` | Unbounded `@media`/`@supports` & `calc()` recursion (stack overflow) and non-finite (`NaN`/`Inf`) CSS lengths | Fixed |
| **COBALT-SEC-012** | **Medium** | `internal/html`, `internal/layout` | `<base href>` hijacking to privileged/dangerous schemes (`cobalt://`, `file://`, `javascript:`) | Fixed |
| **COBALT-SEC-013** | **Medium** | `internal/net` | Unbounded `PartitionedJar` cookie memory growth (per-site, global, and cookie byte size) | Fixed |
| **COBALT-SEC-014** | **Medium** | `internal/layout` | Table column explosion (`colspan` × cells) & `NaN`/`Inf` viewport width handling | Fixed |
| **COBALT-SEC-015** | **Low** | `internal/net` | Unbounded `Content-Encoding` decompression chain depth & missing scheme validation in `sendRaw` | Fixed |
| **COBALT-SEC-016** | **Low** | `internal/net` | Unbounded HTML subresource prescan fan-out (`PreScanSubresources`) | Fixed |

---

## Detailed Findings & Remediations

### COBALT-SEC-001 — Untrusted Webpage Navigation & Subresource Bypass to Privileged `cobalt://` / `file://` / `javascript:` Schemes
- **Severity**: High
- **Component & Location**: `internal/ui/viewport.go` (`Layout`, hit-test `HitLink`), `internal/ui/app.go` (`submitForm`, `LayoutFrame` `viewportCB.OnNavigate`, `startAsyncLoad` `cssFetcher`), `internal/ui/images.go` (`GetOrFetch`), `internal/layout/engine.go` (`collectSheets`, `imageURLs`), `internal/app/frame.go` (`LoadPage` `cssFetcher`)
- **Root Cause & Real-World Impact**:
  Viewport link clicks (`types.HitLink`) and form submissions (`submitForm`) passed resolved webpage URLs directly to `BrowserApp.Navigate` / `NavigateTab` without checking the navigation initiator's origin or privilege boundary. Similarly, external `<link rel="stylesheet">` and `<img src>` subresources did not filter out internal or local schemes before dispatching to fetchers/mods. A malicious website could embed `<a href="cobalt://poison">`, `<form action="cobalt://mods">`, `<img src="cobalt://...">`, or `file://` / `javascript:` targets to navigate users into privileged internal UI chrome or probe internal routes.
- **Remediation Applied**:
  - Added `IsWebURL`, `IsInternalURL`, and `AllowPageInitiatedNavigation(fromURL, target)` in `internal/ui/state.go`: untrusted web pages may only navigate to `http(s)://` URLs, while trusted user omnibox/sidebar chrome (`BrowserApp.Navigate`) and internal-to-internal links retain full access to `cobalt://`.
  - Enforced `AllowPageInitiatedNavigation` in `internal/ui/viewport.go` (link clicks) and `internal/ui/app.go` (`navigateFromPage` and `submitForm`).
  - Enforced `http(s)`-only subresource scheme validation in `internal/ui/images.go` (`GetOrFetch`), `internal/ui/app.go` (`cssFetcher`), `internal/app/frame.go` (`cssFetcher`), and `internal/layout/engine.go` (`collectSheets`, `imageURLs`, plus a 64-stylesheet cap per document).
- **Regression Tests**:
  - `TestSecurity_PageInitiatedNavigationBlocksPrivilegedSchemes` (`internal/ui/security_test.go`)
  - `TestSecurity_ImageCacheRejectsNonWebSchemes` (`internal/ui/security_test.go`)
  - `TestSecurity_SubresourceAndBaseHrefSchemeIsolation` (`internal/layout/security_test.go`)

### COBALT-SEC-002 — Untrusted Disk Mod Core-Privilege Escalation & Core Module Shadowing
- **Severity**: High
- **Component & Location**: `internal/mod/manager.go` (`scanFS`), `internal/mod/manifest.go` (`hasPerm`, `Manifest.Core`)
- **Root Cause & Real-World Impact**:
  `Manager.scanFS` trusted `"core": true` and `"permissions": ["core"]` from untrusted on-disk `manifest.json` files (including `./mods`). Any disk mod could declare itself a locked-on core module—granting itself all engine capabilities and making it impossible for the user to disable (`ErrCoreModLocked`). Furthermore, disk directories were scanned after `builtinFS` and overwrote `found[mf.ID]`, allowing an untrusted disk mod with `"id": "data-poisoning"` to silently replace the built-in locked `data-poisoning` module.
- **Remediation Applied**:
  - Restricted `Core` status and `PermCore` exclusively to embedded `builtin:` and compiled native core modules.
  - Added `stripCorePerm` in `internal/mod/manifest.go` (substituting an inert `"none"` marker when stripping empties a non-empty permission list, preventing accidental fallback to empty-list allow-all).
  - Refused any untrusted disk mod whose `ID` collides with an already loaded core module (`prev.core`).
- **Regression Tests**:
  - `TestSecurity_DiskModCannotClaimCore` (`internal/mod/security_test.go`)
  - `TestSecurity_DiskModCannotShadowCore` (`internal/mod/security_test.go`)

### COBALT-SEC-003 — Image Pixel Bomb OOM & Unbounded Image Cache Memory
- **Severity**: High
- **Component & Location**: `internal/ui/images.go` (`DecodeBytes`, `GetOrFetch`, `store`, `Clear`)
- **Root Cause & Real-World Impact**:
  `ImageCache.DecodeBytes` and `GetOrFetch` called `image.Decode` directly without inspecting image headers first. A tiny (~100-byte) crafted PNG/GIF/JPEG/WebP declaring `65535×65535` pixels triggered an immediate ~17 GiB RGBA allocation (OOM crash). Additionally, `ImageCache` bounded only item count (128) rather than total decoded bytes, left `failed` unbounded, did not cap concurrent in-flight decode goroutines, and did not reset byte accounting on `Clear`.
- **Remediation Applied**:
  - Added `decodeBounded` using `image.DecodeConfig` prior to `image.Decode`, enforcing `maxImageInputBytes` (20 MiB), `maxImageDimension` (16,384 px), and `maxImagePixels` (16 Mpx / ~64 MiB RGBA).
  - Enforced total decoded memory cap (`maxCacheBytes` = 256 MiB), bounded `failed` map (`maxFailedEntries` = 4,096), bounded concurrent fetches (`maxInflightImages` = 16), and reset `bytesUsed` in `Clear()`.
- **Regression Tests**:
  - `TestSecurity_ImageCacheRejectsPixelBomb` (`internal/ui/security_test.go`)

### COBALT-SEC-004 — Cross-Origin Credential Header Leakage Across HTTP Redirects
- **Severity**: High
- **Component & Location**: `internal/net/client.go` (`Client.Fetch` redirect loop)
- **Root Cause & Real-World Impact**:
  On every redirect hop in `Client.Fetch`, caller-supplied `req.Headers` (including `Authorization`, `Proxy-Authorization`, `Cookie`, `Cookie2`, and `Www-Authenticate`) were copied verbatim onto the outbound `http.Request`, even when a `301`/`302`/`303`/`307`/`308` response redirected to a different scheme, host, or port. An open redirect or cross-origin redirect leaked credentials to third-party origins or across HTTPS-to-HTTP downgrades.
- **Remediation Applied**:
  - Tracked normalized initial origin (`originOf`, accounting for default `80`/`443` ports) across hops; once a redirect crosses origins, `stripCredentialHeaders` removes `Authorization`, `Proxy-Authorization`, `Cookie`, `Cookie2`, and `Www-Authenticate` on that hop and all subsequent hops.
- **Regression Tests**:
  - `TestSecurity_RedirectStripsCredentialsCrossOrigin` (`internal/net/security_test.go`)
  - `TestSecurity_RedirectToNonHTTPSchemeRejected` (`internal/net/security_test.go`)

### COBALT-SEC-005 — Exponential CSS Custom Property (`var()`) Amplification ("Billion Laughs")
- **Severity**: High
- **Component & Location**: `internal/css/parser.go` (`ResolveVars`, `resolveVars`)
- **Root Cause & Real-World Impact**:
  `resolveVars` bounded recursion depth at `maxVarDepth = 16`, but did not bound cumulative expanded bytes. A 16-level chain where each variable references the next 4 times (`--v0: var(--v1) var(--v1) var(--v1) var(--v1); ...`) expands exponentially ($4^{15} \approx 10^9$ substitutions), causing CPU hang and memory exhaustion from a sub-kilobyte stylesheet.
- **Remediation Applied**:
  - Added a shared expansion budget (`maxVarExpansion = 64 KiB`) threaded through all recursive `resolveVars` calls and fallbacks, aborting cleanly when exhausted.
- **Regression Tests**:
  - `TestSecurity_VarBillionLaughsBounded` (`internal/css/security_test.go`)

### COBALT-SEC-006 — Unbounded HTML DOM Nesting Depth, Arena Node Count & Quadratic Attribute Parsing DoS
- **Severity**: High
- **Component & Location**: `internal/html/html.go` (`ParseString`, `push`, `startTag`, `open`, `appendText`, `comment`)
- **Root Cause & Real-World Impact**:
  `parser.push` imposed no nesting depth limit, allowing 50,000+ nested `<div>` tags to trigger quadratic open-stack scans during parsing and deep recursive stack exhaustion in downstream DOM/CSS/layout traversals. `startTag` also performed O(N²) duplicate attribute scans with no per-element attribute limit, and the DOM node arena had no upper bound.
- **Remediation Applied**:
  - Enforced `MaxDOMDepth = 512` (attaching deeper nodes to the current stack top rather than deepening the tree), `MaxDOMNodes = 250,000`, and `MaxAttrsPerElement = 512`.
- **Regression Tests**:
  - `TestSecurity_DeepNestingBounded` (`internal/html/security_test.go`)
  - `TestSecurity_AttributeCountBounded` (`internal/html/security_test.go`)
  - `TestSecurity_NodeCountBounded` (`internal/html/security_test.go`)
  - `TestSecurity_DeeplyNestedHTMLFullLayoutNoPanic` (`internal/layout/security_test.go`)

### COBALT-SEC-007 — Mod Directory Symlink Escape & Unbounded Mod File Reads
- **Severity**: Medium
- **Component & Location**: `internal/mod/manager.go` (`Reload`, `scanFS`), new `internal/mod/confine.go`
- **Root Cause & Real-World Impact**:
  `os.DirFS` in Go follows symlinks pointing outside the root directory. A malicious or crafted mod directory containing symlinks for `manifest.json`, `script`, `style`, or `filters` could read arbitrary files outside the mod root (e.g., `/etc/passwd` or user secrets) into the JS runtime or injected CSS. Additionally, `fs.ReadFile` had no size cap, allowing huge files or device nodes to exhaust memory.
- **Remediation Applied**:
  - Replaced `os.DirFS` for disk mod directories with `confinedFS` (`internal/mod/confine.go`), which resolves symlinks via `filepath.EvalSymlinks` and rejects any path escaping the mod root.
  - Added `readModFile` with strict size caps: manifest (256 KiB), script (4 MiB), style (4 MiB), filters (64 MiB).
- **Regression Tests**:
  - `TestSecurity_SymlinkEscapeRejected` (`internal/mod/security_test.go`)
  - `TestSecurity_OversizeScriptRejected` (`internal/mod/security_test.go`)

### COBALT-SEC-008 — `goja` Sandbox Runtime `registerHook` Permission Bypass & Resource Exhaustion
- **Severity**: Medium
- **Component & Location**: `internal/mod/sandbox.go` (`newSandbox`, `installAPI`, `addCSS`, `run`)
- **Root Cause & Real-World Impact**:
  1. `cobalt.registerHook` wrote directly to `sb.hooks` without checking `sb.hookAllowed` and remained callable after sandbox initialization—allowing a `dom`-only mod to invoke `cobalt.registerHook("onRequest", ...)` inside `onDOM` (both bypassing post-init permission filtering and racing on `sb.hooks`).
  2. `doc.replaceHTML(oldS, newS)` called `strings.ReplaceAll` without rejecting empty `oldS` or capping output expansion, enabling instant OOM outside the JS interrupt timer.
  3. The `goja` VM lacked `SetMaxCallStackSize`, `cobalt.storage` and `cobalt.injectCSS` had no key/count/byte quotas, and hook return fields (`html`/`css`/`body`) had no size bound.
- **Remediation Applied**:
  - Sealed `sb.hooks` after init (`sb.sealed = true`) and enforced `sb.hookAllowed` inside `registerHook`.
  - Guarded `replaceHTML` against empty `oldS` and expansions exceeding `maxHookTextBytes` (64 MiB).
  - Configured `SetMaxCallStackSize(512)`, storage quotas (1,024 keys, 256 B key, 64 KiB value, 1 MiB total), dynamic CSS caps (256 entries / 1 MiB), and 64 MiB cap on hook text results.
- **Regression Tests**:
  - `TestSecurity_RuntimeRegisterHookBlocked` (`internal/mod/security_test.go`)
  - `TestSecurity_ReplaceHTMLBounded` (`internal/mod/security_test.go`)
  - `TestSecurity_StorageQuotaAndRecursion` (`internal/mod/security_test.go`)
  - `TestSecurity_RunawayRecursionContained` (`internal/mod/security_test.go`)

### COBALT-SEC-009 — uBlock Filter Engine ReDoS, Unbounded Rule Ingestion & Cosmetic CSS Breakout
- **Severity**: Medium
- **Component & Location**: `internal/mod/ublock.go` (`matchFrom`, `Parse`, `CosmeticCSS`)
- **Root Cause & Real-World Impact**:
  1. Wildcard matching (`matchFrom`) used recursive backtracking over `*` segments, creating exponential ReDoS on crafted URLs matching multi-wildcard filter rules.
  2. `FilterEngine.Parse` imposed no line-length or rule-count caps.
  3. Cosmetic filter selectors (`##...`) were interpolated directly into generated CSS rules without rejecting CSS breakout characters (`}`, `@`, `/*`, `<`, `\`), allowing a filter list entry to inject arbitrary CSS rules or `@import` directives.
- **Remediation Applied**:
  - Replaced recursive backtracking in wildcard matching with linear greedy segment scanning (`O(segs * len)`), capping wildcard segments at 32.
  - Capped filter parsing at 500,000 rules and 4,096 bytes per line.
  - Rejected cosmetic selectors containing CSS breakout characters (`}`, `{`, `@`, `/*`, `<`, `\`, `\r`, `\n`).
- **Regression Tests**:
  - `TestSecurity_FilterMatchLinear` (`internal/mod/security_test.go`)
  - `TestSecurity_FilterListBounded` (`internal/mod/security_test.go`)
  - `TestSecurity_CosmeticRuleCannotBreakOutOfCSS` (`internal/mod/security_test.go`)

### COBALT-SEC-010 — Cross-Site HTTP Cache Partitioning & Authenticated / `Set-Cookie` Caching
- **Severity**: Medium
- **Component & Location**: `internal/net/client.go` (`Client.Fetch`), `internal/net/cache.go` (`freshness`)
- **Root Cause & Real-World Impact**:
  `HTTPCache` keyed entries solely by `method + " " + url` across all browsing sites, enabling cross-site cache probing and cache poisoning. In addition, responses to requests carrying `Authorization`/`Cookie` headers, responses containing `Set-Cookie`, and responses declaring `Vary: Cookie` or `Vary: Authorization` were still cached and replayed to subsequent requests.
- **Remediation Applied**:
  - Partitioned cache keys by top-level site (`eTLD+1`) in `Client.Fetch`.
  - Bypassed cache reads/writes whenever caller-supplied credential headers are present.
  - Updated `freshness()` in `internal/net/cache.go` to refuse caching responses containing `Set-Cookie` or `Vary` tokens matching `*`, `cookie`, or `authorization`.
- **Regression Tests**:
  - `TestSecurity_CacheNotSharedAcrossSitesOrCredentials` (`internal/net/security_test.go`)
  - `TestSecurity_CacheRejectsSetCookieAndVaryCookie` (`internal/net/security_test.go`)

### COBALT-SEC-011 — Unbounded CSS At-Rule / `calc()` Recursion & Non-Finite (`NaN`/`Inf`) Lengths
- **Severity**: Medium
- **Component & Location**: `internal/css/parser.go` (`parseRuleList`, `parseDeclarations`), `internal/css/values.go` (`ParseNumber`, `ParseLength`, `parseCalc`)
- **Root Cause & Real-World Impact**:
  1. Nested `@media`/`@supports`/`@layer`/`@container`/`@document`/`@scope` blocks and nested `calc(calc(...))` expressions recursed with no depth limit, allowing stack overflow DoS on crafted CSS.
  2. `parseRuleList` and `parseDeclarations` had no upper bounds on rule or declaration counts.
  3. `strconv.ParseFloat("1e308", 64)` succeeded in `float64` and overflowed to `+Inf` when cast to `float32`; `calc()` arithmetic could also yield `NaN`/`Inf` or huge dimensions that overflow integer coordinates during painting.
- **Remediation Applied**:
  - Bounded `parseRuleList` nesting depth (`maxRuleNestingDepth = 32`), stylesheet rule count (`100,000`), and declarations per rule (`4,096`).
  - Bounded `parseCalc` recursion depth (`maxCalcDepth = 32`), rejected non-finite (`NaN`/`Inf`) floats in `ParseNumber`/`ParseLength`/`parseCalc`, and clamped CSS lengths to `[-1e6, 1e6]`.
- **Regression Tests**:
  - `TestSecurity_DeepAtRuleNestingBounded` (`internal/css/security_test.go`)
  - `TestSecurity_DeepCalcNestingAndNonFiniteLengths` (`internal/css/security_test.go`)

### COBALT-SEC-012 — `<base href>` Scheme Hijacking
- **Severity**: Medium
- **Component & Location**: `internal/html/html.go` (`open`, `dom.TagBase`), `internal/layout/engine.go` (`layoutDoc`)
- **Root Cause & Real-World Impact**:
  The HTML parser accepted any `<base href>` value verbatim—including `cobalt://poison`, `file:///etc/`, and `javascript:`—causing every relative link, stylesheet, and image on the page to resolve against a privileged or unsafe scheme.
- **Remediation Applied**:
  - Added `isSafeBaseHref` in `internal/html/html.go` and `isSafeSubresourceURL` validation in `internal/layout/engine.go`, accepting only relative or `http`/`https` `<base href>` URLs.
- **Regression Tests**:
  - `TestSecurity_BaseHrefRejectsPrivilegedSchemes` (`internal/html/security_test.go`)
  - `TestSecurity_SubresourceAndBaseHrefSchemeIsolation` (`internal/layout/security_test.go`)

### COBALT-SEC-013 — Unbounded Cookie Jar Growth
- **Severity**: Medium
- **Component & Location**: `internal/net/cookies.go` (`PartitionedJar.SetCookies`)
- **Root Cause & Real-World Impact**:
  `PartitionedJar` imposed no limits on cookie name/value length, per-site cookie count, or total stored cookies across all sites. A malicious server returning large or numerous `Set-Cookie` headers could exhaust browser memory.
- **Remediation Applied**:
  - Enforced RFC-aligned caps: 4,096 bytes per cookie (`name+value`), domain/path length caps, 180 cookies per site, and 8,192 cookies globally with oldest-entry eviction.
- **Regression Tests**:
  - `TestSecurity_CookieJarBounded` (`internal/net/security_test.go`)

### COBALT-SEC-014 — Table Column Allocation Explosion & `NaN`/`Inf` Viewport Width Handling
- **Severity**: Medium
- **Component & Location**: `internal/layout/table.go` (`buildTable`), `internal/layout/engine.go` (`layoutDoc`), `internal/app/frame.go` (`LoadPage`)
- **Root Cause & Real-World Impact**:
  Although `atoiAttr` capped individual `colspan` values at 1,000, a single `<tr>` with 1,000 `<td colspan="1000">` cells produced `m.ncols = 1,000,000`, causing large column-array allocations and quadratic layout work. Additionally, `vw <= 0` guards in `Engine.layoutDoc` and `Frame.LoadPage` evaluated to `false` for `NaN`, allowing `NaN` viewport widths to propagate through layout.
- **Remediation Applied**:
  - Capped total table column count (`maxTableCols = 1,000`) in `buildTable`.
  - Checked `math.IsNaN` and `math.IsInf` when sanitizing viewport widths in `internal/layout/engine.go` and `internal/app/frame.go`.
- **Regression Tests**:
  - `TestSecurity_TableColspanExplosionBounded` (`internal/layout/security_test.go`)
  - `TestSecurity_NaNViewportAndExtremeCSSDimensions` (`internal/layout/security_test.go`)

### COBALT-SEC-015 — Unbounded `Content-Encoding` Layer Chain & `sendRaw` Scheme Validation
- **Severity**: Low
- **Component & Location**: `internal/net/decompress.go` (`Decompress`), `internal/net/client.go` (`sendRaw`)
- **Root Cause & Real-World Impact**:
  `Decompress` split comma-separated `Content-Encoding` headers with no limit on layer count, allowing a server to force hundreds of repeated decompression passes up to 64 MiB each. Separately, `Client.sendRaw` (used for decoy/beacon requests) did not validate that the target URL used `http` or `https`.
- **Remediation Applied**:
  - Capped non-identity `Content-Encoding` layers at `maxEncodingLayers = 5`.
  - Validated `http`/`https` scheme in `Client.sendRaw`.
- **Regression Tests**:
  - `TestSecurity_DecompressEncodingLayerCap` (`internal/net/security_test.go`)
  - `TestSecurity_SendRawRejectsNonHTTPScheme` (`internal/net/security_test.go`)

### COBALT-SEC-016 — Unbounded Subresource Prescan Fan-Out
- **Severity**: Low
- **Component & Location**: `internal/net/prescan.go` (`PreScanSubresources`)
- **Root Cause & Real-World Impact**:
  A page embedding tens of thousands of `<img>` or `<link>` tags caused `PreScanSubresources` and `PreFetchSubresources` to queue unbounded background fetches.
- **Remediation Applied**:
  - Capped `PreScanSubresources` output at `MaxPrescanSubresources = 512`.
- **Regression Tests**:
  - `TestSecurity_PrescanBounded` (`internal/net/security_test.go`)

---

## Controls Audited & Verified Clean

The following security-critical mechanisms were inspected and verified to be properly implemented in the existing codebase:

- **Decompression Bomb Caps (`internal/net/decompress.go`, `internal/net/client.go`)**: Raw HTTP response reads and all four decoders (`gzip`, `deflate`/zlib+raw, `br`, `zstd`) enforce the 64 MiB `MaxDecodedSize` bound via `io.LimitReader` / `zstd.WithDecoderMaxMemory`.
- **Redirect Loop & Scheme Enforcement (`internal/net/client.go`)**: Redirects are capped at `maxRedirects = 10`, non-`http`/`https` redirect targets are rejected before dialing (`TestSecurity_RedirectToNonHTTPSchemeRejected`), and `301`/`302`/`303` downgrade non-GET/HEAD requests to `GET` with `nil` body.
- **Cookie Partitioning & `Secure` Attribute (`internal/net/cookies.go`)**: Top-level site partitioning uses `golang.org/x/net/publicsuffix` (`eTLD+1`), blocks setting cookies on public suffixes, enforces `Secure` over non-HTTPS non-loopback origins, and enforces `SameSite` restrictions on cross-site requests.
- **TLS & DNS Transport (`internal/net/tls_transport.go`, `internal/net/dns_cache.go`)**: uTLS handshakes verify server certificates with `ServerName` set (no `InsecureSkipVerify`), and `DNSCache` is bounded.
- **Header CRLF Injection (`net/http`, `mods/*.js`)**: Go's `net/http` transport rejects CRLF in header names/values, and built-in JS mods (`data-poisoning`, `ublock-origin`, `cobalt-reader`) do not construct unsafe HTML/headers from untrusted input.
- **Gio Viewport Clip Stack Safety (`internal/ui/viewport.go`)**: Mismatched `DrawClipPop` commands are ignored when the clip stack is empty, and remaining clip frames are always unwound via `defer` and post-loop drain.
