package net

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func testCfg() *config.Config { return config.Default() }

func newTestClient(t *testing.T, opts ...ClientOption) *Client {
	t.Helper()
	c := NewClient(testCfg(), append([]ClientOption{WithDisableBackgroundDecoys()}, opts...)...)
	t.Cleanup(func() { c.Close() })
	return c
}

func poolFor(ts *httptest.Server) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ts.Certificate())
	return p
}

func TestFirefoxHeaders(t *testing.T) {
	id := testCfg().Firefox.ToIdentity()
	r, _ := http.NewRequest("GET", "https://a.example.com/", nil)
	ApplyFirefoxHeaders(r, id, ResourceDocument, "https://a.example.com/", "")
	want := map[string]string{
		"User-Agent": config.DefaultFirefoxUA, "Accept": acceptDocument, "Accept-Language": "en-US,en;q=0.5",
		"Accept-Encoding": "gzip, deflate, br, zstd", "DNT": "1", "Sec-GPC": "1", "Connection": "keep-alive",
		"Upgrade-Insecure-Requests": "1", "Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate",
		"Sec-Fetch-Site": "none", "Sec-Fetch-User": "?1", "Priority": "u=0, i",
	}
	for k, v := range want {
		if got := r.Header.Get(k); got != v {
			t.Errorf("doc %s = %q want %q", k, got, v)
		}
	}
	r, _ = http.NewRequest("GET", "https://cdn.example.com/a.css", nil)
	ApplyFirefoxHeaders(r, id, ResourceStylesheet, r.URL.String(), "https://www.example.com/")
	for k, v := range map[string]string{"Accept": "text/css,*/*;q=0.1", "Sec-Fetch-Dest": "style",
		"Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Site": "same-site", "Priority": "u=2"} {
		if got := r.Header.Get(k); got != v {
			t.Errorf("css %s = %q want %q", k, got, v)
		}
	}
	if r.Header.Get("Upgrade-Insecure-Requests") != "" || r.Header.Get("Sec-Fetch-User") != "" {
		t.Error("css must not carry document-only headers")
	}
	r, _ = http.NewRequest("GET", "https://img.other.org/a.png", nil)
	ApplyFirefoxHeaders(r, id, ResourceImage, r.URL.String(), "https://www.example.com/")
	for k, v := range map[string]string{"Accept": acceptImage, "Sec-Fetch-Dest": "image",
		"Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Site": "cross-site", "Priority": "u=5, i"} {
		if got := r.Header.Get(k); got != v {
			t.Errorf("img %s = %q want %q", k, got, v)
		}
	}
	// no DNT/GPC when unset
	id.DoNotTrack, id.SecGPC = "", ""
	r, _ = http.NewRequest("GET", "https://x.com/", nil)
	ApplyFirefoxHeaders(r, id, ResourceDocument, "https://x.com/", "")
	if r.Header.Get("DNT") != "" || r.Header.Get("Sec-GPC") != "" {
		t.Error("DNT/GPC should be absent")
	}
}

func TestSecFetchSite(t *testing.T) {
	cases := []struct{ target, ref, want string }{
		{"https://a.com/x", "", "none"},
		{"https://a.com/x", "https://a.com/y", "same-origin"},
		{"https://a.com/x", "http://a.com/y", "same-site"},
		{"https://cdn.a.co.uk/x", "https://www.a.co.uk/", "same-site"},
		{"https://a.co.uk/x", "https://b.co.uk/", "cross-site"},
		{"http://127.0.0.1:1/x", "http://127.0.0.1:2/", "same-site"},
	}
	for _, c := range cases {
		if got := SecFetchSite(c.target, c.ref); got != c.want {
			t.Errorf("%s from %s = %s want %s", c.target, c.ref, got, c.want)
		}
	}
}

func TestDetectResourceKindAndOrder(t *testing.T) {
	cases := []struct {
		r    types.FetchRequest
		want ResourceKind
	}{
		{types.FetchRequest{URL: "https://a.com/"}, ResourceDocument},
		{types.FetchRequest{URL: "https://a.com/s.css", IsSubresource: true}, ResourceStylesheet},
		{types.FetchRequest{URL: "https://a.com/x", Accept: acceptImage, IsSubresource: true}, ResourceImage},
		{types.FetchRequest{URL: "https://a.com/x.js", IsSubresource: true}, ResourceScript},
		{types.FetchRequest{URL: "https://a.com/api", IsSubresource: true}, ResourceOther},
	}
	for _, c := range cases {
		if got := DetectResourceKind(&c.r); got != c.want {
			t.Errorf("%s: got %v want %v", c.r.URL, got, c.want)
		}
	}
	if o := FirefoxHeaderOrder(ResourceDocument); o[1] != "User-Agent" || o[len(o)-1] != "Priority" {
		t.Errorf("bad order %v", o)
	}
}

func TestClientSendsFirefoxHeadersOverHTTP(t *testing.T) {
	var got http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Write([]byte("ok"))
	}))
	defer ts.Close()
	c := newTestClient(t)
	resp, err := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL})
	if err != nil || string(resp.Body) != "ok" {
		t.Fatal(err, resp)
	}
	if got.Get("User-Agent") != config.DefaultFirefoxUA || got.Get("Sec-Fetch-Dest") != "document" {
		t.Errorf("headers: %v", got)
	}
	if got.Get("Accept-Encoding") != "gzip, deflate, br, zstd" {
		t.Errorf("accept-encoding %q (auto compression must be disabled)", got.Get("Accept-Encoding"))
	}
}

func tlsServer(t *testing.T, h2 bool, h http.Handler) *httptest.Server {
	ts := httptest.NewUnstartedServer(h)
	ts.EnableHTTP2 = h2
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts
}

func TestUTLSHandshakeAndReuse(t *testing.T) {
	for _, h2 := range []bool{true, false} {
		t.Run(fmt.Sprintf("h2=%v", h2), func(t *testing.T) {
			var conns sync.Map
			var n atomic.Int32
			ts := tlsServer(t, h2, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conns.Store(r.RemoteAddr, true)
				n.Add(1)
				fmt.Fprintf(w, "%s", r.Proto)
			}))
			c := newTestClient(t, WithTLSRootCAs(poolFor(ts)))
			wantProto := "HTTP/1.1"
			if h2 {
				wantProto = "HTTP/2.0"
			}
			var first *types.FetchResponse
			for i := 0; i < 4; i++ {
				resp, err := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL + "/p", BypassCache: true})
				if err != nil {
					t.Fatal(err)
				}
				if string(resp.Body) != wantProto {
					t.Fatalf("proto %q want %q", resp.Body, wantProto)
				}
				if i == 0 {
					first = resp
				} else if resp.TLSMs != 0 {
					t.Errorf("reused conn should have TLSMs=0, got %v", resp.TLSMs)
				}
			}
			if first.TLSMs <= 0 || first.TTFBMs <= 0 || first.TotalMs <= 0 {
				t.Errorf("timings: %+v", first)
			}
			cnt := 0
			conns.Range(func(_, _ any) bool { cnt++; return true })
			if cnt != 1 {
				t.Errorf("expected 1 connection reused, got %d", cnt)
			}
		})
	}
}

func TestResolveTLSProfile(t *testing.T) {
	for _, n := range []string{"Firefox_133", "Firefox_Auto", "", "Firefox_120", "Firefox_105", "bogus"} {
		if ResolveTLSProfile(n).Client == "" {
			t.Errorf("profile %q unresolved", n)
		}
	}
	if ResolveTLSProfile("Firefox_105").Version != "105" {
		t.Error("105 mismatch")
	}
}

func TestDecompress(t *testing.T) {
	plain := bytes.Repeat([]byte("cobalt firefox "), 500)
	var gz, df, zl, br, zs bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(plain)
	w.Close()
	fw, _ := flate.NewWriter(&df, 6)
	fw.Write(plain)
	fw.Close()
	zw := zlib.NewWriter(&zl)
	zw.Write(plain)
	zw.Close()
	bw := brotli.NewWriter(&br)
	bw.Write(plain)
	bw.Close()
	zenc, _ := zstd.NewWriter(&zs)
	zenc.Write(plain)
	zenc.Close()
	cases := map[string][]byte{"gzip": gz.Bytes(), "deflate": df.Bytes(), "deflate-zlib": zl.Bytes(), "br": br.Bytes(), "zstd": zs.Bytes()}
	for name, data := range cases {
		enc := strings.TrimSuffix(name, "-zlib")
		out, err := Decompress(data, enc)
		if err != nil || !bytes.Equal(out, plain) {
			t.Errorf("%s: err=%v eq=%v", name, err, bytes.Equal(out, plain))
		}
	}
	// chained: gzip then br (applied in that order)
	var chain bytes.Buffer
	bw2 := brotli.NewWriter(&chain)
	bw2.Write(gz.Bytes())
	bw2.Close()
	out, err := Decompress(chain.Bytes(), "gzip, br")
	if err != nil || !bytes.Equal(out, plain) {
		t.Errorf("chain: %v", err)
	}
	if _, err := Decompress([]byte("x"), "weird"); err == nil {
		t.Error("unknown encoding should error")
	}
}

func TestDecompressSizeCap(t *testing.T) {
	big := make([]byte, MaxDecodedSize+1024)
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(big)
	w.Close()
	if _, err := Decompress(gz.Bytes(), "gzip"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("want ErrTooLarge got %v", err)
	}
}

func TestClientDecodesAllEncodings(t *testing.T) {
	plain := bytes.Repeat([]byte("hello cobalt "), 100)
	enc := map[string]func() []byte{
		"gzip": func() []byte {
			var b bytes.Buffer
			w := gzip.NewWriter(&b)
			w.Write(plain)
			w.Close()
			return b.Bytes()
		},
		"deflate": func() []byte {
			var b bytes.Buffer
			w := zlib.NewWriter(&b)
			w.Write(plain)
			w.Close()
			return b.Bytes()
		},
		"br": func() []byte {
			var b bytes.Buffer
			w := brotli.NewWriter(&b)
			w.Write(plain)
			w.Close()
			return b.Bytes()
		},
		"zstd": func() []byte {
			var b bytes.Buffer
			w, _ := zstd.NewWriter(&b)
			w.Write(plain)
			w.Close()
			return b.Bytes()
		},
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e := strings.TrimPrefix(r.URL.Path, "/")
		w.Header().Set("Content-Encoding", e)
		w.Write(enc[e]())
	}))
	defer ts.Close()
	c := newTestClient(t)
	for name := range enc {
		resp, err := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL + "/" + name})
		if err != nil || !bytes.Equal(resp.Body, plain) {
			t.Errorf("%s: %v", name, err)
		} else if resp.Headers.Get("Content-Encoding") != "" {
			t.Errorf("%s: Content-Encoding not stripped", name)
		}
	}
}

func TestPartitionedJar(t *testing.T) {
	j := NewPartitionedJar()
	siteA, _ := url.Parse("https://a.com/")
	siteB, _ := url.Parse("https://b.com/")
	tracker, _ := url.Parse("https://tracker.net/px")
	j.SetCookies(siteA, tracker, []*http.Cookie{{Name: "id", Value: "A", SameSite: http.SameSiteNoneMode, Secure: true}})
	if cs := j.Cookies(siteA, tracker); len(cs) != 1 || cs[0].Value != "A" {
		t.Errorf("A partition: %v", cs)
	}
	if cs := j.Cookies(siteB, tracker); len(cs) != 0 {
		t.Errorf("B must not see A's tracker cookie: %v", cs)
	}
	j.SetCookies(siteB, tracker, []*http.Cookie{{Name: "id", Value: "B", SameSite: http.SameSiteNoneMode, Secure: true}})
	if cs := j.Cookies(siteB, tracker); len(cs) != 1 || cs[0].Value != "B" {
		t.Errorf("B partition: %v", cs)
	}
	if cs := j.Cookies(siteA, tracker); cs[0].Value != "A" {
		t.Error("A clobbered")
	}
}

func TestJarRules(t *testing.T) {
	j := NewPartitionedJar()
	now := time.Now()
	j.now = func() time.Time { return now }
	u, _ := url.Parse("https://www.example.com/app/page")
	other, _ := url.Parse("https://other.org/")
	j.SetCookies(u, u, []*http.Cookie{
		{Name: "dom", Value: "1", Domain: "example.com", Path: "/"},
		{Name: "host", Value: "1"}, // host-only, default path /app
		{Name: "sec", Value: "1", Secure: true, Path: "/"},
		{Name: "bad", Value: "1", Domain: "other.org"}, // rejected
		{Name: "tld", Value: "1", Domain: "com"},       // public suffix rejected
		{Name: "ma", Value: "1", MaxAge: 10, Path: "/"},
		{Name: "lax", Value: "1", Path: "/", SameSite: http.SameSiteLaxMode},
	})
	names := func(cs []*http.Cookie) string {
		var s []string
		for _, c := range cs {
			s = append(s, c.Name)
		}
		return strings.Join(s, ",")
	}
	got := names(j.Cookies(u, u))
	for _, n := range []string{"dom", "host", "sec", "ma", "lax"} {
		if !strings.Contains(got, n) {
			t.Errorf("missing %s in %s", n, got)
		}
	}
	if strings.Contains(got, "bad") || strings.Contains(got, "tld") {
		t.Errorf("invalid cookies stored: %s", got)
	}
	// path scoping
	root, _ := url.Parse("https://www.example.com/")
	if strings.Contains(names(j.Cookies(root, root)), "host") {
		t.Error("path /app cookie sent to /")
	}
	// sibling subdomain: domain cookie yes, host-only no
	sib, _ := url.Parse("https://api.example.com/app/")
	g := names(j.Cookies(sib, sib))
	if !strings.Contains(g, "dom") || strings.Contains(g, "host") {
		t.Errorf("sibling: %s", g)
	}
	// insecure
	ins, _ := url.Parse("http://www.example.com/app/")
	if strings.Contains(names(j.Cookies(ins, ins)), "sec") {
		t.Error("secure cookie over http")
	}
	// cross-site subresource: SameSite default Lax not sent
	if len(j.Cookies(other, u)) != 0 {
		t.Error("cross-site must not send non-None cookies")
	}
	// expiry & deletion
	now = now.Add(11 * time.Second)
	if strings.Contains(names(j.Cookies(u, u)), "ma") {
		t.Error("max-age cookie not expired")
	}
	j.SetCookies(u, u, []*http.Cookie{{Name: "dom", Domain: "example.com", Path: "/", MaxAge: -1}})
	if strings.Contains(names(j.Cookies(u, u)), "dom") {
		t.Error("delete failed")
	}
	j.SetCookies(u, u, []*http.Cookie{{Name: "past", Value: "1", Path: "/", Expires: now.Add(-time.Hour)}})
	if strings.Contains(names(j.Cookies(u, u)), "past") {
		t.Error("expired cookie stored")
	}
}

func TestClientCookiesAcrossRequests(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/set" {
			http.SetCookie(w, &http.Cookie{Name: "s", Value: "42", Path: "/"})
			return
		}
		w.Write([]byte(r.Header.Get("Cookie")))
	}))
	defer ts.Close()
	c := newTestClient(t)
	c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL + "/set"})
	resp, _ := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL + "/get"})
	if string(resp.Body) != "s=42" {
		t.Errorf("cookie header %q", resp.Body)
	}
}

func TestRedirects(t *testing.T) {
	var methods sync.Map
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/r/"):
			code := strings.TrimPrefix(r.URL.Path, "/r/")
			var n int
			fmt.Sscan(code, &n)
			http.Redirect(w, r, "/final", n)
		case r.URL.Path == "/loop":
			http.Redirect(w, r, "/loop", 302)
		case r.URL.Path == "/final":
			b := make([]byte, 16)
			k, _ := r.Body.Read(b)
			methods.Store("last", r.Method+":"+string(b[:k]))
			w.Write([]byte("final"))
		}
	}))
	defer ts.Close()
	c := newTestClient(t)
	for _, tc := range []struct {
		code int
		want string
	}{{301, "GET:"}, {302, "GET:"}, {303, "GET:"}, {307, "POST:data"}, {308, "POST:data"}} {
		resp, err := c.Fetch(context.Background(), &types.FetchRequest{URL: fmt.Sprintf("%s/r/%d", ts.URL, tc.code),
			Method: "POST", Body: []byte("data"), BypassCache: true})
		if err != nil || string(resp.Body) != "final" || !strings.HasSuffix(resp.URL, "/final") {
			t.Fatalf("%d: %v %+v", tc.code, err, resp)
		}
		if v, _ := methods.Load("last"); v != tc.want {
			t.Errorf("%d: got %v want %s", tc.code, v, tc.want)
		}
	}
	if _, err := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL + "/loop"}); err == nil ||
		!strings.Contains(err.Error(), "redirects") {
		t.Errorf("loop err: %v", err)
	}
}

func TestHTTPCache(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/ns":
			w.Header().Set("Cache-Control", "no-store")
		case "/nc":
			w.Header().Set("Cache-Control", "no-cache, max-age=60")
		case "/pragma":
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
		case "/exp":
			w.Header().Set("Expires", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
		default:
			w.Header().Set("Cache-Control", "max-age=60")
		}
		w.Write([]byte("body"))
	}))
	defer ts.Close()
	c := newTestClient(t)
	ctx := context.Background()
	f := func(p string, bypass bool) *types.FetchResponse {
		r, err := c.Fetch(ctx, &types.FetchRequest{URL: ts.URL + p, BypassCache: bypass})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if f("/a", false).FromCache {
		t.Error("first should miss")
	}
	r := f("/a", false)
	if !r.FromCache || string(r.Body) != "body" {
		t.Error("second should hit")
	}
	r.Body[0] = 'X' // safe copy
	if string(f("/a", false).Body) != "body" {
		t.Error("cache returned shared slice")
	}
	if f("/a", true).FromCache {
		t.Error("bypass ignored")
	}
	for _, p := range []string{"/ns", "/nc", "/pragma"} {
		f(p, false)
		if f(p, false).FromCache {
			t.Errorf("%s must not be cached", p)
		}
	}
	f("/exp", false)
	if !f("/exp", false).FromCache {
		t.Error("Expires should cache")
	}
	// POST never cached
	n := hits.Load()
	for i := 0; i < 2; i++ {
		c.Fetch(ctx, &types.FetchRequest{URL: ts.URL + "/a", Method: "POST"})
	}
	if hits.Load() != n+2 {
		t.Error("POST cached")
	}
}

func TestHTTPCacheEvictionAndTTL(t *testing.T) {
	c := NewHTTPCache(2, 1<<20)
	now := time.Now()
	c.now = func() time.Time { return now }
	mk := func() *types.FetchResponse {
		return &types.FetchResponse{StatusCode: 200, Body: []byte("x"), Headers: http.Header{"Cache-Control": {"max-age=10"}}}
	}
	c.Put("GET", "u1", mk())
	c.Put("GET", "u2", mk())
	c.Get("GET", "u1") // u2 is now LRU
	c.Put("GET", "u3", mk())
	if _, ok := c.Get("GET", "u2"); ok {
		t.Error("u2 should be evicted")
	}
	if _, ok := c.Get("GET", "u1"); !ok {
		t.Error("u1 should remain")
	}
	now = now.Add(11 * time.Second)
	if _, ok := c.Get("GET", "u1"); ok {
		t.Error("ttl expiry failed")
	}
	// byte bound
	b := NewHTTPCache(100, 4096)
	big := func() *types.FetchResponse {
		return &types.FetchResponse{StatusCode: 200, Body: make([]byte, 1000), Headers: http.Header{"Cache-Control": {"max-age=10"}}}
	}
	for i := 0; i < 10; i++ {
		b.Put("GET", fmt.Sprint(i), big())
	}
	if b.bytes > 4096 || b.Len() >= 10 {
		t.Errorf("byte bound violated: %d bytes %d entries", b.bytes, b.Len())
	}
}

func TestDNSCache(t *testing.T) {
	d := NewDNSCache(time.Minute, 2)
	now := time.Now()
	d.now = func() time.Time { return now }
	var calls atomic.Int32
	d.lookup = func(ctx context.Context, h string) ([]string, error) {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
		return []string{"10.0.0.1"}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, _, err := d.Resolve(context.Background(), "x.test")
			if err != nil || a[0] != "10.0.0.1" {
				t.Error(a, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("singleflight: %d lookups", calls.Load())
	}
	if _, dur, _ := d.Resolve(context.Background(), "x.test"); dur != 0 {
		t.Error("cache hit should report 0 duration")
	}
	now = now.Add(2 * time.Minute)
	d.Resolve(context.Background(), "x.test")
	if calls.Load() != 2 {
		t.Errorf("TTL expiry: %d lookups", calls.Load())
	}
	d.Resolve(context.Background(), "y.test")
	d.Resolve(context.Background(), "z.test")
	if d.Len() > 2 {
		t.Errorf("bound exceeded: %d", d.Len())
	}
}

func TestDialContextRecordsDNS(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()
	d := NewDNSCache(time.Minute, 8)
	d.lookup = func(context.Context, string) ([]string, error) {
		time.Sleep(20 * time.Millisecond)
		return []string{"127.0.0.1"}, nil
	}
	tm := &RequestTimings{}
	port := ts.Listener.Addr().String()[strings.LastIndex(ts.Listener.Addr().String(), ":")+1:]
	conn, err := d.DialContext(WithTimings(context.Background(), tm), "tcp", "fake.test:"+port)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if tm.DNSMs() < 15 {
		t.Errorf("DNSMs=%v", tm.DNSMs())
	}
}

const pageHTML = `<html><head><base href="/assets/">
<link rel="stylesheet" href="a.css"><link rel="preload" as="style" href="b.css">
<link rel="preload" as="image" href="/pre.png"><link rel="shortcut icon" href="fav.ico">
<link rel="preload" as="font" href="f.woff2"><link rel="stylesheet" href="a.css">
<link rel="stylesheet" href="data:text/css,x"></head><body>
<img src="i1.png"><img srcset="s1.png 1x, s2.png 2x"><img src="javascript:void(0)"><img src="#x">
<img src="mailto:a@b.c"><img src="data:image/png;base64,AAA"><img src="https://cdn.example.net/x.png">
</body></html>`

func TestPreScan(t *testing.T) {
	got := PreScanSubresources([]byte(pageHTML), "https://site.test/dir/page.html")
	want := []Subresource{
		{"https://site.test/assets/a.css", ResourceStylesheet},
		{"https://site.test/assets/b.css", ResourceStylesheet},
		{"https://site.test/pre.png", ResourceImage},
		{"https://site.test/assets/fav.ico", ResourceImage},
		{"https://site.test/assets/i1.png", ResourceImage},
		{"https://site.test/assets/s1.png", ResourceImage},
		{"https://cdn.example.net/x.png", ResourceImage},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %v want %v", i, got[i], want[i])
		}
	}
}

func TestFetchBatchAndPreFetch(t *testing.T) {
	var hits, cur, maxCur atomic.Int32
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			fmt.Fprintf(w, `<link rel=stylesheet href="/1.css"><img src="/2.png"><img src="/3.png">`)
			return
		}
		hits.Add(1)
		n := cur.Add(1)
		for {
			m := maxCur.Load()
			if n <= m || maxCur.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		cur.Add(-1)
		w.Header().Set("Cache-Control", "max-age=60")
		w.Write([]byte(r.URL.Path))
	}))
	defer ts.Close()
	cfg := testCfg()
	cfg.Net.MaxSubresourceConcurrency = 2
	c := NewClient(cfg, WithDisableBackgroundDecoys())
	defer c.Close()
	var reqs []*types.FetchRequest
	for i := 0; i < 6; i++ {
		reqs = append(reqs, &types.FetchRequest{URL: fmt.Sprintf("%s/x%d", ts.URL, i), IsSubresource: true})
	}
	resps, errs := c.FetchBatch(context.Background(), reqs)
	for i := range reqs {
		if errs[i] != nil || string(resps[i].Body) != fmt.Sprintf("/x%d", i) {
			t.Errorf("order broken at %d: %v", i, errs[i])
		}
	}
	if maxCur.Load() > 2 {
		t.Errorf("concurrency bound exceeded: %d", maxCur.Load())
	}
	home, _ := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL + "/"})
	before := hits.Load()
	if n := c.PreFetchSubresources(context.Background(), home.Body, ts.URL+"/"); n != 3 {
		t.Errorf("prefetch ok=%d", n)
	}
	r, _ := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL + "/2.png", IsSubresource: true})
	if !r.FromCache || hits.Load() != before+3 {
		t.Error("prefetch should warm cache")
	}
}

// fakePoisoner is a test double.
type fakePoisoner struct {
	mu         sync.Mutex
	enabled    bool
	started    bool
	closed     bool
	sender     func(context.Context, string, http.Header) (int, error)
	bursts     int
	shortHost  string
	cookieSeen int
}

func (f *fakePoisoner) Enabled() bool     { return f.enabled }
func (f *fakePoisoner) SetEnabled(e bool) { f.enabled = e }
func (f *fakePoisoner) Stats() types.PoisonStats {
	return types.PoisonStats{Enabled: f.enabled, DecoysSent: 7}
}
func (f *fakePoisoner) Start()       { f.started = true }
func (f *fakePoisoner) Close() error { f.closed = true; return nil }
func (f *fakePoisoner) SetSender(s func(context.Context, string, http.Header) (int, error)) {
	f.sender = s
}
func (f *fakePoisoner) ProcessURL(u string) (string, []string, bool) {
	if strings.Contains(u, "utm_source=") {
		return strings.Replace(u, "utm_source=track", "utm_source=noise", 1), []string{"tracker_param"}, true
	}
	return u, nil, false
}
func (f *fakePoisoner) NormalizeReferer(target, ref string) (string, bool) {
	if ref == "" {
		return ref, false
	}
	pu, _ := url.Parse(ref)
	o := pu.Scheme + "://" + pu.Host + "/"
	return o, o != ref
}
func (f *fakePoisoner) CheckShortCircuit(u string) (bool, int, string, []byte, string) {
	if f.shortHost != "" && strings.Contains(u, f.shortHost) {
		return true, 204, "text/plain", []byte("blocked"), "tracker_short_circuit"
	}
	return false, 0, "", nil, ""
}
func (f *fakePoisoner) PoisonTrackerCookies(h string, cs []*http.Cookie) ([]*http.Cookie, bool) {
	f.cookieSeen++
	out := make([]*http.Cookie, len(cs))
	for i, c := range cs {
		out[i] = &http.Cookie{Name: c.Name, Value: "poisoned"}
	}
	return out, true
}
func (f *fakePoisoner) TriggerDecoyBurst(context.Context) error { f.bursts++; return nil }

func TestPoisonerIntegration(t *testing.T) {
	var gotQuery, gotRef, gotCookie string
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotQuery, gotRef, gotCookie = r.URL.RawQuery, r.Header.Get("Referer"), r.Header.Get("Cookie")
		if r.URL.Path == "/set" {
			http.SetCookie(w, &http.Cookie{Name: "id", Value: "real", Path: "/"})
		}
	}))
	defer ts.Close()
	fp := &fakePoisoner{enabled: true, shortHost: "tracker.invalid"}
	c := NewClient(testCfg(), WithPoisoner(fp))
	defer func() {
		c.Close()
		if !fp.closed {
			t.Error("poisoner not closed")
		}
	}()
	if !fp.started || fp.sender == nil {
		t.Fatal("start/sender not wired")
	}
	ctx := context.Background()
	// short circuit
	n := hits.Load()
	r, err := c.Fetch(ctx, &types.FetchRequest{URL: "https://tracker.invalid/collect"})
	if err != nil || !r.ShortCircuited || r.StatusCode != 204 || string(r.Body) != "blocked" || hits.Load() != n {
		t.Fatalf("short-circuit: %v %+v", err, r)
	}
	if r.TotalMs > 5 {
		t.Errorf("short circuit slow: %vms", r.TotalMs)
	}
	// param poisoning + referer normalization
	r, err = c.Fetch(ctx, &types.FetchRequest{URL: ts.URL + "/p?utm_source=track", Referer: "https://news.example.com/a/b?q=1"})
	if err != nil || !r.Poisoned || len(r.PoisonActions) == 0 {
		t.Fatalf("poison: %v %+v", err, r)
	}
	if gotQuery != "utm_source=noise" || gotRef != "https://news.example.com/" {
		t.Errorf("query=%q ref=%q", gotQuery, gotRef)
	}
	// cookie poisoning
	c.Fetch(ctx, &types.FetchRequest{URL: ts.URL + "/set"})
	r, _ = c.Fetch(ctx, &types.FetchRequest{URL: ts.URL + "/c"})
	if gotCookie != "id=poisoned" || !r.Poisoned {
		t.Errorf("cookie=%q poisoned=%v", gotCookie, r.Poisoned)
	}
	// delegation
	c.SetPoisoningEnabled(false)
	if c.IsPoisoningEnabled() || c.PoisonStats().DecoysSent != 7 {
		t.Error("delegation broken")
	}
	c.TriggerDecoyBurst(ctx)
	if fp.bursts != 1 {
		t.Error("burst not delegated")
	}
	// sender bypasses short-circuit & cache, no recursion
	n = hits.Load()
	code, err := fp.sender(ctx, ts.URL+"/decoy?utm_source=track", http.Header{"X-Decoy": {"1"}})
	if err != nil || code != 200 || hits.Load() != n+1 || gotQuery != "utm_source=track" {
		t.Errorf("sender: %d %v q=%q", code, err, gotQuery)
	}
}

func TestNoopPoisonerDefault(t *testing.T) {
	c := newTestClient(t)
	if !c.IsPoisoningEnabled() {
		t.Error("default cfg has poisoning enabled")
	}
	c.SetPoisoningEnabled(false)
	if c.IsPoisoningEnabled() || c.Identity().UserAgent != config.DefaultFirefoxUA {
		t.Error("noop/identity")
	}
	if err := c.TriggerDecoyBurst(context.Background()); err != nil {
		t.Error(err)
	}
}

func TestFetchErrors(t *testing.T) {
	c := newTestClient(t)
	if _, err := c.Fetch(context.Background(), nil); err == nil {
		t.Error("nil req")
	}
	if _, err := c.Fetch(context.Background(), &types.FetchRequest{URL: "ftp://x/"}); err == nil {
		t.Error("ftp should fail")
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer ts.Close()
	if _, err := c.Fetch(context.Background(), &types.FetchRequest{URL: ts.URL, Timeout: 50 * time.Millisecond}); err == nil {
		t.Error("timeout expected")
	}
}

func TestImageAcceptExcludesAVIF(t *testing.T) {
	id := config.Default().Firefox.ToIdentity()

	imgReq, _ := http.NewRequest("GET", "https://cdn.example.com/photo.webp", nil)
	ApplyFirefoxHeaders(imgReq, id, ResourceImage, imgReq.URL.String(), "https://search.brave.com/search?q=youtube")
	imgAccept := imgReq.Header.Get("Accept")
	if strings.Contains(strings.ToLower(imgAccept), "image/avif") {
		t.Fatalf("image Accept must not advertise undecodable image/avif: %q", imgAccept)
	}
	for _, want := range []string{"image/webp", "image/png", "image/jpeg", "image/gif", "image/svg+xml"} {
		if !strings.Contains(imgAccept, want) {
			t.Errorf("image Accept %q missing %q", imgAccept, want)
		}
	}

	// Document navigation Accept must still match Firefox 133 strictly.
	docReq, _ := http.NewRequest("GET", "https://search.brave.com/search?q=youtube", nil)
	ApplyFirefoxHeaders(docReq, id, ResourceDocument, docReq.URL.String(), "")
	if got := docReq.Header.Get("Accept"); got != acceptDocument {
		t.Fatalf("document Accept = %q, want %q", got, acceptDocument)
	}
}
