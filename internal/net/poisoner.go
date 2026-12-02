package net

import (
	"context"
	"net/http"

	"github.com/cinderflaer/cobalt/internal/types"
)

// Poisoner is the data-poisoning surface consumed by Client. *poison.Engine is
// expected to satisfy it.
type Poisoner interface {
	Enabled() bool
	SetEnabled(enabled bool)
	Stats() types.PoisonStats
	Start()
	Close() error
	SetSender(sender func(ctx context.Context, rawURL string, headers http.Header) (statusCode int, err error))
	ProcessURL(rawURL string) (poisonedURL string, actions []string, changed bool)
	NormalizeReferer(targetURL, rawReferer string) (normalized string, changed bool)
	CheckShortCircuit(rawURL string) (shortCircuit bool, statusCode int, contentType string, body []byte, reason string)
	PoisonTrackerCookies(host string, cookies []*http.Cookie) ([]*http.Cookie, bool)
	TriggerDecoyBurst(ctx context.Context) error
}

// noopPoisoner is the inert fallback used when no Poisoner is injected.
type noopPoisoner struct{ enabled bool }

func (n *noopPoisoner) Enabled() bool                                                     { return n.enabled }
func (n *noopPoisoner) SetEnabled(e bool)                                                 { n.enabled = e }
func (n *noopPoisoner) Stats() types.PoisonStats                                          { return types.PoisonStats{Enabled: n.enabled} }
func (n *noopPoisoner) Start()                                                            {}
func (n *noopPoisoner) Close() error                                                      { return nil }
func (n *noopPoisoner) SetSender(func(context.Context, string, http.Header) (int, error)) {}
func (n *noopPoisoner) ProcessURL(u string) (string, []string, bool)                      { return u, nil, false }
func (n *noopPoisoner) NormalizeReferer(_, r string) (string, bool)                       { return r, false }
func (n *noopPoisoner) CheckShortCircuit(string) (bool, int, string, []byte, string) {
	return false, 0, "", nil, ""
}
func (n *noopPoisoner) PoisonTrackerCookies(_ string, c []*http.Cookie) ([]*http.Cookie, bool) {
	return c, false
}
func (n *noopPoisoner) TriggerDecoyBurst(context.Context) error { return nil }
