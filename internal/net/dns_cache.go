package net

import (
	"context"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// RequestTimings accumulates per-request network timings. Safe for concurrent use.
type RequestTimings struct {
	dns, tls, ttfb atomic.Int64 // nanoseconds
}

func (t *RequestTimings) AddDNS(d time.Duration)  { t.dns.Add(int64(d)) }
func (t *RequestTimings) AddTLS(d time.Duration)  { t.tls.Add(int64(d)) }
func (t *RequestTimings) SetTTFB(d time.Duration) { t.ttfb.Store(int64(d)) }
func (t *RequestTimings) DNSMs() float64          { return float64(t.dns.Load()) / 1e6 }
func (t *RequestTimings) TLSMs() float64          { return float64(t.tls.Load()) / 1e6 }
func (t *RequestTimings) TTFBMs() float64         { return float64(t.ttfb.Load()) / 1e6 }

type timingsKey struct{}

// WithTimings attaches a timings tracker to ctx.
func WithTimings(ctx context.Context, t *RequestTimings) context.Context {
	return context.WithValue(ctx, timingsKey{}, t)
}

// TimingsFrom returns the tracker attached to ctx, or nil.
func TimingsFrom(ctx context.Context) *RequestTimings {
	t, _ := ctx.Value(timingsKey{}).(*RequestTimings)
	return t
}

// DefaultDNSTTL is the default DNS cache entry lifetime.
const DefaultDNSTTL = 5 * time.Minute

type dnsEntry struct {
	addrs   []string
	expires time.Time
}

type dnsCall struct {
	done  chan struct{}
	addrs []string
	err   error
}

// DNSCache is a bounded TTL resolver cache with in-flight lookup deduplication.
type DNSCache struct {
	ttl     time.Duration
	max     int
	lookup  func(ctx context.Context, host string) ([]string, error)
	now     func() time.Time
	dialer  net.Dialer
	mu      sync.Mutex
	entries map[string]dnsEntry
	flight  map[string]*dnsCall
	lookups atomic.Int64
}

// NewDNSCache creates a cache. ttl<=0 → 5m; maxEntries<=0 → 1024.
func NewDNSCache(ttl time.Duration, maxEntries int) *DNSCache {
	if ttl <= 0 {
		ttl = DefaultDNSTTL
	}
	if maxEntries <= 0 {
		maxEntries = 1024
	}
	return &DNSCache{
		ttl: ttl, max: maxEntries, now: time.Now,
		lookup:  func(ctx context.Context, h string) ([]string, error) { return net.DefaultResolver.LookupHost(ctx, h) },
		dialer:  net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second},
		entries: map[string]dnsEntry{}, flight: map[string]*dnsCall{},
	}
}

// Lookups returns the number of real (uncached) lookups performed.
func (c *DNSCache) Lookups() int64 { return c.lookups.Load() }

// Resolve returns addresses for host and the time spent (≈0 on cache hit).
func (c *DNSCache) Resolve(ctx context.Context, host string) ([]string, time.Duration, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []string{host}, 0, nil
	}
	start := time.Now()
	c.mu.Lock()
	if e, ok := c.entries[host]; ok && c.now().Before(e.expires) {
		c.mu.Unlock()
		return append([]string(nil), e.addrs...), 0, nil
	}
	call, inflight := c.flight[host]
	if !inflight {
		call = &dnsCall{done: make(chan struct{})}
		c.flight[host] = call
		go c.doLookup(ctx, host, call)
	}
	c.mu.Unlock()
	select {
	case <-call.done:
	case <-ctx.Done():
		return nil, time.Since(start), ctx.Err()
	}
	if call.err != nil {
		return nil, time.Since(start), call.err
	}
	return append([]string(nil), call.addrs...), time.Since(start), nil
}

func (c *DNSCache) doLookup(ctx context.Context, host string, call *dnsCall) {
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	c.lookups.Add(1)
	addrs, err := c.lookup(lctx, host)
	if err == nil && len(addrs) == 0 {
		err = &net.DNSError{Err: "no addresses", Name: host}
	}
	if err == nil {
		sort.SliceStable(addrs, func(i, j int) bool { // IPv4 first
			return net.ParseIP(addrs[i]).To4() != nil && net.ParseIP(addrs[j]).To4() == nil
		})
	}
	call.addrs, call.err = addrs, err
	c.mu.Lock()
	if err == nil {
		if len(c.entries) >= c.max {
			c.evictLocked()
		}
		c.entries[host] = dnsEntry{addrs: addrs, expires: c.now().Add(c.ttl)}
	}
	delete(c.flight, host)
	c.mu.Unlock()
	close(call.done)
}

func (c *DNSCache) evictLocked() {
	now := c.now()
	var oldest string
	var oldestT time.Time
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
			continue
		}
		if oldest == "" || e.expires.Before(oldestT) {
			oldest, oldestT = k, e.expires
		}
	}
	if len(c.entries) >= c.max && oldest != "" {
		delete(c.entries, oldest)
	}
}

// Len returns the number of cached entries.
func (c *DNSCache) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.entries) }

// DialContext resolves via the cache and dials, recording DNS time in ctx timings.
func (c *DNSCache) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	addrs, d, err := c.Resolve(ctx, host)
	if t := TimingsFrom(ctx); t != nil && d > 0 {
		t.AddDNS(d)
	}
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, a := range addrs {
		conn, err := c.dialer.DialContext(ctx, network, net.JoinHostPort(a, port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}
