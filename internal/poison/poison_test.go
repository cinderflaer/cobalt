package poison

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func cfg() config.PoisoningConfig {
	c := config.Default().Poisoning
	c.DecoyInterval = 10 * time.Millisecond
	return c
}

func TestTrackers(t *testing.T) {
	for _, u := range []string{"https://www.google-analytics.com/collect", "https://a.b.doubleclick.net/x", "https://www.facebook.com/tr?id=1",
		"https://site.com/fbevents.js", "https://site.com/img/1x1.gif", "https://bam.nr-data.net/x"} {
		if ok, _ := IsTrackerURL(u); !ok {
			t.Errorf("want tracker %s", u)
		}
	}
	for _, u := range []string{"https://example.com/", "https://notdoubleclick.net/", "https://facebook.com/home"} {
		if ok, _ := IsTrackerURL(u); ok {
			t.Errorf("not tracker %s", u)
		}
	}
	if !IsTrackerDomain("HOTJAR.com:443") {
		t.Error("port/case")
	}
	cases := map[string][2]interface{}{
		"https://x.com/gtm.js":  {200, "application/javascript"},
		"https://x.com/1x1.gif": {200, "image/gif"},
		"https://x.com/a.css":   {200, "text/css"},
		"https://x.com/a.json":  {200, "application/json"},
		"https://x.com/collect": {204, ""},
	}
	for u, w := range cases {
		c, ct, b := SyntheticTrackerResponse(u)
		if c != w[0].(int) || ct != w[1].(string) {
			t.Errorf("%s: %d %s", u, c, ct)
		}
		if c == 200 && len(b) == 0 {
			t.Error("empty body")
		}
	}
}

func TestParams(t *testing.T) {
	in := "https://a.com/p?q=go&utm_source=x&fbclid=abc&_ga=old&keep=1&pk_campaign=z"
	out, acts, ch := PoisonURLParams(in)
	if !ch || len(acts) != 4 {
		t.Fatalf("%v %v", acts, ch)
	}
	q, _ := url.ParseQuery(strings.SplitN(out, "?", 2)[1])
	if q.Get("q") != "go" || q.Get("keep") != "1" {
		t.Error("non-tracking altered")
	}
	if q.Get("fbclid") == "abc" || !strings.HasPrefix(q.Get("_ga"), "GA1.1.") {
		t.Error(out)
	}
	if _, _, ch := PoisonURLParams("https://a.com/?q=1"); ch {
		t.Error("changed")
	}
}

func TestReferer(t *testing.T) {
	if n, _ := NormalizeReferer("https://b.com/x", "https://a.com/p?q=1"); n != "https://a.com/" {
		t.Error(n)
	}
	if n, ch := NormalizeReferer("http://b.com/", "https://b.com/p"); n != "" || !ch {
		t.Error("downgrade")
	}
	if n, _ := NormalizeReferer("https://google-analytics.com/c", "https://a.com/p"); n != "" {
		t.Error("tracker")
	}
	n, _ := NormalizeReferer("https://a.com/y", "https://a.com/p?utm_source=x&k=v")
	if strings.Contains(n, "utm_") || !strings.Contains(n, "k=v") {
		t.Error(n)
	}
	if n, ch := NormalizeReferer("https://a.com/y", "https://a.com/p"); ch || n != "https://a.com/p" {
		t.Error("unchanged")
	}
}

func TestCookies(t *testing.T) {
	for _, n := range []string{"_ga", "_gid", "IDE", "NID", "fr", "mp_abc_mixpanel", "_hjSessionUser_1", "amplitude_id_x", "_fbp"} {
		if !IsTrackerCookie(n) {
			t.Error(n)
		}
	}
	if IsTrackerCookie("session") {
		t.Error("session")
	}
	if v := PoisonCookieValue("_fbp"); !strings.HasPrefix(v, "fb.1.") {
		t.Error(v)
	}
	if h := GenerateDecoyCookieHeader("x.com"); !strings.Contains(h, "_ga=GA1.1.") {
		t.Error(h)
	}
}

func TestRingBuffer(t *testing.T) {
	tl := newTelemetry(3)
	for i := 0; i < 5; i++ {
		tl.record(types.PoisonCookie, string(rune('a'+i)), "", 0)
	}
	s := tl.snapshot(true)
	if len(s.RecentEvents) != 3 || s.RecentEvents[0].Target != "e" || s.RecentEvents[2].Target != "c" || s.TotalEvents != 5 || s.CookiesPoisoned != 5 {
		t.Errorf("%+v", s)
	}
	if newTelemetry(0) == nil || len(newTelemetry(0).buf) != 200 {
		t.Error("fallback")
	}
}

func TestEngineFlows(t *testing.T) {
	e := NewEngine(cfg(), nil)
	defer e.Close()
	if _, _, ch := e.ProcessURL("https://a.com/?gclid=1"); !ch {
		t.Error("process")
	}
	if _, ch := e.NormalizeReferer("https://b.com/", "https://a.com/x"); !ch {
		t.Error("ref")
	}
	ck, ch := e.PoisonTrackerCookies("a.com", []*http.Cookie{{Name: "_ga", Value: "old"}, {Name: "sid", Value: "s"}})
	if !ch || ck[0].Value == "old" || ck[1].Value != "s" {
		t.Error("cookies")
	}
	sc, code, _, _, _ := e.CheckShortCircuit("https://www.googletagmanager.com/gtm.js")
	if !sc || code != 200 {
		t.Error("sc")
	}
	s := e.Stats()
	if s.TrackerParamsPoisoned != 1 || s.CookiesPoisoned != 1 || s.TrackersShortCircuited != 1 || s.RecentEvents[0].Kind != types.PoisonShortCircuit {
		t.Errorf("%+v", s)
	}
	e.SetEnabled(false)
	if _, _, ch := e.ProcessURL("https://a.com/?gclid=1"); ch {
		t.Error("disabled")
	}
	if sc, _, _, _, _ := e.CheckShortCircuit("https://doubleclick.net/"); sc {
		t.Error("disabled sc")
	}
	if err := e.TriggerDecoyBurst(context.Background()); err != nil || e.Stats().DecoysSent != 0 {
		t.Error("burst disabled")
	}
	e.SetEnabled(true)
	if err := e.TriggerDecoyBurst(context.Background()); err != nil || e.Stats().DecoysSent != 4 {
		t.Errorf("dry burst %d", e.Stats().DecoysSent)
	}
}

func TestBurstSender(t *testing.T) {
	var n, cur, max int32
	e := NewEngine(cfg(), func(ctx context.Context, u string, h http.Header) (int, error) {
		c := atomic.AddInt32(&cur, 1)
		for {
			m := atomic.LoadInt32(&max)
			if c <= m || atomic.CompareAndSwapInt32(&max, m, c) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		atomic.AddInt32(&n, 1)
		if h.Get("Cookie") == "" {
			return 0, errors.New("no cookie")
		}
		return 200, nil
	})
	defer e.Close()
	if err := e.TriggerDecoyBurst(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n != 4 || max > 2 || e.Stats().DecoysSent != 4 {
		t.Errorf("n=%d max=%d", n, max)
	}
}

func TestBeaconNonBlocking(t *testing.T) {
	block := make(chan struct{})
	var calls int32
	e := NewEngine(cfg(), func(ctx context.Context, u string, h http.Header) (int, error) {
		atomic.AddInt32(&calls, 1)
		select {
		case <-block:
		case <-ctx.Done():
		}
		return 204, nil
	})
	start := time.Now()
	for i := 0; i < 50; i++ {
		e.CheckShortCircuit("https://px.ads.linkedin.com/collect")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Error("blocked")
	}
	if c := atomic.LoadInt32(&calls); c > 2 {
		t.Errorf("pool unbounded: %d", c)
	}
	close(block)
	e.Close()
	e.CheckShortCircuit("https://px.ads.linkedin.com/collect") // after close: no panic
}

func TestStartClose(t *testing.T) {
	var n int32
	e := NewEngine(cfg(), func(ctx context.Context, u string, h http.Header) (int, error) {
		atomic.AddInt32(&n, 1)
		return 200, nil
	})
	e.Start()
	e.Start()
	time.Sleep(60 * time.Millisecond)
	if err := e.Close(); err != nil || e.Close() != nil {
		t.Fatal("close")
	}
	if atomic.LoadInt32(&n) == 0 {
		t.Error("no decoys")
	}
	e.Start()
}

func TestConcurrency(t *testing.T) {
	e := NewEngine(cfg(), nil)
	defer e.Close()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.ProcessURL("https://a.com/?fbclid=1")
			e.CheckShortCircuit("https://hotjar.com/x.js")
			e.Stats()
			e.SetEnabled(true)
		}()
	}
	wg.Wait()
	if e.Stats().TotalEvents < 40 {
		t.Error("lost events")
	}
}
