package js

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/html"
	"github.com/cinderflaer/cobalt/internal/types"
)

func TestSecurityHostAndPageIsolation(t *testing.T) {
	raw1 := `<html><body><script>
		var leaked = [];
		["cobalt", "require", "process", "module", "exports", "Buffer", "Deno", "Bun", "os", "fs", "go"].forEach(function(k) {
			if (typeof globalThis[k] !== "undefined") leaked.push(k);
		});
		console.log("leaked:" + leaked.join(","));
		globalThis.__pageSecret = "secret-page-1";
		localStorage.setItem("secret", "page1");
		sessionStorage.setItem("secret", "page1");
		document.cookie = "sid=page1";
	</script></body></html>`

	_, res1 := runPageHTML(t, raw1, "https://example.com/", nil, nil)
	if len(res1.ScriptErrors) != 0 {
		t.Fatalf("unexpected errors on page 1: %v", res1.ScriptErrors)
	}
	if len(res1.ConsoleLogs) != 1 || res1.ConsoleLogs[0] != "leaked:" {
		t.Fatalf("unexpected host globals exposed: %v", res1.ConsoleLogs)
	}

	raw2 := `<html><body><script>
		console.log([
			typeof globalThis.__pageSecret,
			localStorage.getItem("secret") === null,
			sessionStorage.getItem("secret") === null,
			document.cookie === ""
		].join("|"));
	</script></body></html>`

	_, res2 := runPageHTML(t, raw2, "https://example.com/", nil, nil)
	if len(res2.ScriptErrors) != 0 {
		t.Fatalf("unexpected errors on page 2: %v", res2.ScriptErrors)
	}
	if len(res2.ConsoleLogs) != 1 || res2.ConsoleLogs[0] != "undefined|true|true|true" {
		t.Fatalf("state leaked between consecutive ExecutePageScripts calls: %v", res2.ConsoleLogs)
	}
}

func TestSecurityStackOverflowProtection(t *testing.T) {
	raw := `<html><body>
		<script>function f() { return f(); } f();</script>
		<script>console.log("after-overflow");</script>
	</body></html>`
	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) == 0 {
		t.Fatal("expected stack overflow error to be recorded")
	}
	if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0] != "after-overflow" {
		t.Fatalf("expected subsequent script to still run, logs=%v", res.ConsoleLogs)
	}
}

func TestSecurityPerScriptTimeoutAllowsNextScript(t *testing.T) {
	raw := `<html><body>
		<script>while (true) {}</script>
		<script>document.body.setAttribute("data-ok", "1"); console.log("second-ran");</script>
	</body></html>`
	doc := html.ParseString(raw)
	cfg := config.JSConfig{
		Enabled:            true,
		ScriptTimeoutMs:    50,
		PageBudgetMs:       250,
		MaxExternalScripts: 4,
	}
	start := time.Now()
	res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", cfg, nil, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
	if res.ScriptsExecuted != 2 {
		t.Fatalf("expected 2 scripts executed, got %d", res.ScriptsExecuted)
	}
	if len(res.ScriptErrors) == 0 {
		t.Fatal("expected timeout error for script 1")
	}
	if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0] != "second-ran" {
		t.Fatalf("expected script 2 to execute after script 1 timed out, logs=%v errors=%v", res.ConsoleLogs, res.ScriptErrors)
	}
	if !res.Mutated || doc.Attr(doc.Body, "data-ok") != "1" {
		t.Fatal("expected script 2 DOM mutation to persist")
	}
}

func TestSecurityPageBudgetStopsRunawayScripts(t *testing.T) {
	raw := `<html><body>
		<script>while (true) {}</script>
		<script>while (true) {}</script>
		<script>while (true) {}</script>
		<script>while (true) {}</script>
		<script>console.log("should-not-run");</script>
	</body></html>`
	doc := html.ParseString(raw)
	cfg := config.JSConfig{
		Enabled:            true,
		ScriptTimeoutMs:    50,
		PageBudgetMs:       120,
		MaxExternalScripts: 4,
	}
	start := time.Now()
	res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", cfg, nil, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed > 350*time.Millisecond {
		t.Fatalf("page budget did not bound runaway scripts: elapsed=%v", elapsed)
	}
	if len(res.ScriptErrors) == 0 {
		t.Fatal("expected budget/timeout errors")
	}
	if len(res.ConsoleLogs) != 0 {
		t.Fatalf("final script should not have run after budget exhausted: logs=%v", res.ConsoleLogs)
	}
}

func TestSecurityAsyncInfiniteLoopsInterrupted(t *testing.T) {
	cases := []struct {
		name string
		html string
		net  types.NetClient
	}{
		{
			name: "DOMContentLoaded listener",
			html: `<html><body><script>document.addEventListener("DOMContentLoaded", function() { while (true) {} });</script></body></html>`,
		},
		{
			name: "setTimeout callback",
			html: `<html><body><script>setTimeout(function() { while (true) {} }, 0);</script></body></html>`,
		},
		{
			name: "fetch then callback",
			html: `<html><body><script>fetch("/data").then(function() { while (true) {} });</script></body></html>`,
			net: &mockNetClient{
				handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
					return &types.FetchResponse{StatusCode: 200, Body: []byte("ok")}, nil
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := html.ParseString(tc.html)
			cfg := config.JSConfig{
				Enabled:         true,
				ScriptTimeoutMs: 40,
				PageBudgetMs:    100,
			}
			start := time.Now()
			res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", cfg, tc.net, nil)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if elapsed > 300*time.Millisecond {
				t.Fatalf("%s hung for %v", tc.name, elapsed)
			}
			if len(res.ScriptErrors) == 0 && elapsed < 35*time.Millisecond {
				t.Fatalf("%s did not appear to run or hit timeout: errors=%v elapsed=%v", tc.name, res.ScriptErrors, elapsed)
			}
		})
	}
}

func TestSecurityContextCancellationNoGoroutineLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()

	doc := html.ParseString(`<html><body><script>while (true) {}</script></body></html>`)
	cfg := config.JSConfig{
		Enabled:         true,
		ScriptTimeoutMs: 5000,
		PageBudgetMs:    5000,
	}
	start := time.Now()
	res, err := ExecutePageScripts(ctx, doc, "https://example.com/", cfg, nil, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("cancelled ctx did not stop JS promptly: elapsed=%v", elapsed)
	}
	if len(res.ScriptErrors) == 0 {
		t.Fatal("expected cancellation error in ScriptErrors")
	}

	// Give runtime a brief moment to reap the watcher goroutine.
	time.Sleep(20 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+4 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", before, after)
	}
}

func TestSecurityDOMNodeGrowthCap(t *testing.T) {
	doc := html.ParseString(`<!doctype html><html><body>
		<div id="host"><span id="seed"><i>x</i></span></div>
		<script>
			var errors = [];
			try {
				for (var i = 0; i < 30; i++) {
					document.createElement("div");
				}
			} catch (e) {
				errors.push("createElement:" + e.message);
			}
			try {
				document.getElementById("host").innerHTML = "<a>1</a><b>2</b><c>3</c><d>4</d><e>5</e><f>6</f><g>7</g><h>8</h><i>9</i><j>10</j><k>11</k><l>12</l>";
			} catch (e) {
				errors.push("innerHTML:" + e.message);
			}
			try {
				var seed = document.getElementById("seed");
				for (var j = 0; j < 20; j++) {
					seed.cloneNode(true);
				}
			} catch (e) {
				errors.push("cloneNode:" + e.message);
			}
			console.log("caught:" + errors.length);
		</script>
	</body></html>`)

	// Pre-populate document right up near MaxDOMNodes (250,000).
	const target = MaxDOMNodes - 10
	for doc.NodeCount() < target {
		doc.NewText("")
	}

	res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", defaultJSConfig(), nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("errors should have been caught cleanly in JS: %v", res.ScriptErrors)
	}
	if doc.NodeCount() > MaxDOMNodes {
		t.Fatalf("DOM node cap violated: got %d > %d", doc.NodeCount(), MaxDOMNodes)
	}
	if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0] != "caught:3" {
		t.Fatalf("expected all 3 DOM allocation vectors to throw cleanly, logs=%v", res.ConsoleLogs)
	}
}

func TestSecurityBoundedStorageQuotas(t *testing.T) {
	raw := `<html><body><script>
		var keyErr = "";
		try {
			for (var i = 0; i < 300; i++) {
				localStorage.setItem("k" + i, "v");
			}
		} catch (e) {
			keyErr = e.name;
		}
		var byteErr = "";
		try {
			var chunk = "x".repeat(10000);
			for (var j = 0; j < 60; j++) {
				sessionStorage.setItem("b" + j, chunk);
			}
		} catch (e) {
			byteErr = e.name;
		}
		console.log("keyErr:" + keyErr + "|len:" + localStorage.length + "|byteErr:" + byteErr);
	</script></body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := fmt.Sprintf("keyErr:QuotaExceededError|len:%d|byteErr:QuotaExceededError", MaxStorageKeys)
	if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0] != want {
		t.Fatalf("storage quota check failed:\n got: %v\nwant: [%s]", res.ConsoleLogs, want)
	}
}

func TestSecurityStrictHTTPOnlyURLGuard(t *testing.T) {
	badURLs := []string{
		"cobalt://settings",
		"cobalt://home",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"data:text/html,<script>1</script>",
		"ftp://example.com/a",
	}

	net := &mockNetClient{
		handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
			t.Errorf("netClient.Fetch should NEVER be called for disallowed scheme: %s", req.URL)
			return &types.FetchResponse{StatusCode: 200}, nil
		},
	}

	var scriptTags strings.Builder
	for _, u := range badURLs {
		scriptTags.WriteString(`<script src="` + u + `"></script>`)
	}

	raw := `<html><head>` + scriptTags.String() + `</head><body><script>
		var bad = [
			"cobalt://settings",
			"cobalt://home",
			"file:///etc/passwd",
			"javascript:alert(1)",
			"data:text/html,<scr" + "ipt>1</scr" + "ipt>",
			"ftp://example.com/a"
		];
		var navBlocked = 0;
		var fetchBlocked = 0;
		bad.forEach(function(u) {
			try { location.href = u; } catch (e) { navBlocked++; }
			try { location.assign(u); } catch (e) { navBlocked++; }
			try { location.replace(u); } catch (e) { navBlocked++; }
			try { window.location = u; } catch (e) { navBlocked++; }
			try { document.location = u; } catch (e) { navBlocked++; }
			fetch(u).catch(function() { fetchBlocked++; });
		});
		setTimeout(function() {
			console.log("navBlocked:" + navBlocked + "|fetchBlocked:" + fetchBlocked);
		}, 10);
	</script></body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", net, nil)
	if res.RedirectURL != "" {
		t.Fatalf("disallowed scheme set RedirectURL: %q", res.RedirectURL)
	}
	if net.callCount() != 0 {
		t.Fatalf("disallowed scheme reached netClient: %v", net.recordedURLs())
	}
	// Expect all 6*5 = 30 navigation attempts and all 6 fetch attempts blocked.
	want := "navBlocked:30|fetchBlocked:6"
	if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0] != want {
		t.Fatalf("URL guard mismatch:\n got: %v\nwant: [%s]", res.ConsoleLogs, want)
	}
}

func TestSecurityBoundedFetchConsoleAndTimerIterations(t *testing.T) {
	t.Run("fetch limit", func(t *testing.T) {
		net := &mockNetClient{
			handler: func(ctx context.Context, req *types.FetchRequest) (*types.FetchResponse, error) {
				return &types.FetchResponse{StatusCode: 200, Body: []byte("ok")}, nil
			},
		}
		raw := `<html><body><script>
			var okCount = 0;
			var limitErrs = 0;
			for (var i = 0; i < 12; i++) {
				fetch("/item/" + i).then(function() {
					okCount++;
				}).catch(function(e) {
					if (e && e.message && e.message.indexOf("fetch limit") >= 0) limitErrs++;
				});
			}
			setTimeout(function() {
				console.log("ok:" + okCount + "|limitErrs:" + limitErrs);
			}, 20);
		</script></body></html>`
		_, res := runPageHTML(t, raw, "https://example.com/", net, nil)
		if net.callCount() != MaxFetchesPerPage {
			t.Fatalf("expected %d network fetches, got %d", MaxFetchesPerPage, net.callCount())
		}
		want := fmt.Sprintf("ok:%d|limitErrs:%d", MaxFetchesPerPage, 12-MaxFetchesPerPage)
		if len(res.ConsoleLogs) != 1 || res.ConsoleLogs[0] != want {
			t.Fatalf("fetch cap mismatch:\n got: %v\nwant: [%s]", res.ConsoleLogs, want)
		}
	})

	t.Run("console ring buffer cap", func(t *testing.T) {
		raw := `<html><body><script>
			for (var i = 0; i < 400; i++) {
				console.log("m" + i);
			}
		</script></body></html>`
		_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
		if len(res.ConsoleLogs) != MaxConsoleLogs {
			t.Fatalf("expected %d console logs, got %d", MaxConsoleLogs, len(res.ConsoleLogs))
		}
		if res.ConsoleLogs[0] != "m144" || res.ConsoleLogs[MaxConsoleLogs-1] != "m399" {
			t.Fatalf("ring buffer bounds mismatch: first=%q last=%q", res.ConsoleLogs[0], res.ConsoleLogs[MaxConsoleLogs-1])
		}
	})

	t.Run("timer iterations cap", func(t *testing.T) {
		raw := `<html><body><div id="cnt">0</div><script>
			var n = 0;
			function tick() {
				n++;
				document.getElementById("cnt").textContent = String(n);
				setTimeout(tick, 0);
			}
			setTimeout(tick, 0);
		</script></body></html>`
		doc, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
		if len(res.ScriptErrors) != 0 {
			t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
		}
		cntEl := doc.GetElementByID("cnt")
		var got int
		_, _ = fmt.Sscanf(doc.TextContent(cntEl), "%d", &got)
		if got == 0 || got > MaxTimerIterations {
			t.Fatalf("expected 0 < timer iterations <= %d, got %d", MaxTimerIterations, got)
		}
	})
}

// Sanity check that detached nodes created before hitting cap don't panic when
// inspected via Go DOM APIs.
func TestSecurityNoPanicOnEmptyDoc(t *testing.T) {
	doc := dom.NewDocument(16)
	res, err := ExecutePageScripts(context.Background(), doc, "https://example.com/", defaultJSConfig(), nil, nil)
	if err != nil || res.ScriptsExecuted != 0 {
		t.Fatalf("unexpected result on empty doc: res=%+v err=%v", res, err)
	}
}
