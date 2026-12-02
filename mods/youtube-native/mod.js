// YouTube Native Renderer — built-in Cobalt deep-access mod.
// Extracts YouTube's embedded ytInitialData / ytInitialPlayerResponse JSON
// and renders clean, fast, ad-free semantic HTML5 for home, search, and watch pages.
// Pure ES5/ES6 for goja (50ms timeout, zero external deps).

var VIDEO_ID_RE = /^[A-Za-z0-9_-]{11}$/;
var SAFE_CHANNEL_PATH_RE = /^\/(?:@[A-Za-z0-9._-]+|channel\/[A-Za-z0-9_-]+|c\/[A-Za-z0-9._-]+|user\/[A-Za-z0-9._-]+)$/;
var FULL_PARSE_MAX_BYTES = 260000;
var MAX_FEED_VIDEOS = 24;
var MAX_RELATED_VIDEOS = 12;

var DATA_MARKERS = [
  "var ytInitialData =",
  "var ytInitialData=",
  'window["ytInitialData"] =',
  'window["ytInitialData"]=',
  "window['ytInitialData'] =",
  "window['ytInitialData']="
];

var PLAYER_MARKERS = [
  "var ytInitialPlayerResponse =",
  "var ytInitialPlayerResponse=",
  'window["ytInitialPlayerResponse"] =',
  'window["ytInitialPlayerResponse"]=',
  "window['ytInitialPlayerResponse'] =",
  "window['ytInitialPlayerResponse']="
];

var YT_STYLE = [
  "body{margin:0;padding:0;background:#0f0f0f;color:#f1f1f1;font-family:sans-serif;font-size:15px;line-height:1.5;}",
  "a{color:#3ea6ff;text-decoration:none;}",
  "a:hover{text-decoration:underline;}",
  ".yt-header{background:linear-gradient(180deg,#181818,#0f0f0f);border-bottom:1px solid #272727;padding:12px 20px;display:flex;align-items:center;gap:16px;flex-wrap:wrap;}",
  ".yt-brand{display:inline-block;padding:4px 12px;background:linear-gradient(135deg,#ff1a1a,#cc0000);color:#ffffff;border-radius:8px;font-size:16px;font-weight:bold;box-shadow:0 2px 6px rgba(255,0,0,0.3);}",
  ".yt-search{display:flex;gap:8px;flex:1;max-width:620px;margin:0 auto;}",
  ".yt-search input[type=text]{flex:1;min-width:180px;padding:8px 14px;background:#121212;color:#f1f1f1;border:1px solid #303030;border-radius:20px;font-size:14px;}",
  ".yt-search input[type=submit]{padding:8px 16px;background:#272727;color:#f1f1f1;border:1px solid #303030;border-radius:20px;font-size:14px;font-weight:bold;}",
  ".yt-cats{padding:10px 20px;display:flex;gap:10px;flex-wrap:wrap;border-bottom:1px solid #272727;background:#0f0f0f;}",
  ".yt-cats a{display:inline-block;padding:6px 14px;background:#272727;color:#f1f1f1;border-radius:8px;font-size:14px;}",
  ".yt-main{max-width:1480px;margin:0 auto;padding:20px;}",
  ".yt-heading{margin:0 0 16px 0;font-size:20px;color:#ffffff;}",
  ".yt-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(280px,1fr));gap:20px;}",
  ".yt-card{background:#181818;border-radius:12px;padding:10px;box-shadow:0 2px 8px rgba(0,0,0,0.5);}",
  ".yt-thumb{display:block;width:100%;object-fit:cover;border-radius:12px;background:#000000;margin-bottom:10px;}",
  ".yt-title{margin:0 0 6px 0;font-size:15px;line-height:1.35;}",
  ".yt-title a{color:#ffffff;}",
  ".yt-meta{margin:0;font-size:13px;color:#aaaaaa;}",
  ".yt-dur{display:inline-block;margin-left:6px;padding:1px 6px;background:#000000;color:#ffffff;border-radius:4px;font-size:12px;}",
  ".yt-empty{background:#181818;border-radius:12px;padding:24px;max-width:640px;}",
  ".yt-empty h2{margin:0 0 8px 0;font-size:18px;color:#ffffff;}",
  ".yt-empty p{margin:0;color:#aaaaaa;}",
  ".yt-watch-hero{background:#181818;border-radius:12px;padding:18px;margin-bottom:24px;box-shadow:0 4px 14px rgba(0,0,0,0.55);}",
  ".yt-watch-hero h1{margin:14px 0 8px 0;font-size:22px;color:#ffffff;}",
  ".yt-player{display:block;width:100%;max-width:854px;height:480px;background:#000000;border-radius:12px;object-fit:cover;}",
  ".yt-play{display:inline-block;margin:12px 0;padding:12px 22px;background:linear-gradient(135deg,#ff1a1a,#cc0000);color:#ffffff;border:none;border-radius:24px;font-size:16px;font-weight:bold;box-shadow:0 4px 12px rgba(255,0,0,0.35);}",
  ".yt-desc{margin:12px 0 0 0;padding:12px;background:#272727;border-radius:12px;color:#f1f1f1;font-size:14px;white-space:pre-wrap;}"
].join("");

function escapeHTML(s) {
  if (s === null || s === undefined) return "";
  var str = String(s);
  if (!str) return "";
  return str
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function isValidVideoID(id) {
  return typeof id === "string" && id.length === 11 && VIDEO_ID_RE.test(id);
}

function safeChannelURL(path) {
  if (typeof path !== "string" || !SAFE_CHANNEL_PATH_RE.test(path)) return "";
  return "https://www.youtube.com" + path;
}

function safeDecodeQuery(s) {
  if (!s) return "";
  try {
    return decodeURIComponent(s.replace(/\+/g, "%20"));
  } catch (e) {
    return s;
  }
}

function getURLQueryParam(url, name) {
  if (!url) return "";
  var q = url.indexOf("?");
  if (q === -1) return "";
  var hash = url.indexOf("#", q);
  var qs = url.substring(q + 1, hash === -1 ? url.length : hash);
  var parts = qs.split("&");
  var target = name.toLowerCase();
  for (var i = 0; i < parts.length; i++) {
    var eq = parts[i].indexOf("=");
    var k = (eq === -1 ? parts[i] : parts[i].substring(0, eq)).toLowerCase();
    if (k === target) {
      return eq === -1 ? "" : safeDecodeQuery(parts[i].substring(eq + 1));
    }
  }
  return "";
}

function getURLPath(url) {
  if (!url) return "/";
  var scheme = url.indexOf("://");
  var start = scheme === -1 ? 0 : url.indexOf("/", scheme + 3);
  if (start === -1) return "/";
  var q = url.indexOf("?", start);
  var h = url.indexOf("#", start);
  var end = url.length;
  if (q !== -1 && q < end) end = q;
  if (h !== -1 && h < end) end = h;
  return url.substring(start, end) || "/";
}

function isSpace(ch) {
  return ch === " " || ch === "\t" || ch === "\n" || ch === "\r";
}

// Ultra-fast O(n) balanced-brace extractor using ONLY native String.indexOf
// (avoids goja RegExp UTF-16->UTF-8 conversion overhead on large strings).
function extractBalancedObject(src, startIdx) {
  if (!src || startIdx < 0 || startIdx >= src.length || src.charAt(startIdx) !== "{") {
    return null;
  }
  var len = src.length;
  var depth = 1;
  var pos = startIdx + 1;
  var nextOpen = src.indexOf("{", pos);
  var nextClose = src.indexOf("}", pos);
  var nextQuote = src.indexOf('"', pos);

  while (depth > 0) {
    if (nextClose === -1) return null;

    // Pick earliest of nextOpen, nextClose, nextQuote.
    var minPos = nextClose;
    var kind = 2; // 1='{', 2='}', 3='"'
    if (nextOpen !== -1 && nextOpen < minPos) {
      minPos = nextOpen;
      kind = 1;
    }
    if (nextQuote !== -1 && nextQuote < minPos) {
      minPos = nextQuote;
      kind = 3;
    }

    if (kind === 3) {
      var q = minPos + 1;
      var closed = false;
      while (q < len) {
        var endQ = src.indexOf('"', q);
        if (endQ === -1) return null;
        var bs = 0;
        while (endQ - 1 - bs >= q && src.charAt(endQ - 1 - bs) === "\\") bs++;
        if ((bs & 1) === 0) {
          pos = endQ + 1;
          closed = true;
          break;
        }
        q = endQ + 1;
      }
      if (!closed) return null;
      nextQuote = src.indexOf('"', pos);
      if (nextOpen !== -1 && nextOpen < pos) nextOpen = src.indexOf("{", pos);
      if (nextClose < pos) nextClose = src.indexOf("}", pos);
    } else if (kind === 1) {
      depth++;
      nextOpen = src.indexOf("{", minPos + 1);
    } else {
      depth--;
      if (depth === 0) {
        return src.substring(startIdx, minPos + 1);
      }
      nextClose = src.indexOf("}", minPos + 1);
    }
  }
  return null;
}

// Locates the raw <script> block starting at '{' for any of the given assignment markers.
function findAssignedObjectBlock(html, markers) {
  for (var i = 0; i < markers.length; i++) {
    var m = markers[i];
    var pos = 0;
    while (pos < html.length) {
      var idx = html.indexOf(m, pos);
      if (idx === -1) break;
      var p = idx + m.length;
      while (p < html.length && isSpace(html.charAt(p))) p++;
      if (p < html.length && html.charAt(p) === "{") {
        var scriptEnd = html.indexOf("</script>", p);
        if (scriptEnd === -1) scriptEnd = html.length;
        return { block: html.substring(p, scriptEnd), start: p };
      }
      pos = idx + m.length;
    }
  }
  return null;
}

// Parses an assigned JSON object block safely. Returns { ok: bool, obj: Object|null, raw: string }.
function parseAssignedBlock(entry, fullHTML) {
  if (!entry || !entry.block) return { ok: false, obj: null, raw: "" };
  var block = entry.block;
  var trimmed = block.trim();
  if (trimmed.length >= 2 && trimmed.charAt(trimmed.length - 1) === ";") {
    trimmed = trimmed.substring(0, trimmed.length - 1).trim();
  }
  if (trimmed.length >= 2 && trimmed.charAt(0) === "{" && trimmed.charAt(trimmed.length - 1) === "}") {
    try {
      return { ok: true, obj: JSON.parse(trimmed), raw: trimmed };
    } catch (e) {
      // Fall through to balanced-brace extraction (e.g., trailing statements in same <script>).
    }
  }
  var balanced = extractBalancedObject(block, 0);
  if (!balanced && fullHTML) {
    var winEnd = entry.start + FULL_PARSE_MAX_BYTES;
    if (winEnd > fullHTML.length) winEnd = fullHTML.length;
    balanced = extractBalancedObject(fullHTML.substring(entry.start, winEnd), 0);
  }
  if (!balanced) return { ok: false, obj: null, raw: "" };
  try {
    return { ok: true, obj: JSON.parse(balanced), raw: balanced };
  } catch (e2) {
    return { ok: false, obj: null, raw: "" };
  }
}

function extractText(node) {
  if (!node) return "";
  if (typeof node === "string") return node;
  if (typeof node.simpleText === "string") return node.simpleText;
  if (typeof node.content === "string") return node.content;
  if (Array.isArray(node.runs)) {
    var parts = [];
    for (var i = 0; i < node.runs.length; i++) {
      if (node.runs[i] && typeof node.runs[i].text === "string") {
        parts.push(node.runs[i].text);
      }
    }
    return parts.join("");
  }
  return "";
}

function formatDurationSeconds(secStr) {
  var total = parseInt(secStr, 10);
  if (!total || total <= 0) return "";
  var h = Math.floor(total / 3600);
  var m = Math.floor((total % 3600) / 60);
  var s = total % 60;
  var ss = s < 10 ? "0" + s : String(s);
  if (h > 0) {
    var mm = m < 10 ? "0" + m : String(m);
    return h + ":" + mm + ":" + ss;
  }
  return m + ":" + ss;
}

function formatViewCount(rawCount) {
  var n = parseInt(rawCount, 10);
  if (!n || n <= 0) return "";
  var s = String(n);
  var out = "";
  for (var i = 0; i < s.length; i++) {
    if (i > 0 && (s.length - i) % 3 === 0) out += ",";
    out += s.charAt(i);
  }
  return out + " views";
}

function videoFromRenderer(r, isReel) {
  if (!r || typeof r !== "object") return null;
  var id = r.videoId;
  if (!isValidVideoID(id)) return null;
  var title = extractText(r.title) || extractText(r.headline);
  if (!title) return null;

  var channel = extractText(r.ownerText) || extractText(r.longBylineText) || extractText(r.shortBylineText);
  var channelPath = "";
  var byline = r.ownerText || r.longBylineText || r.shortBylineText;
  if (byline && Array.isArray(byline.runs) && byline.runs[0] &&
      byline.runs[0].navigationEndpoint &&
      byline.runs[0].navigationEndpoint.browseEndpoint &&
      byline.runs[0].navigationEndpoint.browseEndpoint.canonicalBaseUrl) {
    channelPath = byline.runs[0].navigationEndpoint.browseEndpoint.canonicalBaseUrl;
  }

  var views = extractText(r.shortViewCountText) || extractText(r.viewCountText);
  var published = extractText(r.publishedTimeText);
  var duration = extractText(r.lengthText) || (isReel ? "Short" : "");

  return {
    id: id,
    title: title,
    channel: channel,
    channelURL: safeChannelURL(channelPath),
    views: views,
    published: published,
    duration: duration
  };
}

function videoFromLockup(r) {
  if (!r || typeof r !== "object") return null;
  var id = r.contentId;
  if (!isValidVideoID(id)) return null;
  var meta = r.metadata && r.metadata.lockupMetadataViewModel;
  if (!meta) return null;
  var title = extractText(meta.title);
  if (!title) return null;

  var channel = "";
  var views = "";
  var published = "";
  var rows = meta.metadata && meta.metadata.contentMetadataViewModel &&
             meta.metadata.contentMetadataViewModel.metadataRows;
  if (Array.isArray(rows)) {
    if (rows[0] && Array.isArray(rows[0].metadataParts) && rows[0].metadataParts[0]) {
      channel = extractText(rows[0].metadataParts[0].text);
    }
    if (rows[1] && Array.isArray(rows[1].metadataParts)) {
      if (rows[1].metadataParts[0]) views = extractText(rows[1].metadataParts[0].text);
      if (rows[1].metadataParts[1]) published = extractText(rows[1].metadataParts[1].text);
    }
  }

  var duration = "";
  var overlays = r.contentImage && r.contentImage.thumbnailViewModel && r.contentImage.thumbnailViewModel.overlays;
  if (Array.isArray(overlays)) {
    for (var i = 0; i < overlays.length; i++) {
      var badges = overlays[i] && overlays[i].thumbnailOverlayBadgeViewModel &&
                   overlays[i].thumbnailOverlayBadgeViewModel.thumbnailBadges;
      if (Array.isArray(badges) && badges[0] && badges[0].thumbnailBadgeViewModel &&
          typeof badges[0].thumbnailBadgeViewModel.text === "string") {
        duration = badges[0].thumbnailBadgeViewModel.text;
        break;
      }
    }
  }

  return {
    id: id,
    title: title,
    channel: channel,
    channelURL: "",
    views: views,
    published: published,
    duration: duration
  };
}

// Recursive walk over parsed JSON object (bounded depth & count).
function collectVideosFromObject(root, maxCount) {
  var videos = [];
  var seen = {};
  var stack = [{ node: root, depth: 0 }];

  function pushVideo(v) {
    if (!v || seen.hasOwnProperty(v.id)) return;
    seen[v.id] = 1;
    videos.push(v);
  }

  while (stack.length > 0 && videos.length < maxCount) {
    var cur = stack.pop();
    var node = cur.node;
    if (!node || typeof node !== "object" || cur.depth > 28) continue;

    if (Array.isArray(node)) {
      for (var i = node.length - 1; i >= 0; i--) {
        if (node[i] && typeof node[i] === "object") {
          stack.push({ node: node[i], depth: cur.depth + 1 });
        }
      }
      continue;
    }

    if (node.videoRenderer) {
      pushVideo(videoFromRenderer(node.videoRenderer, false));
      continue;
    }
    if (node.gridVideoRenderer) {
      pushVideo(videoFromRenderer(node.gridVideoRenderer, false));
      continue;
    }
    if (node.compactVideoRenderer) {
      pushVideo(videoFromRenderer(node.compactVideoRenderer, false));
      continue;
    }
    if (node.reelItemRenderer) {
      pushVideo(videoFromRenderer(node.reelItemRenderer, true));
      continue;
    }
    if (node.lockupViewModel) {
      pushVideo(videoFromLockup(node.lockupViewModel));
      continue;
    }
    if (node.richItemRenderer && node.richItemRenderer.content) {
      stack.push({ node: node.richItemRenderer.content, depth: cur.depth + 1 });
      continue;
    }

    var keys = Object.keys(node);
    for (var k = keys.length - 1; k >= 0; k--) {
      var val = node[keys[k]];
      if (val && typeof val === "object") {
        stack.push({ node: val, depth: cur.depth + 1 });
      }
    }
  }
  return videos;
}

// Fast targeted extraction for huge (>250KB) live ytInitialData blocks.
// Slices a bounded window around each renderer sub-object so goja never scans
// the entire 950KB blob per regex exec.
function extractSubObjectsByKey(raw, keyLiteral, maxCount) {
  var results = [];
  var pos = 0;
  var rawLen = raw.length;
  var needle = '"' + keyLiteral + '":{';
  while (pos < rawLen && results.length < maxCount) {
    var idx = raw.indexOf(needle, pos);
    if (idx === -1) break;
    var objStart = idx + needle.length - 1;
    var winEnd = objStart + 24576;
    if (winEnd > rawLen) winEnd = rawLen;
    var sub = extractBalancedObject(raw.substring(objStart, winEnd), 0);
    if (!sub && winEnd < rawLen) {
      winEnd = objStart + 65536;
      if (winEnd > rawLen) winEnd = rawLen;
      sub = extractBalancedObject(raw.substring(objStart, winEnd), 0);
    }
    if (!sub) {
      pos = objStart + 1;
      continue;
    }
    try {
      results.push(JSON.parse(sub));
    } catch (e) {
      // Skip malformed sub-object.
    }
    pos = objStart + sub.length;
  }
  return results;
}

function collectVideosFromLargeRaw(raw, maxCount) {
  var videos = [];
  var seen = {};
  var specs = [
    { key: "videoRenderer", type: "std" },
    { key: "gridVideoRenderer", type: "std" },
    { key: "compactVideoRenderer", type: "std" },
    { key: "lockupViewModel", type: "lockup" },
    { key: "reelItemRenderer", type: "reel" }
  ];

  for (var s = 0; s < specs.length && videos.length < maxCount; s++) {
    var spec = specs[s];
    var objs = extractSubObjectsByKey(raw, spec.key, maxCount - videos.length + 6);
    for (var i = 0; i < objs.length && videos.length < maxCount; i++) {
      var v = spec.type === "lockup"
        ? videoFromLockup(objs[i])
        : videoFromRenderer(objs[i], spec.type === "reel");
      if (v && !seen.hasOwnProperty(v.id)) {
        seen[v.id] = 1;
        videos.push(v);
      }
    }
  }
  return videos;
}

function findPrimaryAndSecondaryInfo(root) {
  var out = { primary: null, secondary: null };
  var stack = [{ node: root, depth: 0 }];
  while (stack.length > 0 && (!out.primary || !out.secondary)) {
    var cur = stack.pop();
    var node = cur.node;
    if (!node || typeof node !== "object" || cur.depth > 20) continue;
    if (Array.isArray(node)) {
      for (var i = node.length - 1; i >= 0; i--) {
        if (node[i] && typeof node[i] === "object") {
          stack.push({ node: node[i], depth: cur.depth + 1 });
        }
      }
      continue;
    }
    if (!out.primary && node.videoPrimaryInfoRenderer) {
      out.primary = node.videoPrimaryInfoRenderer;
    }
    if (!out.secondary && node.videoSecondaryInfoRenderer) {
      out.secondary = node.videoSecondaryInfoRenderer;
    }
    var keys = Object.keys(node);
    for (var k = keys.length - 1; k >= 0; k--) {
      var val = node[keys[k]];
      if (val && typeof val === "object") {
        stack.push({ node: val, depth: cur.depth + 1 });
      }
    }
  }
  return out;
}

function renderHeader(query) {
  return [
    '<header class="yt-header">',
    '<a class="yt-brand" href="https://www.youtube.com/">&#9654; YouTube</a>',
    '<form class="yt-search" action="https://www.youtube.com/results" method="GET">',
    '<input type="text" name="search_query" value="' + escapeHTML(query) + '" placeholder="Search YouTube...">',
    '<input type="submit" value="Search">',
    '</form>',
    '</header>',
    '<nav class="yt-cats"><a href="https://www.youtube.com/feed/trending">Trending</a><a href="https://www.youtube.com/results?search_query=music">Music</a><a href="https://www.youtube.com/results?search_query=gaming">Gaming</a><a href="https://www.youtube.com/results?search_query=tech">Tech</a><a href="https://www.youtube.com/results?search_query=news">News</a></nav>'
  ].join("");
}

function renderVideoCard(v) {
  var watchURL = "https://www.youtube.com/watch?v=" + v.id;
  var thumbURL = "https://i.ytimg.com/vi/" + v.id + "/hqdefault.jpg";
  var safeTitle = escapeHTML(v.title);
  var metaParts = [];
  if (v.channel) {
    if (v.channelURL) {
      metaParts.push('<a href="' + escapeHTML(v.channelURL) + '">' + escapeHTML(v.channel) + '</a>');
    } else {
      metaParts.push(escapeHTML(v.channel));
    }
  }
  if (v.views) metaParts.push(escapeHTML(v.views));
  if (v.published) metaParts.push(escapeHTML(v.published));
  var durHTML = v.duration ? '<span class="yt-dur">' + escapeHTML(v.duration) + '</span>' : "";

  return [
    '<article class="yt-card">',
    '<a href="' + watchURL + '"><img class="yt-thumb" src="' + thumbURL + '" width="320" height="180" alt="' + safeTitle + '"></a>',
    '<h3 class="yt-title"><a href="' + watchURL + '">' + safeTitle + '</a>' + durHTML + '</h3>',
    '<p class="yt-meta">' + metaParts.join(" &middot; ") + '</p>',
    '</article>'
  ].join("");
}

function wrapPage(title, query, bodyHTML) {
  return [
    '<!doctype html><html lang="en" data-cobalt-youtube="1"><head><meta charset="utf-8">',
    '<title>' + escapeHTML(title) + '</title>',
    '<style>' + YT_STYLE + '</style>',
    '</head><body>',
    renderHeader(query),
    '<main class="yt-main">',
    bodyHTML,
    '</main></body></html>'
  ].join("");
}

function renderFeedPage(url, query, videos) {
  var pageTitle = query ? (query + " - YouTube") : "YouTube";
  var body = "";
  if (videos.length === 0) {
    body = [
      '<section class="yt-empty">',
      '<h2>YouTube Search</h2>',
      '<p>No feed items were returned for this view. Use the search bar above to browse YouTube ad-free.</p>',
      '</section>'
    ].join("");
  } else {
    var heading = query ? ('Results for "' + escapeHTML(query) + '"') : "Videos";
    var cards = [];
    for (var i = 0; i < videos.length; i++) {
      cards.push(renderVideoCard(videos[i]));
    }
    body = '<h1 class="yt-heading">' + heading + '</h1><section class="yt-grid">' + cards.join("") + '</section>';
  }
  return wrapPage(pageTitle, query, body);
}

function renderWatchPage(videoID, details, related) {
  var title = details.title || ("Video " + videoID);
  var thumbURL = "https://i.ytimg.com/vi/" + videoID + "/hqdefault.jpg";
  var safeTitle = escapeHTML(title);
  var playURL = "https://www.youtube.com/watch?v=" + videoID;

  var metaParts = [];
  if (details.channel) {
    if (details.channelURL) {
      metaParts.push('<a href="' + escapeHTML(details.channelURL) + '">' + escapeHTML(details.channel) + '</a>');
    } else {
      metaParts.push(escapeHTML(details.channel));
    }
  }
  if (details.views) metaParts.push(escapeHTML(details.views));
  if (details.date) metaParts.push(escapeHTML(details.date));
  if (details.duration) metaParts.push(escapeHTML(details.duration));

  var desc = details.description || "";
  if (desc.length > 600) {
    desc = desc.substring(0, 597) + "...";
  }

  var hero = [
    '<section class="yt-watch-hero">',
    '<video class="yt-player" width="640" height="360" poster="' + thumbURL + '" data-cobalt-play="' + playURL + '"></video>',
    '<button class="yt-play" type="button" data-cobalt-play="' + playURL + '">&#9654; Play in Native Player (mpv)</button>',
    '<h1>' + safeTitle + '</h1>',
    '<p class="yt-meta">' + metaParts.join(" &middot; ") + '</p>',
    desc ? ('<p class="yt-desc">' + escapeHTML(desc) + '</p>') : '',
    '</section>'
  ].join("");

  var relHTML = "";
  if (related.length > 0) {
    var cards = [];
    for (var i = 0; i < related.length; i++) {
      cards.push(renderVideoCard(related[i]));
    }
    relHTML = '<h2 class="yt-heading">Related Videos</h2><section class="yt-grid">' + cards.join("") + '</section>';
  }

  return wrapPage(title + " - YouTube", "", hero + relHTML);
}

cobalt.registerHook("onDOM", function (doc) {
  var html = doc.html || "";
  if (!html) return;
  if (html.indexOf('data-cobalt-youtube="1"') !== -1) return;

  var url = doc.url || "";
  var path = getURLPath(url).toLowerCase();
  var isWatch = path === "/watch" || path.indexOf("/watch/") === 0;
  var query = getURLQueryParam(url, "search_query");

  var dataEntry = findAssignedObjectBlock(html, DATA_MARKERS);
  var playerEntry = isWatch ? findAssignedObjectBlock(html, PLAYER_MARKERS) : null;
  if (!dataEntry && !playerEntry) return;

  // Watch page flow: combine ytInitialPlayerResponse + ytInitialData.
  if (isWatch) {
    var playerParsed = playerEntry ? parseAssignedBlock(playerEntry, html) : { ok: false, obj: null, raw: "" };
    var dataParsed = null;
    var dataLargeRaw = null;
    if (dataEntry) {
      if (dataEntry.block.length <= FULL_PARSE_MAX_BYTES) {
        dataParsed = parseAssignedBlock(dataEntry, html);
      } else {
        // Large live watch ytInitialData: verify it looks like a JSON object without 550KB full parse.
        var trimmedEnd = dataEntry.block.trim();
        if (trimmedEnd.charAt(trimmedEnd.length - 1) === ";") {
          trimmedEnd = trimmedEnd.substring(0, trimmedEnd.length - 1).trim();
        }
        if (trimmedEnd.charAt(0) === "{" && trimmedEnd.charAt(trimmedEnd.length - 1) === "}") {
          dataLargeRaw = trimmedEnd;
        } else {
          dataParsed = parseAssignedBlock(dataEntry, html);
        }
      }
    }

    if (!playerParsed.ok && !dataLargeRaw && (!dataParsed || !dataParsed.ok)) {
      return; // Malformed / unparseable JSON -> leave original HTML untouched.
    }

    var watchID = getURLQueryParam(url, "v");
    var details = { title: "", channel: "", channelURL: "", views: "", date: "", duration: "", description: "" };

    if (playerParsed.ok && playerParsed.obj && playerParsed.obj.videoDetails) {
      var vd = playerParsed.obj.videoDetails;
      if (!isValidVideoID(watchID) && isValidVideoID(vd.videoId)) {
        watchID = vd.videoId;
      }
      details.title = vd.title || "";
      details.channel = vd.author || "";
      details.views = formatViewCount(vd.viewCount);
      details.duration = formatDurationSeconds(vd.lengthSeconds);
      details.description = vd.shortDescription || "";
    }

    var primary = null;
    var secondary = null;
    var related = [];
    if (dataParsed && dataParsed.ok && dataParsed.obj) {
      var ps = findPrimaryAndSecondaryInfo(dataParsed.obj);
      primary = ps.primary;
      secondary = ps.secondary;
      related = collectVideosFromObject(dataParsed.obj, MAX_RELATED_VIDEOS);
    } else if (dataLargeRaw) {
      var pArr = extractSubObjectsByKey(dataLargeRaw, "videoPrimaryInfoRenderer", 1);
      var sArr = extractSubObjectsByKey(dataLargeRaw, "videoSecondaryInfoRenderer", 1);
      if (pArr.length > 0) primary = pArr[0];
      if (sArr.length > 0) secondary = sArr[0];
      related = collectVideosFromLargeRaw(dataLargeRaw, MAX_RELATED_VIDEOS);
    }

    if (primary) {
      if (!details.title) details.title = extractText(primary.title);
      if (!details.views && primary.viewCount && primary.viewCount.videoViewCountRenderer) {
        details.views = extractText(primary.viewCount.videoViewCountRenderer.viewCount) ||
                        extractText(primary.viewCount.videoViewCountRenderer.shortViewCount);
      }
      if (!details.date) details.date = extractText(primary.dateText);
    }
    if (secondary) {
      if (!details.channel && secondary.owner && secondary.owner.videoOwnerRenderer) {
        details.channel = extractText(secondary.owner.videoOwnerRenderer.title);
      }
      if (!details.description) {
        details.description = extractText(secondary.attributedDescription) || extractText(secondary.description);
      }
    }

    if (!isValidVideoID(watchID)) {
      return;
    }

    // Filter out the currently watched video from related cards.
    var filteredRelated = [];
    for (var ri = 0; ri < related.length; ri++) {
      if (related[ri].id !== watchID) filteredRelated.push(related[ri]);
    }

    doc.html = renderWatchPage(watchID, details, filteredRelated);
    doc.metadata["youtube_native"] = "active";
    doc.metadata["youtube_native_mode"] = "watch";
    doc.metadata["youtube_native_videos"] = String(filteredRelated.length);
    return;
  }

  // Home / Search / Channel feed flow.
  if (!dataEntry) return;
  var videos = [];
  if (dataEntry.block.length <= FULL_PARSE_MAX_BYTES) {
    var parsed = parseAssignedBlock(dataEntry, html);
    if (!parsed.ok || !parsed.obj) {
      return; // Malformed JSON -> leave original HTML untouched.
    }
    videos = collectVideosFromObject(parsed.obj, MAX_FEED_VIDEOS);
  } else {
    var trimmed = dataEntry.block.trim();
    if (trimmed.charAt(trimmed.length - 1) === ";") {
      trimmed = trimmed.substring(0, trimmed.length - 1).trim();
    }
    if (trimmed.charAt(0) !== "{" || trimmed.charAt(trimmed.length - 1) !== "}") {
      var fallback = parseAssignedBlock(dataEntry, html);
      if (!fallback.ok || !fallback.obj) return;
      videos = collectVideosFromObject(fallback.obj, MAX_FEED_VIDEOS);
    } else {
      videos = collectVideosFromLargeRaw(trimmed, MAX_FEED_VIDEOS);
    }
  }

  doc.html = renderFeedPage(url, query, videos);
  doc.metadata["youtube_native"] = "active";
  doc.metadata["youtube_native_mode"] = query ? "search" : "home";
  doc.metadata["youtube_native_videos"] = String(videos.length);
});
