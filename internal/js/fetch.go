package js

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/dop251/goja"
)

func init() {
	installFetchHook = installFetch
	drainPendingFetchesHook = drainPendingFetches
}

const defaultFetchTimeout = 2 * time.Second

var forbiddenFetchHeaders = map[string]bool{
	"host": true, "cookie": true, "content-length": true, "connection": true,
	"transfer-encoding": true, "upgrade": true, "keep-alive": true, "te": true,
	"trailer": true, "proxy-authorization": true,
}

func installFetch(r *pageRuntime) {
	_ = r.vm.Set("fetch", func(call goja.FunctionCall) goja.Value {
		return r.jsFetch(call)
	})
}

func (r *pageRuntime) rejectedPromise(err error) goja.Value {
	p, _, reject := r.vm.NewPromise()
	_ = reject(r.vm.NewTypeError(err.Error()))
	return r.vm.ToValue(p)
}

func isNullish(v goja.Value) bool {
	return v == nil || goja.IsUndefined(v) || goja.IsNull(v)
}

func validHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f || strings.IndexByte("()<>@,;:\\\"/[]?={}", c) >= 0 {
			return false
		}
	}
	return true
}

func addFetchHeader(h http.Header, k, v string) {
	if !validHeaderToken(k) || hasControlChar(v) || forbiddenFetchHeaders[strings.ToLower(k)] {
		return
	}
	h.Add(k, v)
}

func (r *pageRuntime) parseFetchHeaders(v goja.Value) http.Header {
	h := http.Header{}
	if isNullish(v) {
		return h
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		return h
	}
	if fe, ok := goja.AssertFunction(obj.Get("forEach")); ok && obj.ClassName() != "Array" {
		cb := r.vm.ToValue(func(c goja.FunctionCall) goja.Value {
			addFetchHeader(h, c.Argument(1).String(), c.Argument(0).String())
			return goja.Undefined()
		})
		_, _ = fe(obj, cb)
		return h
	}
	if obj.ClassName() == "Array" {
		n := int(obj.Get("length").ToInteger())
		if n > 256 {
			n = 256
		}
		for i := 0; i < n; i++ {
			pair, ok := obj.Get(fmt.Sprint(i)).(*goja.Object)
			if !ok {
				continue
			}
			addFetchHeader(h, pair.Get("0").String(), pair.Get("1").String())
		}
		return h
	}
	for _, k := range obj.Keys() {
		addFetchHeader(h, k, obj.Get(k).String())
	}
	return h
}

func (r *pageRuntime) jsFetch(call goja.FunctionCall) goja.Value {
	if r.fetchCount >= MaxFetchesPerPage {
		return r.rejectedPromise(ErrFetchLimit)
	}
	input := call.Argument(0)
	var rawURL string
	if obj, ok := input.(*goja.Object); ok && !isNullish(obj.Get("url")) {
		rawURL = obj.Get("url").String()
	} else if isNullish(input) {
		return r.rejectedPromise(errors.New("fetch: missing URL"))
	} else {
		rawURL = input.String()
	}
	resolved, err := resolveHTTPURL(r.effectiveBaseURL(), rawURL)
	if err != nil {
		return r.rejectedPromise(err)
	}

	method := "GET"
	headers := http.Header{}
	var body []byte
	if obj, ok := input.(*goja.Object); ok {
		if m := obj.Get("method"); !isNullish(m) {
			method = strings.ToUpper(strings.TrimSpace(m.String()))
		}
		headers = r.parseFetchHeaders(obj.Get("headers"))
	}
	if initObj, ok := call.Argument(1).(*goja.Object); ok {
		if m := initObj.Get("method"); !isNullish(m) {
			method = strings.ToUpper(strings.TrimSpace(m.String()))
		}
		if hv := initObj.Get("headers"); !isNullish(hv) {
			headers = r.parseFetchHeaders(hv)
		}
		if b := initObj.Get("body"); !isNullish(b) {
			s := b.String()
			if len(s) > MaxFetchReqBodyBytes {
				return r.rejectedPromise(errors.New("fetch: request body too large"))
			}
			body = []byte(s)
		}
	}
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		return r.rejectedPromise(fmt.Errorf("fetch: method %q not permitted", method))
	}
	if len(body) > 0 && (method == "GET" || method == "HEAD") {
		return r.rejectedPromise(errors.New("fetch: body not allowed for " + method))
	}

	if r.mods != nil {
		hookCtx := &types.ModHookContext{
			URL:      resolved,
			Method:   method,
			Headers:  headers,
			Metadata: map[string]string{"resource_type": "fetch", "page_url": r.baseURL},
		}
		if herr := r.mods.RunRequestHooks(hookCtx); herr != nil {
			return r.rejectedPromise(fmt.Errorf("fetch blocked: %w", herr))
		}
		if hookCtx.Cancel {
			return r.rejectedPromise(errors.New("fetch blocked by mod"))
		}
		if hookCtx.URL != resolved {
			u, verr := validateHTTPURL(hookCtx.URL)
			if verr != nil {
				return r.rejectedPromise(verr)
			}
			resolved = u.String()
		}
		if hookCtx.Headers != nil {
			headers = hookCtx.Headers
		}
	}
	if r.netClient == nil {
		return r.rejectedPromise(errors.New("fetch: network unavailable"))
	}

	req := &types.FetchRequest{
		URL:           resolved,
		Method:        method,
		Headers:       headers,
		Body:          body,
		ContentType:   headers.Get("Content-Type"),
		Accept:        headers.Get("Accept"),
		Referer:       r.baseURL,
		IsSubresource: true,
	}

	promise, resolve, reject := r.vm.NewPromise()
	r.fetchCount++

	var fetchCtx context.Context
	var cancel context.CancelFunc
	if !r.deadline.IsZero() {
		fetchCtx, cancel = context.WithDeadline(r.ctx, r.deadline)
	} else {
		fetchCtx, cancel = context.WithTimeout(r.ctx, defaultFetchTimeout)
	}
	done := make(chan fetchCompletion, 1)
	client := r.netClient
	go func() {
		defer cancel()
		var resp *types.FetchResponse
		var ferr error
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					ferr = fmt.Errorf("fetch panic: %v", rec)
				}
			}()
			resp, ferr = client.Fetch(fetchCtx, req)
		}()
		done <- fetchCompletion{resp: resp, reqURL: resolved, err: ferr, resolve: resolve, reject: reject}
	}()
	r.pendingFetches = append(r.pendingFetches, &pendingFetch{done: done})
	return r.vm.ToValue(promise)
}

// drainPendingFetches waits (bounded by the remaining budget and ctx) for
// in-flight fetches and settles them on the VM goroutine.
func drainPendingFetches(r *pageRuntime) bool {
	if len(r.pendingFetches) == 0 {
		return false
	}
	pending := r.pendingFetches
	r.pendingFetches = nil

	wait := r.remainingBudget()
	timer := time.NewTimer(wait)
	defer timer.Stop()

	settled := false
	for i, pf := range pending {
		var c fetchCompletion
		select {
		case c = <-pf.done:
		case <-timer.C:
			_ = i
			return settled
		case <-r.ctx.Done():
			return settled
		}
		settled = true
		comp := c
		_, _ = r.execGuarded("fetch.settle", func() (goja.Value, error) {
			if comp.err != nil || comp.resp == nil {
				msg := "fetch failed"
				if comp.err != nil {
					msg = "fetch failed: " + comp.err.Error()
				}
				_ = comp.reject(r.vm.NewTypeError(msg))
			} else {
				_ = comp.resolve(r.buildFetchResponseObj(comp.resp, comp.reqURL))
			}
			// Running a trivial program flushes the promise job queue.
			return r.vm.RunString("undefined")
		})
	}
	return settled
}

func statusText(resp *types.FetchResponse) string {
	s := strings.TrimSpace(resp.Status)
	if s == "" {
		return http.StatusText(resp.StatusCode)
	}
	if i := strings.IndexByte(s, ' '); i >= 0 && strings.HasPrefix(s, fmt.Sprint(resp.StatusCode)) {
		return strings.TrimSpace(s[i+1:])
	}
	if s == fmt.Sprint(resp.StatusCode) {
		return http.StatusText(resp.StatusCode)
	}
	return s
}

func (r *pageRuntime) buildFetchResponseObj(resp *types.FetchResponse, reqURL string) *goja.Object {
	vm := r.vm
	body := resp.Body
	if len(body) > MaxFetchBodyBytes {
		body = body[:MaxFetchBodyBytes]
	}
	bodyStr := string(body)
	finalURL := resp.URL
	if finalURL == "" {
		finalURL = reqURL
	}
	hdr := resp.Headers
	if hdr == nil {
		hdr = http.Header{}
	}

	obj := vm.NewObject()
	_ = obj.Set("ok", resp.StatusCode >= 200 && resp.StatusCode < 300)
	_ = obj.Set("status", resp.StatusCode)
	_ = obj.Set("statusText", statusText(resp))
	_ = obj.Set("url", finalURL)

	lowerHdr := make(map[string][]string, len(hdr))
	keys := make([]string, 0, len(hdr))
	for k, vals := range hdr {
		lk := strings.ToLower(k)
		if _, exists := lowerHdr[lk]; !exists {
			keys = append(keys, lk)
		}
		lowerHdr[lk] = append(lowerHdr[lk], vals...)
	}
	sortStrings(keys)
	joined := func(k string) (string, bool) {
		vals := lowerHdr[strings.ToLower(k)]
		if len(vals) == 0 {
			return "", false
		}
		return strings.Join(vals, ", "), true
	}

	h := vm.NewObject()
	_ = h.Set("get", func(c goja.FunctionCall) goja.Value {
		if s, ok := joined(c.Argument(0).String()); ok {
			return vm.ToValue(s)
		}
		return goja.Null()
	})
	_ = h.Set("has", func(c goja.FunctionCall) goja.Value {
		_, ok := joined(c.Argument(0).String())
		return vm.ToValue(ok)
	})
	_ = h.Set("forEach", func(c goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(c.Argument(0))
		if !ok {
			panic(vm.NewTypeError("Headers.forEach: callback is not a function"))
		}
		for _, k := range dedupe(keys) {
			s, _ := joined(k)
			if _, err := fn(goja.Undefined(), vm.ToValue(s), vm.ToValue(k), h); err != nil {
				panic(err)
			}
		}
		return goja.Undefined()
	})
	_ = h.Set("entries", func(c goja.FunctionCall) goja.Value {
		out := make([]interface{}, 0, len(keys))
		for _, k := range dedupe(keys) {
			s, _ := joined(k)
			out = append(out, []interface{}{k, s})
		}
		return vm.ToValue(out)
	})
	_ = obj.Set("headers", h)

	_ = obj.Set("text", func(c goja.FunctionCall) goja.Value {
		p, res, _ := vm.NewPromise()
		_ = res(bodyStr)
		return vm.ToValue(p)
	})
	_ = obj.Set("json", func(c goja.FunctionCall) goja.Value {
		p, res, rej := vm.NewPromise()
		if !json.Valid(body) {
			_ = rej(vm.NewTypeError("fetch: invalid JSON in response body"))
			return vm.ToValue(p)
		}
		jsonObj, ok := vm.Get("JSON").(*goja.Object)
		if ok {
			if parse, ok := goja.AssertFunction(jsonObj.Get("parse")); ok {
				v, err := parse(jsonObj, vm.ToValue(bodyStr))
				if err != nil {
					_ = rej(vm.NewTypeError("fetch: invalid JSON in response body"))
				} else {
					_ = res(v)
				}
				return vm.ToValue(p)
			}
		}
		_ = rej(vm.NewTypeError("fetch: JSON unavailable"))
		return vm.ToValue(p)
	})
	_ = obj.Set("clone", func(c goja.FunctionCall) goja.Value {
		return r.buildFetchResponseObj(resp, reqURL)
	})
	return obj
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func dedupe(sorted []string) []string {
	out := sorted[:0:0]
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}
	return out
}
