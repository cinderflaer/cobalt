package net

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

// decoyRecorder is a local server standing in for the decoy URL pools.
type decoyRecorder struct {
	mu   sync.Mutex
	uas  []string
	cook []string
}

func (d *decoyRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.uas = append(d.uas, r.UserAgent())
	d.cook = append(d.cook, r.Header.Get("Cookie"))
	d.mu.Unlock()
	w.WriteHeader(200)
	_, _ = w.Write([]byte("ok"))
}

func (d *decoyRecorder) snapshot() ([]string, []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.uas...), append([]string(nil), d.cook...)
}

func newIntegrationClient(t *testing.T, decoyURL string, noDecoys bool) *Client {
	t.Helper()
	cfg := config.Default()
	cfg.Poisoning.DecoyURLPools = []string{decoyURL}
	if noDecoys {
		return NewClient(cfg, WithDisableBackgroundDecoys())
	}
	cfg.Poisoning.DecoyInterval = time.Hour
	return NewClient(cfg)
}

func TestIntegrationDefaultEngineAndShortCircuit(t *testing.T) {
	dec := &decoyRecorder{}
	ds := httptest.NewServer(dec)
	defer ds.Close()
	c := newIntegrationClient(t, ds.URL, true)
	defer c.Close()

	if !c.IsPoisoningEnabled() {
		t.Fatal("poisoning must be enabled by default")
	}
	trackers := []string{
		"https://www.google-analytics.com/g/collect?v=2&tid=G-XXXX&cid=123",
		"https://www.googletagmanager.com/gtm.js?id=GTM-ABCD",
	}
	for _, u := range trackers {
		start := time.Now()
		r, err := c.Fetch(context.Background(), &types.FetchRequest{URL: u, IsSubresource: true})
		el := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		if !r.ShortCircuited || !r.Poisoned {
			t.Fatalf("%s: ShortCircuited=%v Poisoned=%v", u, r.ShortCircuited, r.Poisoned)
		}
		if el > time.Millisecond {
			t.Errorf("%s: short-circuit took %v", u, el)
		}
	}
	st := c.PoisonStats()
	if st.TrackersShortCircuited < 2 || len(st.RecentEvents) == 0 {
		t.Fatalf("stats: %+v", st)
	}
	// newest-first
	for i := 1; i < len(st.RecentEvents); i++ {
		if st.RecentEvents[i].Timestamp.After(st.RecentEvents[i-1].Timestamp) {
			t.Fatalf("RecentEvents not newest-first at %d", i)
		}
	}
	if !strings.Contains(st.RecentEvents[0].Target, "googletagmanager") {
		// beacon spoof events are disabled-sender-free here; newest should be gtm short-circuit
		t.Errorf("newest event target = %q", st.RecentEvents[0].Target)
	}

	// Live toggle off: no short circuit (request fails offline or hits nothing) — verify via stats.
	c.SetPoisoningEnabled(false)
	if c.IsPoisoningEnabled() {
		t.Fatal("toggle off failed")
	}
	before := c.PoisonStats().TrackersShortCircuited
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	r, _ := c.Fetch(ctx, &types.FetchRequest{URL: "https://www.google-analytics.com/g/collect?v=2", Timeout: 200 * time.Millisecond})
	cancel()
	if r != nil && r.ShortCircuited {
		t.Fatal("short-circuit happened while disabled")
	}
	if c.PoisonStats().TrackersShortCircuited != before {
		t.Fatal("counter moved while disabled")
	}
	c.SetPoisoningEnabled(true)
	r, err := c.Fetch(context.Background(), &types.FetchRequest{URL: trackers[0]})
	if err != nil || !r.ShortCircuited {
		t.Fatalf("re-enable failed: %v %+v", err, r)
	}
}

func TestIntegrationParamPoisoningAndToggle(t *testing.T) {
	ds := httptest.NewServer(&decoyRecorder{})
	defer ds.Close()
	var mu sync.Mutex
	var seen []url.Values
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Query())
		mu.Unlock()
		w.Write([]byte("hi"))
	}))
	defer app.Close()
	c := newIntegrationClient(t, ds.URL, true)
	defer c.Close()

	orig := "utm_source=origsrc&fbclid=ORIGFB&gclid=ORIGG&_ga=GA1.2.1.1&q=hello&page=3"
	r, err := c.Fetch(context.Background(), &types.FetchRequest{URL: app.URL + "/?" + orig, BypassCache: true})
	if err != nil || !r.Poisoned {
		t.Fatalf("err=%v resp=%+v", err, r)
	}
	mu.Lock()
	q := seen[0]
	mu.Unlock()
	if q.Get("q") != "hello" || q.Get("page") != "3" {
		t.Errorf("non-tracking params altered: %v", q)
	}
	for k, o := range map[string]string{"utm_source": "origsrc", "fbclid": "ORIGFB", "gclid": "ORIGG", "_ga": "GA1.2.1.1"} {
		if v := q.Get(k); v != "" && v == o {
			t.Errorf("%s not poisoned: %q", k, v)
		}
	}
	if c.PoisonStats().TrackerParamsPoisoned == 0 {
		t.Error("TrackerParamsPoisoned counter 0")
	}

	c.SetPoisoningEnabled(false)
	if _, err := c.Fetch(context.Background(), &types.FetchRequest{URL: app.URL + "/?" + orig, BypassCache: true}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	q = seen[len(seen)-1]
	mu.Unlock()
	if q.Get("fbclid") != "ORIGFB" || q.Get("utm_source") != "origsrc" {
		t.Errorf("params changed while disabled: %v", q)
	}
	c.SetPoisoningEnabled(true)
	if _, err := c.Fetch(context.Background(), &types.FetchRequest{URL: app.URL + "/?" + orig, BypassCache: true}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	q = seen[len(seen)-1]
	mu.Unlock()
	if q.Get("fbclid") == "ORIGFB" {
		t.Errorf("params not poisoned after re-enable: %v", q)
	}
}

func TestIntegrationCookiePoisoning(t *testing.T) {
	ds := httptest.NewServer(&decoyRecorder{})
	defer ds.Close()
	var mu sync.Mutex
	var got []string
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/set" {
			http.SetCookie(w, &http.Cookie{Name: "_ga", Value: "GA1.1.REAL.REAL", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "_fbp", Value: "fb.1.REAL.REAL", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "session_id", Value: "keepme", Path: "/"})
			return
		}
		mu.Lock()
		got = append(got, r.Header.Get("Cookie"))
		mu.Unlock()
	}))
	defer app.Close()
	c := newIntegrationClient(t, ds.URL, true)
	defer c.Close()
	ctx := context.Background()
	if _, err := c.Fetch(ctx, &types.FetchRequest{URL: app.URL + "/set"}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Fetch(ctx, &types.FetchRequest{URL: app.URL + "/echo", BypassCache: true})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	h := got[0]
	mu.Unlock()
	if !strings.Contains(h, "session_id=keepme") {
		t.Errorf("session cookie lost/altered: %q", h)
	}
	if strings.Contains(h, "REAL") {
		t.Errorf("tracker cookie leaked real value: %q", h)
	}
	if !strings.Contains(h, "_ga=") || !strings.Contains(h, "_fbp=") {
		t.Errorf("tracker cookies missing: %q", h)
	}
	if !r.Poisoned || c.PoisonStats().CookiesPoisoned == 0 {
		t.Errorf("cookie poisoning not recorded: poisoned=%v stats=%+v", r.Poisoned, c.PoisonStats())
	}
}

func TestIntegrationDecoyBurstAndClose(t *testing.T) {
	before := runtime.NumGoroutine()
	dec := &decoyRecorder{}
	ds := httptest.NewServer(dec)
	c := newIntegrationClient(t, ds.URL, false) // background loop running
	if err := c.TriggerDecoyBurst(context.Background()); err != nil {
		t.Fatal(err)
	}
	uas, cooks := dec.snapshot()
	if len(uas) == 0 {
		t.Fatal("no decoy hit local server")
	}
	if !strings.Contains(uas[0], "Firefox/133.0") || !strings.Contains(uas[0], "Linux x86_64") {
		t.Errorf("decoy UA = %q", uas[0])
	}
	if cooks[0] == "" {
		t.Error("decoy lacked Cookie header")
	}
	if c.PoisonStats().DecoysSent == 0 {
		t.Error("DecoysSent == 0")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	_ = c.Close() // idempotent
	ds.Close()
	var after int
	for i := 0; i < 50; i++ {
		runtime.GC()
		after = runtime.NumGoroutine()
		if after <= before+1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if after > before+1 {
		buf := make([]byte, 1<<16)
		t.Errorf("goroutine leak: before=%d after=%d\n%s", before, after, buf[:runtime.Stack(buf, true)])
	}
}

func TestIntegrationConcurrentStatsRace(t *testing.T) {
	ds := httptest.NewServer(&decoyRecorder{})
	defer ds.Close()
	c := newIntegrationClient(t, ds.URL, true)
	defer c.Close()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_, _ = c.Fetch(context.Background(), &types.FetchRequest{URL: "https://www.google-analytics.com/collect?x=1"})
				_ = c.PoisonStats()
				if i == 0 && j%10 == 0 {
					c.SetPoisoningEnabled(j%20 != 0)
				}
			}
		}(i)
	}
	wg.Wait()
}

func BenchmarkTrackerShortCircuit(b *testing.B) {
	c := NewClient(config.Default(), WithDisableBackgroundDecoys())
	defer c.Close()
	req := &types.FetchRequest{URL: "https://www.google-analytics.com/g/collect?v=2&tid=G-1"}
	ctx := context.Background()
	var worst time.Duration
	var tot time.Duration
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := time.Now()
		r, _ := c.Fetch(ctx, req)
		d := time.Since(s)
		tot += d
		if d > worst {
			worst = d
		}
		if !r.ShortCircuited {
			b.Fatal("not short-circuited")
		}
	}
	b.StopTimer()
	if avg := tot / time.Duration(b.N); avg > 100*time.Microsecond {
		b.Fatalf("avg short-circuit %v > 100µs", avg)
	}
}

func BenchmarkHTTPCacheHit(b *testing.B) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=600")
		w.Write([]byte("cached body"))
	}))
	defer app.Close()
	c := NewClient(config.Default(), WithDisableBackgroundDecoys())
	defer c.Close()
	ctx := context.Background()
	req := &types.FetchRequest{URL: app.URL + "/style.css"}
	if _, err := c.Fetch(ctx, req); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, err := c.Fetch(ctx, req)
		if err != nil || !r.FromCache {
			b.Fatalf("not from cache: %v", err)
		}
	}
}

func BenchmarkPreScanSubresources(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("<html><head>")
	for i := 0; i < 20; i++ {
		sb.WriteString(`<link rel="stylesheet" href="/s` + string(rune('a'+i)) + `.css">`)
	}
	sb.WriteString("</head><body>")
	for i := 0; i < 50; i++ {
		sb.WriteString(`<img src="/img/` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `.png"><p>text</p>`)
	}
	sb.WriteString("</body></html>")
	html := []byte(sb.String())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(PreScanSubresources(html, "https://example.com/")) == 0 {
			b.Fatal("none")
		}
	}
}
