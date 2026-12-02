package js

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
)

const (
	maxParallelScriptFetches = 8
	externalScriptTimeout    = 3 * time.Second
)

var classicScriptTypes = map[string]bool{
	"": true, "text/javascript": true, "application/javascript": true,
	"application/ecmascript": true, "text/ecmascript": true, "text/jscript": true,
	"application/x-javascript": true,
	"text/javascript1.0":       true, "text/javascript1.1": true, "text/javascript1.2": true,
	"text/javascript1.3": true, "text/javascript1.4": true, "text/javascript1.5": true,
}

type scriptEntry struct {
	nodeID   dom.NodeID
	name     string
	src      string // raw src attribute (external when hasSrc)
	hasSrc   bool
	deferred bool
	code     string
	fetched  bool // external body available in code
}

func isClassicScriptType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return classicScriptTypes[t]
}

func discoverScripts(doc *dom.Document) []*scriptEntry {
	var out []*scriptEntry
	inline := 0
	for _, id := range doc.QuerySelectorAll(dom.NoNode, "script") {
		if doc.HasAttribute(id, "nomodule") {
			continue
		}
		typ, _ := doc.GetAttribute(id, "type")
		if !isClassicScriptType(typ) {
			continue
		}
		src, hasSrc := doc.GetAttribute(id, "src")
		if hasSrc && strings.TrimSpace(src) != "" {
			out = append(out, &scriptEntry{
				nodeID: id, src: src, hasSrc: true,
				deferred: doc.HasAttribute(id, "defer"),
			})
			continue
		}
		text := doc.TextContent(id)
		if strings.TrimSpace(text) == "" {
			continue
		}
		inline++
		out = append(out, &scriptEntry{
			nodeID: id, name: fmt.Sprintf("inline-script-%d", inline), code: text, fetched: true,
		})
	}
	return out
}

// ExecutePageScripts discovers and runs a document's classic scripts inside a
// fresh sandboxed goja runtime.
func ExecutePageScripts(
	ctx context.Context,
	doc *dom.Document,
	baseURL string,
	cfg config.JSConfig,
	netClient types.NetClient,
	mods types.ModManager,
) (*ExecutionResult, error) {
	start := time.Now()
	if doc == nil || !cfg.Enabled {
		return &ExecutionResult{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	scripts := discoverScripts(doc)
	if len(scripts) == 0 {
		return &ExecutionResult{Duration: time.Since(start)}, nil
	}

	r := newPageRuntime(ctx, doc, baseURL, cfg, netClient, mods)
	prepareExternalScripts(ctx, r, scripts, cfg)
	r.startBudget()

	var ordered []*scriptEntry
	for _, s := range scripts {
		if s.fetched && !s.deferred {
			ordered = append(ordered, s)
		}
	}
	for _, s := range scripts {
		if s.fetched && s.deferred {
			ordered = append(ordered, s)
		}
	}

	for _, s := range ordered {
		if r.budgetExhausted || r.remainingBudget() <= 0 || ctx.Err() != nil {
			r.recordError("script execution stopped: page budget exhausted or cancelled")
			break
		}
		r.currentScript = s.nodeID
		err := execScript(r, s.name, s.code)
		r.currentScript = dom.NoNode
		r.result.ScriptsExecuted++
		if err != nil {
			r.recordError(err.Error())
		}
	}

	r.readyState = "interactive"
	if dispatchDocEventHook != nil {
		dispatchDocEventHook(r, "DOMContentLoaded")
	}
	if flushEventLoopHook != nil {
		flushEventLoopHook(r)
	}
	r.readyState = "complete"
	if dispatchWindowEventHook != nil {
		dispatchWindowEventHook(r, "load")
	}
	if flushEventLoopHook != nil {
		flushEventLoopHook(r)
	} else if drainPendingFetchesHook != nil {
		drainPendingFetchesHook(r)
	}

	r.result.Duration = time.Since(start)
	return r.result, nil
}

// prepareExternalScripts resolves, mod-gates and concurrently downloads all
// external scripts, filling in code/name/fetched on each entry.
func prepareExternalScripts(ctx context.Context, r *pageRuntime, scripts []*scriptEntry, cfg config.JSConfig) {
	maxExt := cfg.MaxExternalScripts
	if maxExt <= 0 {
		maxExt = DefaultMaxExternal
	}
	type job struct {
		s   *scriptEntry
		req *types.FetchRequest
	}
	var jobs []job
	for _, s := range scripts {
		if !s.hasSrc {
			continue
		}
		s.name = s.src
		if len(jobs) >= maxExt {
			r.recordError(fmt.Sprintf("external script limit (%d) exceeded: %s", maxExt, s.src))
			continue
		}
		resolved, err := resolveHTTPURL(r.effectiveBaseURL(), s.src)
		if err != nil {
			r.recordError(fmt.Sprintf("script %s: %v", s.src, err))
			continue
		}
		s.name = resolved
		headers := http.Header{}
		if r.mods != nil {
			hookCtx := &types.ModHookContext{
				URL:      resolved,
				Method:   "GET",
				Headers:  headers,
				Metadata: map[string]string{"resource_type": "script", "page_url": r.baseURL},
			}
			if herr := r.mods.RunRequestHooks(hookCtx); herr != nil {
				r.recordError(fmt.Sprintf("script %s blocked: %v", resolved, herr))
				continue
			}
			if hookCtx.Cancel {
				r.recordError(fmt.Sprintf("script %s blocked by mod", resolved))
				continue
			}
			if hookCtx.URL != resolved {
				u, verr := validateHTTPURL(hookCtx.URL)
				if verr != nil {
					r.recordError(fmt.Sprintf("script %s: %v", resolved, verr))
					continue
				}
				resolved = u.String()
			}
			if hookCtx.Headers != nil {
				headers = hookCtx.Headers
			}
		}
		if r.netClient == nil {
			r.recordError(fmt.Sprintf("script %s: network unavailable", resolved))
			continue
		}
		jobs = append(jobs, job{s: s, req: &types.FetchRequest{
			URL:           resolved,
			Method:        "GET",
			Headers:       headers,
			Referer:       r.baseURL,
			Accept:        "*/*",
			IsSubresource: true,
		}})
	}
	if len(jobs) == 0 {
		return
	}

	errs := make([]string, len(jobs))
	sem := make(chan struct{}, maxParallelScriptFetches)
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if rec := recover(); rec != nil {
					errs[i] = fmt.Sprintf("script %s: fetch panic: %v", jobs[i].req.URL, rec)
				}
			}()
			fctx, cancel := context.WithTimeout(ctx, externalScriptTimeout)
			defer cancel()
			resp, err := r.netClient.Fetch(fctx, jobs[i].req)
			if err != nil {
				errs[i] = fmt.Sprintf("script %s: %v", jobs[i].req.URL, err)
				return
			}
			if resp == nil || resp.StatusCode < 200 || resp.StatusCode > 299 {
				code := 0
				if resp != nil {
					code = resp.StatusCode
				}
				errs[i] = fmt.Sprintf("script %s: HTTP status %d", jobs[i].req.URL, code)
				return
			}
			body := resp.Body
			if len(body) > MaxExternalScriptBytes {
				body = body[:MaxExternalScriptBytes]
			}
			jobs[i].s.code = strings.TrimPrefix(string(body), "\ufeff")
			jobs[i].s.fetched = true
		}(i)
	}
	wg.Wait()
	for _, e := range errs {
		if e != "" {
			r.recordError(e)
		}
	}
}
