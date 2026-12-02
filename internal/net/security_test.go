package net

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/cinderflaer/cobalt/internal/types"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func resp(code int, hdr http.Header, body string) *http.Response {
	if hdr == nil {
		hdr = http.Header{}
	}
	return &http.Response{StatusCode: code, Status: fmt.Sprint(code), Header: hdr, Body: io.NopCloser(strings.NewReader(body))}
}

func TestSecurity_RedirectStripsCredentialsCrossOrigin(t *testing.T) {
	var seen []http.Header
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.Header.Clone())
		if r.URL.Host == "a.example.com" && r.URL.Path == "/" {
			return resp(302, http.Header{"Location": {"https://evil.test/x"}}, ""), nil
		}
		return resp(200, nil, "ok"), nil
	})
	c := newTestClient(t, WithTransport(rt))
	_, err := c.Fetch(context.Background(), &types.FetchRequest{URL: "https://a.example.com/",
		Headers: http.Header{"Authorization": {"Bearer s3cret"}, "Cookie": {"sid=1"}, "Proxy-Authorization": {"x"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("hops %d", len(seen))
	}
	if seen[0].Get("Authorization") == "" {
		t.Fatal("same-origin first hop must keep Authorization")
	}
	for _, k := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if v := seen[1].Get(k); v != "" {
			t.Fatalf("%s leaked cross-origin: %q", k, v)
		}
	}
}

func TestSecurity_RedirectToNonHTTPSchemeRejected(t *testing.T) {
	for _, loc := range []string{"file:///etc/passwd", "cobalt://settings", "javascript:alert(1)", "data:text/html,x"} {
		rt := rtFunc(func(r *http.Request) (*http.Response, error) {
			return resp(302, http.Header{"Location": {loc}}, ""), nil
		})
		c := newTestClient(t, WithTransport(rt))
		if _, err := c.Fetch(context.Background(), &types.FetchRequest{URL: "https://a.example.com/"}); err == nil {
			t.Fatalf("redirect to %s accepted", loc)
		}
	}
}

func TestSecurity_CacheNotSharedAcrossSitesOrCredentials(t *testing.T) {
	n := 0
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		n++
		return resp(200, http.Header{"Cache-Control": {"max-age=60"}}, "body"), nil
	})
	c := newTestClient(t, WithTransport(rt))
	ctx := context.Background()
	sub := func(top string) *types.FetchRequest {
		return &types.FetchRequest{URL: "https://cdn.test/lib.png", Referer: top, IsSubresource: true}
	}
	c.Fetch(ctx, sub("https://site-a.test/"))
	r, _ := c.Fetch(ctx, sub("https://site-b.test/"))
	if r.FromCache || n != 2 {
		t.Fatalf("cache entry leaked across top-level sites (n=%d)", n)
	}
	r, _ = c.Fetch(ctx, sub("https://site-b.test/"))
	if !r.FromCache {
		t.Fatal("same-site should hit cache")
	}
	// Authorized responses are never cached.
	n = 0
	a := &types.FetchRequest{URL: "https://api.test/me", Headers: http.Header{"Authorization": {"Bearer t"}}}
	c.Fetch(ctx, a)
	c.Fetch(ctx, a)
	if n != 2 {
		t.Fatalf("response to Authorization request was cached (n=%d)", n)
	}
	if r, _ := c.Fetch(ctx, &types.FetchRequest{URL: "https://api.test/me"}); r.FromCache {
		t.Fatal("authorized response served to unauthenticated request")
	}
}

func TestSecurity_CookieJarBounded(t *testing.T) {
	j := NewPartitionedJar()
	u, _ := url.Parse("https://flood.test/")
	var cs []*http.Cookie
	for i := 0; i < 5000; i++ {
		cs = append(cs, &http.Cookie{Name: fmt.Sprintf("c%d", i), Value: "v", Path: "/"})
	}
	cs = append(cs, &http.Cookie{Name: "big", Value: strings.Repeat("A", 1<<20), Path: "/"})
	j.SetCookies(u, u, cs)
	got := j.Cookies(u, u)
	if len(got) > maxCookiesPerSite {
		t.Fatalf("per-site cookie cap exceeded: %d", len(got))
	}
	for _, c := range got {
		if c.Name == "big" {
			t.Fatal("oversize cookie stored")
		}
	}
	for i := 0; i < 200; i++ {
		h, _ := url.Parse(fmt.Sprintf("https://h%d.test/", i))
		var batch []*http.Cookie
		for k := 0; k < 100; k++ {
			batch = append(batch, &http.Cookie{Name: fmt.Sprintf("k%d", k), Value: "v"})
		}
		j.SetCookies(h, h, batch)
	}
	total := 0
	for _, bh := range j.data {
		for _, m := range bh {
			total += len(m)
		}
	}
	if total > maxCookiesTotal {
		t.Fatalf("jar total cap exceeded: %d", total)
	}
}

func TestSecurity_PrescanBounded(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 50000; i++ {
		fmt.Fprintf(&b, `<img src="/i%d.png">`, i)
	}
	if got := PreScanSubresources([]byte(b.String()), "https://x.test/"); len(got) > MaxPrescanSubresources {
		t.Fatalf("prescan returned %d subresources", len(got))
	}
}

func TestSecurity_CacheRejectsSetCookieAndVaryCookie(t *testing.T) {
	cache := NewHTTPCache(32, 1<<20)
	respSetCookie := &types.FetchResponse{
		URL:        "https://a.test/profile",
		StatusCode: http.StatusOK,
		Headers: http.Header{
			"Cache-Control": []string{"max-age=3600"},
			"Set-Cookie":    []string{"sid=secret; HttpOnly; Secure"},
		},
		Body: []byte("sensitive"),
	}
	if cache.Put(http.MethodGet, "a.test|https://a.test/profile", respSetCookie) {
		t.Fatal("cache must not store responses carrying Set-Cookie")
	}

	respVaryCookie := &types.FetchResponse{
		URL:        "https://a.test/dash",
		StatusCode: http.StatusOK,
		Headers: http.Header{
			"Cache-Control": []string{"max-age=3600"},
			"Vary":          []string{"Accept-Encoding, Cookie"},
		},
		Body: []byte("personalized"),
	}
	if cache.Put(http.MethodGet, "a.test|https://a.test/dash", respVaryCookie) {
		t.Fatal("cache must not store responses with Vary: Cookie")
	}
}

func TestSecurity_DecompressEncodingLayerCap(t *testing.T) {
	chain := strings.TrimSuffix(strings.Repeat("gzip, ", maxEncodingLayers+2), ", ")
	if _, err := Decompress([]byte("dummy"), chain); err == nil {
		t.Fatal("expected excessive Content-Encoding layer chain to be rejected")
	}
}

func TestSecurity_SendRawRejectsNonHTTPScheme(t *testing.T) {
	c := NewClient(nil, WithDisableBackgroundDecoys())
	defer c.Close()
	for _, bad := range []string{"cobalt://poison", "file:///etc/passwd", "javascript:alert(1)"} {
		if _, err := c.sendRaw(context.Background(), bad, nil); err == nil {
			t.Fatalf("sendRaw accepted disallowed scheme %q", bad)
		}
	}
}
