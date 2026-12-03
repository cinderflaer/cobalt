package webkit

import (
	"fmt"
	"html"
	"strings"

	"github.com/cinderflaer/cobalt/internal/types"
)

// CobaltPageData supplies live browser state rendered into built-in cobalt:// HTML pages.
type CobaltPageData struct {
	Identity    types.FirefoxIdentity
	PoisonStats types.PoisonStats
	Mods        []types.ModInfo
	ModDirs     []string
	LastLoadMs  float64
	ProxyURL    string
	IsCoreMod   func(id string) bool
}

// BuildCobaltPageHTML renders the transparent frosted-glass HTML document for any built-in
// cobalt:// route (cobalt://home, cobalt://about, cobalt://mods, cobalt://poison).
func BuildCobaltPageHTML(route string, data CobaltPageData) string {
	canon := NormalizeCobaltRoute(route)
	if canon == "" {
		canon = "cobalt://home"
	}
	switch canon {
	case "cobalt://about":
		return buildAboutPageHTML(data)
	case "cobalt://mods":
		return buildModsPageHTML(data)
	case "cobalt://poison":
		return buildPoisonPageHTML(data)
	default:
		return buildHomePageHTML()
	}
}

const cobaltPageBaseCSS = `
:root {
  color-scheme: dark;
  --text-primary: #ECF2F8;
  --wordmark: #DEE8F4;
  --text-secondary: #B4C3D6;
  --text-muted: #7C90A8;
  --card-bg: rgba(24, 34, 48, 0.56);
  --card-border: rgba(128, 158, 192, 0.24);
  --input-bg: rgba(48, 62, 80, 0.54);
  --input-border: rgba(130, 158, 190, 0.36);
  --accent: #4A89F3;
  --accent-bright: #6EACFA;
  --accent-soft: rgba(74, 137, 243, 0.22);
  --cyan: #38BDF8;
  --cyan-soft: rgba(56, 189, 248, 0.20);
  --success: #34D399;
  --success-soft: rgba(52, 211, 153, 0.20);
  --warning: #FBBF24;
  --warning-soft: rgba(251, 191, 36, 0.18);
  --danger: #F87171;
  --danger-soft: rgba(248, 113, 113, 0.18);
}
* { box-sizing: border-box; }
html, body {
  margin: 0;
  padding: 0;
  min-height: 100vh;
  background: rgba(18, 26, 38, 0.38);
  color: var(--text-primary);
  font-family: -apple-system, BlinkMacSystemFont, "Inter", "Cantarell", "Noto Sans", sans-serif;
  -webkit-font-smoothing: antialiased;
}
.page {
  max-width: 840px;
  margin: 0 auto;
  padding: 36px 28px 48px;
}
.header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 22px;
  flex-wrap: wrap;
}
.header h1 {
  margin: 0;
  font-size: 24px;
  font-weight: 500;
  letter-spacing: -0.01em;
  color: var(--wordmark);
}
.actions {
  display: flex;
  align-items: center;
  gap: 10px;
}
.card {
  background: var(--card-bg);
  border: 1px solid var(--card-border);
  border-radius: 12px;
  padding: 18px 20px;
  margin-bottom: 14px;
}
.card h2 {
  margin: 0 0 12px;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
}
.btn {
  appearance: none;
  border: 1px solid var(--card-border);
  background: rgba(56, 72, 92, 0.62);
  color: var(--text-primary);
  border-radius: 9px;
  padding: 8px 14px;
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition: background 120ms ease, border-color 120ms ease;
}
.btn:hover {
  background: rgba(74, 94, 118, 0.78);
  border-color: rgba(154, 182, 214, 0.44);
}
.btn-primary {
  background: var(--accent);
  border-color: var(--accent-bright);
  color: #F6FAFF;
}
.btn-primary:hover {
  background: var(--accent-bright);
}
.pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  border-radius: 999px;
  padding: 3px 10px;
  font-size: 11.5px;
  font-weight: 500;
  background: rgba(68, 86, 108, 0.55);
  color: var(--text-secondary);
}
.pill-accent { background: var(--accent-soft); color: var(--accent-bright); }
.pill-cyan { background: var(--cyan-soft); color: var(--cyan); }
.pill-success { background: var(--success-soft); color: var(--success); }
.pill-warning { background: var(--warning-soft); color: var(--warning); }
.pill-danger { background: var(--danger-soft); color: var(--danger); }
.pill-core {
  background: rgba(61, 76, 95, 0.72);
  border: 1px solid rgba(120, 148, 180, 0.34);
  color: var(--text-secondary);
  letter-spacing: 0.04em;
}
.dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: currentColor;
  display: inline-block;
}
.kv-row {
  display: flex;
  align-items: baseline;
  gap: 16px;
  padding: 7px 0;
  border-bottom: 1px solid rgba(120, 148, 180, 0.12);
  font-size: 13px;
}
.kv-row:last-child { border-bottom: none; }
.kv-key {
  flex: 0 0 164px;
  color: var(--text-secondary);
}
.kv-val {
  flex: 1;
  color: var(--text-primary);
  word-break: break-word;
  font-family: ui-monospace, "JetBrains Mono", "Fira Code", monospace;
  font-size: 12.5px;
}
.metrics {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(128px, 1fr));
  gap: 10px;
  margin-bottom: 18px;
}
.metric {
  background: var(--card-bg);
  border: 1px solid var(--card-border);
  border-radius: 12px;
  padding: 14px 16px;
}
.metric-val {
  font-size: 24px;
  font-weight: 600;
  color: var(--wordmark);
  line-height: 1.15;
}
.metric-label {
  margin-top: 4px;
  font-size: 11.5px;
  color: var(--text-secondary);
}
.mod-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.mod-name {
  font-size: 15.5px;
  font-weight: 600;
  color: var(--text-primary);
}
.mod-meta {
  font-size: 12px;
  color: var(--text-muted);
  margin-top: 2px;
}
.mod-desc {
  margin: 8px 0 10px;
  font-size: 13px;
  color: var(--text-secondary);
  line-height: 1.45;
}
.badges {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.toggle-btn {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  border-radius: 999px;
  padding: 6px 13px;
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  border: 1px solid rgba(120, 148, 180, 0.34);
  background: rgba(61, 76, 95, 0.72);
  color: var(--text-secondary);
}
.toggle-btn.on {
  background: var(--success-soft);
  border-color: rgba(52, 211, 153, 0.45);
  color: var(--success);
}
.event-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 14px;
  background: var(--card-bg);
  border: 1px solid var(--card-border);
  border-radius: 10px;
  margin-bottom: 8px;
}
.event-top {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
}
.event-time {
  color: var(--text-muted);
  font-family: ui-monospace, "JetBrains Mono", monospace;
  font-size: 11.5px;
}
.event-target {
  color: var(--text-primary);
  word-break: break-all;
}
.event-detail {
  color: var(--text-secondary);
  font-size: 12px;
}
.empty {
  text-align: center;
  padding: 36px 20px;
  color: var(--text-secondary);
}
.empty strong {
  display: block;
  color: var(--text-primary);
  font-size: 15px;
  margin-bottom: 6px;
}
`

const cobaltBridgeJS = `
function cobaltSend(payload) {
  try {
    if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.cobalt) {
      window.webkit.messageHandlers.cobalt.postMessage(JSON.stringify(payload));
    }
  } catch (err) {
    console.error('cobalt bridge error:', err);
  }
}
`

func buildHomePageHTML() string {
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Cobalt Home</title>
<style>` + cobaltPageBaseCSS + `
body {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100vh;
  overflow: hidden;
}
.home-wrap {
  display: flex;
  flex-direction: column;
  align-items: center;
  width: 100%;
  padding: 0 28px 36px;
}
.wordmark {
  margin: 0 0 24px;
  font-size: 52px;
  font-weight: 400;
  letter-spacing: -0.02em;
  color: #DEE8F4;
  user-select: none;
}
.search-form {
  width: 100%;
  max-width: 460px;
}
.search-box {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  height: 44px;
  padding: 0 15px;
  border-radius: 12px;
  background: var(--input-bg);
  border: 1px solid var(--input-border);
  transition: border-color 120ms ease, background 120ms ease, box-shadow 120ms ease;
}
.search-box:focus-within {
  background: rgba(54, 70, 90, 0.68);
  border-color: var(--accent);
  box-shadow: 0 0 0 2px rgba(74, 137, 243, 0.22);
}
.search-icon {
  width: 16px;
  height: 16px;
  flex: 0 0 16px;
  opacity: 0.72;
}
.search-input {
  flex: 1;
  width: 100%;
  border: none;
  outline: none;
  background: transparent;
  color: var(--text-primary);
  font-size: 14px;
  font-family: inherit;
}
.search-input::placeholder {
  color: var(--text-muted);
}
</style>
</head>
<body>
  <main class="home-wrap">
    <h1 class="wordmark">Cobalt</h1>
    <form class="search-form" id="cobalt-search-form" autocomplete="off">
      <div class="search-box">
        <svg class="search-icon" viewBox="0 0 24 24" fill="none" stroke="#B4C3D6" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <circle cx="11" cy="11" r="7"></circle>
          <line x1="20" y1="20" x2="16.65" y2="16.65"></line>
        </svg>
        <input class="search-input" id="cobalt-search-input" type="text" placeholder="Search or enter URL..." autofocus />
      </div>
    </form>
  </main>
  <script>` + cobaltBridgeJS + `
    const form = document.getElementById('cobalt-search-form');
    const input = document.getElementById('cobalt-search-input');
    form.addEventListener('submit', function(e) {
      e.preventDefault();
      const q = (input.value || '').trim();
      if (!q) return;
      cobaltSend({ action: 'navigate', url: q });
      input.value = '';
    });
  </script>
</body>
</html>`
}

func buildAboutPageHTML(data CobaltPageData) string {
	id := data.Identity
	kv := func(k, v string) string {
		if strings.TrimSpace(v) == "" {
			v = "—"
		}
		return fmt.Sprintf(`<div class="kv-row"><div class="kv-key">%s</div><div class="kv-val">%s</div></div>`,
			html.EscapeString(k), html.EscapeString(v))
	}

	loadDisplay := "Ready"
	if data.LastLoadMs > 0 {
		loadDisplay = fmt.Sprintf("%.1f ms", data.LastLoadMs)
	}
	proxyDisplay := "Direct (no local proxy)"
	if strings.TrimSpace(data.ProxyURL) != "" {
		proxyDisplay = data.ProxyURL + " (Firefox uTLS + Poisoning + Mods)"
	}

	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>About Cobalt</title><style>`)
	b.WriteString(cobaltPageBaseCSS)
	b.WriteString(`</style></head><body><main class="page">`)
	b.WriteString(`<div class="header"><h1>About Cobalt</h1><span class="pill pill-accent">WebKitGTK 6.0 · Firefox 133</span></div>`)

	b.WriteString(`<section class="card"><h2>Firefox 133 Identity</h2>`)
	b.WriteString(kv("User-Agent", id.UserAgent))
	b.WriteString(kv("TLS Profile", id.TLSProfile))
	b.WriteString(kv("Platform", id.Platform))
	b.WriteString(kv("App Version", id.AppVersion))
	b.WriteString(kv("Accept-Language", id.AcceptLanguage))
	b.WriteString(kv("Accept-Encoding", id.AcceptEncoding))
	b.WriteString(kv("Do Not Track", id.DoNotTrack))
	b.WriteString(kv("Sec-GPC", id.SecGPC))
	b.WriteString(`</section>`)

	b.WriteString(`<section class="card"><h2>Runtime &amp; Performance</h2>`)
	b.WriteString(kv("Render Engine", "GTK4 + WebKitGTK 6.0 (Wayland ARGB Frosted Glass)"))
	b.WriteString(kv("Last Page Load", loadDisplay))
	b.WriteString(kv("Network Pipeline", proxyDisplay))
	b.WriteString(kv("Data Poisoning", fmt.Sprintf("%d total events (%d decoys, %d blocked)",
		data.PoisonStats.TotalEvents, data.PoisonStats.DecoysSent, data.PoisonStats.TrackersShortCircuited)))
	b.WriteString(`</section>`)
	b.WriteString(`</main></body></html>`)
	return b.String()
}

func buildModsPageHTML(data CobaltPageData) string {
	enabledCount := 0
	for _, m := range data.Mods {
		if m.Enabled {
			enabledCount++
		}
	}

	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Mods</title><style>`)
	b.WriteString(cobaltPageBaseCSS)
	b.WriteString(`</style></head><body><main class="page">`)
	b.WriteString(`<div class="header"><h1>Mods</h1><div class="actions">`)
	b.WriteString(fmt.Sprintf(`<span class="pill pill-accent">%d / %d active</span>`, enabledCount, len(data.Mods)))
	b.WriteString(`<button class="btn" type="button" onclick="cobaltSend({action:'reload_mods'})">Reload Mods</button>`)
	b.WriteString(`</div></div>`)

	if len(data.Mods) == 0 {
		dirs := "No mod directories configured."
		if len(data.ModDirs) > 0 {
			dirs = "Looking in: " + strings.Join(data.ModDirs, ", ")
		}
		b.WriteString(`<div class="card empty"><strong>No mods installed</strong><span>`)
		b.WriteString(html.EscapeString(dirs))
		b.WriteString(`</span></div>`)
	} else {
		for _, m := range data.Mods {
			isCore := IsCoreMod(m, data.IsCoreMod)
			meta := strings.TrimSpace(m.Version)
			if m.Author != "" {
				if meta != "" {
					meta += " · "
				}
				meta += "by " + m.Author
			}
			b.WriteString(`<section class="card"><div class="mod-head"><div>`)
			b.WriteString(`<div class="mod-name">` + html.EscapeString(m.Name) + `</div>`)
			if meta != "" {
				b.WriteString(`<div class="mod-meta">` + html.EscapeString(meta) + `</div>`)
			}
			b.WriteString(`</div>`)
			if isCore {
				b.WriteString(`<span class="pill pill-core"><span class="dot" style="color:var(--accent-bright)"></span>CORE</span>`)
			} else {
				cls := "toggle-btn"
				lbl := "Disabled"
				nextVal := "true"
				if m.Enabled {
					cls = "toggle-btn on"
					lbl = "Enabled"
					nextVal = "false"
				}
				b.WriteString(fmt.Sprintf(
					`<button class="%s" type="button" data-mod-id="%s" data-next="%s" onclick="toggleMod(this)"><span class="dot"></span>%s</button>`,
					cls, html.EscapeString(m.ID), nextVal, lbl))
			}
			b.WriteString(`</div>`)
			if m.Description != "" {
				b.WriteString(`<p class="mod-desc">` + html.EscapeString(m.Description) + `</p>`)
			}
			b.WriteString(`<div class="badges">`)
			if m.HasJS {
				b.WriteString(`<span class="pill pill-warning">JS</span>`)
			}
			if m.HasCSS {
				b.WriteString(`<span class="pill pill-cyan">CSS</span>`)
			}
			for _, h := range m.Hooks {
				if strings.EqualFold(strings.TrimSpace(h), "core") {
					continue
				}
				b.WriteString(`<span class="pill pill-accent">` + html.EscapeString(h) + `</span>`)
			}
			for i, match := range m.Matches {
				if i >= 2 {
					b.WriteString(fmt.Sprintf(`<span class="pill">+%d</span>`, len(m.Matches)-2))
					break
				}
				b.WriteString(`<span class="pill">` + html.EscapeString(match) + `</span>`)
			}
			if m.LastError != "" {
				b.WriteString(`<span class="pill pill-danger">⚠ ` + html.EscapeString(m.LastError) + `</span>`)
			}
			b.WriteString(`</div></section>`)
		}
	}

	b.WriteString(`<script>` + cobaltBridgeJS + `
function toggleMod(btn) {
  cobaltSend({ action: 'toggle_mod', id: btn.getAttribute('data-mod-id'), enabled: btn.getAttribute('data-next') === 'true' });
}
</script></main></body></html>`)
	return b.String()
}

func buildPoisonPageHTML(data CobaltPageData) string {
	st := data.PoisonStats
	toggleCls := "toggle-btn"
	toggleLbl := "Paused"
	nextEnabled := "true"
	if st.Enabled {
		toggleCls = "toggle-btn on"
		toggleLbl = "Active"
		nextEnabled = "false"
	}

	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Data Poisoning</title><style>`)
	b.WriteString(cobaltPageBaseCSS)
	b.WriteString(`</style></head><body><main class="page">`)
	b.WriteString(`<div class="header"><h1>Data Poisoning</h1><div class="actions">`)
	b.WriteString(fmt.Sprintf(
		`<button class="%s" type="button" onclick="cobaltSend({action:'set_poisoning',enabled:%s})"><span class="dot"></span>%s</button>`,
		toggleCls, nextEnabled, toggleLbl))
	b.WriteString(`<button class="btn btn-primary" type="button" onclick="cobaltSend({action:'decoy_burst'})">Send Decoy Burst</button>`)
	b.WriteString(`</div></div>`)

	metric := func(label string, val uint64) {
		b.WriteString(fmt.Sprintf(`<div class="metric"><div class="metric-val">%d</div><div class="metric-label">%s</div></div>`,
			val, html.EscapeString(label)))
	}
	b.WriteString(`<div class="metrics">`)
	metric("Total Events", st.TotalEvents)
	metric("Decoys Sent", st.DecoysSent)
	metric("Params Poisoned", st.TrackerParamsPoisoned)
	metric("Cookies Poisoned", st.CookiesPoisoned)
	metric("Trackers Blocked", st.TrackersShortCircuited)
	b.WriteString(`</div>`)

	b.WriteString(`<h2 style="font-size:15px;font-weight:500;color:var(--text-secondary);margin:8px 0 12px;">Live Events</h2>`)
	if len(st.RecentEvents) == 0 {
		b.WriteString(`<div class="card empty"><strong>All quiet</strong><span>Poisoning events will appear here as they happen.</span></div>`)
	} else {
		for _, ev := range st.RecentEvents {
			pillCls := poisonKindPillClass(ev.Kind)
			kindName := strings.ReplaceAll(string(ev.Kind), "_", " ")
			detail := ev.Detail
			if ev.StatusCode > 0 {
				detail = strings.TrimSpace(fmt.Sprintf("%s · %d", detail, ev.StatusCode))
			}
			b.WriteString(`<div class="event-row"><div class="event-top">`)
			b.WriteString(`<span class="event-time">` + html.EscapeString(ev.Timestamp.Format("15:04:05")) + `</span>`)
			b.WriteString(`<span class="pill ` + pillCls + `">` + html.EscapeString(kindName) + `</span>`)
			b.WriteString(`<span class="event-target">` + html.EscapeString(ev.Target) + `</span>`)
			b.WriteString(`</div>`)
			if detail != "" {
				b.WriteString(`<div class="event-detail">` + html.EscapeString(detail) + `</div>`)
			}
			b.WriteString(`</div>`)
		}
	}

	b.WriteString(`<script>` + cobaltBridgeJS + `</script></main></body></html>`)
	return b.String()
}

func poisonKindPillClass(kind types.PoisonKind) string {
	switch kind {
	case types.PoisonDecoyTraffic:
		return "pill-cyan"
	case types.PoisonTrackerParam:
		return "pill-accent"
	case types.PoisonCookie:
		return "pill-warning"
	case types.PoisonBeaconSpoof:
		return "pill-danger"
	case types.PoisonShortCircuit:
		return "pill-success"
	default:
		return ""
	}
}
