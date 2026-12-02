package net

import (
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

type cookieEntry struct {
	name, value string
	domain      string // lowercase, no leading dot
	hostOnly    bool
	path        string
	secure      bool
	httpOnly    bool
	sameSite    http.SameSite
	expires     time.Time // zero = session
	created     time.Time
}

// PartitionedJar is an in-memory cookie jar partitioned by top-level site
// (eTLD+1). Cookies set while browsing site A are invisible while browsing B.
// Partition → cookie host (eTLD+1 of the setting host) → cookies.
type PartitionedJar struct {
	mu   sync.Mutex
	now  func() time.Time
	data map[string]map[string]map[string]*cookieEntry // top → cookieHost → name|domain|path
}

// NewPartitionedJar creates an empty jar.
func NewPartitionedJar() *PartitionedJar {
	return &PartitionedJar{now: time.Now, data: map[string]map[string]map[string]*cookieEntry{}}
}

// SiteKey returns the partition key (eTLD+1, or host for IPs/localhost) of u.
func SiteKey(u *url.URL) string { return siteOf(u.Hostname()) }

func isIPHost(h string) bool { return net.ParseIP(h) != nil }

func domainMatch(host, domain string, hostOnly bool) bool {
	if host == domain {
		return true
	}
	if hostOnly || isIPHost(host) {
		return false
	}
	return strings.HasSuffix(host, "."+domain)
}

func pathMatch(reqPath, cp string) bool {
	if reqPath == "" {
		reqPath = "/"
	}
	if reqPath == cp {
		return true
	}
	if strings.HasPrefix(reqPath, cp) {
		return strings.HasSuffix(cp, "/") || reqPath[len(cp)] == '/'
	}
	return false
}

func defaultPath(p string) string {
	if p == "" || p[0] != '/' {
		return "/"
	}
	i := strings.LastIndex(p, "/")
	if i == 0 {
		return "/"
	}
	return p[:i]
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// SetCookies stores cookies set by a response from u while browsing top.
func (j *PartitionedJar) SetCookies(top, u *url.URL, cookies []*http.Cookie) {
	if top == nil {
		top = u
	}
	host := strings.ToLower(u.Hostname())
	topKey := SiteKey(top)
	chost := SiteKey(u)
	now := j.now()
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cookies {
		if c == nil || c.Name == "" || len(c.Name)+len(c.Value) > maxCookieBytes || len(c.Domain) > 255 || len(c.Path) > 1024 {
			continue
		}
		if c.Secure && u.Scheme != "https" && !isLoopbackHost(host) {
			continue
		}
		e := &cookieEntry{name: c.Name, value: c.Value, secure: c.Secure, httpOnly: c.HttpOnly,
			sameSite: c.SameSite, created: now, path: c.Path}
		// Domain
		if d := strings.ToLower(strings.TrimPrefix(c.Domain, ".")); d != "" {
			if isIPHost(host) {
				if d != host {
					continue
				}
				e.domain, e.hostOnly = host, true
			} else {
				if ps, _ := publicsuffix.PublicSuffix(d); ps == d && d != host {
					continue
				}
				if !domainMatch(host, d, false) {
					continue
				}
				e.domain = d
			}
		} else {
			e.domain, e.hostOnly = host, true
		}
		if e.path == "" || e.path[0] != '/' {
			e.path = defaultPath(u.EscapedPath())
		}
		del := false
		if c.MaxAge < 0 {
			del = true
		} else if c.MaxAge > 0 {
			e.expires = now.Add(time.Duration(c.MaxAge) * time.Second)
		} else if !c.Expires.IsZero() {
			e.expires = c.Expires
			if !e.expires.After(now) {
				del = true
			}
		}
		key := e.name + "|" + e.domain + "|" + e.path
		byHost := j.data[topKey]
		if del {
			if byHost != nil && byHost[chost] != nil {
				delete(byHost[chost], key)
			}
			continue
		}
		if byHost == nil {
			byHost = map[string]map[string]*cookieEntry{}
			j.data[topKey] = byHost
		}
		if byHost[chost] == nil {
			byHost[chost] = map[string]*cookieEntry{}
		}
		if old := byHost[chost][key]; old != nil {
			e.created = old.created
		}
		byHost[chost][key] = e
		j.enforceLimitsLocked(byHost[chost])
	}
	j.enforceTotalLocked()
}

// Cookie jar limits (browser-like) so hostile sites cannot grow the jar unboundedly.
const (
	maxCookieBytes    = 4096
	maxCookiesPerSite = 180
	maxCookiesTotal   = 8192
)

// enforceLimitsLocked evicts the oldest cookies of one cookie host above the per-site cap.
func (j *PartitionedJar) enforceLimitsLocked(m map[string]*cookieEntry) {
	for len(m) > maxCookiesPerSite {
		var ok string
		var ot time.Time
		first := true
		for k, e := range m {
			if first || e.created.Before(ot) {
				ok, ot, first = k, e.created, false
			}
		}
		delete(m, ok)
	}
}

// enforceTotalLocked evicts the globally oldest cookies above the jar-wide cap.
func (j *PartitionedJar) enforceTotalLocked() {
	total := 0
	for _, byHost := range j.data {
		for _, m := range byHost {
			total += len(m)
		}
	}
	for ; total > maxCookiesTotal; total-- {
		var op, oh, ok string
		var ot time.Time
		first := true
		for p, byHost := range j.data {
			for h, m := range byHost {
				for k, e := range m {
					if first || e.created.Before(ot) {
						op, oh, ok, ot, first = p, h, k, e.created, false
					}
				}
			}
		}
		delete(j.data[op][oh], ok)
	}
}

// Cookies returns cookies to send for a request to u made within top's partition.
// SameSite: when u is cross-site relative to top, only SameSite=None cookies are sent.
func (j *PartitionedJar) Cookies(top, u *url.URL) []*http.Cookie {
	if top == nil {
		top = u
	}
	host := strings.ToLower(u.Hostname())
	cross := SiteKey(top) != SiteKey(u)
	now := j.now()
	j.mu.Lock()
	defer j.mu.Unlock()
	var matched []*cookieEntry
	for _, byName := range j.data[SiteKey(top)] {
		for k, e := range byName {
			if !e.expires.IsZero() && !e.expires.After(now) {
				delete(byName, k)
				continue
			}
			if !domainMatch(host, e.domain, e.hostOnly) || !pathMatch(u.EscapedPath(), e.path) {
				continue
			}
			if e.secure && u.Scheme != "https" && !isLoopbackHost(host) {
				continue
			}
			if cross && e.sameSite != http.SameSiteNoneMode {
				continue
			}
			matched = append(matched, e)
		}
	}
	sort.Slice(matched, func(a, b int) bool {
		if len(matched[a].path) != len(matched[b].path) {
			return len(matched[a].path) > len(matched[b].path)
		}
		return matched[a].created.Before(matched[b].created)
	})
	out := make([]*http.Cookie, len(matched))
	for i, e := range matched {
		out[i] = &http.Cookie{Name: e.name, Value: e.value}
	}
	return out
}

// Clear removes all cookies.
func (j *PartitionedJar) Clear() {
	j.mu.Lock()
	j.data = map[string]map[string]map[string]*cookieEntry{}
	j.mu.Unlock()
}
