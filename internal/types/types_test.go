package types

import "testing"

func TestRectContains(t *testing.T) {
	r := Rect{X: 10, Y: 20, W: 100, H: 50}
	if !r.Contains(10, 20) {
		t.Fatalf("expected top-left corner inside rect")
	}
	if !r.Contains(60, 45) {
		t.Fatalf("expected center inside rect")
	}
	if !r.Contains(110, 70) {
		t.Fatalf("expected bottom-right corner inside rect")
	}
	if r.Contains(9.9, 20) || r.Contains(110.1, 70) || r.Contains(50, 71) {
		t.Fatalf("expected outside points to return false")
	}
}

func TestPageTimingsAndResponseMetadata(t *testing.T) {
	resp := FetchResponse{
		URL:            "https://example.com",
		StatusCode:     200,
		DNSMs:          1.2,
		TLSMs:          3.4,
		TTFBMs:         12.5,
		TotalMs:        15.8,
		FromCache:      false,
		ShortCircuited: false,
	}
	page := RenderedPage{
		URL:   resp.URL,
		Title: "Example",
		Timings: PageTimings{
			DNSMs:                  resp.DNSMs,
			TLSMs:                  resp.TLSMs,
			TTFBMs:                 resp.TTFBMs,
			ParseUs:                180,
			StyleUs:                120,
			LayoutUs:               240,
			PaintUs:                90,
			TotalMs:                16.4,
			SubresourcesFetched:    2,
			CacheHits:              1,
			TrackersShortCircuited: 3,
		},
	}
	state := PageState{
		URL:         page.URL,
		Title:       page.Title,
		DisplayList: page.DisplayList,
		Timings:     page.Timings,
		FormValues:  map[string]string{},
	}

	if state.Timings.TrackersShortCircuited != 3 || state.Timings.ParseUs != 180 {
		t.Fatalf("unexpected page timings: %+v", state.Timings)
	}
}
