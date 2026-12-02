// Package layout implements Cobalt's fast single-pass layout engine and
// DisplayList builder.
package layout

import (
	"math"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/html"
	"github.com/cinderflaer/cobalt/internal/types"
)

var _ types.Engine = (*Engine)(nil)

// Engine is a stateless, concurrency-safe layout engine.
type Engine struct {
	darkMode       bool
	viewportHeight float32
}

// Option configures an Engine.
type Option func(*Engine)

// WithDarkMode enables prefers-color-scheme: dark media evaluation and the
// dark fallback page background.
func WithDarkMode(dark bool) Option { return func(e *Engine) { e.darkMode = dark } }

// WithViewportHeight sets the viewport height used for vh units and media queries.
func WithViewportHeight(h float32) Option {
	return func(e *Engine) {
		if h > 0 {
			e.viewportHeight = h
		}
	}
}

// NewEngine creates an Engine (default viewport height 900, light mode).
func NewEngine(opts ...Option) *Engine {
	e := &Engine{viewportHeight: 900}
	for _, o := range opts {
		o(e)
	}
	return e
}

// ParseAndLayout parses HTML, resolves styles and produces a RenderedPage.
func (e *Engine) ParseAndLayout(htmlBytes []byte, baseURL string, cssFetcher types.CSSFetcher, viewportWidth float32, injectedCSS []string) (*types.RenderedPage, error) {
	t0 := time.Now()
	doc := html.Parse(htmlBytes)
	parseUs := time.Since(t0).Microseconds()
	page, err := e.layoutDoc(doc, baseURL, cssFetcher, viewportWidth, injectedCSS, t0)
	if page != nil {
		page.Timings.ParseUs = parseUs
	}
	return page, err
}

// LayoutDocument styles and lays out an already-parsed (and possibly mutated) document.
func (e *Engine) LayoutDocument(doc *dom.Document, baseURL string, cssFetcher types.CSSFetcher, viewportWidth float32, injectedCSS []string) (*types.RenderedPage, error) {
	return e.layoutDoc(doc, baseURL, cssFetcher, viewportWidth, injectedCSS, time.Now())
}

// LayoutDocument is a package-level convenience using a default Engine.
func LayoutDocument(doc *dom.Document, baseURL string, cssFetcher types.CSSFetcher, viewportWidth float32, injectedCSS []string) (*types.RenderedPage, error) {
	return NewEngine().LayoutDocument(doc, baseURL, cssFetcher, viewportWidth, injectedCSS)
}

func (e *Engine) layoutDoc(doc *dom.Document, baseURL string, cssFetcher types.CSSFetcher, vw float32, injected []string, t0 time.Time) (*types.RenderedPage, error) {
	if doc == nil {
		return nil, errNilDoc
	}
	if vw <= 0 || math.IsNaN(float64(vw)) || math.IsInf(float64(vw), 0) {
		vw = 1024
	}
	base := baseURL
	if doc.BaseHref != "" {
		if cand := ResolveURL(baseURL, doc.BaseHref); isSafeSubresourceURL(cand) {
			base = cand
		}
	}

	// ---- stylesheets ----
	ts := time.Now()
	sheets, fetched := collectSheets(doc, base, cssFetcher, css.MediaEnv{Width: vw, Height: e.viewportHeight, Dark: e.darkMode}, injected)
	tree := css.ComputeStyles(doc, sheets, vw, e.viewportHeight, e.darkMode)
	styleUs := time.Since(ts).Microseconds()

	// ---- layout ----
	tl := time.Now()
	c := newCtx(doc, tree, base, vw, e.viewportHeight)
	rootH := c.layoutRoot()
	layoutUs := time.Since(tl).Microseconds()

	// ---- paint finalize ----
	tp := time.Now()
	dl := c.finish(rootH, e.darkMode)
	paintUs := time.Since(tp).Microseconds()

	page := &types.RenderedPage{
		URL:             baseURL,
		Title:           strings.TrimSpace(doc.Title),
		FaviconURL:      faviconURL(doc, base),
		DisplayList:     dl,
		NodeCount:       doc.NodeCount(),
		StylesheetCount: len(sheets),
		ImageURLs:       imageURLs(doc, base),
	}
	page.Timings = types.PageTimings{
		StyleUs:             styleUs,
		LayoutUs:            layoutUs,
		PaintUs:             paintUs,
		TotalMs:             float64(time.Since(t0).Microseconds()) / 1000,
		SubresourcesFetched: int(fetched),
	}
	return page, nil
}

type layoutError string

func (e layoutError) Error() string { return string(e) }

const errNilDoc = layoutError("layout: nil document")

func faviconURL(doc *dom.Document, base string) string {
	if doc.FaviconURL != "" {
		return ResolveURL(base, doc.FaviconURL)
	}
	if strings.HasPrefix(base, "http://") || strings.HasPrefix(base, "https://") {
		return ResolveURL(base, "/favicon.ico")
	}
	return ""
}

func imageURLs(doc *dom.Document, base string) []string {
	raw := html.ExtractImageURLs(doc)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, r := range raw {
		u := ResolveURL(base, strings.TrimSpace(r))
		if u == "" || !isSafeSubresourceURL(u) {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

const (
	maxParallelFetch       = 8
	maxExternalStylesheets = 64
)

// isSafeSubresourceURL allows relative URLs and http(s) URLs, rejecting privileged
// or dangerous schemes (cobalt:, file:, javascript:, data:, etc.) in web documents.
func isSafeSubresourceURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "", "http", "https":
		return true
	default:
		return false
	}
}

// collectSheets gathers document stylesheets in exact document order (fetching
// external ones concurrently), followed by injected mod CSS.
func collectSheets(doc *dom.Document, base string, fetch types.CSSFetcher, env css.MediaEnv, injected []string) ([]*css.Stylesheet, int32) {
	sources := html.ExtractStyleSources(doc)
	slots := make([]*css.Stylesheet, len(sources))
	var fetched int32
	var queued int
	var wg sync.WaitGroup
	var sem chan struct{}
	for i := range sources {
		s := &sources[i]
		if m := strings.TrimSpace(s.Media); m != "" && !strings.EqualFold(m, "all") {
			if !css.EvalMedia(css.ParseMediaQueries(m), env) {
				continue
			}
		}
		if s.Href == "" {
			if strings.TrimSpace(s.Inline) != "" {
				slots[i] = css.ParseStylesheet([]byte(s.Inline))
			}
			continue
		}
		if fetch == nil || queued >= maxExternalStylesheets {
			continue
		}
		u := ResolveURL(base, s.Href)
		if !isSafeSubresourceURL(u) {
			continue
		}
		queued++
		if sem == nil {
			sem = make(chan struct{}, maxParallelFetch)
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, u string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() { _ = recover() }()
			b, err := fetch(u)
			if err != nil || len(b) == 0 {
				return
			}
			atomic.AddInt32(&fetched, 1)
			slots[i] = css.ParseStylesheet(b)
		}(i, u)
	}
	wg.Wait()
	out := make([]*css.Stylesheet, 0, len(slots)+len(injected))
	for _, s := range slots {
		if s != nil {
			out = append(out, s)
		}
	}
	for _, s := range injected {
		if strings.TrimSpace(s) != "" {
			out = append(out, css.ParseStylesheet([]byte(s)))
		}
	}
	return out, fetched
}

// ResolveURL resolves href against baseURL. Absolute URLs and special schemes
// (data:, mailto:, javascript:, cobalt:, ...) are preserved.
func ResolveURL(baseURL, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	if hasScheme(href) {
		return href
	}
	if baseURL == "" {
		return href
	}
	b, err := url.Parse(baseURL)
	if err != nil {
		return href
	}
	if strings.HasPrefix(href, "//") {
		sch := b.Scheme
		if sch == "" {
			sch = "https"
		}
		return sch + ":" + href
	}
	r, err := url.Parse(href)
	if err != nil {
		return href
	}
	return b.ResolveReference(r).String()
}

func hasScheme(s string) bool {
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z':
		case i > 0 && (ch >= '0' && ch <= '9' || ch == '+' || ch == '-' || ch == '.'):
		case ch == ':':
			return i > 1 || (i == 1 && false)
		default:
			return false
		}
	}
	return false
}
