package types

import (
	"context"
	"net/http"
	"time"
)

// FetchRequest describes an outgoing HTTP request handled by NetClient.
type FetchRequest struct {
	URL           string
	Method        string
	Headers       http.Header
	Body          []byte
	ContentType   string
	Referer       string
	Accept        string
	IsSubresource bool
	BypassCache   bool
	Timeout       time.Duration
}

// FetchResponse holds the response payload along with network timing and privacy metadata.
type FetchResponse struct {
	URL            string
	StatusCode     int
	Status         string
	Headers        http.Header
	Body           []byte
	ContentType    string
	DNSMs          float64
	TLSMs          float64
	TTFBMs         float64
	TotalMs        float64
	FromCache      bool
	ShortCircuited bool
	Poisoned       bool
	PoisonActions  []string
}

// FirefoxIdentity defines the spoofed Firefox network, header, and TLS profile.
type FirefoxIdentity struct {
	UserAgent      string `json:"user_agent"`
	AcceptLanguage string `json:"accept_language"`
	AcceptEncoding string `json:"accept_encoding"`
	Platform       string `json:"platform"`
	AppVersion     string `json:"app_version"`
	TLSProfile     string `json:"tls_profile"`
	DoNotTrack     string `json:"do_not_track"`
	SecGPC         string `json:"sec_gpc"`
}

// PoisonKind categorizes an active data-poisoning or tracker-defense event.
type PoisonKind string

const (
	PoisonDecoyTraffic PoisonKind = "decoy_traffic"
	PoisonTrackerParam PoisonKind = "tracker_param"
	PoisonCookie       PoisonKind = "cookie_poison"
	PoisonBeaconSpoof  PoisonKind = "beacon_spoof"
	PoisonShortCircuit PoisonKind = "tracker_short_circuit"
	PoisonHeaderNoise  PoisonKind = "header_noise"
)

// PoisonEvent records a single data-poisoning action for the live UI HUD.
type PoisonEvent struct {
	Timestamp  time.Time  `json:"timestamp"`
	Kind       PoisonKind `json:"kind"`
	Target     string     `json:"target"`
	Detail     string     `json:"detail"`
	StatusCode int        `json:"status_code,omitempty"`
}

// PoisonStats summarizes cumulative data-poisoning counters and a ring-buffer
// snapshot of recent events (ordered newest-first).
type PoisonStats struct {
	Enabled                bool          `json:"enabled"`
	TotalEvents            uint64        `json:"total_events"`
	DecoysSent             uint64        `json:"decoys_sent"`
	TrackerParamsPoisoned  uint64        `json:"tracker_params_poisoned"`
	CookiesPoisoned        uint64        `json:"cookies_poisoned"`
	BeaconsSpoofed         uint64        `json:"beacons_spoofed"`
	TrackersShortCircuited uint64        `json:"trackers_short_circuited"`
	LastEventAt            time.Time     `json:"last_event_at"`
	RecentEvents           []PoisonEvent `json:"recent_events"`
}

// NetClient is the shared networking contract implemented by internal/net.
type NetClient interface {
	Fetch(ctx context.Context, req *FetchRequest) (*FetchResponse, error)
	Identity() FirefoxIdentity
	PoisonStats() PoisonStats
	SetPoisoningEnabled(enabled bool)
	IsPoisoningEnabled() bool
	TriggerDecoyBurst(ctx context.Context) error
	Close() error
}

// ModInfo describes a discovered user mod (JS/CSS) and its current state.
type ModInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Author      string   `json:"author"`
	Path        string   `json:"path"`
	Enabled     bool     `json:"enabled"`
	Matches     []string `json:"matches"`
	HasJS       bool     `json:"has_js"`
	HasCSS      bool     `json:"has_css"`
	Hooks       []string `json:"hooks"`
	LastError   string   `json:"last_error,omitempty"`
}

// ModHookContext carries mutable request, response, DOM, and CSS state across mod hooks.
type ModHookContext struct {
	URL         string
	Method      string
	Headers     http.Header
	StatusCode  int
	HTML        string
	CSS         string
	Cancel      bool
	InjectedCSS []string
	Metadata    map[string]string
}

// ModManager is the shared modding runtime contract implemented by internal/mods.
type ModManager interface {
	ListMods() []ModInfo
	SetEnabled(id string, enabled bool) error
	Reload() error
	RunRequestHooks(ctx *ModHookContext) error
	RunResponseHooks(ctx *ModHookContext) error
	RunDOMHooks(ctx *ModHookContext) error
	CollectInjectedCSS(pageURL string) []string
}

// Rect is an axis-aligned rectangle in CSS pixels (dp).
type Rect struct {
	X float32
	Y float32
	W float32
	H float32
}

// Contains reports whether point (px, py) lies within r.
func (r Rect) Contains(px, py float32) bool {
	return px >= r.X && px <= r.X+r.W && py >= r.Y && py <= r.Y+r.H
}

// Color is a non-premultiplied 8-bit RGBA color.
type Color struct {
	R uint8
	G uint8
	B uint8
	A uint8
}

// TextAlign controls horizontal text alignment.
type TextAlign string

const (
	TextAlignLeft   TextAlign = "left"
	TextAlignCenter TextAlign = "center"
	TextAlignRight  TextAlign = "right"
)

// TextStyle describes font and text rendering attributes for DrawText commands.
type TextStyle struct {
	FontFamily    string
	FontSize      float32
	FontWeight    int
	Italic        bool
	Underline     bool
	Strikethrough bool
	Monospace     bool
	Color         Color
	LineHeight    float32
	Align         TextAlign
}

// DrawOp identifies the primitive operation of a DrawCmd.
type DrawOp uint8

const (
	DrawFillRect DrawOp = iota
	DrawRoundedRect
	DrawBorder
	DrawText
	DrawImage
	DrawClipPush
	DrawClipPop
	DrawLine
	DrawLinearGradient
	DrawBoxShadow
)

// GradientStop defines a color stop along a linear gradient (Pos in [0, 1]).
type GradientStop struct {
	Color Color
	Pos   float32
}

// DrawCmd is a single painting instruction in a DisplayList.
type DrawCmd struct {
	Op          DrawOp
	Rect        Rect
	Color       Color
	Radius      float32
	BorderWidth float32
	Text        string
	Style       TextStyle
	ImageURL    string
	ImageBytes  []byte
	ImageAlt    string
	ZIndex      int

	// Linear gradient fields (used with DrawLinearGradient).
	// GradientAngle uses CSS degrees: 0=to top, 90=to right, 180=to bottom, 270=to left.
	GradientAngle float32
	GradientStops []GradientStop

	// Box shadow fields (used with DrawBoxShadow).
	ShadowOffsetX float32
	ShadowOffsetY float32
	ShadowBlur    float32
	ShadowSpread  float32
	ShadowInset   bool

	// Image sizing and tiling fields (used with DrawImage).
	// ImageFit: "", "fill", "cover", "contain", "none".
	// ImageRepeat: "", "no-repeat", "repeat", "repeat-x", "repeat-y".
	// ImagePosX/ImagePosY: normalized 0..1 position (default 0 or 0.5).
	ImageFit    string
	ImageRepeat string
	ImagePosX   float32
	ImagePosY   float32
}

// HitKind identifies the interactive role of a HitRegion.
type HitKind string

const (
	HitLink     HitKind = "link"
	HitInput    HitKind = "input"
	HitButton   HitKind = "button"
	HitSubmit   HitKind = "submit"
	HitTextarea HitKind = "textarea"
	HitCheckbox HitKind = "checkbox"
	HitVideo    HitKind = "video"
)

// HitRegion maps a laid-out bounding box to an interactive page control.
type HitRegion struct {
	ID          string
	Kind        HitKind
	Rect        Rect
	Href        string
	Name        string
	Value       string
	Placeholder string
	InputType   string
	FormAction  string
	FormMethod  string
	Checked     bool
	Label       string
	MediaURL    string
}

// DisplayList contains the complete paint commands and interactive hit regions for a laid-out page.
type DisplayList struct {
	Commands      []DrawCmd
	HitRegions    []HitRegion
	ContentWidth  float32
	ContentHeight float32
	Background    Color
}

// PageTimings captures end-to-end load and rendering benchmarks across network and engine layers.
type PageTimings struct {
	DNSMs                  float64 `json:"dns_ms"`
	TLSMs                  float64 `json:"tls_ms"`
	TTFBMs                 float64 `json:"ttfb_ms"`
	ParseUs                int64   `json:"parse_us"`
	ScriptUs               int64   `json:"script_us"`
	ScriptsExecuted        int     `json:"scripts_executed"`
	StyleUs                int64   `json:"style_us"`
	LayoutUs               int64   `json:"layout_us"`
	PaintUs                int64   `json:"paint_us"`
	TotalMs                float64 `json:"total_ms"`
	SubresourcesFetched    int     `json:"subresources_fetched"`
	CacheHits              int     `json:"cache_hits"`
	TrackersShortCircuited int     `json:"trackers_short_circuited"`
}

// RenderedPage is the output of Engine.ParseAndLayout.
type RenderedPage struct {
	URL             string
	Title           string
	FaviconURL      string
	DisplayList     DisplayList
	Timings         PageTimings
	NodeCount       int
	StylesheetCount int
	ImageURLs       []string
}

// PageState holds the live UI state for a browser tab's active document.
type PageState struct {
	URL            string
	Title          string
	FaviconURL     string
	FaviconBytes   []byte
	Loading        bool
	Error          string
	DisplayList    DisplayList
	FormValues     map[string]string
	FocusedInputID string
	ScrollX        float32
	ScrollY        float32
	Timings        PageTimings
	LastUpdated    time.Time
}

// CSSFetcher retrieves external stylesheet bytes for a resolved URL.
type CSSFetcher func(rawURL string) ([]byte, error)

// Engine is the shared HTML/CSS parsing and layout contract implemented by internal/engine.
type Engine interface {
	ParseAndLayout(htmlBytes []byte, baseURL string, cssFetcher CSSFetcher, viewportWidth float32, injectedCSS []string) (*RenderedPage, error)
}
