// Customize: edit PARAMS (name -> decoy values), TRACKER_HOSTS, TRACKER_COOKIES.
var PARAMS = {
  utm_source: ["cobalt_newsletter", "cobalt_feed", "cobalt_digest"],
  utm_medium: ["email", "social", "referral"],
  utm_campaign: ["cobalt_spring", "cobalt_launch", "cobalt_noise"],
  utm_term: ["decoy_term", "cobalt_term"],
  utm_content: ["decoy_a", "decoy_b"],
  fbclid: ["IwAR_decoy_"], gclid: ["Cj0K_decoy_"], msclkid: ["decoy_"],
  mc_cid: ["decoy_"], mc_eid: ["decoy_"], igshid: ["decoy_"], yclid: ["decoy_"],
  ttclid: ["decoy_"], twclid: ["decoy_"], _ga: ["GA1.2.decoy."], _gl: ["1*decoy*"]
};
var TRACKER_HOSTS = ["google-analytics.com", "doubleclick.net", "facebook.com/tr", "bat.bing.com",
  "clarity.ms", "analytics.tiktok.com", "scorecardresearch.com", "hotjar.com"];
var TRACKER_COOKIES = ["_ga", "_gid", "_fbp", "IDE", "MUID", "_gcl_au"];
var PERSONAS = ["cohort-a", "cohort-b", "cohort-c", "cohort-d"];
var counter = 0;

function rnd() {
  counter++;
  return (Math.floor(Math.random() * 1e9) + counter).toString(36);
}
function bump(key) {
  var n = parseInt(cobalt.storage.get(key) || "0", 10) || 0;
  cobalt.storage.set(key, String(n + 1));
  var t = parseInt(cobalt.storage.get("poisoned_total") || "0", 10) || 0;
  cobalt.storage.set("poisoned_total", String(t + 1));
}

cobalt.registerHook("onRequest", function (req) {
  var url = req.url;
  var q = url.indexOf("?");
  if (q !== -1) {
    var hash = url.indexOf("#", q);
    var tail = hash === -1 ? "" : url.substring(hash);
    var parts = url.substring(q + 1, hash === -1 ? url.length : hash).split("&");
    var changed = false;
    for (var i = 0; i < parts.length; i++) {
      var eq = parts[i].indexOf("=");
      var key = eq === -1 ? parts[i] : parts[i].substring(0, eq);
      if (PARAMS.hasOwnProperty(key)) {
        var d = PARAMS[key];
        var v = d[counter++ % d.length];
        if (d.length === 1) v += rnd();
        parts[i] = key + "=" + v;
        changed = true;
      }
    }
    if (changed) {
      bump("poisoned_params");
      req.addPoisonAction("data-poisoning: rewrote tracking params on " + url);
      url = url.substring(0, q) + "?" + parts.join("&") + tail;
      req.redirect(url);
    }
  }
  for (var j = 0; j < TRACKER_HOSTS.length; j++) {
    if (url.indexOf(TRACKER_HOSTS[j]) !== -1) {
      req.setHeader("X-Cobalt-Persona", PERSONAS[counter++ % PERSONAS.length]);
      req.deleteHeader("Cookie");
      bump("poisoned_beacons");
      req.addPoisonAction("data-poisoning: spoofed beacon " + url);
      break;
    }
  }
  req.setHeader("X-Cobalt-Poison", "active");
  req.setHeader("Sec-GPC", "1");
});

cobalt.registerHook("onResponse", function (res) {
  var sc = res.getHeader("Set-Cookie");
  if (!sc) return;
  for (var i = 0; i < TRACKER_COOKIES.length; i++) {
    if (sc.indexOf(TRACKER_COOKIES[i] + "=") === 0) {
      res.setHeader("Set-Cookie", TRACKER_COOKIES[i] + "=decoy" + rnd() + "; Path=/; SameSite=Lax");
      bump("poisoned_cookies");
      return;
    }
  }
});
