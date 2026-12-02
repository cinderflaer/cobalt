package js

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/html"
	"github.com/cinderflaer/cobalt/internal/types"
)

func defaultJSConfig() config.JSConfig {
	return config.JSConfig{
		Enabled:            true,
		PageBudgetMs:       500,
		ScriptTimeoutMs:    150,
		MaxExternalScripts: DefaultMaxExternal,
	}
}

func runPageHTML(t *testing.T, rawHTML, baseURL string, netClient types.NetClient, mods types.ModManager) (*dom.Document, *ExecutionResult) {
	t.Helper()
	doc := html.ParseString(rawHTML)
	res, err := ExecutePageScripts(context.Background(), doc, baseURL, defaultJSConfig(), netClient, mods)
	if err != nil {
		t.Fatalf("ExecutePageScripts returned unexpected error: %v", err)
	}
	return doc, res
}

type mockNetClient struct {
	mu       sync.Mutex
	identity types.FirefoxIdentity
	handler  func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error)
	calls    []*types.FetchRequest
}

func (m *mockNetClient) Fetch(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, req)
	h := m.handler
	m.mu.Unlock()
	if h == nil {
		return nil, errors.New("unexpected fetch: " + req.URL)
	}
	return h(ctx, req)
}

func (m *mockNetClient) Identity() types.FirefoxIdentity { return m.identity }
func (m *mockNetClient) PoisonStats() types.PoisonStats  { return types.PoisonStats{} }
func (m *mockNetClient) SetPoisoningEnabled(bool)        {}
func (m *mockNetClient) IsPoisoningEnabled() bool        { return false }
func (m *mockNetClient) TriggerDecoyBurst(context.Context) error {
	return nil
}
func (m *mockNetClient) Close() error { return nil }

func (m *mockNetClient) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func (m *mockNetClient) recordedURLs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.calls))
	for i, c := range m.calls {
		out[i] = c.URL
	}
	return out
}

type mockModManager struct {
	mu      sync.Mutex
	onReq   func(ctx *types.ModHookContext) error
	seenReq []*types.ModHookContext
}

func (m *mockModManager) ListMods() []types.ModInfo        { return nil }
func (m *mockModManager) SetEnabled(string, bool) error    { return nil }
func (m *mockModManager) Reload() error                    { return nil }
func (m *mockModManager) RunResponseHooks(*types.ModHookContext) error { return nil }
func (m *mockModManager) RunDOMHooks(*types.ModHookContext) error      { return nil }
func (m *mockModManager) CollectInjectedCSS(string) []string           { return nil }

func (m *mockModManager) RunRequestHooks(ctx *types.ModHookContext) error {
	m.mu.Lock()
	cp := *ctx
	m.seenReq = append(m.seenReq, &cp)
	fn := m.onReq
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func TestFastPathSkipsExecution(t *testing.T) {
	t.Run("disabled config", func(t *testing.T) {
		doc := html.ParseString(`<html><body><script>document.body.textContent = "ran";</script></body></html>`)
		cfg := defaultJSConfig()
		cfg.Enabled = false
		res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", cfg, nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ScriptsExecuted != 0 || res.Mutated {
			t.Fatalf("expected 0 scripts & Mutated=false, got ScriptsExecuted=%d Mutated=%v", res.ScriptsExecuted, res.Mutated)
		}
	})

	t.Run("nil document", func(t *testing.T) {
		res, err := ExecutePageScripts(context.Background(), nil, "https://example.com/", defaultJSConfig(), nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ScriptsExecuted != 0 || res.Mutated {
			t.Fatalf("expected empty result for nil doc, got %+v", res)
		}
	})

	t.Run("zero executable scripts", func(t *testing.T) {
		raw := `<!doctype html><html><head>
			<script type="application/json">{"a": 1}</script>
			<script type="application/ld+json">{"@context":"https://schema.org"}</script>
			<script type="importmap">{"imports":{"x":"/x.js"}}</script>
			<script type="speculationrules">{"prerender":[]}</script>
			<script nomodule>console.log("nomodule")</script>
			<script type="module">console.log("module")</script>
			<script>   </script>
		</head><body><p>static</p></body></html>`
		doc := html.ParseString(raw)
		res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", defaultJSConfig(), nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ScriptsExecuted != 0 || res.Mutated || len(res.ConsoleLogs) != 0 {
			t.Fatalf("expected fast-path no-op, got %+v", res)
		}
	})
}

func TestScriptExecutionOrderingAndLifecycle(t *testing.T) {
	net := &mockNetClient{
		handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
			switch req.URL {
			case "https://example.com/a.js":
				return &types.FetchResponse{StatusCode: 200, Body: []byte(`order.push("ext-a:" + document.readyState);`)}, nil
			case "https://example.com/d1.js":
				return &types.FetchResponse{StatusCode: 200, Body: []byte(`order.push("defer-1:" + document.readyState);`)}, nil
			case "https://example.com/d2.js":
				return &types.FetchResponse{StatusCode: 200, Body: []byte(`order.push("defer-2:" + document.readyState);`)}, nil
			default:
				return &types.FetchResponse{StatusCode: 404}, nil
			}
		},
	}

	raw := `<!doctype html><html><head>
		<script>
			var order = [];
			document.addEventListener("DOMContentLoaded", function() {
				order.push("DCL:" + document.readyState);
			});
			window.addEventListener("load", function() {
				order.push("load:" + document.readyState);
				console.log(order.join(","));
			});
			order.push("inline-1:" + document.readyState);
		</script>
		<script defer src="/d1.js"></script>
		<script src="/a.js"></script>
		<script defer src="/d2.js"></script>
	</head><body>
		<script>order.push("inline-2:" + document.readyState);</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/page", net, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	if res.ScriptsExecuted != 5 {
		t.Fatalf("expected 5 scripts executed, got %d", res.ScriptsExecuted)
	}
	want := "inline-1:loading,ext-a:loading,inline-2:loading,defer-1:loading,defer-2:loading,DCL:interactive,load:complete"
	if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0] != want {
		t.Fatalf("order mismatch:\n got: %v\nwant: [%s]", res.ConsoleLogs, want)
	}
}

func TestExternalScriptsConcurrentBaseHrefAndCap(t *testing.T) {
	t.Run("parallel fetch barrier", func(t *testing.T) {
		var inFlight atomic.Int32
		allArrived := make(chan struct{})
		net := &mockNetClient{
			handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
				if inFlight.Add(1) == 3 {
					close(allArrived)
				}
				select {
				case <-allArrived:
				case <-time.After(2 * time.Second):
					return nil, errors.New("scripts were not fetched concurrently")
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return &types.FetchResponse{StatusCode: 200, Body: []byte(`console.log("ok:" + "` + req.URL + `");`)}, nil
			},
		}
		raw := `<!doctype html><html><head>
			<base href="https://cdn.example.com/assets/">
			<script src="s1.js"></script>
			<script src="sub/s2.js"></script>
			<script src="https://other.example.com/s3.js"></script>
		</head><body></body></html>`

		_, res := runPageHTML(t, raw, "https://example.com/app/index.html", net, nil)
		if len(res.ScriptErrors) != 0 {
			t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
		}
		want := []string{
			"ok:https://cdn.example.com/assets/s1.js",
			"ok:https://cdn.example.com/assets/sub/s2.js",
			"ok:https://other.example.com/s3.js",
		}
		if !reflect.DeepEqual(res.ConsoleLogs, want) {
			t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
		}
	})

	t.Run("MaxExternalScripts cap", func(t *testing.T) {
		net := &mockNetClient{
			handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
				return &types.FetchResponse{StatusCode: 200, Body: []byte(`console.log("ran");`)}, nil
			},
		}
		raw := `<html><head>
			<script src="/1.js"></script>
			<script src="/2.js"></script>
			<script src="/3.js"></script>
			<script src="/4.js"></script>
		</head><body></body></html>`
		doc := html.ParseString(raw)
		cfg := defaultJSConfig()
		cfg.MaxExternalScripts = 2
		res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", cfg, net, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if net.callCount() != 2 {
			t.Fatalf("expected 2 network calls, got %d", net.callCount())
		}
		if res.ScriptsExecuted != 2 {
			t.Fatalf("expected 2 scripts executed, got %d", res.ScriptsExecuted)
		}
		if len(res.ScriptErrors) != 2 {
			t.Fatalf("expected 2 cap errors, got %v", res.ScriptErrors)
		}
	})
}

func TestModBlockingScriptAndFetch(t *testing.T) {
	net := &mockNetClient{
		handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
			if strings.Contains(req.URL, "tracker") {
				t.Errorf("netClient.Fetch must NOT be called for mod-blocked URL: %s", req.URL)
			}
			if strings.HasSuffix(req.URL, "/allowed.js") {
				return &types.FetchResponse{StatusCode: 200, Body: []byte(`console.log("allowed-script");`)}, nil
			}
			if strings.HasSuffix(req.URL, "/api/ok") {
				return &types.FetchResponse{StatusCode: 200, Body: []byte(`{"ok":true}`)}, nil
			}
			return &types.FetchResponse{StatusCode: 404}, nil
		},
	}

	mods := &mockModManager{
		onReq: func(ctx *types.ModHookContext) error {
			if strings.Contains(ctx.URL, "tracker") {
				ctx.Cancel = true
			}
			return nil
		},
	}

	raw := `<html><head>
		<script src="https://tracker.ads.example/ad.js"></script>
		<script src="https://example.com/allowed.js"></script>
	</head><body>
		<script>
			fetch("https://tracker.ads.example/pixel").then(function() {
				console.log("tracker-fetch-resolved");
			}).catch(function(err) {
				console.log("tracker-fetch-blocked:" + (err.message.indexOf("blocked") >= 0));
			});
			fetch("/api/ok").then(function(r) { return r.json(); }).then(function(d) {
				console.log("ok-fetch:" + d.ok);
			});
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", net, mods)
	for _, u := range net.recordedURLs() {
		if strings.Contains(u, "tracker") {
			t.Fatalf("tracker URL reached netClient: %s", u)
		}
	}
	logs := strings.Join(res.ConsoleLogs, "|")
	if !strings.Contains(logs, "allowed-script") {
		t.Fatalf("expected allowed-script to run, logs=%v", res.ConsoleLogs)
	}
	if !strings.Contains(logs, "tracker-fetch-blocked:true") {
		t.Fatalf("expected tracker fetch to be rejected as blocked, logs=%v", res.ConsoleLogs)
	}
	if strings.Contains(logs, "tracker-fetch-resolved") {
		t.Fatalf("tracker fetch unexpectedly resolved, logs=%v", res.ConsoleLogs)
	}
	if !strings.Contains(logs, "ok-fetch:true") {
		t.Fatalf("expected allowed fetch to succeed, logs=%v", res.ConsoleLogs)
	}
}

func TestFetchAPIAndDOMHydration(t *testing.T) {
	var gotMethod, gotBody, gotCustomHeader, gotForbiddenHost string
	net := &mockNetClient{
		handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
			switch req.URL {
			case "https://example.com/api/items":
				gotMethod = req.Method
				gotBody = string(req.Body)
				gotCustomHeader = req.Headers.Get("X-Custom")
				gotForbiddenHost = req.Headers.Get("Host")
				h := http.Header{}
				h.Add("Content-Type", "application/json")
				h.Add("X-Trace", "abc")
				h.Add("X-Trace", "def")
				return &types.FetchResponse{
					URL:        "https://example.com/api/items",
					StatusCode: 201,
					Status:     "201 Created",
					Headers:    h,
					Body:       []byte(`{"title":"Hydrated","count":3}`),
				}, nil
			case "https://api.other.test/text":
				return &types.FetchResponse{
					StatusCode: 200,
					Body:       []byte("plain-hello"),
				}, nil
			default:
				return &types.FetchResponse{StatusCode: 404, Status: "404 Not Found"}, nil
			}
		},
	}

	raw := `<html><body><div id="out"></div><script>
		fetch("/api/items", {
			method: "post",
			headers: { "X-Custom": "val1", "Host": "evil.example", "Content-Type": "application/json" },
			body: JSON.stringify({ q: 1 })
		}).then(function(resp) {
			var clone = resp.clone();
			var entries = resp.headers.entries();
			var seen = [];
			resp.headers.forEach(function(v, k) { seen.push(k + "=" + v); });
			console.log([
				resp.ok,
				resp.status,
				resp.statusText,
				resp.url,
				resp.headers.has("x-trace"),
				resp.headers.get("X-Trace"),
				resp.headers.get("missing") === null,
				entries.length,
				seen.join(";")
			].join("|"));
			return Promise.all([resp.json(), clone.text()]);
		}).then(function(pair) {
			var data = pair[0];
			var txt = pair[1];
			document.getElementById("out").textContent = data.title + ":" + data.count + ":" + (txt.indexOf("Hydrated") >= 0);
		});

		fetch("https://api.other.test/text").then(function(r) { return r.text(); }).then(function(s) {
			console.log("text:" + s);
		});
	</script></body></html>`

	doc, res := runPageHTML(t, raw, "https://example.com/app", net, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	if gotMethod != "POST" || gotBody != `{"q":1}` || gotCustomHeader != "val1" || gotForbiddenHost != "" {
		t.Fatalf("request mismatch: method=%q body=%q custom=%q host=%q", gotMethod, gotBody, gotCustomHeader, gotForbiddenHost)
	}
	if !res.Mutated {
		t.Fatal("expected res.Mutated=true after fetch DOM hydration")
	}
	outID := doc.GetElementByID("out")
	if got := doc.TextContent(outID); got != "Hydrated:3:true" {
		t.Fatalf("hydrated DOM mismatch: got %q", got)
	}
	logs := strings.Join(res.ConsoleLogs, "\n")
	if !strings.Contains(logs, "true|201|Created|https://example.com/api/items|true|abc, def|true|2|") {
		t.Fatalf("response metadata mismatch: %v", res.ConsoleLogs)
	}
	if !strings.Contains(logs, "text:plain-hello") {
		t.Fatalf("expected plain text fetch result, logs=%v", res.ConsoleLogs)
	}
}

func TestWebGlobalsAndFirefoxIdentity(t *testing.T) {
	raw := `<html><body><script>
		console.log("self:" + (window === self && self === globalThis));
		console.log("ua:" + navigator.userAgent);
		console.log("nav:" + [
			navigator.platform,
			navigator.language,
			navigator.languages.join(","),
			navigator.vendor === "",
			navigator.product,
			navigator.hardwareConcurrency,
			navigator.doNotTrack,
			navigator.webdriver,
			navigator.cookieEnabled
		].join("|"));

		console.log("loc:" + [
			location.href,
			location.origin,
			location.protocol,
			location.host,
			location.hostname,
			location.port,
			location.pathname,
			location.search,
			location.hash
		].join("|"));
		location.reload();
		location.href = "/next?x=1";

		console.warn("w1");
		console.error("e1");
		console.info("i1");
		console.debug("d1");

		var u = new URL("/search?a=1&b=2#top", "https://example.com:8443/base");
		u.searchParams.append("c", "3");
		u.searchParams.set("a", "9");
		console.log("url:" + u.href + "|" + u.searchParams.get("a") + "|" + u.searchParams.get("c"));
		var sp = new URLSearchParams("k=v1&k=v2");
		console.log("sp:" + sp.getAll("k").join(","));

		console.log("b64:" + btoa("Hello, Cobalt!") + "|" + atob(btoa("Hello, Cobalt!")));

		console.log("mm:" + [
			matchMedia("(prefers-color-scheme: dark)").matches,
			matchMedia("(min-width: 1000px)").matches,
			matchMedia("(min-width: 2000px)").matches
		].join("|"));

		localStorage.setItem("k1", "v1");
		sessionStorage.setItem("s1", "sv1");
		console.log("store:" + localStorage.getItem("k1") + "|" + localStorage.length + "|" + sessionStorage.getItem("s1"));

		var mo = new MutationObserver(function(){});
		mo.observe(document.body, { childList: true });
		mo.disconnect();
		var io = new IntersectionObserver(function(){});
		io.observe(document.body);
		io.disconnect();
		var ro = new ResizeObserver(function(){});
		ro.observe(document.body);
		ro.disconnect();
		console.log("obs:ok");

		var t0 = performance.now();
		console.log("perf:" + (typeof t0 === "number" && t0 >= 0));
	</script></body></html>`

	_, res := runPageHTML(t, raw, "https://example.com:8443/path/page?foo=bar#sec", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	if res.RedirectURL != "https://example.com:8443/next?x=1" {
		t.Fatalf("RedirectURL mismatch: got %q", res.RedirectURL)
	}

	joined := strings.Join(res.ConsoleLogs, "\n")
	checks := []string{
		"self:true",
		"ua:" + config.DefaultFirefoxUA,
		"nav:Linux x86_64|en-US|en-US,en|true|Gecko|4|1|false|true",
		"loc:https://example.com:8443/path/page?foo=bar#sec|https://example.com:8443|https:|example.com:8443|example.com|8443|/path/page|?foo=bar|#sec",
		"[warn] w1",
		"[error] e1",
		"[info] i1",
		"[debug] d1",
		"url:https://example.com:8443/search?a=9&b=2&c=3#top|9|3",
		"sp:v1,v2",
		"b64:SGVsbG8sIENvYmFsdCE=|Hello, Cobalt!",
		"mm:true|true|false",
		"store:v1|1|sv1",
		"obs:ok",
		"perf:true",
	}
	for _, want := range checks {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected log %q in:\n%s", want, joined)
		}
	}
}

func TestLocationAssignAndReplace(t *testing.T) {
	t.Run("assign", func(t *testing.T) {
		_, res := runPageHTML(t, `<html><body><script>location.assign("/assigned");</script></body></html>`, "https://example.com/start", nil, nil)
		if res.RedirectURL != "https://example.com/assigned" {
			t.Fatalf("got RedirectURL=%q", res.RedirectURL)
		}
	})
	t.Run("replace", func(t *testing.T) {
		_, res := runPageHTML(t, `<html><body><script>location.replace("https://other.example/dest");</script></body></html>`, "https://example.com/start", nil, nil)
		if res.RedirectURL != "https://other.example/dest" {
			t.Fatalf("got RedirectURL=%q", res.RedirectURL)
		}
	})
}

func TestTimersMicrotasksAndRAF(t *testing.T) {
	raw := `<html><body><script>
		var seq = [];
		queueMicrotask(function() { seq.push("micro-1"); });
		var cancelled = setTimeout(function() { seq.push("cancelled"); }, 0);
		clearTimeout(cancelled);
		setTimeout(function() { seq.push("t20"); }, 20);
		setTimeout(function() { seq.push("t5"); }, 5);
		setTimeout(function() { seq.push("t50"); }, 50);
		setTimeout(function() { seq.push("long-500"); }, 500);
		var ivCount = 0;
		var iv = setInterval(function() { ivCount++; seq.push("iv:" + ivCount); }, 10);
		var ivCancelled = setInterval(function() { seq.push("iv-cancelled"); }, 1);
		clearInterval(ivCancelled);
		requestAnimationFrame(function(ts) { seq.push("raf:" + (typeof ts === "number")); });
		setTimeout(function() {
			console.log(seq.join(","));
		}, 50);
	</script></body></html>`

	start := time.Now()
	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	elapsed := time.Since(start)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("long timer (>50ms) should not block load; elapsed=%v", elapsed)
	}
	if len(res.ConsoleLogs) != 1 {
		t.Fatalf("expected 1 log entry, got %v", res.ConsoleLogs)
	}
	got := res.ConsoleLogs[0]
	if strings.Contains(got, "cancelled") || strings.Contains(got, "long-500") || strings.Contains(got, "iv:2") {
		t.Fatalf("unexpected timer fired: %s", got)
	}
	want := "micro-1,raf:true,t5,iv:1,t20,t50"
	if got != want {
		t.Fatalf("timer order mismatch:\n got: %s\nwant: %s", got, want)
	}
}

func BenchmarkExecuteNoScripts(b *testing.B) {
	doc := html.ParseString(`<!doctype html><html><head><title>Static</title><script type="application/ld+json">{"a":1}</script></head><body><h1>Hello</h1><p>No scripts here.</p></body></html>`)
	cfg := defaultJSConfig()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ExecutePageScripts(ctx, doc, "https://example.com/", cfg, nil, nil)
		if err != nil || res.ScriptsExecuted != 0 {
			b.Fatalf("unexpected result: res=%+v err=%v", res, err)
		}
	}
}

func BenchmarkExecuteSimpleDOMHydration(b *testing.B) {
	raw := `<!doctype html><html><head><title>App</title></head><body>
		<div id="root"></div>
		<script>
			var root = document.getElementById("root");
			var ul = document.createElement("ul");
			for (var i = 0; i < 10; i++) {
				var li = document.createElement("li");
				li.className = "item";
				li.textContent = "Row " + i;
				ul.appendChild(li);
			}
			root.appendChild(ul);
		</script>
	</body></html>`
	cfg := defaultJSConfig()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		doc := html.ParseString(raw)
		res, err := ExecutePageScripts(ctx, doc, "https://example.com/", cfg, nil, nil)
		if err != nil || len(res.ScriptErrors) != 0 || !res.Mutated {
			b.Fatalf("unexpected result: res=%+v err=%v", res, err)
		}
	}
}
