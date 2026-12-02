package layout

import (
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSecurity_DeeplyNestedHTMLFullLayoutNoPanic(t *testing.T) {
	h := strings.Repeat("<div>", 50000) + "hello" + strings.Repeat("</div>", 50000)
	start := time.Now()
	page, err := NewEngine().ParseAndLayout([]byte(h), "https://example.test/", nil, 1024, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if page == nil {
		t.Fatal("expected non-nil rendered page")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("deeply nested layout took too long: %v", time.Since(start))
	}
}

func TestSecurity_TableColspanExplosionBounded(t *testing.T) {
	row := "<tr>" + strings.Repeat(`<td colspan="1000">x</td>`, 200) + "</tr>"
	h := "<table>" + row + "</table>"
	start := time.Now()
	page, err := NewEngine().ParseAndLayout([]byte(h), "https://example.test/", nil, 800, nil)
	if err != nil || page == nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("table colspan layout took too long: %v", time.Since(start))
	}
}

func TestSecurity_SubresourceAndBaseHrefSchemeIsolation(t *testing.T) {
	var mu sync.Mutex
	var fetched []string
	fetcher := func(u string) ([]byte, error) {
		mu.Lock()
		fetched = append(fetched, u)
		mu.Unlock()
		return []byte("body{color:red}"), nil
	}
	h := `<!doctype html><html><head>
		<base href="cobalt://poison">
		<link rel="stylesheet" href="cobalt://mods">
		<link rel="stylesheet" href="file:///etc/passwd">
		<link rel="stylesheet" href="javascript:alert(1)">
		<link rel="stylesheet" href="https://cdn.example.test/ok.css">
	</head><body>
		<img src="cobalt://poison">
		<img src="file:///etc/passwd">
		<img src="javascript:alert(1)">
		<img src="https://cdn.example.test/ok.png">
	</body></html>`

	page, err := NewEngine().ParseAndLayout([]byte(h), "https://evil.test/", fetcher, 800, nil)
	if err != nil {
		t.Fatalf("ParseAndLayout error: %v", err)
	}
	for _, u := range fetched {
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			t.Fatalf("disallowed stylesheet URL fetched: %q", u)
		}
	}
	if len(fetched) != 1 || fetched[0] != "https://cdn.example.test/ok.css" {
		t.Fatalf("unexpected stylesheet fetches: %v", fetched)
	}
	for _, img := range page.ImageURLs {
		if !strings.HasPrefix(img, "https://") && !strings.HasPrefix(img, "http://") {
			t.Fatalf("disallowed image URL exposed: %q", img)
		}
	}
}

func TestSecurity_NaNViewportAndExtremeCSSDimensions(t *testing.T) {
	h := `<div style="width:1e308px;height:calc(1e38px * 10);border-radius:1e30px;font-size:1e30px">hi</div>`
	for _, vw := range []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1)), -100} {
		page, err := NewEngine().ParseAndLayout([]byte(h), "https://example.test/", nil, vw, nil)
		if err != nil {
			t.Fatalf("unexpected error for vw=%v: %v", vw, err)
		}
		if math.IsNaN(float64(page.DisplayList.ContentWidth)) || math.IsInf(float64(page.DisplayList.ContentWidth), 0) ||
			math.IsNaN(float64(page.DisplayList.ContentHeight)) || math.IsInf(float64(page.DisplayList.ContentHeight), 0) {
			t.Fatalf("non-finite content size: %vx%v", page.DisplayList.ContentWidth, page.DisplayList.ContentHeight)
		}
	}
}
