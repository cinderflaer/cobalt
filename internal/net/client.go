package net

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/poison"
	"github.com/cinderflaer/cobalt/internal/types"
)

var (
	_ types.NetClient = (*Client)(nil)
	_ Poisoner        = (*poison.Engine)(nil)
)

const maxRedirects = 10

// Client is Cobalt's Firefox-masquerading network client.
type Client struct {
	cfg       *config.Config
	identity  types.FirefoxIdentity
	rt        http.RoundTripper
	ownedFT   *FirefoxTransport
	jar       *PartitionedJar
	cache     *HTTPCache
	poisoner  Poisoner
	closeOnce sync.Once
}

type clientOptions struct {
	rt       http.RoundTripper
	rootCAs  *x509.CertPool
	poisoner Poisoner
	noDecoys bool
}

// ClientOption customizes NewClient.
type ClientOption func(*clientOptions)

func WithTransport(rt http.RoundTripper) ClientOption { return func(o *clientOptions) { o.rt = rt } }
func WithTLSRootCAs(p *x509.CertPool) ClientOption    { return func(o *clientOptions) { o.rootCAs = p } }
func WithPoisoner(p Poisoner) ClientOption            { return func(o *clientOptions) { o.poisoner = p } }
func WithPoisonEngine(e *poison.Engine) ClientOption {
	return func(o *clientOptions) { o.poisoner = e }
}
func WithDisableBackgroundDecoys() ClientOption { return func(o *clientOptions) { o.noDecoys = true } }

// NewClient builds a Client from cfg (nil → defaults).
func NewClient(cfg *config.Config, opts ...ClientOption) *Client {
	if cfg == nil {
		cfg = config.Default()
	}
	var o clientOptions
	for _, f := range opts {
		f(&o)
	}
	c := &Client{cfg: cfg, identity: cfg.Firefox.ToIdentity(), jar: NewPartitionedJar(), poisoner: o.poisoner}
	if c.poisoner == nil {
		c.poisoner = poison.NewEngine(cfg.Poisoning, nil)
	}
	if o.rt != nil {
		c.rt = o.rt
	} else {
		c.ownedFT = NewFirefoxTransport(cfg, TransportOptions{RootCAs: o.rootCAs, MaxIdleConnsPerHost: cfg.Net.MaxIdleConnsPerHost})
		c.rt = c.ownedFT
	}
	if cfg.Net.EnableHTTPCache {
		c.cache = NewHTTPCache(cfg.Net.CacheMaxEntries, cfg.Net.CacheMaxBytes)
	}
	c.poisoner.SetSender(c.sendRaw)
	if !o.noDecoys {
		c.poisoner.Start()
	}
	return c
}

// Identity returns the Firefox identity.
func (c *Client) Identity() types.FirefoxIdentity { return c.identity }
func (c *Client) PoisonStats() types.PoisonStats  { return c.poisoner.Stats() }
func (c *Client) SetPoisoningEnabled(e bool)      { c.poisoner.SetEnabled(e) }
func (c *Client) IsPoisoningEnabled() bool        { return c.poisoner.Enabled() }
func (c *Client) TriggerDecoyBurst(ctx context.Context) error {
	return c.poisoner.TriggerDecoyBurst(ctx)
}

// Close releases poisoner and transport resources.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		err = c.poisoner.Close()
		if c.ownedFT != nil {
			err = errors.Join(err, c.ownedFT.Close())
		} else if ci, ok := c.rt.(interface{ CloseIdleConnections() }); ok {
			ci.CloseIdleConnections()
		}
	})
	return err
}

func ms(d time.Duration) float64 { return float64(d) / 1e6 }

// sendRaw sends a decoy/beacon request, bypassing cache, poisoning and cookies.
func (c *Client) sendRaw(ctx context.Context, rawURL string, headers http.Header) (int, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return 0, fmt.Errorf("net: unsupported scheme %q", u.Scheme)
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Net.RequestTimeout+time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	ApplyFirefoxHeaders(r, c.identity, ResourceDocument, rawURL, "")
	for k, v := range headers {
		r.Header[http.CanonicalHeaderKey(k)] = append([]string(nil), v...)
	}
	resp, err := c.rt.RoundTrip(r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 256<<10))
	return resp.StatusCode, nil
}

// Fetch executes the full privacy/perf pipeline.
func (c *Client) Fetch(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
	start := time.Now()
	if req == nil || req.URL == "" {
		return nil, errors.New("net: empty request URL")
	}
	method := strings.ToUpper(req.Method)
	if method == "" {
		method = http.MethodGet
	}
	p := c.poisoner
	var actions []string
	poisoned := false

	if sc, status, ctype, body, reason := p.CheckShortCircuit(req.URL); sc {
		h := http.Header{}
		if ctype != "" {
			h.Set("Content-Type", ctype)
		}
		if reason == "" {
			reason = string(types.PoisonShortCircuit)
		}
		return &types.FetchResponse{URL: req.URL, StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
			Headers: h, Body: body, ContentType: ctype, ShortCircuited: true, Poisoned: true, PoisonActions: []string{reason},
			TotalMs: ms(time.Since(start))}, nil
	}

	target := req.URL
	if nu, acts, changed := p.ProcessURL(target); changed {
		target, poisoned = nu, true
		actions = append(actions, acts...)
	}
	referer := req.Referer
	if nr, changed := p.NormalizeReferer(target, referer); changed {
		referer = nr
		poisoned = true
		actions = append(actions, "referer_normalized")
	}
	cacheable := c.cache != nil && (method == http.MethodGet || method == http.MethodHead) && !hasCredentialHeaders(req.Headers)
	// The cache is partitioned by top-level site so one site cannot probe or
	// poison entries belonging to another.
	cachePart := cachePartition(req, target, referer)
	cacheTarget := cachePart + "|" + target
	if cacheable && !req.BypassCache {
		if r, ok := c.cache.Get(method, cacheTarget); ok {
			r.FromCache, r.Poisoned, r.PoisonActions = true, poisoned, actions
			r.TotalMs = ms(time.Since(start))
			return r, nil
		}
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = c.cfg.Net.RequestTimeout
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	tm := &RequestTimings{}
	ctx = WithTimings(ctx, tm)

	kind := DetectResourceKind(req)
	topURL, _ := url.Parse(target)
	if req.IsSubresource {
		if ru, err := url.Parse(referer); err == nil && ru.Host != "" {
			topURL = ru
		}
	}

	curURL, curMethod, body := target, method, req.Body
	origin := originOf(target)
	crossed := false
	var resp *http.Response
	var ttfb time.Duration
	for hop := 0; ; hop++ {
		u, err := url.Parse(curURL)
		if err != nil {
			return nil, err
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("net: unsupported scheme %q", u.Scheme)
		}
		var rdr io.Reader
		if len(body) > 0 {
			rdr = bytes.NewReader(body)
		}
		hr, err := http.NewRequestWithContext(ctx, curMethod, curURL, rdr)
		if err != nil {
			return nil, err
		}
		ApplyFirefoxHeaders(hr, c.identity, kind, curURL, referer)
		if req.Accept != "" {
			hr.Header.Set("Accept", req.Accept)
		}
		for k, v := range req.Headers {
			hr.Header[http.CanonicalHeaderKey(k)] = append([]string(nil), v...)
		}
		if len(body) > 0 && req.ContentType != "" {
			hr.Header.Set("Content-Type", req.ContentType)
		}
		if hop > 0 && originOf(curURL) != origin {
			crossed = true
		}
		if crossed {
			// Never forward caller-supplied credentials to a different origin.
			stripCredentialHeaders(hr.Header)
		}
		if hr.Header.Get("Cookie") == "" {
			if cs := c.jar.Cookies(topURL, u); len(cs) > 0 {
				if pc, changed := p.PoisonTrackerCookies(u.Hostname(), cs); changed {
					cs, poisoned = pc, true
					actions = append(actions, string(types.PoisonCookie))
				}
				parts := make([]string, len(cs))
				for i, ck := range cs {
					parts[i] = ck.Name + "=" + ck.Value
				}
				hr.Header.Set("Cookie", strings.Join(parts, "; "))
			}
		}
		hopStart := time.Now()
		resp, err = c.rt.RoundTrip(hr)
		if err != nil {
			return nil, err
		}
		ttfb = time.Since(hopStart)
		if sc := resp.Cookies(); len(sc) > 0 {
			c.jar.SetCookies(topURL, u, sc)
		}
		if !isRedirect(resp.StatusCode) || resp.Header.Get("Location") == "" {
			break
		}
		loc, err := u.Parse(resp.Header.Get("Location"))
		if err != nil {
			resp.Body.Close()
			return nil, err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if hop+1 > maxRedirects {
			return nil, fmt.Errorf("net: stopped after %d redirects", maxRedirects)
		}
		next := loc.String()
		if sc, status, ctype, b, reason := p.CheckShortCircuit(next); sc {
			h := http.Header{}
			if ctype != "" {
				h.Set("Content-Type", ctype)
			}
			if reason == "" {
				reason = string(types.PoisonShortCircuit)
			}
			return &types.FetchResponse{URL: next, StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
				Headers: h, Body: b, ContentType: ctype, ShortCircuited: true, Poisoned: true,
				PoisonActions: append(actions, reason), TotalMs: ms(time.Since(start))}, nil
		}
		if nu, acts, changed := p.ProcessURL(next); changed {
			next, poisoned = nu, true
			actions = append(actions, acts...)
		}
		switch resp.StatusCode {
		case 301, 302, 303:
			if curMethod != http.MethodGet && curMethod != http.MethodHead {
				curMethod, body = http.MethodGet, nil
			}
		}
		curURL = next
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxDecodedSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxDecodedSize {
		return nil, ErrTooLarge
	}
	hdr := resp.Header.Clone()
	if ce := hdr.Get("Content-Encoding"); ce != "" {
		if data, err = Decompress(data, ce); err != nil {
			return nil, err
		}
		hdr.Del("Content-Encoding")
		hdr.Set("Content-Length", strconv.Itoa(len(data)))
	}
	out := &types.FetchResponse{
		URL: curURL, StatusCode: resp.StatusCode, Status: resp.Status, Headers: hdr, Body: data,
		ContentType: hdr.Get("Content-Type"),
		DNSMs:       tm.DNSMs(), TLSMs: tm.TLSMs(), TTFBMs: ms(ttfb),
		Poisoned: poisoned, PoisonActions: actions,
	}
	if cacheable {
		c.cache.Put(method, cacheTarget, out)
	}
	out.TotalMs = ms(time.Since(start))
	return out, nil
}

func isRedirect(code int) bool {
	switch code {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

// FetchBatch fetches reqs in parallel (bounded), preserving order.
func (c *Client) FetchBatch(ctx context.Context, reqs []*types.FetchRequest) ([]*types.FetchResponse, []error) {
	resps := make([]*types.FetchResponse, len(reqs))
	errs := make([]error, len(reqs))
	n := c.cfg.Net.MaxSubresourceConcurrency
	if n <= 0 {
		n = 8
	}
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	for i, r := range reqs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			errs[i] = ctx.Err()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			resps[i], errs[i] = c.Fetch(ctx, r)
		}()
	}
	wg.Wait()
	return resps, errs
}

// PreFetchSubresources scans HTML and warms the cache; returns successful fetches.
func (c *Client) PreFetchSubresources(ctx context.Context, htmlBytes []byte, baseURL string) int {
	subs := PreScanSubresources(htmlBytes, baseURL)
	reqs := make([]*types.FetchRequest, len(subs))
	for i, s := range subs {
		r := &types.FetchRequest{URL: s.URL, Method: "GET", Referer: baseURL, IsSubresource: true}
		switch s.Kind {
		case ResourceStylesheet:
			r.Accept = acceptStylesheet
		case ResourceImage:
			r.Accept = acceptImage
		}
		reqs[i] = r
	}
	resps, errs := c.FetchBatch(ctx, reqs)
	ok := 0
	for i := range resps {
		if errs[i] == nil && resps[i] != nil && resps[i].StatusCode < 400 {
			ok++
		}
	}
	return ok
}

// credentialHeaders must never be replayed across origins on redirects.
var credentialHeaders = []string{"Authorization", "Proxy-Authorization", "Cookie", "Cookie2", "Www-Authenticate"}

func stripCredentialHeaders(h http.Header) {
	for _, k := range credentialHeaders {
		h.Del(k)
	}
}

func hasCredentialHeaders(h http.Header) bool {
	for _, k := range credentialHeaders {
		if len(h.Values(k)) > 0 {
			return true
		}
	}
	return false
}

// originOf returns scheme://host:port (default ports normalised) of raw.
func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// cachePartition returns the top-level-site partition key for a request.
func cachePartition(req *types.FetchRequest, target, referer string) string {
	raw := target
	if req.IsSubresource && referer != "" {
		raw = referer
	}
	if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
		return SiteKey(u)
	}
	return ""
}
