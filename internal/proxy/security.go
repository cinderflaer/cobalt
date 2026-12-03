package proxy

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/cinderflaer/cobalt/internal/poison"
)

// WHATWG Fetch bad-ports list plus common internal database/admin service ports
// that a web browser proxy must never tunnel or forward to.
var unsafePorts = map[int]struct{}{
	1: {}, 7: {}, 9: {}, 11: {}, 13: {}, 15: {}, 17: {}, 19: {}, 20: {}, 21: {},
	22: {}, 23: {}, 25: {}, 37: {}, 42: {}, 43: {}, 53: {}, 69: {}, 77: {}, 79: {},
	87: {}, 95: {}, 101: {}, 102: {}, 103: {}, 104: {}, 109: {}, 110: {}, 111: {},
	113: {}, 115: {}, 117: {}, 119: {}, 123: {}, 135: {}, 137: {}, 139: {}, 143: {},
	161: {}, 179: {}, 389: {}, 427: {}, 445: {}, 465: {}, 512: {}, 513: {}, 514: {},
	515: {}, 526: {}, 530: {}, 531: {}, 532: {}, 540: {}, 548: {}, 554: {}, 556: {},
	563: {}, 587: {}, 601: {}, 636: {}, 989: {}, 990: {}, 993: {}, 995: {},
	1719: {}, 1720: {}, 1723: {}, 2049: {}, 2375: {}, 2376: {}, 3306: {}, 3659: {},
	4045: {}, 5060: {}, 5061: {}, 5432: {}, 6000: {}, 6379: {}, 6566: {},
	6665: {}, 6666: {}, 6667: {}, 6668: {}, 6669: {}, 6697: {}, 9200: {},
	10080: {}, 11211: {}, 27017: {},
}

// Standard RFC 9110 hop-by-hop headers stripped when forwarding requests/responses.
var hopByHopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Proxy-Connection",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

// Chromium/WebKit Client Hints headers stripped so upstream sees a pure Firefox 133 profile.
var clientHintHeaders = []string{
	"Sec-Ch-Ua",
	"Sec-Ch-Ua-Arch",
	"Sec-Ch-Ua-Bitness",
	"Sec-Ch-Ua-Full-Version",
	"Sec-Ch-Ua-Full-Version-List",
	"Sec-Ch-Ua-Mobile",
	"Sec-Ch-Ua-Model",
	"Sec-Ch-Ua-Platform",
	"Sec-Ch-Ua-Platform-Version",
	"Sec-Ch-Ua-Wow64",
}

// Benign 1x1 transparent GIF returned for blocked image requests so WebKit never
// shows broken-image icons.
var blockedGIF1x1 = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00, 0x80, 0x00,
	0x00, 0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0x21, 0xf9, 0x04, 0x01, 0x00,
	0x00, 0x00, 0x00, 0x2c, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00,
	0x00, 0x02, 0x02, 0x44, 0x01, 0x00, 0x3b,
}

// loopbackListener wraps a net.Listener and immediately closes any accepted
// connection whose RemoteAddr is not a loopback address (127.0.0.0/8 or ::1).
type loopbackListener struct {
	net.Listener
}

func (l *loopbackListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if !isLoopbackNetAddr(c.RemoteAddr()) {
			_ = c.Close()
			continue
		}
		return c, nil
	}
}

func isLoopbackNetAddr(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	if ta, ok := addr.(*net.TCPAddr); ok {
		return ta.IP != nil && ta.IP.IsLoopback()
	}
	return isLoopbackAddrString(addr.String())
}

func isLoopbackAddrString(raw string) bool {
	if raw == "" {
		return false
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// isPrivateOrSpecialIP reports whether ip is private, link-local, unspecified,
// CGNAT (100.64.0.0/10), multicast, or loopback.
func isPrivateOrSpecialIP(ip net.IP) (isLoopback bool, isPrivate bool) {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false, true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return true, true
	}
	if addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || addr.IsInterfaceLocalMulticast() {
		return false, true
	}
	// RFC 6598 Carrier-Grade NAT (100.64.0.0/10) and RFC 1122 "this network" (0.0.0.0/8).
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 0 || (b[0] == 100 && b[1] >= 64 && b[1] <= 127) {
			return false, true
		}
	}
	return false, false
}

type targetPolicy struct {
	allowLoopback bool
	allowPrivate  bool
	allowedPorts  map[int]struct{} // nil = allow any non-unsafe port
	selfPort      int
}

func (p targetPolicy) validateHostPort(host string, port int, isConnect bool) error {
	h := strings.TrimSpace(host)
	if h == "" || len(h) > 253 {
		return errors.New("empty or oversized host")
	}
	if strings.ContainsAny(h, " \t\r\n/\\@") {
		return fmt.Errorf("invalid characters in host %q", h)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	if _, bad := unsafePorts[port]; bad {
		return fmt.Errorf("port %d is blocked", port)
	}
	if isConnect && len(p.allowedPorts) > 0 {
		if _, ok := p.allowedPorts[port]; !ok {
			return fmt.Errorf("connect port %d is not allowed", port)
		}
	}

	bare := strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
	if bare == "" {
		return errors.New("empty host")
	}

	// Never proxy back to ourselves (prevents infinite self-proxy loop).
	if p.selfPort > 0 && port == p.selfPort && isLoopbackHost(bare) {
		return errors.New("refusing self-proxy connection")
	}

	if bare == "localhost" || strings.HasSuffix(bare, ".localhost") {
		if !p.allowLoopback && !p.allowPrivate {
			return fmt.Errorf("loopback target %q blocked", bare)
		}
		return nil
	}

	if ip := net.ParseIP(bare); ip != nil {
		loopback, priv := isPrivateOrSpecialIP(ip)
		if loopback {
			if !p.allowLoopback && !p.allowPrivate {
				return fmt.Errorf("loopback IP %q blocked", bare)
			}
			return nil
		}
		if priv && !p.allowPrivate {
			return fmt.Errorf("private/special IP %q blocked", bare)
		}
	}
	return nil
}

func parseHostPortDefault(authority, defaultPort string) (string, int, error) {
	if authority == "" {
		return "", 0, errors.New("empty authority")
	}
	host, portStr, err := net.SplitHostPort(authority)
	if err != nil {
		// Might be a bare host (or bare IPv6 with brackets) without port.
		if defaultPort == "" {
			return "", 0, fmt.Errorf("missing port in %q", authority)
		}
		host = strings.Trim(authority, "[]")
		portStr = defaultPort
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, fmt.Errorf("invalid port %q", portStr)
	}
	return host, port, nil
}

func validateHTTPURL(raw string) (*url.URL, error) {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return nil, errors.New("invalid URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("disallowed scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("missing URL host")
	}
	return u, nil
}

func stripHopByHop(h http.Header) {
	if h == nil {
		return
	}
	// Strip any headers nominated by the Connection header first.
	for _, connVal := range h.Values("Connection") {
		for _, tok := range strings.Split(connVal, ",") {
			if name := strings.TrimSpace(tok); name != "" {
				h.Del(name)
			}
		}
	}
	for _, k := range hopByHopHeaders {
		h.Del(k)
	}
	// Strip any non-standard Proxy-* headers.
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "proxy-") {
			delete(h, k)
		}
	}
}

func stripClientHints(h http.Header) {
	if h == nil {
		return
	}
	for _, k := range clientHintHeaders {
		h.Del(k)
	}
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func cloneHeaders(src http.Header) http.Header {
	if src == nil {
		return http.Header{}
	}
	return src.Clone()
}

func isWebSocketUpgrade(r *http.Request) bool {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

// inferResourceType maps request metadata (Upgrade, Sec-Fetch-Dest, Accept, URL ext)
// to the uBlock/FilterEngine resource type vocabulary.
func inferResourceType(r *http.Request, rawURL string) string {
	if isWebSocketUpgrade(r) {
		return "websocket"
	}
	dest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
	switch dest {
	case "document":
		return "document"
	case "iframe", "frame", "fencedframe":
		return "subdocument"
	case "script", "worker", "sharedworker", "serviceworker":
		return "script"
	case "style":
		return "stylesheet"
	case "image":
		return "image"
	case "font":
		return "font"
	case "audio", "video", "track":
		return "media"
	case "object", "embed":
		return "object"
	case "empty":
		// Browser fetch()/XHR uses Sec-Fetch-Dest: empty.
		return "xmlhttprequest"
	}

	accept := strings.ToLower(r.Header.Get("Accept"))
	switch {
	case strings.Contains(accept, "text/html"):
		return "document"
	case strings.Contains(accept, "text/css"):
		return "stylesheet"
	case strings.HasPrefix(accept, "image/"):
		return "image"
	case strings.Contains(accept, "javascript"):
		return "script"
	case strings.HasPrefix(accept, "video/") || strings.HasPrefix(accept, "audio/"):
		return "media"
	}

	if u, err := url.Parse(rawURL); err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".js", ".mjs":
			return "script"
		case ".css":
			return "stylesheet"
		case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".avif", ".bmp":
			return "image"
		case ".woff", ".woff2", ".ttf", ".otf", ".eot":
			return "font"
		case ".mp4", ".webm", ".mp3", ".ogg", ".wav", ".m4a", ".m3u8", ".mpd":
			return "media"
		case ".html", ".htm":
			return "document"
		}
	}

	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")), "navigate") {
		return "document"
	}
	return ""
}

// isTopLevelNavigation reports whether r is a top-level GET page navigation
// (where a Clean Links rewrite should return 302 Found so the browser URL bar updates).
func isTopLevelNavigation(r *http.Request, resourceType string) bool {
	if r.Method != http.MethodGet {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")))
	dest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
	if mode == "navigate" || dest == "document" {
		return true
	}
	// If Fetch Metadata explicitly declares a non-document subresource, do not 302.
	if mode != "" || dest != "" {
		return false
	}
	if resourceType == "document" {
		return true
	}
	// Simple HTTP clients without Fetch Metadata headers making a top-level GET
	// (no Referer, no subresource type inferred from Accept/extension).
	return resourceType == "" && r.Header.Get("Referer") == ""
}

// writeBlockedResponse returns a fast benign response tailored to resourceType
// with zero upstream I/O.
func writeBlockedResponse(w http.ResponseWriter, resourceType string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Cobalt-Blocked", "true")
	switch resourceType {
	case "script":
		body := []byte("/* blocked by cobalt */\n")
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	case "stylesheet":
		body := []byte("/* blocked by cobalt */\n")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	case "image":
		w.Header().Set("Content-Type", "image/gif")
		w.Header().Set("Content-Length", strconv.Itoa(len(blockedGIF1x1)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(blockedGIF1x1)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// poisonCookieHeader replaces known tracker cookie values in a Cookie header
// with plausible noise while preserving all non-tracker session/auth cookies.
func poisonCookieHeader(host, raw string) (string, bool) {
	if raw == "" {
		return raw, false
	}
	onTracker := poison.IsTrackerDomain(host)
	parts := strings.Split(raw, ";")
	changed := false
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		k, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		name := strings.TrimSpace(k)
		if onTracker || poison.IsTrackerCookie(name) {
			parts[i] = name + "=" + poison.PoisonCookieValue(name)
			changed = true
		} else {
			parts[i] = trimmed
		}
	}
	if !changed {
		return raw, false
	}
	return strings.Join(parts, "; "), true
}
