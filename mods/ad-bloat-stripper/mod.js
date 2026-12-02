var PATTERNS = [
  "doubleclick.net", "googlesyndication.com", "googletagmanager.com", "google-analytics.com",
  "googleadservices.com", "adservice.google.", "taboola.com", "outbrain.com", "amazon-adsystem.com",
  "adnxs.com", "criteo.com", "criteo.net", "connect.facebook.net", "hotjar.com", "scorecardresearch.com",
  "quantserve.com", "moatads.com", "rubiconproject.com", "pubmatic.com", "openx.net", "adsrvr.org"
];
cobalt.registerHook("onRequest", function (req) {
  var url = req.url;
  for (var i = 0; i < PATTERNS.length; i++) {
    if (url.indexOf(PATTERNS[i]) !== -1) {
      req.block();
      req.addPoisonAction("ad-bloat-stripper: blocked " + url);
      var n = parseInt(cobalt.storage.get("blocked_count") || "0", 10) || 0;
      cobalt.storage.set("blocked_count", String(n + 1));
      return;
    }
  }
});
