var DECOYS = {
  utm_source: ["cobalt_newsletter", "cobalt_feed", "cobalt_digest"],
  utm_medium: ["email", "social", "referral"],
  utm_campaign: ["cobalt_spring", "cobalt_launch", "cobalt_noise"],
  utm_term: ["decoy_term", "cobalt_term"],
  utm_content: ["decoy_a", "decoy_b"],
  fbclid: ["IwAR_decoy_"], gclid: ["Cj0K_decoy_"], msclkid: ["decoy"],
  mc_cid: ["decoy"], mc_eid: ["decoy"], igshid: ["decoy"], yclid: ["decoy"]
};
var counter = 0;
function rnd() {
  counter++;
  return (Math.floor(Math.random() * 1e9) + counter).toString(36);
}
cobalt.registerHook("onRequest", function (req) {
  var url = req.url;
  var q = url.indexOf("?");
  var changed = false;
  if (q !== -1) {
    var hash = url.indexOf("#", q);
    var tail = hash === -1 ? "" : url.substring(hash);
    var query = url.substring(q + 1, hash === -1 ? url.length : hash);
    var parts = query.split("&");
    for (var i = 0; i < parts.length; i++) {
      var eq = parts[i].indexOf("=");
      var key = eq === -1 ? parts[i] : parts[i].substring(0, eq);
      var d = DECOYS.hasOwnProperty(key) ? DECOYS[key] : null;
      if (d) {
        var v = d[counter % d.length];
        if (key === "fbclid" || key === "gclid") v += rnd(); else if (d.length === 1) v += rnd();
        parts[i] = key + "=" + v;
        changed = true;
      }
    }
    if (changed) {
      var np = url.substring(0, q) + "?" + parts.join("&") + tail;
      req.addPoisonAction("poison-boost: rewrote tracking params on " + url);
      req.redirect(np);
    }
  }
  req.setHeader("X-Cobalt-Poison", "active");
  req.setHeader("Sec-GPC", "1");
  var n = parseInt(cobalt.storage.get("poisoned_count") || "0", 10) || 0;
  cobalt.storage.set("poisoned_count", String(n + 1));
});
