cobalt.registerHook("onDOM", function (doc) {
  var html = doc.html || "";
  var start = html.indexOf("<aside");
  var guard = 0;
  while (start !== -1 && guard++ < 20) {
    var end = html.indexOf("</aside>", start);
    if (end === -1) break;
    html = html.substring(0, start) + html.substring(end + 8);
    start = html.indexOf("<aside");
  }
  if (html !== doc.html) doc.replaceHTML(doc.html, html);
  doc.metadata["reader_mode"] = "active";
});
