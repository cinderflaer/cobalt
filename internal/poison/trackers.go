// Package poison implements Cobalt's data poisoning engine.
package poison

import (
	"net/url"
	"strings"
)

var trackerDomains = map[string]struct{}{}

func init() {
	for _, d := range []string{
		"google-analytics.com", "googletagmanager.com", "doubleclick.net", "googlesyndication.com",
		"googleadservices.com", "connect.facebook.net", "pixel.facebook.com", "analytics.tiktok.com",
		"bat.bing.com", "ads.twitter.com", "analytics.twitter.com", "px.ads.linkedin.com",
		"snap.licdn.com", "hotjar.com", "mixpanel.com", "segment.io", "segment.com", "amplitude.com",
		"scorecardresearch.com", "quantserve.com", "criteo.com", "outbrain.com", "taboola.com",
		"adnxs.com", "rubiconproject.com", "pubmatic.com", "openx.net", "chartbeat.com",
		"bam.nr-data.net", "clarity.ms", "mc.yandex.ru", "fullstory.com", "heapanalytics.com",
	} {
		trackerDomains[d] = struct{}{}
	}
}

func normHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	return strings.Trim(host, "[].")
}

// IsTrackerDomain reports whether host or a parent domain is a known tracker.
func IsTrackerDomain(host string) bool {
	host = normHost(host)
	for host != "" {
		if _, ok := trackerDomains[host]; ok {
			return true
		}
		i := strings.IndexByte(host, '.')
		if i < 0 {
			return false
		}
		host = host[i+1:]
	}
	return false
}

var beaconPathParts = []string{"/pixel", "/beacon", "/collect", "/fbevents.js", "/gtag/js", "/gtm.js", "/analytics.js", "1x1.gif"}

// IsTrackerURL reports whether rawURL is a tracker and why.
func IsTrackerURL(rawURL string) (bool, string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return false, ""
	}
	h := normHost(u.Hostname())
	if IsTrackerDomain(h) {
		return true, "tracker domain: " + h
	}
	p := strings.ToLower(u.Path)
	if (h == "facebook.com" || h == "www.facebook.com") && (p == "/tr" || strings.HasPrefix(p, "/tr/")) {
		return true, "facebook pixel"
	}
	for _, b := range beaconPathParts {
		if strings.Contains(p, b) {
			return true, "beacon path: " + b
		}
	}
	return false, ""
}

var gif1x1 = []byte{0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00, 0x80, 0x00, 0x00, 0x00, 0x00, 0x00,
	0xff, 0xff, 0xff, 0x21, 0xf9, 0x04, 0x01, 0x00, 0x00, 0x00, 0x00, 0x2c, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00,
	0x01, 0x00, 0x00, 0x02, 0x02, 0x44, 0x01, 0x00, 0x3b}

// SyntheticTrackerResponse returns a benign canned response for a tracker URL.
func SyntheticTrackerResponse(rawURL string) (int, string, []byte) {
	p := ""
	if u, err := url.Parse(rawURL); err == nil {
		p = strings.ToLower(u.Path)
	}
	switch {
	case strings.HasSuffix(p, ".js") || strings.Contains(p, "/gtag/js"):
		return 200, "application/javascript", []byte("/* noop */\n")
	case strings.HasSuffix(p, ".gif") || strings.HasSuffix(p, ".png") || strings.HasSuffix(p, ".jpg") ||
		strings.Contains(p, "/pixel") || p == "/tr" || strings.HasPrefix(p, "/tr/"):
		return 200, "image/gif", append([]byte(nil), gif1x1...)
	case strings.HasSuffix(p, ".css"):
		return 200, "text/css", []byte("/* noop */\n")
	case strings.HasSuffix(p, ".json"):
		return 200, "application/json", []byte("{}")
	}
	return 204, "", nil
}
