package mod

import (
	"net/http"

	"github.com/cinderflaer/cobalt/internal/types"
)

// NativeMod is a compiled-in Go extension with zero JS overhead. It plugs into
// the same deep-access pipeline as JS mods.
type NativeMod struct {
	ID               string
	Name             string
	Version          string
	Author           string
	Description      string
	EnabledByDefault bool
	// Core marks a locked-on engine module that cannot be disabled.
	Core        bool
	Permissions []string
	Matches     []string
	CSS         string
	OnRequest   func(*types.ModHookContext) error
	OnResponse  func(*types.ModHookContext) error
	OnDOM       func(*types.ModHookContext) error
	// OnToggle is called when the mod is enabled/disabled (and synced on Reload).
	OnToggle func(enabled bool)
	// OnDisplayList may post-process the rendered display list.
	OnDisplayList func(dl *types.DisplayList, pageURL string) error
	// OnUIPage may serve custom cobalt:// pages.
	OnUIPage func(route string) (html string, handled bool)
}

// SyntheticResponse is a response fabricated by a mod, short-circuiting the network.
type SyntheticResponse struct {
	StatusCode  int
	ContentType string
	Body        string
	Headers     http.Header
}

const (
	metaSynthetic     = "synthetic_response"
	metaSyntheticType = "synthetic_content_type"
)

// SetSyntheticResponse cancels the request and stores a synthetic response on ctx.
func SetSyntheticResponse(ctx *types.ModHookContext, statusCode int, contentType string, body string) {
	ctx.Cancel = true
	ctx.StatusCode = statusCode
	ctx.HTML = body
	if ctx.Headers == nil {
		ctx.Headers = http.Header{}
	}
	if contentType != "" {
		ctx.Headers.Set("Content-Type", contentType)
	}
	if ctx.Metadata == nil {
		ctx.Metadata = map[string]string{}
	}
	ctx.Metadata[metaSynthetic] = "true"
	ctx.Metadata[metaSyntheticType] = contentType
}

// GetSyntheticResponse returns the synthetic response set on ctx, if any.
func GetSyntheticResponse(ctx *types.ModHookContext) (SyntheticResponse, bool) {
	if ctx == nil || ctx.Metadata[metaSynthetic] != "true" {
		return SyntheticResponse{}, false
	}
	return SyntheticResponse{StatusCode: ctx.StatusCode, ContentType: ctx.Metadata[metaSyntheticType], Body: ctx.HTML, Headers: ctx.Headers}, true
}
