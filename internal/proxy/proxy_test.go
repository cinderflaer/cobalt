package proxy

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/mod"
	cnet "github.com/cinderflaer/cobalt/internal/net"
	"github.com/cinderflaer/cobalt/internal/types"
)

func upstreamPoolFor(ts *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	return pool
}

func proxyClientFor(t *testing.T, srv *Server, checkRedirect func(*http.Request, []*http.Request) error) *http.Client {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(srv.CACertPEM()) {
		t.Fatal("failed to parse proxy CA PEM")
	}
	pu, err := url.Parse(srv.ProxyURL())
	if err != nil {
		t.Fatalf("parse proxy url: %v", err)
	}
	tr := &http.Transport{
		Proxy: http.ProxyURL(pu),
		TLSClientConfig: &tls.Config{
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		},
		DisableCompression: true,
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{
		Transport:     tr,
		Timeout:       10 * time.Second,
		CheckRedirect: checkRedirect,
	}
}

func newTestModManager(t *testing.T) *mod.Manager {
	t.Helper()
	cfg := config.Default()
	cfg.Mods.Dirs = nil // use built-in embedded mods only for determinism
	mgr, err := mod.NewManager(cfg.Mods, mod.WithStatePath(filepath.Join(t.TempDir(), "mods-state.json")))
	if err != nil {
		t.Fatalf("mod.NewManager: %v", err)
	}
	return mgr
}

func newTestNetClient(t *testing.T, cfg *config.Config) *cnet.Client {
	t.Helper()
	if cfg == nil {
		cfg = config.Default()
	}
	nc := cnet.NewClient(cfg, cnet.WithDisableBackgroundDecoys())
	t.Cleanup(func() { _ = nc.Close() })
	return nc
}

func TestCA_MintVerifyAndLRUEviction(t *testing.T) {
	ca, err := NewCA(4)
	if err != nil {
		t.Fatalf("NewCA: %v", err)
	}

	caCert := ca.CACert()
	if caCert.Subject.CommonName != "Cobalt Local Privacy Proxy CA" {
		t.Fatalf("unexpected CA CN: %q", caCert.Subject.CommonName)
	}
	if !caCert.IsCA {
		t.Fatal("expected IsCA=true")
	}
	if _, ok := caCert.PublicKey.(*ecdsa.PublicKey); !ok {
		t.Fatalf("expected ECDSA CA public key, got %T", caCert.PublicKey)
	}
	if dur := caCert.NotAfter.Sub(caCert.NotBefore); dur < 23*time.Hour || dur > 25*time.Hour {
		t.Fatalf("expected ~24h CA validity, got %v", dur)
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.CACertPEM()) {
		t.Fatal("CACertPEM invalid")
	}

	// DNS hostname leaf + GetCertificate cache hit.
	c1, err := ca.GetCertificate(&tls.ClientHelloInfo{ServerName: "example.com"})
	if err != nil {
		t.Fatalf("GetCertificate(example.com): %v", err)
	}
	if _, err := c1.Leaf.Verify(x509.VerifyOptions{
		DNSName: "example.com",
		Roots:   roots,
		KeyUsages: []x509.ExtKeyUsage{
			x509.ExtKeyUsageServerAuth,
		},
	}); err != nil {
		t.Fatalf("leaf verify(example.com): %v", err)
	}
	c2, err := ca.CertForHost("EXAMPLE.COM.")
	if err != nil {
		t.Fatalf("CertForHost(EXAMPLE.COM.): %v", err)
	}
	if c1 != c2 {
		t.Fatal("expected cached leaf certificate pointer to match")
	}

	// IP literal SAN leaf.
	ipCert, err := ca.CertForHost("127.0.0.1")
	if err != nil {
		t.Fatalf("CertForHost(127.0.0.1): %v", err)
	}
	if _, err := ipCert.Leaf.Verify(x509.VerifyOptions{
		DNSName: "127.0.0.1",
		Roots:   roots,
	}); err != nil {
		t.Fatalf("leaf verify(127.0.0.1): %v", err)
	}

	// Bounded LRU eviction (cap = 4).
	for i := 0; i < 10; i++ {
		host := fmt.Sprintf("host-%d.example.com", i)
		if _, err := ca.CertForHost(host); err != nil {
			t.Fatalf("CertForHost(%s): %v", host, err)
		}
	}
	if got := ca.CacheLen(); got > 4 {
		t.Fatalf("expected cache len <= 4, got %d", got)
	}
}

func TestProxy_HTTPSConnectMITMAndFirefoxUA(t *testing.T) {
	for _, enableH2 := range []bool{false, true} {
		name := "h1"
		if enableH2 {
			name = "h2"
		}
		t.Run(name, func(t *testing.T) {
			var gotUA, gotLang, gotDNT, gotGPC, gotSecCH, gotProxyAuth string
			var mu sync.Mutex

			ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				gotUA = r.Header.Get("User-Agent")
				gotLang = r.Header.Get("Accept-Language")
				gotDNT = r.Header.Get("DNT")
				gotGPC = r.Header.Get("Sec-GPC")
				gotSecCH = r.Header.Get("Sec-Ch-Ua")
				gotProxyAuth = r.Header.Get("Proxy-Authorization")
				mu.Unlock()
				w.Header().Set("Content-Type", "text/plain")
				_, _ = io.WriteString(w, "hello-from-upstream-"+r.Proto)
			}))
			ts.EnableHTTP2 = enableH2
			ts.StartTLS()
			defer ts.Close()

			nc := newTestNetClient(t, config.Default())
			srv, err := New(nc, nil, WithUpstreamRootCAs(upstreamPoolFor(ts)))
			if err != nil {
				t.Fatalf("proxy.New: %v", err)
			}
			defer srv.Close()

			client := proxyClientFor(t, srv, nil)
			req, err := http.NewRequest(http.MethodGet, ts.URL+"/hello", nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Header.Set("User-Agent", "WebKitGTK/2.46 Safari/605.1.15")
			req.Header.Set("Sec-Ch-Ua", `"Chromium";v="120"`)
			req.Header.Set("Proxy-Authorization", "Basic c2VjcmV0")

			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("client.Do: %v", err)
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, body = %q", resp.StatusCode, string(body))
			}
			if !strings.HasPrefix(string(body), "hello-from-upstream-") {
				t.Fatalf("unexpected body: %q", string(body))
			}

			// Verify client saw a leaf cert signed by the proxy's ephemeral CA.
			if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
				t.Fatal("missing TLS peer certificates")
			}
			peer := resp.TLS.PeerCertificates[0]
			if peer.Issuer.CommonName != "Cobalt Local Privacy Proxy CA" {
				t.Fatalf("expected proxy CA issuer, got %q", peer.Issuer.CommonName)
			}

			mu.Lock()
			defer mu.Unlock()
			if gotUA != config.DefaultFirefoxUA {
				t.Fatalf("expected Firefox 133 UA %q, got %q", config.DefaultFirefoxUA, gotUA)
			}
			if gotLang != config.DefaultFirefoxAcceptLanguage {
				t.Fatalf("expected Accept-Language %q, got %q", config.DefaultFirefoxAcceptLanguage, gotLang)
			}
			if gotDNT != "1" || gotGPC != "1" {
				t.Fatalf("expected DNT=1 and Sec-GPC=1, got DNT=%q Sec-GPC=%q", gotDNT, gotGPC)
			}
			if gotSecCH != "" {
				t.Fatalf("expected Sec-Ch-Ua stripped, got %q", gotSecCH)
			}
			if gotProxyAuth != "" {
				t.Fatalf("expected Proxy-Authorization stripped, got %q", gotProxyAuth)
			}
		})
	}
}

type failRoundTripper struct {
	hits atomic.Int64
}

func (f *failRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	f.hits.Add(1)
	return nil, fmt.Errorf("unexpected upstream request to %s", r.URL.String())
}

func TestProxy_UBlockOriginBlocksAdsZeroUpstream(t *testing.T) {
	nc := newTestNetClient(t, config.Default())
	mgr := newTestModManager(t)
	rt := &failRoundTripper{}

	srv, err := New(nc, mgr, WithUpstreamTransport(rt))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	client := proxyClientFor(t, srv, nil)

	// 1. Ad script blocked by built-in uBlock Origin (||googlesyndication.com^).
	req, err := http.NewRequest(http.MethodGet, "https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Sec-Fetch-Dest", "script")
	req.Header.Set("Referer", "https://news.example.com/")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do(adsbygoogle): %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.Header.Get("X-Cobalt-Blocked") != "true" {
		t.Fatalf("expected X-Cobalt-Blocked=true, got %q (status=%d)", resp.Header.Get("X-Cobalt-Blocked"), resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") {
		t.Fatalf("expected benign JS response for blocked script, got status=%d ct=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Type"), string(body))
	}

	// 2. Ad XHR/beacon blocked with 204 No Content.
	req2, _ := http.NewRequest(http.MethodGet, "https://ad.doubleclick.net/collect", nil)
	req2.Header.Set("Sec-Fetch-Dest", "empty")
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("client.Do(doubleclick): %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 No Content for blocked XHR, got %d", resp2.StatusCode)
	}

	// 3. Ad image blocked with 1x1 GIF.
	req3, _ := http.NewRequest(http.MethodGet, "https://ad.doubleclick.net/pixel.png", nil)
	req3.Header.Set("Sec-Fetch-Dest", "image")
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatalf("client.Do(doubleclick img): %v", err)
	}
	imgBody, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK || resp3.Header.Get("Content-Type") != "image/gif" || !bytes.HasPrefix(imgBody, []byte("GIF89a")) {
		t.Fatalf("expected 1x1 GIF for blocked image, got status=%d ct=%q len=%d", resp3.StatusCode, resp3.Header.Get("Content-Type"), len(imgBody))
	}

	if hits := rt.hits.Load(); hits != 0 {
		t.Fatalf("expected ZERO upstream hits, got %d", hits)
	}
	st := srv.Stats()
	if st.RequestsBlocked < 3 || st.RequestsForwarded != 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}
}

func TestProxy_CleanLinksUnwrapRedirect302(t *testing.T) {
	nc := newTestNetClient(t, config.Default())
	mgr := newTestModManager(t)
	rt := &failRoundTripper{}

	srv, err := New(nc, mgr, WithUpstreamTransport(rt))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	noFollow := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client := proxyClientFor(t, srv, noFollow)

	req, err := http.NewRequest(http.MethodGet, "https://duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fvideo", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Dest", "document")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do(ddg relay): %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 Found, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "https://example.com/video" {
		t.Fatalf("expected Location https://example.com/video, got %q", loc)
	}
	if hits := rt.hits.Load(); hits != 0 {
		t.Fatalf("expected ZERO upstream hits on duckduckgo.com, got %d", hits)
	}
	if st := srv.Stats(); st.LinksUnwrapped != 1 {
		t.Fatalf("expected LinksUnwrapped=1, got %+v", st)
	}
}

func TestProxy_SubresourceParamRewriteForwardsCleanedURL(t *testing.T) {
	var gotRawQuery string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRawQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = io.WriteString(w, "console.log('ok');")
	}))
	defer ts.Close()

	nc := newTestNetClient(t, config.Default())
	mgr := newTestModManager(t)

	srv, err := New(nc, mgr, WithUpstreamRootCAs(upstreamPoolFor(ts)))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	noFollow := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client := proxyClientFor(t, srv, noFollow)

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/app.js?v=42&utm_source=tracker&fbclid=abc123", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Sec-Fetch-Dest", "script")
	req.Header.Set("Sec-Fetch-Mode", "no-cors")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK (not 302) for subresource rewrite, got %d", resp.StatusCode)
	}
	if string(body) != "console.log('ok');" {
		t.Fatalf("unexpected body: %q", string(body))
	}
	if gotRawQuery != "v=42" {
		t.Fatalf("expected cleaned upstream query v=42, got %q", gotRawQuery)
	}
}

func TestProxy_DataPoisoningShortCircuitAndCookiePoisoning(t *testing.T) {
	var gotCookie string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		_, _ = io.WriteString(w, "ok")
	}))
	defer ts.Close()

	nc := newTestNetClient(t, config.Default())
	// Pass mods=nil to specifically verify Data Poisoning layer short-circuiting.
	srv, err := New(nc, nil, WithUpstreamRootCAs(upstreamPoolFor(ts)))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	client := proxyClientFor(t, srv, nil)

	// 1. Known tracker short-circuited without upstream I/O.
	resp, err := client.Get("https://www.google-analytics.com/analytics.js")
	if err != nil {
		t.Fatalf("Get tracker: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Cobalt-Poisoned") != "short-circuit" {
		t.Fatalf("expected short-circuited tracker, got status=%d header=%q body=%q",
			resp.StatusCode, resp.Header.Get("X-Cobalt-Poisoned"), string(body))
	}
	if st := srv.Stats(); st.TrackersShortCircuited != 1 {
		t.Fatalf("expected TrackersShortCircuited=1, got %+v", st)
	}

	// 2. Normal request preserves session cookie while poisoning tracker cookies.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/page", nil)
	req.Header.Set("Cookie", "session_id=keepme123; _ga=GA1.1.REALUSER.999999")
	resp2, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do page: %v", err)
	}
	resp2.Body.Close()
	if !strings.Contains(gotCookie, "session_id=keepme123") {
		t.Fatalf("expected session cookie preserved, got %q", gotCookie)
	}
	if strings.Contains(gotCookie, "REALUSER") {
		t.Fatalf("expected _ga cookie value poisoned, got %q", gotCookie)
	}
}

func TestProxy_ModSyntheticResponse(t *testing.T) {
	nc := newTestNetClient(t, config.Default())
	mgr := newTestModManager(t)
	if err := mgr.RegisterNativeMod(mod.NativeMod{
		ID:               "test-synth",
		Name:             "Synthetic Responder",
		EnabledByDefault: true,
		Permissions:      []string{"engine.net"},
		Matches:          []string{"https://synth.example/*"},
		OnRequest: func(ctx *types.ModHookContext) error {
			mod.SetSyntheticResponse(ctx, http.StatusCreated, "text/plain", "synthetic-payload")
			return nil
		},
	}); err != nil {
		t.Fatalf("RegisterNativeMod: %v", err)
	}

	rt := &failRoundTripper{}
	srv, err := New(nc, mgr, WithUpstreamTransport(rt))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	client := proxyClientFor(t, srv, nil)
	resp, err := client.Get("https://synth.example/test")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated || string(body) != "synthetic-payload" {
		t.Fatalf("unexpected synthetic response: status=%d body=%q", resp.StatusCode, string(body))
	}
	if rt.hits.Load() != 0 {
		t.Fatalf("expected zero upstream hits, got %d", rt.hits.Load())
	}
}

func TestProxy_Range206Streaming(t *testing.T) {
	payload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
	largeChunk := bytes.Repeat([]byte("VIDEOSTREAMDATA!"), 64*1024) // 1 MiB

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "video.mp4", time.Unix(1700000000, 0), bytes.NewReader(payload))
		case "/stream.webm":
			w.Header().Set("Content-Type", "video/webm")
			// Chunked response (no Content-Length) to test unbuffered streaming.
			fl, _ := w.(http.Flusher)
			for off := 0; off < len(largeChunk); off += 64 * 1024 {
				end := off + 64*1024
				if end > len(largeChunk) {
					end = len(largeChunk)
				}
				_, _ = w.Write(largeChunk[off:end])
				if fl != nil {
					fl.Flush()
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	nc := newTestNetClient(t, config.Default())
	srv, err := New(nc, nil, WithUpstreamRootCAs(upstreamPoolFor(ts)))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	client := proxyClientFor(t, srv, nil)

	// 1. Range: bytes=0-9 -> 206 Partial Content.
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/video.mp4", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Range", "bytes=0-9")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do(range): %v", err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read range body: %v", err)
	}

	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", resp.StatusCode)
	}
	wantCR := fmt.Sprintf("bytes 0-9/%d", len(payload))
	if cr := resp.Header.Get("Content-Range"); cr != wantCR {
		t.Fatalf("expected Content-Range %q, got %q", wantCR, cr)
	}
	if ar := resp.Header.Get("Accept-Ranges"); ar != "bytes" {
		t.Fatalf("expected Accept-Ranges=bytes, got %q", ar)
	}
	if string(got) != "0123456789" {
		t.Fatalf("expected exact slice 0123456789, got %q", string(got))
	}

	// 2. Chunked 1 MiB stream.
	resp2, err := client.Get(ts.URL + "/stream.webm")
	if err != nil {
		t.Fatalf("Get stream.webm: %v", err)
	}
	gotLarge, err := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if err != nil {
		t.Fatalf("read stream.webm: %v", err)
	}
	if !bytes.Equal(gotLarge, largeChunk) {
		t.Fatalf("streamed chunked payload mismatch: got %d bytes, want %d", len(gotLarge), len(largeChunk))
	}
	if st := srv.Stats(); st.BytesStreamed < uint64(len(largeChunk)+10) {
		t.Fatalf("expected BytesStreamed >= %d, got %d", len(largeChunk)+10, st.BytesStreamed)
	}
}

func TestProxy_PostJSONAndHeaders(t *testing.T) {
	type payload struct {
		VideoID string `json:"videoId"`
		Client  string `json:"client"`
	}

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Origin", "https://www.youtube.com")
			w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "expected POST", http.StatusMethodNotAllowed)
			return
		}
		var p payload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "pref", Value: "dark", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: "lang", Value: "en", Path: "/"})
		w.Header().Set("Access-Control-Allow-Origin", "https://www.youtube.com")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"echoVideoId": p.VideoID,
			"echoClient":  p.Client,
			"ct":          r.Header.Get("Content-Type"),
		})
	}))
	defer ts.Close()

	nc := newTestNetClient(t, config.Default())
	srv, err := New(nc, nil, WithUpstreamRootCAs(upstreamPoolFor(ts)))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	client := proxyClientFor(t, srv, nil)

	// CORS OPTIONS preflight.
	optReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/youtubei/v1/player", nil)
	optResp, err := client.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS: %v", err)
	}
	optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent || optResp.Header.Get("Access-Control-Allow-Origin") != "https://www.youtube.com" {
		t.Fatalf("unexpected OPTIONS response: status=%d cors=%q", optResp.StatusCode, optResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// POST JSON body.
	rawJSON := `{"videoId":"dQw4w9WgXcQ","client":"WEB"}`
	resp, err := client.Post(ts.URL+"/youtubei/v1/player", "application/json", strings.NewReader(rawJSON))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var out map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if out["echoVideoId"] != "dQw4w9WgXcQ" || out["echoClient"] != "WEB" || out["ct"] != "application/json" {
		t.Fatalf("unexpected JSON echo: %+v", out)
	}
	if len(resp.Cookies()) != 2 {
		t.Fatalf("expected 2 Set-Cookie headers preserved, got %d: %v", len(resp.Cookies()), resp.Header.Values("Set-Cookie"))
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://www.youtube.com" {
		t.Fatalf("missing CORS header: %q", resp.Header.Get("Access-Control-Allow-Origin"))
	}
}

func TestProxy_WebSocketUpgradePassThrough(t *testing.T) {
	var gotUA atomic.Value
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(w, "expected websocket upgrade", http.StatusBadRequest)
			return
		}
		gotUA.Store(r.Header.Get("User-Agent"))
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, brw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()

		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: test-accept\r\n\r\n")
		line, err := brw.ReadString('\n')
		if err == nil {
			_, _ = io.WriteString(conn, "echo:"+line)
		}
	}))
	defer ts.Close()

	nc := newTestNetClient(t, config.Default())
	srv, err := New(nc, nil, WithUpstreamRootCAs(upstreamPoolFor(ts)))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	// Perform raw CONNECT + TLS handshake + HTTP/1.1 WebSocket Upgrade through proxy.
	rawConn, err := net.DialTimeout("tcp", srv.Addr(), 5*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer rawConn.Close()

	upAddr := ts.Listener.Addr().String()
	fmt.Fprintf(rawConn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", upAddr, upAddr)
	br := bufio.NewReader(rawConn)
	connectResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || connectResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT failed: resp=%v err=%v", connectResp, err)
	}

	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(srv.CACertPEM())
	upHost, _, _ := net.SplitHostPort(upAddr)
	tlsConn := tls.Client(rawConn, &tls.Config{RootCAs: caPool, ServerName: upHost, MinVersion: tls.VersionTLS12})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatalf("MITM TLS handshake: %v", err)
	}
	defer tlsConn.Close()

	fmt.Fprintf(tlsConn, "GET /ws HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nUser-Agent: WebKit\r\n\r\n", upAddr)
	tlsBR := bufio.NewReader(tlsConn)
	wsResp, err := http.ReadResponse(tlsBR, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("ReadResponse(ws): %v", err)
	}
	if wsResp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got %d", wsResp.StatusCode)
	}

	if _, err := io.WriteString(tlsConn, "ping-cobalt\n"); err != nil {
		t.Fatalf("write ws frame: %v", err)
	}
	echo, err := tlsBR.ReadString('\n')
	if err != nil {
		t.Fatalf("read ws echo: %v", err)
	}
	if echo != "echo:ping-cobalt\n" {
		t.Fatalf("expected echo:ping-cobalt\\n, got %q", echo)
	}
	if ua, _ := gotUA.Load().(string); ua != config.DefaultFirefoxUA {
		t.Fatalf("expected Firefox UA on WebSocket upgrade, got %q", ua)
	}
}

func TestProxy_SecurityRejections(t *testing.T) {
	nc := newTestNetClient(t, config.Default())
	// Production defaults: loopback & private targets disabled.
	srv, err := New(nc, nil)
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	// Verify listener is strictly loopback.
	host, _, err := net.SplitHostPort(srv.Addr())
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("expected 127.0.0.1 listener, got %q", srv.Addr())
	}

	sendRaw := func(rawReq string) int {
		t.Helper()
		conn, err := net.DialTimeout("tcp", srv.Addr(), 3*time.Second)
		if err != nil {
			t.Fatalf("dial proxy: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := io.WriteString(conn, rawReq); err != nil {
			t.Fatalf("write raw req: %v", err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
		if err != nil {
			t.Fatalf("read raw resp: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	forbiddenTargets := []struct {
		name string
		raw  string
	}{
		{"connect_ssh_port", "CONNECT example.com:22 HTTP/1.1\r\nHost: example.com:22\r\n\r\n"},
		{"connect_smtp_port", "CONNECT example.com:25 HTTP/1.1\r\nHost: example.com:25\r\n\r\n"},
		{"connect_aws_metadata", "CONNECT 169.254.169.254:443 HTTP/1.1\r\nHost: 169.254.169.254:443\r\n\r\n"},
		{"connect_rfc1918_10", "CONNECT 10.0.0.1:443 HTTP/1.1\r\nHost: 10.0.0.1:443\r\n\r\n"},
		{"connect_rfc1918_192", "CONNECT 192.168.1.1:443 HTTP/1.1\r\nHost: 192.168.1.1:443\r\n\r\n"},
		{"connect_loopback_default", "CONNECT 127.0.0.1:443 HTTP/1.1\r\nHost: 127.0.0.1:443\r\n\r\n"},
		{"connect_self_loop", fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", srv.Addr(), srv.Addr())},
		{"scheme_cobalt", "GET cobalt://settings HTTP/1.1\r\nHost: settings\r\n\r\n"},
		{"scheme_file", "GET file:///etc/passwd HTTP/1.1\r\nHost: localhost\r\n\r\n"},
		{"scheme_javascript", "GET javascript:alert(1) HTTP/1.1\r\nHost: example.com\r\n\r\n"},
	}

	for _, tc := range forbiddenTargets {
		t.Run(tc.name, func(t *testing.T) {
			if code := sendRaw(tc.raw); code != http.StatusForbidden {
				t.Fatalf("%s: expected 403 Forbidden, got %d", tc.name, code)
			}
		})
	}

	// Defense-in-depth: direct handler rejects non-loopback RemoteAddr.
	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.RemoteAddr = "198.51.100.7:54321"
	rec := httptest.NewRecorder()
	srv.serveProxy(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback RemoteAddr, got %d", rec.Code)
	}
}

func TestProxy_PlainHTTPForwarding(t *testing.T) {
	var gotUA string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "plain-http-ok")
	}))
	defer ts.Close()

	nc := newTestNetClient(t, config.Default())
	srv, err := New(nc, nil, WithAllowLoopbackTargets(true))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	client := proxyClientFor(t, srv, nil)
	resp, err := client.Get(ts.URL + "/plain")
	if err != nil {
		t.Fatalf("plain HTTP Get: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK || string(body) != "plain-http-ok" {
		t.Fatalf("unexpected plain HTTP response: status=%d body=%q", resp.StatusCode, string(body))
	}
	if gotUA != config.DefaultFirefoxUA {
		t.Fatalf("expected Firefox UA on plain HTTP, got %q", gotUA)
	}
}

func TestProxy_CompressedContentEncodingPassThrough(t *testing.T) {
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte("native-webkit-compressed-payload"))
	_ = gw.Close()
	wantRaw := gzBuf.Bytes()

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(wantRaw)
	}))
	defer ts.Close()

	nc := newTestNetClient(t, config.Default())
	srv, err := New(nc, nil, WithUpstreamRootCAs(upstreamPoolFor(ts)))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}
	defer srv.Close()

	client := proxyClientFor(t, srv, nil)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/compressed", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding=gzip preserved, got %q", resp.Header.Get("Content-Encoding"))
	}
	if !bytes.Equal(got, wantRaw) {
		t.Fatalf("expected compressed bytes passed through verbatim (got %d bytes, want %d)", len(got), len(wantRaw))
	}
}

func BenchmarkCA_MintLeaf(b *testing.B) {
	ca, err := NewCA(DefaultCertCacheSize)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ca.CertForHost(fmt.Sprintf("bench-%d.example.com", i)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCA_CacheHit(b *testing.B) {
	ca, err := NewCA(DefaultCertCacheSize)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := ca.CertForHost("youtube.com"); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := ca.CertForHost("youtube.com"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestProxy_ConcurrentAndCleanClose(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok-"+r.URL.Path)
	}))
	defer ts.Close()

	// Settle baseline goroutines before starting the proxy.
	runtime.GC()
	time.Sleep(30 * time.Millisecond)
	before := runtime.NumGoroutine()

	nc := cnet.NewClient(config.Default(), cnet.WithDisableBackgroundDecoys())
	srv, err := New(nc, nil, WithUpstreamRootCAs(upstreamPoolFor(ts)))
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(srv.CACertPEM())
	pu, _ := url.Parse(srv.ProxyURL())
	tr := &http.Transport{
		Proxy:           http.ProxyURL(pu),
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second}

	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := client.Get(fmt.Sprintf("%s/item/%d", ts.URL, idx))
			if err != nil {
				errs <- fmt.Errorf("worker %d: %w", idx, err)
				return
			}
			body, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if rerr != nil {
				errs <- fmt.Errorf("worker %d read: %w", idx, rerr)
				return
			}
			want := fmt.Sprintf("ok-/item/%d", idx)
			if resp.StatusCode != http.StatusOK || string(body) != want {
				errs <- fmt.Errorf("worker %d: status=%d body=%q want=%q", idx, resp.StatusCode, string(body), want)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// Shut down client connections, proxy (twice for idempotence), and netClient.
	tr.CloseIdleConnections()
	if err := srv.Close(); err != nil {
		t.Fatalf("srv.Close: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("second srv.Close: %v", err)
	}
	_ = nc.Close()

	// Wait briefly for OS socket teardown goroutines to unwind.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	after := runtime.NumGoroutine()
	t.Fatalf("goroutine leak detected after Close(): before=%d after=%d", before, after)
}
