package poison

import (
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/types"
)

type telemetry struct {
	mu    sync.Mutex
	buf   []types.PoisonEvent
	next  int
	n     int
	stats types.PoisonStats
}

func newTelemetry(size int) *telemetry {
	if size <= 0 {
		size = 200
	}
	return &telemetry{buf: make([]types.PoisonEvent, size)}
}

func (t *telemetry) record(kind types.PoisonKind, target, detail string, status int) {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf[t.next] = types.PoisonEvent{Timestamp: now, Kind: kind, Target: target, Detail: detail, StatusCode: status}
	t.next = (t.next + 1) % len(t.buf)
	if t.n < len(t.buf) {
		t.n++
	}
	t.stats.TotalEvents++
	t.stats.LastEventAt = now
	switch kind {
	case types.PoisonDecoyTraffic:
		t.stats.DecoysSent++
	case types.PoisonTrackerParam:
		t.stats.TrackerParamsPoisoned++
	case types.PoisonCookie:
		t.stats.CookiesPoisoned++
	case types.PoisonBeaconSpoof:
		t.stats.BeaconsSpoofed++
	case types.PoisonShortCircuit:
		t.stats.TrackersShortCircuited++
	}
}

func (t *telemetry) snapshot(enabled bool) types.PoisonStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.stats
	s.Enabled = enabled
	s.RecentEvents = make([]types.PoisonEvent, 0, t.n)
	for i := 1; i <= t.n; i++ {
		s.RecentEvents = append(s.RecentEvents, t.buf[(t.next-i+len(t.buf))%len(t.buf)])
	}
	return s
}
