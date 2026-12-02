package poison

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

var trackerCookieNames = map[string]struct{}{}

func init() {
	for _, n := range []string{"_ga", "_gid", "_gat", "_fbp", "_fbc", "_gcl_au", "_uetvid", "_uetsid", "ide", "nid", "fr",
		"muid", "ajs_anonymous_id", "ajs_user_id", "_hjid", "_clck", "_clsk", "_ttp", "_scid", "_pin_unauth", "test_cookie"} {
		trackerCookieNames[n] = struct{}{}
	}
}

// IsTrackerCookie reports whether a cookie name belongs to a known tracker.
func IsTrackerCookie(name string) bool {
	n := strings.ToLower(name)
	if _, ok := trackerCookieNames[n]; ok {
		return true
	}
	for _, p := range []string{"mp_", "_hjsession", "_hjabsolute", "amplitude_id", "_ga_", "_gat_", "_pk_id", "_pk_ses", "optimizely"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// PoisonCookieValue returns a plausible random value for the named tracker cookie.
func PoisonCookieValue(name string) string {
	n := strings.ToLower(name)
	now := time.Now().Unix()
	switch {
	case n == "_ga" || strings.HasPrefix(n, "_ga_"):
		return fmt.Sprintf("GA1.1.%d.%d", 100000000+randInt(900000000), now-int64(randInt(86400*180)))
	case n == "_gid":
		return fmt.Sprintf("GA1.1.%d.%d", 100000000+randInt(900000000), now)
	case n == "_gat" || strings.HasPrefix(n, "_gat_"):
		return "1"
	case n == "_fbp":
		return fmt.Sprintf("fb.1.%d.%d", now*1000-int64(randInt(86400000)), 1000000000+randInt(2000000000))
	case n == "_fbc":
		return fmt.Sprintf("fb.1.%d.IwAR%s", now*1000, randStr(urlsafe, 40))
	case n == "_gcl_au":
		return fmt.Sprintf("1.1.%d.%d", 100000000+randInt(900000000), now)
	case n == "_uetvid" || n == "_uetsid" || n == "muid":
		return strings.ToUpper(randStr(hexs, 32))
	case n == "ide":
		return randStr(urlsafe, 40)
	case n == "nid":
		return "511=" + randStr(urlsafe, 60)
	case n == "fr":
		return randStr(alnum, 20) + "." + randStr(alnum, 27)
	case n == "ajs_anonymous_id" || n == "ajs_user_id" || strings.HasPrefix(n, "mp_") || strings.HasPrefix(n, "amplitude_id"):
		return uuidLike()
	}
	return randStr(hexs, 32)
}

func uuidLike() string {
	h := randStr(hexs, 32)
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:]
}

// GenerateDecoyCookieHeader builds a Cookie header with decoy tracker cookies.
func GenerateDecoyCookieHeader(host string) string {
	names := []string{"_ga", "_gid", "_fbp", "_gcl_au"}
	if IsTrackerDomain(host) {
		names = append(names, "IDE", "ajs_anonymous_id")
	}
	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, n+"="+PoisonCookieValue(n))
	}
	return strings.Join(parts, "; ")
}

func clonePoisonCookies(host string, cookies []*http.Cookie) ([]*http.Cookie, bool) {
	onTracker := IsTrackerDomain(host)
	out := make([]*http.Cookie, len(cookies))
	changed := false
	for i, c := range cookies {
		if c == nil {
			continue
		}
		cc := *c
		if onTracker || IsTrackerCookie(c.Name) {
			cc.Value = PoisonCookieValue(c.Name)
			changed = true
		}
		out[i] = &cc
	}
	return out, changed
}
