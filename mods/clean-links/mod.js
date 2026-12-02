// Clean Links & Anti-Relay — built-in Cobalt deep-access mod.
// Unwraps redirect relays / link shims (up to 5 hops) and strips tracking
// parameters in both onRequest (before network I/O) and onDOM (<a href>).
// Pure ES5/ES6 for goja (50ms timeout, RE2-safe linear scans, zero external deps).

var MAX_HOPS = 5;
var MAX_URL_LEN = 8192;

// Strictly RE2-compatible (no lookahead/backref), strictly O(n) flat regexes.
var CTRL_OR_SPACE_RE = /[\x00-\x20\x7f]/;
var BAD_AUTH_RE = /[\\<>"'`]/;
var ATTR_RE = /([^\s=\/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;

var TRACKING_PARAMS = {
  fbclid: 1, gclid: 1, gbraid: 1, wbraid: 1, dclid: 1, msclkid: 1,
  mc_cid: 1, mc_eid: 1, yclid: 1, twclid: 1, ttclid: 1, li_fat_id: 1,
  igshid: 1, igsh: 1, si: 1, srsltid: 1, ref_src: 1, ref_url: 1,
  spm: 1, scm: 1, vero_id: 1, mkt_tok: 1, _hsenc: 1, _hsmi: 1,
  epik: 1, scid: 1, ved: 1, ei: 1, gs_lcrp: 1, sourceid: 1,
  wickedid: 1, oly_enc_id: 1, oly_anon_id: 1, _openstat: 1,
  rb_clickid: 1, s_cid: 1, ncid: 1, icid: 1, ascsubtag: 1
};

var TRACKING_PREFIX_RE = /^(?:utm_|pk_|mtm_|hsa_|pd_rd_|pf_rd_)./;

var AMAZON_TRACKING_PARAMS = {
  tag: 1, linkcode: 1, psc: 1, qid: 1, sr: 1,
  sprefix: 1, crid: 1, dib: 1, dib_tag: 1, ascsubtag: 1
};

var AUTH_SEGMENTS = {
  auth: 1, oauth: 1, oauth2: 1, authorize: 1,
  login: 1, "log-in": 1, log_in: 1,
  signin: 1, "sign-in": 1, sign_in: 1,
  logout: 1, "log-out": 1, log_out: 1,
  signout: 1, "sign-out": 1, sign_out: 1,
  sso: 1, saml: 1, saml2: 1, oidc: 1, openid: 1,
  callback: 1, consent: 1, servicelogin: 1,
  accounts: 1, session: 1, mfa: 1, "2fa": 1,
  "wp-login.php": 1, "wp-login": 1
};

var AUTH_HOST_LABELS = {
  accounts: 1, login: 1, signin: 1, auth: 1, sso: 1, oauth: 1, idp: 1
};

var GENERIC_RELAY_SEGMENTS = {
  redirect: 1, redir: 1, out: 1, go: 1, away: 1, jump: 1,
  leave: 1, exit: 1, click: 1, track: 1, dl: 1, download: 1,
  r: 1, linkout: 1, deref: 1, bounce: 1, external: 1
};

var GENERIC_RELAY_PARAMS = [
  "url", "u", "target", "dest", "destination",
  "redirect", "redirect_url", "redirect_uri", "redir",
  "goto", "to", "r", "link", "next", "continue",
  "murl", "uddg", "redirecturl"
];

// O(1) dispatch table for exact single-param relay hosts.
var DIRECT_HOST_PARAM = {
  "l.facebook.com": "u",
  "lm.facebook.com": "u",
  "l.messenger.com": "u",
  "l.instagram.com": "u",
  "l.threads.net": "u",
  "l.threads.com": "u",
  "out.reddit.com": "url",
  "go.skimresources.com": "url",
  "go.redirectingat.com": "url",
  "gate.sc": "url",
  "exit.sc": "url",
  "link.zhihu.com": "target"
};

var B64_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
var B64_TABLE = (function () {
  var t = {};
  for (var i = 0; i < B64_ALPHABET.length; i++) {
    t[B64_ALPHABET.charAt(i)] = i;
  }
  return t;
})();

function bump(key, delta) {
  var n = parseInt(cobalt.storage.get(key) || "0", 10) || 0;
  cobalt.storage.set(key, String(n + (delta || 1)));
}

function safeDecode(s) {
  if (!s || s.indexOf("%") === -1) return s || "";
  try {
    return decodeURIComponent(s);
  } catch (e) {
    return s;
  }
}

function safeQueryDecode(s) {
  if (!s) return "";
  var replaced = s.indexOf("+") === -1 ? s : s.replace(/\+/g, "%20");
  var out = safeDecode(replaced);
  if (out.length > 7 && out.indexOf("%") !== -1) {
    var low = out.substring(0, 8).toLowerCase();
    if (low.indexOf("http%3a") === 0 || low.indexOf("https%3a") === 0) {
      out = safeDecode(out);
    }
  }
  return out;
}

function decodeBase64URL(input) {
  if (!input || input.length > MAX_URL_LEN) return "";
  var s = input.replace(/-/g, "+").replace(/_/g, "/").replace(/\s+/g, "");
  while (s.length % 4 !== 0) {
    s += "=";
  }
  var bytes = [];
  for (var i = 0; i < s.length; i += 4) {
    var c1 = s.charAt(i), c2 = s.charAt(i + 1), c3 = s.charAt(i + 2), c4 = s.charAt(i + 3);
    if (!B64_TABLE.hasOwnProperty(c1) || !B64_TABLE.hasOwnProperty(c2)) return "";
    var n1 = B64_TABLE[c1];
    var n2 = B64_TABLE[c2];
    var n3 = c3 === "=" ? 0 : (B64_TABLE.hasOwnProperty(c3) ? B64_TABLE[c3] : -1);
    var n4 = c4 === "=" ? 0 : (B64_TABLE.hasOwnProperty(c4) ? B64_TABLE[c4] : -1);
    if (n3 === -1 || n4 === -1) return "";
    bytes.push((n1 << 2) | (n2 >> 4));
    if (c3 !== "=") bytes.push(((n2 & 15) << 4) | (n3 >> 2));
    if (c4 !== "=") bytes.push(((n3 & 3) << 6) | n4);
  }
  var pct = "";
  var hex = "0123456789ABCDEF";
  for (var j = 0; j < bytes.length; j++) {
    var b = bytes[j];
    pct += "%" + hex.charAt((b >> 4) & 15) + hex.charAt(b & 15);
  }
  try {
    return decodeURIComponent(pct);
  } catch (e) {
    var raw = "";
    for (var k = 0; k < bytes.length; k++) {
      raw += String.fromCharCode(bytes[k]);
    }
    return raw;
  }
}

// Strict security validation: ONLY valid http:// or https:// URLs with a non-empty host.
// Rejects javascript:, file:, cobalt:, data:, blob:, scheme-relative //, control chars, etc.
function parseHTTPURL(raw) {
  if (typeof raw !== "string") return null;
  var u = raw.trim();
  if (u.length < 10 || u.length > MAX_URL_LEN) return null;

  var lowPrefix = u.substring(0, 8).toLowerCase();
  var scheme, restStart;
  if (lowPrefix.indexOf("https://") === 0) {
    scheme = "https";
    restStart = 8;
  } else if (lowPrefix.indexOf("http://") === 0) {
    scheme = "http";
    restStart = 7;
  } else {
    return null;
  }

  if (CTRL_OR_SPACE_RE.test(u)) return null;

  var slashIdx = u.indexOf("/", restStart);
  var qMarkIdx = u.indexOf("?", restStart);
  var hashMarkIdx = u.indexOf("#", restStart);
  var authEnd = u.length;
  if (slashIdx !== -1 && slashIdx < authEnd) authEnd = slashIdx;
  if (qMarkIdx !== -1 && qMarkIdx < authEnd) authEnd = qMarkIdx;
  if (hashMarkIdx !== -1 && hashMarkIdx < authEnd) authEnd = hashMarkIdx;

  var authority = u.substring(restStart, authEnd);
  if (!authority || BAD_AUTH_RE.test(authority)) return null;

  var hostPort = authority;
  var atIdx = hostPort.lastIndexOf("@");
  if (atIdx !== -1) {
    hostPort = hostPort.substring(atIdx + 1);
  }
  if (!hostPort) return null;

  var host = hostPort;
  if (hostPort.charAt(0) === "[") {
    var closeBr = hostPort.indexOf("]");
    if (closeBr <= 1) return null;
    host = hostPort.substring(0, closeBr + 1);
  } else {
    var colon = hostPort.indexOf(":");
    if (colon !== -1) {
      host = hostPort.substring(0, colon);
    }
  }
  host = host.toLowerCase();
  if (!host || host === "." || host === "..") return null;

  var afterAuth = u.substring(authEnd);
  var hashIdx = afterAuth.indexOf("#");
  var hash = hashIdx === -1 ? "" : afterAuth.substring(hashIdx);
  var beforeHash = hashIdx === -1 ? afterAuth : afterAuth.substring(0, hashIdx);

  var qIdx = beforeHash.indexOf("?");
  var path = qIdx === -1 ? beforeHash : beforeHash.substring(0, qIdx);
  var hasQuery = qIdx !== -1;
  var query = hasQuery ? beforeHash.substring(qIdx + 1) : "";

  return {
    raw: u,
    scheme: scheme,
    authority: authority,
    host: host,
    path: path,
    hasQuery: hasQuery,
    query: query,
    beforeHash: beforeHash,
    hash: hash
  };
}

// Fast single-param extractor without allocating maps for non-relay URLs.
function getQueryParam(query, targetKeyLower, rawOnly) {
  if (!query) return null;
  var start = 0;
  var len = query.length;
  while (start <= len) {
    var amp = query.indexOf("&", start);
    var end = amp === -1 ? len : amp;
    if (end > start) {
      var eq = query.indexOf("=", start);
      if (eq !== -1 && eq < end) {
        var k = safeDecode(query.substring(start, eq)).toLowerCase();
        if (k === targetKeyLower) {
          var rawVal = query.substring(eq + 1, end);
          return rawOnly ? rawVal : safeQueryDecode(rawVal);
        }
      }
    }
    if (amp === -1) break;
    start = amp + 1;
  }
  return null;
}

function getFirstSafeParam(query, keys) {
  if (!query) return null;
  for (var i = 0; i < keys.length; i++) {
    var val = getQueryParam(query, keys[i], false);
    if (val) {
      var parsed = parseHTTPURL(val);
      if (parsed) return parsed;
    }
  }
  return null;
}

function hostMatches(host, domain) {
  if (host === domain) return true;
  var suffix = "." + domain;
  return host.length > suffix.length && host.indexOf(suffix, host.length - suffix.length) !== -1;
}

function isGoogleHost(host) {
  if (host.indexOf("google.") === -1) return false;
  var labels = host.split(".");
  for (var i = 0; i < labels.length - 1; i++) {
    if (labels[i] === "google") {
      var tailCount = labels.length - 1 - i;
      if (tailCount === 1 && labels[i + 1].length >= 2 && labels[i + 1].length <= 6) return true;
      if (tailCount === 2 && labels[i + 1].length <= 3 && labels[i + 2].length === 2) return true;
    }
  }
  return false;
}

function isAmazonHost(host) {
  if (host.indexOf("amazon.") === -1) return false;
  var labels = host.split(".");
  for (var i = 0; i < labels.length - 1; i++) {
    if (labels[i] === "amazon") {
      var tailCount = labels.length - 1 - i;
      if (tailCount === 1 || tailCount === 2) return true;
    }
  }
  return false;
}

function stripSegmentExt(seg) {
  var dot = seg.lastIndexOf(".");
  if (dot <= 0) return seg;
  var ext = seg.substring(dot + 1);
  if (ext === "php" || ext === "html" || ext === "htm" || ext === "aspx" || ext === "asp" || ext === "jsp" || ext === "cgi") {
    return seg.substring(0, dot);
  }
  return seg;
}

function isAuthOrOAuthURL(parsed) {
  var host = parsed.host;
  var firstDot = host.indexOf(".");
  if (firstDot !== -1 && AUTH_HOST_LABELS.hasOwnProperty(host.substring(0, firstDot))) {
    return true;
  }
  var pathLow = parsed.path.toLowerCase();
  if (pathLow && pathLow !== "/") {
    var segs = pathLow.split("/");
    for (var i = 0; i < segs.length; i++) {
      var s = segs[i];
      if (!s) continue;
      if (AUTH_SEGMENTS.hasOwnProperty(s) || AUTH_SEGMENTS.hasOwnProperty(stripSegmentExt(s))) {
        return true;
      }
    }
  }
  if (parsed.hasQuery) {
    var qLow = parsed.query.toLowerCase();
    if (qLow.indexOf("samlrequest=") !== -1 || qLow.indexOf("samlresponse=") !== -1) {
      return true;
    }
    if (qLow.indexOf("client_id=") !== -1 &&
        (qLow.indexOf("redirect_uri=") !== -1 || qLow.indexOf("response_type=") !== -1 || qLow.indexOf("scope=") !== -1)) {
      return true;
    }
    if (qLow.indexOf("redirect_uri=") !== -1 &&
        (qLow.indexOf("state=") !== -1 || qLow.indexOf("nonce=") !== -1 || qLow.indexOf("code_challenge=") !== -1)) {
      return true;
    }
  }
  return false;
}

function hasGenericRelayPath(path) {
  if (!path || path === "/") return false;
  var segs = path.toLowerCase().split("/");
  for (var i = 0; i < segs.length; i++) {
    var s = segs[i];
    if (!s) continue;
    var base = stripSegmentExt(s);
    if (GENERIC_RELAY_SEGMENTS.hasOwnProperty(s) || GENERIC_RELAY_SEGMENTS.hasOwnProperty(base)) {
      return true;
    }
  }
  return false;
}

function unwrapAmpPath(afterPrefix, defaultScheme, parsed) {
  if (!afterPrefix) return null;
  var target = afterPrefix;
  var low = target.substring(0, 8).toLowerCase();
  if (low.indexOf("https://") !== 0 && low.indexOf("http://") !== 0) {
    target = defaultScheme + "://" + target;
  }
  if (parsed.hasQuery) target += "?" + parsed.query;
  if (parsed.hash) target += parsed.hash;
  return parseHTTPURL(target);
}

// Returns parsed HTTP URL object on unwrap, or null.
function unwrapOnce(parsed) {
  var host = parsed.host;
  var path = parsed.path;
  var pathLow = path.toLowerCase();

  // Fast O(1) bailout: if query cannot carry an http(s) URL (or Bing a1 base64)
  // and path is not a path-embedded relay, skip all relay host/path checks.
  var queryCanRelay = parsed.hasQuery &&
    (parsed.query.toLowerCase().indexOf("http") !== -1 ||
     (host.indexOf("bing.") !== -1 && pathLow.indexOf("/ck/a") === 0));
  if (!queryCanRelay) {
    if (pathLow.indexOf("/amp/") === -1 &&
        pathLow.indexOf("/c/") === -1 &&
        pathLow.indexOf("/v/") === -1 &&
        pathLow.indexOf("/ru=") === -1 &&
        pathLow.indexOf("/v3/__") === -1 &&
        pathLow.indexOf("/l0/") === -1) {
      return null;
    }
  }

  // Fast O(1) direct single-param relay hosts.
  if (parsed.hasQuery && DIRECT_HOST_PARAM.hasOwnProperty(host)) {
    return getFirstSafeParam(parsed.query, [DIRECT_HOST_PARAM[host]]);
  }

  // DuckDuckGo /l/ (very common on search pages — check early).
  if (parsed.hasQuery && (host === "duckduckgo.com" || hostMatches(host, "duckduckgo.com")) &&
      (pathLow === "/l" || pathLow.indexOf("/l/") === 0)) {
    return getFirstSafeParam(parsed.query, ["uddg"]);
  }

  // Google /url & Google AMP
  if (isGoogleHost(host)) {
    if (parsed.hasQuery && (pathLow === "/url" || pathLow === "/local_url")) {
      return getFirstSafeParam(parsed.query, ["q", "url"]);
    }
    if (pathLow.indexOf("/amp/s/") === 0) {
      return unwrapAmpPath(path.substring(7), "https", parsed);
    }
    if (pathLow.indexOf("/amp/") === 0 && path.length > 5) {
      return unwrapAmpPath(path.substring(5), "http", parsed);
    }
  }

  // AMP Project CDN (*.ampproject.org/c/s/<host/path>)
  if (host.indexOf("ampproject.org") !== -1 && hostMatches(host, "ampproject.org")) {
    if (pathLow.indexOf("/c/s/") === 0 || pathLow.indexOf("/v/s/") === 0) {
      return unwrapAmpPath(path.substring(5), "https", parsed);
    }
    if (pathLow.indexOf("/c/") === 0 && path.length > 3) {
      return unwrapAmpPath(path.substring(3), "http", parsed);
    }
  }

  // Facebook fallback (/l.php on other facebook subdomains)
  if (parsed.hasQuery && pathLow === "/l.php" && hostMatches(host, "facebook.com")) {
    return getFirstSafeParam(parsed.query, ["u"]);
  }

  // YouTube /redirect
  if (parsed.hasQuery && pathLow === "/redirect" && hostMatches(host, "youtube.com")) {
    return getFirstSafeParam(parsed.query, ["q"]);
  }

  // Steam community linkfilter
  if (parsed.hasQuery && (pathLow === "/linkfilter" || pathLow.indexOf("/linkfilter/") === 0) &&
      hostMatches(host, "steamcommunity.com")) {
    return getFirstSafeParam(parsed.query, ["u", "url"]);
  }

  // Outlook SafeLinks
  if (parsed.hasQuery && host.indexOf("safelinks.protection.outlook.com") !== -1 &&
      hostMatches(host, "safelinks.protection.outlook.com")) {
    return getFirstSafeParam(parsed.query, ["url"]);
  }

  // Slack redirector
  if (parsed.hasQuery && pathLow.indexOf("/link") === 0 && hostMatches(host, "slack-redir.net")) {
    return getFirstSafeParam(parsed.query, ["url"]);
  }

  // Bing /ck/a (handles a1 + URL-safe base64 encoding)
  if (parsed.hasQuery && pathLow.indexOf("/ck/a") === 0 && hostMatches(host, "bing.com")) {
    var bu = getQueryParam(parsed.query, "u", false);
    if (bu) {
      bu = bu.trim();
      if (bu.indexOf("a1") === 0 && bu.length > 2) {
        var decoded = decodeBase64URL(bu.substring(2));
        var bp = parseHTTPURL(decoded);
        if (bp) return bp;
      }
      return parseHTTPURL(bu);
    }
    return null;
  }

  // Yahoo r.search.yahoo.com (/RU=<encoded>/RK=...)
  if (host.indexOf("search.yahoo.com") !== -1 && hostMatches(host, "search.yahoo.com")) {
    var ruIdx = pathLow.indexOf("/ru=");
    if (ruIdx !== -1) {
      var start = ruIdx + 4;
      var slash = path.indexOf("/", start);
      var enc = slash === -1 ? path.substring(start) : path.substring(start, slash);
      return parseHTTPURL(safeDecode(enc));
    }
  }

  // Proofpoint v2 & v3
  if (host.indexOf("urldefense.") !== -1) {
    if (hostMatches(host, "urldefense.proofpoint.com")) {
      if (parsed.hasQuery && pathLow.indexOf("/v2/url") === 0) {
        var rawU = getQueryParam(parsed.query, "u", true);
        if (rawU) {
          var pp = rawU.replace(/-/g, "%").replace(/_/g, "/");
          return parseHTTPURL(safeDecode(pp));
        }
      }
      if (parsed.hasQuery && pathLow.indexOf("/v1/url") === 0) {
        return getFirstSafeParam(parsed.query, ["u"]);
      }
    }
    if (hostMatches(host, "urldefense.com")) {
      var bh = parsed.beforeHash;
      if (bh.length > 8 && bh.substring(0, 6).toLowerCase() === "/v3/__") {
        var closeIdx = bh.indexOf("__", 6);
        if (closeIdx > 6) {
          return parseHTTPURL(bh.substring(6, closeIdx));
        }
      }
    }
  }

  // Affiliate / Email / File-relay middlemen
  if (parsed.hasQuery && host.indexOf("linksynergy.com") !== -1 && hostMatches(host, "linksynergy.com")) {
    return getFirstSafeParam(parsed.query, ["murl", "rd_parm1"]);
  }
  if (parsed.hasQuery && host === "t.umblr.com" && pathLow.indexOf("/redirect") === 0) {
    return getFirstSafeParam(parsed.query, ["z"]);
  }
  if (parsed.hasQuery && pathLow === "/away.php" && hostMatches(host, "vk.com")) {
    return getFirstSafeParam(parsed.query, ["to"]);
  }
  if (parsed.hasQuery && host === "href.li") {
    var rawQ = parsed.query.trim();
    var hp = parseHTTPURL(rawQ);
    if (hp) return hp;
    return parseHTTPURL(safeDecode(rawQ));
  }
  if (parsed.hasQuery && (host.indexOf("deref-gmx.net") !== -1 || host.indexOf("deref-web.de") !== -1) &&
      (hostMatches(host, "deref-gmx.net") || hostMatches(host, "deref-web.de"))) {
    return getFirstSafeParam(parsed.query, ["redirecturl"]);
  }
  if (host.indexOf("awstrack.me") !== -1 && hostMatches(host, "awstrack.me") && pathLow.indexOf("/l0/") === 0) {
    var awsStart = 4;
    var awsEnd = path.indexOf("/", awsStart);
    var awsEnc = awsEnd === -1 ? path.substring(awsStart) : path.substring(awsStart, awsEnd);
    return parseHTTPURL(safeDecode(awsEnc));
  }

  // Generic file/download/click relay paths
  if (parsed.hasQuery && hasGenericRelayPath(path)) {
    return getFirstSafeParam(parsed.query, GENERIC_RELAY_PARAMS);
  }

  return null;
}

function isTrackingParam(lowerKey, amazon) {
  if (!lowerKey) return false;
  if (TRACKING_PARAMS.hasOwnProperty(lowerKey)) return true;
  if (amazon && AMAZON_TRACKING_PARAMS.hasOwnProperty(lowerKey)) return true;
  if (lowerKey.indexOf("_") !== -1 && TRACKING_PREFIX_RE.test(lowerKey)) return true;
  return false;
}

function stripAmazonRefPath(path) {
  if (!path) return { path: path, removed: false };
  var trimmed = path;
  while (trimmed.length > 1 && trimmed.charAt(trimmed.length - 1) === "/") {
    trimmed = trimmed.substring(0, trimmed.length - 1);
  }
  var lastSlash = trimmed.lastIndexOf("/");
  if (lastSlash === -1) return { path: path, removed: false };
  var lastSeg = trimmed.substring(lastSlash + 1).toLowerCase();
  if (lastSeg.indexOf("ref=") === 0) {
    var nextPath = trimmed.substring(0, lastSlash);
    if (!nextPath) nextPath = "/";
    return { path: nextPath, removed: true };
  }
  return { path: path, removed: false };
}

function cleanQueryString(query, amazon) {
  if (!query) return { query: "", removed: 0 };
  var parts = query.split("&");
  var kept = [];
  var removed = 0;
  for (var i = 0; i < parts.length; i++) {
    var p = parts[i];
    if (p === "") {
      kept.push(p);
      continue;
    }
    var eq = p.indexOf("=");
    var rawKey = eq === -1 ? p : p.substring(0, eq);
    var lowerKey = safeDecode(rawKey).toLowerCase();
    if (isTrackingParam(lowerKey, amazon)) {
      removed++;
    } else {
      kept.push(p);
    }
  }
  if (removed === 0) return { query: query, removed: 0 };
  var nonEmpty = [];
  for (var j = 0; j < kept.length; j++) {
    if (kept[j] !== "") nonEmpty.push(kept[j]);
  }
  return { query: nonEmpty.join("&"), removed: removed };
}

function cleanURL(rawURL) {
  var parsed = parseHTTPURL(rawURL);
  if (!parsed) {
    return { url: rawURL, unwrapped: 0, paramsRemoved: 0, changed: false };
  }

  var current = parsed;
  var unwrapped = 0;

  // Step 1: Recursively unwrap chained relays (up to MAX_HOPS), never touching auth URLs.
  for (var hop = 0; hop < MAX_HOPS; hop++) {
    if (isAuthOrOAuthURL(current)) {
      return {
        url: current.raw,
        unwrapped: unwrapped,
        paramsRemoved: 0,
        changed: unwrapped > 0 && current.raw !== rawURL
      };
    }
    var nextParsed = unwrapOnce(current);
    if (!nextParsed || nextParsed.raw === current.raw) break;
    current = nextParsed;
    unwrapped++;
  }

  if (unwrapped > 0 && isAuthOrOAuthURL(current)) {
    return {
      url: current.raw,
      unwrapped: unwrapped,
      paramsRemoved: 0,
      changed: current.raw !== rawURL
    };
  }

  // Step 2: Strip tracking query params and Amazon /ref=... trailing path segment.
  var amazon = isAmazonHost(current.host);
  var newPath = current.path;
  var pathCleaned = false;
  if (amazon) {
    var refRes = stripAmazonRefPath(newPath);
    if (refRes.removed) {
      newPath = refRes.path;
      pathCleaned = true;
    }
  }

  var qRes = current.hasQuery ? cleanQueryString(current.query, amazon) : { query: "", removed: 0 };
  var paramsRemoved = qRes.removed + (pathCleaned ? 1 : 0);

  var finalURL = current.raw;
  if (paramsRemoved > 0) {
    finalURL = current.scheme + "://" + current.authority + newPath;
    if (qRes.query) {
      finalURL += "?" + qRes.query;
    }
    finalURL += current.hash;
  }

  return {
    url: finalURL,
    unwrapped: unwrapped,
    paramsRemoved: paramsRemoved,
    changed: finalURL !== rawURL
  };
}

function mightNeedCleaning(href) {
  if (href.indexOf("?") !== -1) return true;
  var low = href.toLowerCase();
  return low.indexOf("/amp/") !== -1 ||
         low.indexOf("/c/") !== -1 ||
         low.indexOf("/v/") !== -1 ||
         low.indexOf("/ru=") !== -1 ||
         low.indexOf("/v3/__") !== -1 ||
         low.indexOf("/l0/") !== -1 ||
         low.indexOf("/ref=") !== -1;
}

// Clean a relative or protocol-relative href found in an HTML <a> tag.
function cleanDOMHref(rawHref, pageParsed) {
  var trimmed = rawHref.trim();
  if (!trimmed || !mightNeedCleaning(trimmed)) {
    return { url: rawHref, unwrapped: 0, paramsRemoved: 0, changed: false };
  }

  var lowPrefix = trimmed.substring(0, 8).toLowerCase();
  if (lowPrefix.indexOf("http://") === 0 || lowPrefix.indexOf("https://") === 0) {
    return cleanURL(trimmed);
  }

  // Protocol-relative URL (e.g. //duckduckgo.com/l/?uddg=https%3A%2F%2F...)
  if (trimmed.indexOf("//") === 0) {
    var scheme = pageParsed ? pageParsed.scheme : "https";
    var absRes = cleanURL(scheme + ":" + trimmed);
    if (absRes.unwrapped > 0) {
      return absRes;
    }
    if (absRes.paramsRemoved > 0) {
      return {
        url: absRes.url.substring(scheme.length + 1),
        unwrapped: 0,
        paramsRemoved: absRes.paramsRemoved,
        changed: true
      };
    }
    return { url: rawHref, unwrapped: 0, paramsRemoved: 0, changed: false };
  }

  // Ignore non-http schemes (javascript:, mailto:, tel:, data:, cobalt:, #fragment).
  var firstHash = trimmed.indexOf("#");
  if (firstHash === 0) {
    return { url: rawHref, unwrapped: 0, paramsRemoved: 0, changed: false };
  }
  var firstColon = trimmed.indexOf(":");
  var firstSlash = trimmed.indexOf("/");
  var firstQ = trimmed.indexOf("?");
  if (firstColon !== -1 &&
      (firstSlash === -1 || firstColon < firstSlash) &&
      (firstQ === -1 || firstColon < firstQ) &&
      (firstHash === -1 || firstColon < firstHash)) {
    return { url: rawHref, unwrapped: 0, paramsRemoved: 0, changed: false };
  }

  // Relative path starting with '/': check if it's a same-origin relay first.
  if (trimmed.charAt(0) === "/" && pageParsed) {
    var resolved = pageParsed.scheme + "://" + pageParsed.authority + trimmed;
    var relAbs = cleanURL(resolved);
    if (relAbs.unwrapped > 0) {
      return relAbs;
    }
  }

  // Clean tracking query parameters on relative URLs while preserving relativity.
  if (firstQ === -1) {
    return { url: rawHref, unwrapped: 0, paramsRemoved: 0, changed: false };
  }
  var hash = firstHash === -1 ? "" : trimmed.substring(firstHash);
  var beforeHash = firstHash === -1 ? trimmed : trimmed.substring(0, firstHash);
  var qPos = beforeHash.indexOf("?");
  if (qPos === -1) {
    return { url: rawHref, unwrapped: 0, paramsRemoved: 0, changed: false };
  }
  var relPath = beforeHash.substring(0, qPos);
  var relQuery = beforeHash.substring(qPos + 1);
  var amazon = pageParsed ? isAmazonHost(pageParsed.host) : false;
  var qRes = cleanQueryString(relQuery, amazon);
  if (qRes.removed === 0) {
    return { url: rawHref, unwrapped: 0, paramsRemoved: 0, changed: false };
  }
  var out = relPath + (qRes.query ? "?" + qRes.query : "") + hash;
  return { url: out, unwrapped: 0, paramsRemoved: qRes.removed, changed: true };
}

function decodeHTMLEntitiesForHref(s) {
  if (s.indexOf("&") === -1) return s;
  return s.replace(/&amp;/gi, "&").replace(/&#38;/g, "&").replace(/&#x26;/gi, "&");
}

function encodeHrefForAttr(url, quote, hadAmpEntity) {
  var out = url;
  if (hadAmpEntity) {
    out = out.replace(/&/g, "&amp;");
  }
  if (quote === '"') {
    out = out.replace(/"/g, "&quot;");
  } else if (quote === "'") {
    out = out.replace(/'/g, "&#39;");
  }
  return out.replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

function findTagEnd(html, start) {
  var p = start;
  var len = html.length;
  while (p < len) {
    var gt = html.indexOf(">", p);
    if (gt === -1) return len;
    var dq = html.indexOf('"', p);
    var sq = html.indexOf("'", p);
    var q = -1;
    var qChar = "";
    if (dq !== -1 && dq < gt && (sq === -1 || dq < sq)) {
      q = dq;
      qChar = '"';
    } else if (sq !== -1 && sq < gt) {
      q = sq;
      qChar = "'";
    }
    if (q === -1) return gt;
    var endQ = html.indexOf(qChar, q + 1);
    if (endQ === -1) return len;
    p = endQ + 1;
  }
  return len;
}

function indexOfTagClose(html, fromIdx, tagNameLower) {
  var needle = "</" + tagNameLower;
  var pos = fromIdx;
  while (pos < html.length) {
    var idx = html.indexOf("<", pos);
    if (idx === -1) return html.length;
    if (idx + needle.length <= html.length &&
        html.substring(idx, idx + needle.length).toLowerCase() === needle) {
      var gt = html.indexOf(">", idx + needle.length);
      return gt === -1 ? html.length : gt + 1;
    }
    pos = idx + 1;
  }
  return html.length;
}

function isSpaceChar(ch) {
  return ch === " " || ch === "\t" || ch === "\n" || ch === "\r" || ch === "\f";
}

// Fast O(n) indexOf-only scanner for <a ... href="..."> tags
// (avoids goja RegExp UTF-16->UTF-8 conversion overhead on large HTML documents).
function cleanHTMLAnchorHrefs(html, pageURL) {
  if (!html || html.indexOf("<") === -1) {
    return { html: html, linksCleaned: 0, relaysUnwrapped: 0, paramsRemoved: 0 };
  }
  var pageParsed = parseHTTPURL(pageURL);
  var out = [];
  var lastEmit = 0;
  var len = html.length;
  var linksCleaned = 0;
  var relaysUnwrapped = 0;
  var paramsRemoved = 0;
  var cache = {};
  var i = 0;

  while (i < len) {
    var lt = html.indexOf("<", i);
    if (lt === -1) break;
    var c1 = lt + 1 < len ? html.charAt(lt + 1) : "";

    // Skip HTML comments.
    if (c1 === "!" && lt + 3 < len && html.charAt(lt + 2) === "-" && html.charAt(lt + 3) === "-") {
      var endCmt = html.indexOf("-->", lt + 4);
      i = endCmt === -1 ? len : endCmt + 3;
      continue;
    }

    // Skip <script> and <style> blocks verbatim.
    if (c1 === "s" || c1 === "S") {
      if (lt + 7 < len && html.substring(lt + 1, lt + 7).toLowerCase() === "script") {
        var afterSc = html.charAt(lt + 7);
        if (isSpaceChar(afterSc) || afterSc === ">") {
          i = indexOfTagClose(html, lt + 7, "script");
          continue;
        }
      }
      if (lt + 6 < len && html.substring(lt + 1, lt + 6).toLowerCase() === "style") {
        var afterSt = html.charAt(lt + 6);
        if (isSpaceChar(afterSt) || afterSt === ">") {
          i = indexOfTagClose(html, lt + 6, "style");
          continue;
        }
      }
    }

    // Match opening <a ...> tag only.
    if ((c1 !== "a" && c1 !== "A") || lt + 2 >= len || !isSpaceChar(html.charAt(lt + 2))) {
      i = lt + 1;
      continue;
    }

    var attrsStart = lt + 3;
    var gt = findTagEnd(html, attrsStart);
    if (gt >= len) break;

    var quote = "";
    var rawHref = "";
    var valStart = -1;

    // Fast path: <a href="..."> or <a href='...'> with no preceding attributes (avoids RegExp).
    var p0 = attrsStart;
    while (p0 < gt && isSpaceChar(html.charAt(p0))) p0++;
    if (p0 + 6 < gt && html.substring(p0, p0 + 5).toLowerCase() === "href=") {
      var qch = html.charAt(p0 + 5);
      if (qch === '"' || qch === "'") {
        var endQ = html.indexOf(qch, p0 + 6);
        if (endQ !== -1 && endQ < gt) {
          quote = qch;
          valStart = p0 + 6;
          rawHref = html.substring(valStart, endQ);
        }
      }
    }

    if (valStart === -1) {
      var attrSlice = html.substring(attrsStart, gt);
      if (attrSlice.indexOf("=") !== -1) {
        ATTR_RE.lastIndex = 0;
        var m;
        while ((m = ATTR_RE.exec(attrSlice)) !== null) {
          if (m[1].toLowerCase() !== "href") continue;
          if (m[2] !== undefined) {
            quote = '"';
            rawHref = m[2];
            valStart = attrsStart + m.index + m[0].length - rawHref.length - 1;
          } else if (m[3] !== undefined) {
            quote = "'";
            rawHref = m[3];
            valStart = attrsStart + m.index + m[0].length - rawHref.length - 1;
          } else if (m[4] !== undefined) {
            quote = "";
            rawHref = m[4];
            valStart = attrsStart + m.index + m[0].length - rawHref.length;
          }
          break;
        }
      }
    }

    if (valStart !== -1 && rawHref) {
      var res;
      if (cache.hasOwnProperty(rawHref)) {
        res = cache[rawHref];
      } else {
        var decodedHref = decodeHTMLEntitiesForHref(rawHref);
        res = cleanDOMHref(decodedHref, pageParsed);
        cache[rawHref] = res;
      }
      if (res.changed) {
        var hadAmp = rawHref.toLowerCase().indexOf("&amp;") !== -1;
        var valEnd = valStart + rawHref.length;
        var replacement = encodeHrefForAttr(res.url, quote, hadAmp);
        out.push(html.substring(lastEmit, valStart));
        out.push(replacement);
        lastEmit = valEnd;
        linksCleaned++;
        relaysUnwrapped += res.unwrapped;
        paramsRemoved += res.paramsRemoved;
      }
    }

    i = gt + 1;
  }

  if (linksCleaned === 0) {
    return { html: html, linksCleaned: 0, relaysUnwrapped: 0, paramsRemoved: 0 };
  }
  out.push(html.substring(lastEmit));
  return {
    html: out.join(""),
    linksCleaned: linksCleaned,
    relaysUnwrapped: relaysUnwrapped,
    paramsRemoved: paramsRemoved
  };
}

cobalt.registerHook("onRequest", function (req) {
  var origURL = req.url;
  var res = cleanURL(origURL);
  if (!res.changed) return;

  req.redirect(res.url);
  req.metadata["clean_links_original"] = origURL;
  req.metadata["clean_links_cleaned"] = "true";
  if (res.unwrapped > 0) {
    req.metadata["clean_links_unwrapped"] = "true";
    bump("relays_unwrapped", res.unwrapped);
  }
  if (res.paramsRemoved > 0) {
    req.metadata["clean_links_params_stripped"] = String(res.paramsRemoved);
    bump("params_cleaned", res.paramsRemoved);
  }
  bump("links_cleaned", 1);
});

cobalt.registerHook("onDOM", function (doc) {
  var html = doc.html || "";
  if (!html) return;
  var res = cleanHTMLAnchorHrefs(html, doc.url || "");
  if (res.linksCleaned === 0) return;

  doc.html = res.html;
  doc.metadata["clean_links_dom_cleaned"] = String(res.linksCleaned);
  if (res.relaysUnwrapped > 0) {
    bump("relays_unwrapped", res.relaysUnwrapped);
  }
  if (res.paramsRemoved > 0) {
    bump("params_cleaned", res.paramsRemoved);
  }
  bump("links_cleaned", res.linksCleaned);
});
