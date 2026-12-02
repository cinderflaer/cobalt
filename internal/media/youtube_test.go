package media

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cinderflaer/cobalt/internal/types"
)

type mockNet struct {
	mu    sync.Mutex
	calls []string
	// handler returns JSON body for (url, body); empty -> 500.
	handler func(url, body string) string
}

func (m *mockNet) Fetch(_ context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, req.URL+" "+string(req.Body))
	m.mu.Unlock()
	b := m.handler(req.URL, string(req.Body))
	if b == "" {
		return &types.FetchResponse{StatusCode: 500}, nil
	}
	return &types.FetchResponse{StatusCode: 200, Body: []byte(b)}, nil
}
func (m *mockNet) Identity() types.FirefoxIdentity         { return types.FirefoxIdentity{} }
func (m *mockNet) PoisonStats() types.PoisonStats          { return types.PoisonStats{} }
func (m *mockNet) SetPoisoningEnabled(bool)                {}
func (m *mockNet) IsPoisoningEnabled() bool                { return false }
func (m *mockNet) TriggerDecoyBurst(context.Context) error { return nil }
func (m *mockNet) Close() error                            { return nil }

func vid(i int) string { return fmt.Sprintf("vid%08d", i) } // 11 chars

func renderers(n int, kind string) string {
	var parts []string
	for i := 0; i < n; i++ {
		parts = append(parts, fmt.Sprintf(`{"%s":{"videoId":"%s","title":{"runs":[{"text":"Live Title %d"}]},"ownerText":{"runs":[{"text":"Chan %d","navigationEndpoint":{"browseEndpoint":{"canonicalBaseUrl":"/@chan%d"}}}]},"shortViewCountText":{"simpleText":"%dK views"},"publishedTimeText":{"simpleText":"1 day ago"},"lengthText":{"simpleText":"3:%02d"}}}`, kind, vid(i), i, i, i, i, i))
	}
	return strings.Join(parts, ",")
}

func browseJSON(n int) string {
	return `{"contents":{"items":[` + renderers(n, "videoRenderer") + `]}}`
}

func TestIsYouTubeURL(t *testing.T) {
	good := []string{"https://www.youtube.com/", "http://youtube.com/watch?v=x", "https://m.youtube.com/", "https://music.youtube.com/", "https://youtu.be/abc", "https://WWW.YouTube.com/"}
	bad := []string{"https://evil-youtube.com/", "https://youtube.com.evil.com/", "ftp://youtube.com/", "javascript:alert(1)", "", "https://notyoutu.be/", "file:///youtube.com", "https://youtube.com@evil.com/"}
	for _, u := range good {
		if !IsYouTubeURL(u) {
			t.Errorf("want true: %q", u)
		}
	}
	for _, u := range bad {
		if IsYouTubeURL(u) {
			t.Errorf("want false: %q", u)
		}
	}
}

func TestHomeInline(t *testing.T) {
	page := `<html><script>var ytInitialData = {"contents":{"a":[` + renderers(2, "gridVideoRenderer") + `,{"richItemRenderer":{"content":{"videoRenderer":{"videoId":"A1B2C3D4E5F","title":{"simpleText":"Rich <b>One</b>"}}}}}]}};</script></html>`
	out, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/", []byte(page), nil)
	if !ok {
		t.Fatal("expected ok")
	}
	s := string(out)
	for _, w := range []string{`data-cobalt-youtube="1"`, "display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 20px;",
		`https://i.ytimg.com/vi/vid00000000/hqdefault.jpg`, "Live Title 1", `https://www.youtube.com/@chan0`, "Rich &lt;b&gt;One&lt;/b&gt;",
		`action="https://www.youtube.com/results"`, `name="search_query"`, "Trending", "Gaming", "#181818", "#0f0f0f", "border-radius:12px"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(s, "<b>One</b>") {
		t.Error("unescaped title")
	}
}

func TestHomeFallbackChain(t *testing.T) {
	var order []string
	mk := func(trend, explore, search int) *mockNet {
		order = nil
		return &mockNet{handler: func(u, b string) string {
			switch {
			case strings.HasSuffix(strings.Split(u, "?")[0], "/browse") && strings.Contains(b, "FEtrending"):
				order = append(order, "trending")
				return browseJSON(trend)
			case strings.Contains(u, "/browse") && strings.Contains(b, "FEexplore"):
				order = append(order, "explore")
				return browseJSON(explore)
			case strings.Contains(u, "/search"):
				order = append(order, "search")
				return browseJSON(search)
			}
			return ""
		}}
	}
	empty := []byte(`<html><body>consent</body></html>`)
	cases := []struct {
		name          string
		tr, ex, se    int
		wantOrder     string
		wantTitleLast int
	}{
		{"trending ok", 12, 0, 0, "trending", 11},
		{"explore", 3, 15, 0, "trending,explore", 14},
		{"search", 0, 4, 20, "trending,explore,search", 19},
	}
	for _, c := range cases {
		m := mk(c.tr, c.ex, c.se)
		out, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/", empty, m)
		if !ok {
			t.Fatalf("%s: not ok", c.name)
		}
		if got := strings.Join(order, ","); got != c.wantOrder {
			t.Errorf("%s: order %s want %s", c.name, got, c.wantOrder)
		}
		if !strings.Contains(string(out), fmt.Sprintf("Live Title %d<", c.wantTitleLast)) {
			t.Errorf("%s: missing last title", c.name)
		}
		if !strings.Contains(m.calls[0], `"clientName":"WEB"`) {
			t.Errorf("missing WEB context: %s", m.calls[0])
		}
	}
	// No netClient and nothing inline -> not enhanced.
	if _, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/", empty, nil); ok {
		t.Error("expected false without netClient")
	}
}

func TestSearchInlineAndFallback(t *testing.T) {
	page := `<script>var ytInitialData = {"x":[` + renderers(2, "videoRenderer") + `]};</script>`
	out, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/results?search_query=go+%22lang%22", []byte(page), nil)
	if !ok || !strings.Contains(string(out), "Live Title 0") || !strings.Contains(string(out), `value="go &#34;lang&#34;"`) {
		t.Fatalf("inline search failed: %v %s", ok, out)
	}
	m := &mockNet{handler: func(u, b string) string {
		if strings.Contains(u, "/search") && strings.Contains(b, `"query":"golang"`) {
			return browseJSON(5)
		}
		return ""
	}}
	out, ok = EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/results?search_query=golang", []byte("<html></html>"), m)
	if !ok || !strings.Contains(string(out), "Live Title 4") {
		t.Fatal("search fallback failed")
	}
}

const watchPage = `<script>var ytInitialPlayerResponse = {"videoDetails":{"videoId":"dQw4w9WgXcQ","title":"Main <script>alert(1)</script>","author":"Rick","channelId":"UCabc123","viewCount":"1234567","lengthSeconds":"213","shortDescription":"Desc <i>x</i>"}};</script>
<script>var ytInitialData = {"a":[` + `{"compactVideoRenderer":{"videoId":"dQw4w9WgXcQ","title":{"simpleText":"SELF"}}},` + `{"compactVideoRenderer":{"videoId":"REL_1234567","title":{"simpleText":"Related One"}}},{"compactVideoRenderer":{"videoId":"bad id!","title":{"simpleText":"Invalid"}}}]};</script>`

func TestWatchInline(t *testing.T) {
	out, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/watch?v=dQw4w9WgXcQ", []byte(watchPage), nil)
	if !ok {
		t.Fatal("not ok")
	}
	s := string(out)
	for _, w := range []string{
		`<video class="yt-player" width="640" height="360" poster="https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg" data-cobalt-play="https://www.youtube.com/watch?v=dQw4w9WgXcQ"></video>`,
		`<button class="yt-play" type="button" data-cobalt-play="https://www.youtube.com/watch?v=dQw4w9WgXcQ">&#9654; Play in Native Player (mpv)</button>`,
		"Main &lt;script&gt;alert(1)&lt;/script&gt;", "Rick", "https://www.youtube.com/channel/UCabc123", "1,234,567 views", "3:33",
		"Desc &lt;i&gt;x&lt;/i&gt;", "Related One", `https://www.youtube.com/watch?v=REL_1234567`, `data-cobalt-youtube="1"`,
	} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(s, "SELF") {
		t.Error("current video in related")
	}
	if strings.Contains(s, "Invalid") || strings.Contains(s, "<script>alert") {
		t.Error("invalid id or XSS leaked")
	}
	// youtu.be form
	if _, ok := EnhanceYouTubeHTML(context.Background(), "https://youtu.be/dQw4w9WgXcQ", []byte(watchPage), nil); !ok {
		t.Error("youtu.be failed")
	}
	// invalid id
	if _, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/watch?v=bad", []byte(watchPage), nil); ok {
		t.Error("invalid id accepted")
	}
}

func TestWatchFallback(t *testing.T) {
	m := &mockNet{handler: func(u, b string) string {
		switch {
		case strings.Contains(u, "/player"):
			return `{"videoDetails":{"title":"Fetched Title","author":"Auth","shortDescription":"d","viewCount":"5","lengthSeconds":"3700"}}`
		case strings.Contains(u, "/next"):
			return `{"x":[` + renderers(3, "compactVideoRenderer") + `,{"compactVideoRenderer":{"videoId":"dQw4w9WgXcQ","title":{"simpleText":"me"}}}]}`
		}
		return ""
	}}
	out, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/watch?v=dQw4w9WgXcQ", []byte("<html></html>"), m)
	if !ok {
		t.Fatal("not ok")
	}
	s := string(out)
	for _, w := range []string{"Fetched Title", "1:01:40", "Live Title 2"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(s, ">me<") {
		t.Error("self in related")
	}
}

func TestIdempotentAndForeign(t *testing.T) {
	out, ok := EnhanceYouTubeHTML(nil, "https://www.youtube.com/", []byte(`<script>var ytInitialData = {"x":[`+renderers(1, "videoRenderer")+`]};</script>`), nil)
	if !ok {
		t.Fatal("nil ctx should succeed")
	}
	if got, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/", out, nil); ok || string(got) != string(out) {
		t.Error("re-enhanced or altered original bytes")
	}
	if got, ok := EnhanceYouTubeHTML(context.Background(), "https://evil.com/", out, nil); ok || string(got) != string(out) {
		t.Error("foreign host enhanced or altered original bytes")
	}
}

func TestChannelPathValidationAndDepth(t *testing.T) {
	page := `<script>var ytInitialData = {"x":[{"videoRenderer":{"videoId":"A1B2C3D4E5F","title":{"simpleText":"T"},"ownerText":{"runs":[{"text":"C","navigationEndpoint":{"browseEndpoint":{"canonicalBaseUrl":"/@a\" onclick=\"x"}}}]}}}]};</script>`
	out, ok := EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/", []byte(page), nil)
	if !ok || strings.Contains(string(out), "onclick") || strings.Contains(string(out), `href="https://www.youtube.com/@a`) {
		t.Fatalf("unsafe channel path: %s", out)
	}
	deep := strings.Repeat(`[`, 5000) + strings.Repeat(`]`, 5000)
	EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/", []byte(`<script>var ytInitialData = {"d":`+deep+`};</script>`), nil)
	deepObj := strings.Repeat(`{"a":`, 150) + `{"videoRenderer":{"videoId":"A1B2C3D4E5F","title":{"simpleText":"Deep"}}}` + strings.Repeat(`}`, 150)
	EnhanceYouTubeHTML(context.Background(), "https://www.youtube.com/", []byte(`<script>var ytInitialData = `+deepObj+`;</script>`), nil)
}
