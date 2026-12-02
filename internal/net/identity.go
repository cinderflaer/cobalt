// Package net implements Cobalt's Firefox-masquerading, fast-fetching network stack.
package net

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

// ResourceKind classifies a request for header selection.
type ResourceKind int

const (
	ResourceDocument ResourceKind = iota
	ResourceStylesheet
	ResourceImage
	ResourceScript
	ResourceOther
)

const (
	acceptDocument   = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	acceptStylesheet = "text/css,*/*;q=0.1"
	acceptImage      = "image/avif,image/webp,image/png,image/svg+xml,image/*;q=0.8,*/*;q=0.5"
	acceptAny        = "*/*"
)

// DetectResourceKind infers the resource kind from Accept hints, URL extension
// and whether the request is a subresource.
func DetectResourceKind(req *types.FetchRequest) ResourceKind {
	if req == nil {
		return ResourceDocument
	}
	accept := req.Accept
	if accept == "" && req.Headers != nil {
		accept = req.Headers.Get("Accept")
	}
	la := strings.ToLower(accept)
	switch {
	case strings.Contains(la, "text/html"):
		return ResourceDocument
	case strings.Contains(la, "text/css"):
		return ResourceStylesheet
	case strings.HasPrefix(la, "image/"):
		return ResourceImage
	}
	if u, err := url.Parse(req.URL); err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".css":
			return ResourceStylesheet
		case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".svg", ".ico", ".bmp":
			return ResourceImage
		case ".js", ".mjs":
			return ResourceScript
		}
	}
	if req.IsSubresource {
		return ResourceOther
	}
	return ResourceDocument
}

// FirefoxHeaderOrder returns the Firefox 133 header ordering for kind.
func FirefoxHeaderOrder(kind ResourceKind) []string {
	switch kind {
	case ResourceDocument:
		return []string{"Host", "User-Agent", "Accept", "Accept-Language", "Accept-Encoding", "Referer",
			"Content-Type", "Content-Length", "DNT", "Sec-GPC", "Connection", "Cookie",
			"Upgrade-Insecure-Requests", "Sec-Fetch-Dest", "Sec-Fetch-Mode", "Sec-Fetch-Site",
			"Sec-Fetch-User", "Priority"}
	default:
		return []string{"Host", "User-Agent", "Accept", "Accept-Language", "Accept-Encoding", "Referer",
			"Content-Type", "Content-Length", "DNT", "Sec-GPC", "Connection", "Cookie",
			"Sec-Fetch-Dest", "Sec-Fetch-Mode", "Sec-Fetch-Site", "Priority"}
	}
}

// SecFetchSite computes the Sec-Fetch-Site value for targetURL given referer.
func SecFetchSite(targetURL, referer string) string {
	if referer == "" {
		return "none"
	}
	t, err1 := url.Parse(targetURL)
	r, err2 := url.Parse(referer)
	if err1 != nil || err2 != nil || t.Host == "" || r.Host == "" {
		return "cross-site"
	}
	if strings.EqualFold(t.Scheme, r.Scheme) && strings.EqualFold(t.Host, r.Host) {
		return "same-origin"
	}
	if siteOf(t.Hostname()) == siteOf(r.Hostname()) {
		return "same-site"
	}
	return "cross-site"
}

// siteOf returns eTLD+1 of host, falling back to the host itself (IPs, localhost).
func siteOf(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return ""
	}
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d
	}
	return host
}

// ApplyFirefoxHeaders sets authentic Firefox 133 request headers on httpReq.
func ApplyFirefoxHeaders(httpReq *http.Request, id types.FirefoxIdentity, kind ResourceKind, targetURL, referer string) {
	if httpReq.Header == nil {
		httpReq.Header = make(http.Header)
	}
	h := httpReq.Header
	ua := id.UserAgent
	if ua == "" {
		ua = config.DefaultFirefoxUA
	}
	lang := id.AcceptLanguage
	if lang == "" {
		lang = config.DefaultFirefoxAcceptLanguage
	}
	enc := id.AcceptEncoding
	if enc == "" {
		enc = config.DefaultFirefoxAcceptEncoding
	}
	h.Set("User-Agent", ua)
	switch kind {
	case ResourceDocument:
		h.Set("Accept", acceptDocument)
	case ResourceStylesheet:
		h.Set("Accept", acceptStylesheet)
	case ResourceImage:
		h.Set("Accept", acceptImage)
	default:
		h.Set("Accept", acceptAny)
	}
	h.Set("Accept-Language", lang)
	h.Set("Accept-Encoding", enc)
	if referer != "" {
		h.Set("Referer", referer)
	}
	if id.DoNotTrack != "" {
		h.Set("DNT", id.DoNotTrack)
	}
	if id.SecGPC != "" {
		h.Set("Sec-GPC", id.SecGPC)
	}
	h.Set("Connection", "keep-alive")
	site := SecFetchSite(targetURL, referer)
	switch kind {
	case ResourceDocument:
		h.Set("Upgrade-Insecure-Requests", "1")
		h.Set("Sec-Fetch-Dest", "document")
		h.Set("Sec-Fetch-Mode", "navigate")
		h.Set("Sec-Fetch-Site", site)
		h.Set("Sec-Fetch-User", "?1")
		h.Set("Priority", "u=0, i")
	case ResourceStylesheet:
		h.Set("Sec-Fetch-Dest", "style")
		h.Set("Sec-Fetch-Mode", "no-cors")
		h.Set("Sec-Fetch-Site", site)
		h.Set("Priority", "u=2")
	case ResourceImage:
		h.Set("Sec-Fetch-Dest", "image")
		h.Set("Sec-Fetch-Mode", "no-cors")
		h.Set("Sec-Fetch-Site", site)
		h.Set("Priority", "u=5, i")
	case ResourceScript:
		h.Set("Sec-Fetch-Dest", "script")
		h.Set("Sec-Fetch-Mode", "no-cors")
		h.Set("Sec-Fetch-Site", site)
		h.Set("Priority", "u=2")
	default:
		h.Set("Sec-Fetch-Dest", "empty")
		h.Set("Sec-Fetch-Mode", "cors")
		h.Set("Sec-Fetch-Site", site)
		h.Set("Priority", "u=4")
	}
}
