package poison

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

// DecoySender performs a decoy/spoofed request and returns its status code.
type DecoySender = func(ctx context.Context, rawURL string, headers http.Header) (statusCode int, err error)

// Engine is the data poisoning engine.
type Engine struct {
	cfg     config.PoisoningConfig
	enabled atomic.Bool
	tel     *telemetry
	sem     chan struct{}

	mu      sync.RWMutex
	sender  DecoySender
	started bool
	closed  bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewEngine creates an Engine. sender may be nil (dry-run).
func NewEngine(cfg config.PoisoningConfig, sender DecoySender) *Engine {
	if cfg.MaxDecoyConcurrency <= 0 {
		cfg.MaxDecoyConcurrency = 2
	}
	if len(cfg.DecoyURLPools) == 0 {
		cfg.DecoyURLPools = config.DefaultDecoyURLPools()
	}
	e := &Engine{cfg: cfg, tel: newTelemetry(cfg.EventHistorySize), sem: make(chan struct{}, cfg.MaxDecoyConcurrency), sender: sender}
	e.enabled.Store(cfg.Enabled)
	e.ctx, e.cancel = context.WithCancel(context.Background())
	return e
}

func (e *Engine) SetSender(sender func(ctx context.Context, rawURL string, headers http.Header) (statusCode int, err error)) {
	e.mu.Lock()
	e.sender = sender
	e.mu.Unlock()
}

func (e *Engine) getSender() DecoySender {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.sender
}

func (e *Engine) Enabled() bool            { return e.enabled.Load() }
func (e *Engine) SetEnabled(on bool)       { e.enabled.Store(on) }
func (e *Engine) Stats() types.PoisonStats { return e.tel.snapshot(e.Enabled()) }

// Start launches the periodic decoy loop. Idempotent.
func (e *Engine) Start() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started || e.closed {
		return
	}
	e.started = true
	iv := e.cfg.DecoyInterval
	if iv <= 0 {
		iv = 12 * time.Second
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		t := time.NewTicker(iv)
		defer t.Stop()
		for {
			select {
			case <-e.ctx.Done():
				return
			case <-t.C:
				_ = e.TriggerDecoyBurst(e.ctx)
			}
		}
	}()
}

// Close stops background work and waits for it. Idempotent.
func (e *Engine) Close() error {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	e.cancel()
	e.wg.Wait()
	return nil
}

func (e *Engine) ProcessURL(rawURL string) (string, []string, bool) {
	if !e.Enabled() || !e.cfg.TrackerParamPoisoning {
		return rawURL, nil, false
	}
	p, acts, ch := PoisonURLParams(rawURL)
	if ch {
		e.tel.record(types.PoisonTrackerParam, rawURL, joinActs(acts), 0)
	}
	return p, acts, ch
}

func joinActs(a []string) string {
	s := ""
	for i, x := range a {
		if i > 0 {
			s += "; "
		}
		s += x
	}
	return s
}

func (e *Engine) NormalizeReferer(targetURL, rawReferer string) (string, bool) {
	if !e.Enabled() {
		return rawReferer, false
	}
	n, ch := NormalizeReferer(targetURL, rawReferer)
	if !ch {
		return rawReferer, false
	}
	e.tel.record(types.PoisonHeaderNoise, targetURL, "referer normalized", 0)
	return n, true
}

func (e *Engine) CheckShortCircuit(rawURL string) (bool, int, string, []byte, string) {
	if !e.Enabled() || !e.cfg.ShortCircuitTrackers {
		return false, 0, "", nil, ""
	}
	ok, reason := IsTrackerURL(rawURL)
	if !ok {
		return false, 0, "", nil, ""
	}
	code, ct, body := SyntheticTrackerResponse(rawURL)
	e.tel.record(types.PoisonShortCircuit, rawURL, reason, code)
	if e.cfg.BeaconSpoofing {
		if s := e.getSender(); s != nil {
			e.spoofBeacon(s, rawURL)
		}
	}
	return true, code, ct, body, reason
}

func (e *Engine) spoofBeacon(s DecoySender, rawURL string) {
	select {
	case e.sem <- struct{}{}:
	default:
		return
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		<-e.sem
		return
	}
	e.wg.Add(1)
	e.mu.Unlock()
	go func() {
		defer e.wg.Done()
		defer func() { <-e.sem }()
		h := http.Header{}
		host := hostOf(rawURL)
		h.Set("Cookie", GenerateDecoyCookieHeader(host))
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		defer cancel()
		code, err := s(ctx, rawURL, h)
		if err == nil {
			e.tel.record(types.PoisonBeaconSpoof, rawURL, "spoofed beacon with decoy cookies", code)
		}
	}()
}

func (e *Engine) PoisonTrackerCookies(host string, cookies []*http.Cookie) ([]*http.Cookie, bool) {
	if !e.Enabled() || !e.cfg.CookiePoisoning || len(cookies) == 0 {
		return cookies, false
	}
	out, ch := clonePoisonCookies(host, cookies)
	if !ch {
		return cookies, false
	}
	n := 0
	for i, c := range out {
		if c != nil && cookies[i] != nil && c.Value != cookies[i].Value {
			n++
			e.tel.record(types.PoisonCookie, host, "poisoned cookie "+c.Name, 0)
		}
	}
	return out, n > 0
}

func (e *Engine) TriggerDecoyBurst(ctx context.Context) error {
	if !e.Enabled() {
		return nil
	}
	pool := e.cfg.DecoyURLPools
	n := 4
	if len(pool) < n {
		n = len(pool)
	}
	perm := make([]int, len(pool))
	for i := range perm {
		perm[i] = i
	}
	for i := len(perm) - 1; i > 0; i-- {
		j := randInt(i + 1)
		perm[i], perm[j] = perm[j], perm[i]
	}
	s := e.getSender()
	var wg sync.WaitGroup
	for _, idx := range perm[:n] {
		u := pool[idx]
		select {
		case e.sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-e.sem }()
			if s == nil {
				e.tel.record(types.PoisonDecoyTraffic, u, "dry-run decoy", 0)
				return
			}
			h := http.Header{}
			h.Set("Cookie", GenerateDecoyCookieHeader(hostOf(u)))
			code, err := s(ctx, u, h)
			if err != nil {
				e.tel.record(types.PoisonDecoyTraffic, u, "decoy failed: "+err.Error(), 0)
				return
			}
			e.tel.record(types.PoisonDecoyTraffic, u, "decoy sent", code)
		}()
	}
	wg.Wait()
	return nil
}
