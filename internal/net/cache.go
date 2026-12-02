package net

import (
	"container/list"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/types"
)

type cacheItem struct {
	key     string
	resp    *types.FetchResponse
	expires time.Time
	size    int64
}

// HTTPCache is a thread-safe LRU+TTL response cache bounded by entries and bytes.
type HTTPCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	bytes      int64
	now        func() time.Time
	ll         *list.List
	items      map[string]*list.Element
}

// NewHTTPCache creates a cache; non-positive limits default to 256 / 64MB.
func NewHTTPCache(maxEntries int, maxBytes int64) *HTTPCache {
	if maxEntries <= 0 {
		maxEntries = 256
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	return &HTTPCache{maxEntries: maxEntries, maxBytes: maxBytes, now: time.Now,
		ll: list.New(), items: map[string]*list.Element{}}
}

func cacheKey(method, url string) string { return method + " " + url }

func cloneResponse(r *types.FetchResponse) *types.FetchResponse {
	c := *r
	c.Headers = r.Headers.Clone()
	if r.Body != nil {
		c.Body = append([]byte(nil), r.Body...)
	}
	c.PoisonActions = append([]string(nil), r.PoisonActions...)
	return &c
}

// Get returns a fresh copy of a cached response.
func (c *HTTPCache) Get(method, url string) (*types.FetchResponse, bool) {
	k := cacheKey(method, url)
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[k]
	if !ok {
		return nil, false
	}
	it := el.Value.(*cacheItem)
	if !c.now().Before(it.expires) {
		c.removeLocked(el)
		return nil, false
	}
	c.ll.MoveToFront(el)
	return cloneResponse(it.resp), true
}

// Put stores resp if RFC-cacheable. Returns whether it was stored.
func (c *HTTPCache) Put(method, url string, resp *types.FetchResponse) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	ttl, ok := freshness(resp, c.now())
	if !ok || ttl <= 0 {
		return false
	}
	size := int64(len(resp.Body)) + 512
	if size > c.maxBytes/2 {
		return false
	}
	k := cacheKey(method, url)
	it := &cacheItem{key: k, resp: cloneResponse(resp), expires: c.now().Add(ttl), size: size}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.removeLocked(el)
	}
	c.items[k] = c.ll.PushFront(it)
	c.bytes += size
	for (c.ll.Len() > c.maxEntries || c.bytes > c.maxBytes) && c.ll.Len() > 0 {
		c.removeLocked(c.ll.Back())
	}
	return true
}

func (c *HTTPCache) removeLocked(el *list.Element) {
	it := el.Value.(*cacheItem)
	c.ll.Remove(el)
	delete(c.items, it.key)
	c.bytes -= it.size
}

// Len returns the entry count.
func (c *HTTPCache) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return c.ll.Len() }

// Clear empties the cache.
func (c *HTTPCache) Clear() {
	c.mu.Lock()
	c.ll.Init()
	c.items = map[string]*list.Element{}
	c.bytes = 0
	c.mu.Unlock()
}

// freshness computes the freshness lifetime; ok=false means uncacheable.
func freshness(r *types.FetchResponse, now time.Time) (time.Duration, bool) {
	switch r.StatusCode {
	case 200, 203, 204, 404, 410:
	default:
		return 0, false
	}
	h := r.Headers
	if len(h.Values("Set-Cookie")) > 0 {
		return 0, false
	}
	if strings.Contains(strings.ToLower(h.Get("Pragma")), "no-cache") {
		return 0, false
	}
	for _, v := range h.Values("Vary") {
		for _, field := range strings.Split(v, ",") {
			switch strings.ToLower(strings.TrimSpace(field)) {
			case "*", "cookie", "authorization":
				return 0, false
			}
		}
	}
	maxAge := time.Duration(-1)
	for _, v := range h.Values("Cache-Control") {
		for _, d := range strings.Split(v, ",") {
			d = strings.ToLower(strings.TrimSpace(d))
			switch {
			case d == "no-store", d == "no-cache", d == "private":
				return 0, false
			case strings.HasPrefix(d, "max-age="):
				n, err := strconv.Atoi(strings.Trim(strings.TrimPrefix(d, "max-age="), `"`))
				if err == nil && n >= 0 {
					maxAge = time.Duration(n) * time.Second
				}
			}
		}
	}
	if maxAge >= 0 {
		return maxAge, true
	}
	if exp := h.Get("Expires"); exp != "" {
		t, err := http.ParseTime(exp)
		if err != nil {
			return 0, false // invalid Expires = already expired
		}
		base := now
		if d, err := http.ParseTime(h.Get("Date")); err == nil {
			base = d
			return t.Sub(d), true
		}
		return t.Sub(base), true
	}
	if lm, err := http.ParseTime(h.Get("Last-Modified")); err == nil && now.After(lm) {
		ttl := now.Sub(lm) / 10
		if ttl > time.Hour {
			ttl = time.Hour
		}
		return ttl, true
	}
	return 0, false
}
