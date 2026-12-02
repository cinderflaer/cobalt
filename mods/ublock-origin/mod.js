// Complementary hook: counts blocked-looking requests via light heuristics.
// Main filtering is done by the filter engine using filters.txt.
cobalt.registerHook("onRequest", function (req) {
  var u = req.url;
  if (u.indexOf("/adserver/") !== -1 || u.indexOf("/beacon/ad") !== -1) {
    req.block();
    var n = parseInt(cobalt.storage.get("blocked_count") || "0", 10) || 0;
    cobalt.storage.set("blocked_count", String(n + 1));
  }
});
