package mod

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/dop251/goja"
)

// DefaultScriptTimeout bounds a single JS execution.
const DefaultScriptTimeout = 50 * time.Millisecond

const (
	hookRequest  = "onRequest"
	hookResponse = "onResponse"
	hookDOM      = "onDOM"
)

// Resource limits for a single mod sandbox.
const (
	maxCallStack     = 512
	maxStorageKeys   = 1024
	maxStorageKeyLen = 256
	maxStorageValLen = 64 << 10
	maxStorageBytes  = 1 << 20
	maxDynamicCSS    = 256
	maxCSSBytes      = 1 << 20
	maxHookTextBytes = 64 << 20 // cap on html/css/body a hook may hand back
)

var titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// sandbox is one mod's isolated goja runtime.
type sandbox struct {
	modID   string
	perms   []string
	timeout time.Duration
	logger  func(modID, msg string)

	mu     sync.Mutex // guards vm
	vm     *goja.Runtime
	hooks  map[string]goja.Callable
	sealed bool

	storeMu    sync.Mutex
	storage    map[string]string
	storeBytes int
	cssBytes   int

	cssMu sync.Mutex
	css   []string
}

func newSandbox(modID, src string, perms []string, timeout time.Duration, logger func(string, string)) (*sandbox, error) {
	if timeout <= 0 {
		timeout = DefaultScriptTimeout
	}
	prog, err := goja.Compile(modID+"/mod.js", src, false)
	if err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}
	sb := &sandbox{
		modID: modID, perms: perms, timeout: timeout, logger: logger,
		vm: goja.New(), hooks: map[string]goja.Callable{}, storage: map[string]string{},
	}
	sb.vm.SetMaxCallStackSize(maxCallStack)
	sb.installAPI()
	if _, err := sb.exec(func() (goja.Value, error) { return sb.vm.RunProgram(prog) }); err != nil {
		return nil, fmt.Errorf("run: %w", err)
	}
	// Fallback: top-level functions.
	for _, name := range []string{hookRequest, hookResponse, hookDOM} {
		if _, ok := sb.hooks[name]; ok {
			continue
		}
		if fn, ok := goja.AssertFunction(sb.vm.Get(name)); ok {
			sb.hooks[name] = fn
		}
	}
	// Permission filtering.
	for name := range sb.hooks {
		if !sb.hookAllowed(name) {
			delete(sb.hooks, name)
		}
	}
	sb.sealed = true
	return sb, nil
}

func (sb *sandbox) hookAllowed(name string) bool {
	switch name {
	case hookRequest, hookResponse:
		return hasPerm(sb.perms, permsNet...)
	case hookDOM:
		return hasPerm(sb.perms, permsDOM...)
	}
	return false
}

func (sb *sandbox) canCSS() bool { return hasPerm(sb.perms, permsCSS...) }

// hookNames lists registered hooks in a stable order.
func (sb *sandbox) hookNames() []string {
	var out []string
	for _, n := range []string{hookRequest, hookResponse, hookDOM} {
		if _, ok := sb.hooks[n]; ok {
			out = append(out, n)
		}
	}
	return out
}

// exec runs fn with the timeout guard. Caller must hold sb.mu (or be single-threaded at init).
func (sb *sandbox) exec(fn func() (goja.Value, error)) (v goja.Value, err error) {
	sb.vm.ClearInterrupt()
	timer := time.AfterFunc(sb.timeout, func() { sb.vm.Interrupt("mod execution timeout") })
	defer timer.Stop()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	v, err = fn()
	var ie *goja.InterruptedError
	if errors.As(err, &ie) {
		err = fmt.Errorf("timeout after %s: %v", sb.timeout, ie.Value())
	}
	return v, err
}

func (sb *sandbox) log(args ...any) {
	if sb.logger == nil {
		return
	}
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = fmt.Sprint(a)
	}
	sb.logger(sb.modID, strings.Join(parts, " "))
}

func (sb *sandbox) addCSS(css string) {
	if css == "" || len(css) > maxCSSBytes {
		return
	}
	sb.cssMu.Lock()
	defer sb.cssMu.Unlock()
	if len(sb.css) >= maxDynamicCSS || sb.cssBytes+len(css) > maxCSSBytes {
		return
	}
	for _, c := range sb.css {
		if c == css {
			return
		}
	}
	sb.css = append(sb.css, css)
	sb.cssBytes += len(css)
}

func (sb *sandbox) dynamicCSS() []string {
	sb.cssMu.Lock()
	defer sb.cssMu.Unlock()
	return append([]string(nil), sb.css...)
}

func (sb *sandbox) installAPI() {
	vm := sb.vm
	c := vm.NewObject()
	_ = c.Set("log", func(call goja.FunctionCall) goja.Value {
		args := make([]any, len(call.Arguments))
		for i, a := range call.Arguments {
			args[i] = a.String()
		}
		sb.log(args...)
		return goja.Undefined()
	})
	_ = c.Set("urlMatch", func(pattern, url string) bool { return MatchGlob(pattern, url) })
	st := vm.NewObject()
	_ = st.Set("get", func(key string) goja.Value {
		sb.storeMu.Lock()
		defer sb.storeMu.Unlock()
		if v, ok := sb.storage[key]; ok {
			return vm.ToValue(v)
		}
		return goja.Null()
	})
	_ = st.Set("set", func(key string, val goja.Value) {
		v := val.String()
		if len(key) > maxStorageKeyLen || len(v) > maxStorageValLen {
			panic(vm.NewTypeError("cobalt.storage: key or value too large"))
		}
		sb.storeMu.Lock()
		defer sb.storeMu.Unlock()
		old, exists := sb.storage[key]
		delta := len(v) - len(old)
		if !exists {
			delta += len(key)
			if len(sb.storage) >= maxStorageKeys {
				panic(vm.NewTypeError("cobalt.storage: too many keys"))
			}
		}
		if sb.storeBytes+delta > maxStorageBytes {
			panic(vm.NewTypeError("cobalt.storage: quota exceeded"))
		}
		sb.storage[key] = v
		sb.storeBytes += delta
	})
	_ = st.Set("delete", func(key string) {
		sb.storeMu.Lock()
		if old, ok := sb.storage[key]; ok {
			sb.storeBytes -= len(old) + len(key)
			delete(sb.storage, key)
		}
		sb.storeMu.Unlock()
	})
	_ = c.Set("storage", st)
	_ = c.Set("registerHook", func(name string, fn goja.Value) {
		if sb.sealed {
			panic(vm.NewTypeError("registerHook: hooks may only be registered during initialization"))
		}
		f, ok := goja.AssertFunction(fn)
		if !ok {
			panic(vm.NewTypeError("registerHook: second argument must be a function"))
		}
		switch name {
		case hookRequest, hookResponse, hookDOM:
			if sb.hookAllowed(name) {
				sb.hooks[name] = f
			}
		default:
			panic(vm.NewTypeError("registerHook: unknown hook " + name))
		}
	})
	_ = c.Set("injectCSS", func(css string) {
		if sb.canCSS() {
			sb.addCSS(css)
		}
	})
	_ = vm.Set("cobalt", c)
}

// ---- hook invocation ----

func (sb *sandbox) hasHook(name string) bool {
	_, ok := sb.hooks[name] // hooks is immutable after construction
	return ok
}

func (sb *sandbox) run(name string, ctx *types.ModHookContext) error {
	fn, ok := sb.hooks[name]
	if !ok {
		return nil
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	vm := sb.vm

	obj := vm.NewObject()
	var injected []string
	cssAllowed := sb.canCSS()
	injectedBytes := 0
	inject := func(css string) {
		if cssAllowed && css != "" && len(injected) < maxDynamicCSS && injectedBytes+len(css) <= maxCSSBytes {
			injectedBytes += len(css)
			injected = append(injected, css)
		}
	}
	_ = obj.Set("url", ctx.URL)
	_ = obj.Set("cancel", ctx.Cancel)
	_ = obj.Set("metadata", mapToObj(vm, ctx.Metadata))
	_ = obj.Set("headers", headersToObj(vm, ctx.Headers))
	hdrs := func() *goja.Object { return obj.Get("headers").ToObject(vm) }
	_ = obj.Set("getHeader", func(k string) goja.Value {
		if key, ok := findKey(hdrs(), k); ok {
			return hdrs().Get(key)
		}
		return goja.Null()
	})
	_ = obj.Set("setHeader", func(k string, v goja.Value) {
		h := hdrs()
		if key, ok := findKey(h, k); ok {
			k = key
		}
		_ = h.Set(k, v.String())
	})
	_ = obj.Set("deleteHeader", func(k string) {
		h := hdrs()
		if key, ok := findKey(h, k); ok {
			_ = h.Delete(key)
		}
	})
	var synth *SyntheticResponse
	switch name {
	case hookRequest:
		_ = obj.Set("method", ctx.Method)
		_ = obj.Set("respond", func(status int, contentType, body string) {
			synth = &SyntheticResponse{StatusCode: status, ContentType: contentType, Body: body}
			_ = obj.Set("statusCode", status)
			_ = obj.Set("contentType", contentType)
			_ = obj.Set("body", body)
			_ = obj.Set("cancel", true)
		})
		_ = obj.Set("block", func() { _ = obj.Set("cancel", true) })
		_ = obj.Set("redirect", func(u string) { _ = obj.Set("url", u) })
		_ = obj.Set("addPoisonAction", func(detail string) {
			md := obj.Get("metadata").ToObject(vm)
			if cur := md.Get("poison_actions"); cur != nil && !goja.IsUndefined(cur) && !goja.IsNull(cur) && cur.String() != "" {
				detail = cur.String() + "; " + detail
			}
			_ = md.Set("poison_actions", detail)
			n := 0
			if cur := md.Get("poison_count"); cur != nil && !goja.IsUndefined(cur) {
				fmt.Sscanf(cur.String(), "%d", &n)
			}
			_ = md.Set("poison_count", fmt.Sprint(n+1))
		})
	case hookResponse:
		_ = obj.Set("statusCode", ctx.StatusCode)
		_ = obj.Set("html", ctx.HTML)
		_ = obj.Set("css", ctx.CSS)
		_ = obj.Set("injectCSS", inject)
	case hookDOM:
		_ = obj.Set("html", ctx.HTML)
		_ = obj.Set("css", ctx.CSS)
		_ = obj.Set("injectCSS", inject)
		_ = obj.DefineAccessorProperty("title",
			vm.ToValue(func() string {
				if m := titleRe.FindStringSubmatch(obj.Get("html").String()); m != nil {
					return strings.TrimSpace(m[1])
				}
				return ""
			}),
			vm.ToValue(func(t string) {
				html := obj.Get("html").String()
				if titleRe.MatchString(html) {
					loc := titleRe.FindStringSubmatchIndex(html)
					html = html[:loc[2]] + t + html[loc[3]:]
				} else if i := strings.Index(strings.ToLower(html), "</head>"); i >= 0 {
					html = html[:i] + "<title>" + t + "</title>" + html[i:]
				} else {
					html = "<title>" + t + "</title>" + html
				}
				_ = obj.Set("html", html)
			}), goja.FLAG_FALSE, goja.FLAG_TRUE)
		_ = obj.Set("replaceHTML", func(oldS, newS string) {
			if oldS == "" {
				return
			}
			cur := obj.Get("html").String()
			if len(newS) > len(oldS) {
				cnt := strings.Count(cur, oldS)
				if int64(len(cur))+int64(cnt)*int64(len(newS)-len(oldS)) > maxHookTextBytes {
					panic(vm.NewTypeError("replaceHTML: result exceeds size limit"))
				}
			}
			_ = obj.Set("html", strings.ReplaceAll(cur, oldS, newS))
		})
	}

	_, err := sb.exec(func() (goja.Value, error) { return fn(goja.Undefined(), obj) })
	if err != nil {
		return err
	}

	// Sync back (bounded: a hook must not hand the engine unbounded text).
	for _, k := range []string{"html", "css", "body"} {
		if v := obj.Get(k); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
			if len(v.String()) > maxHookTextBytes {
				return fmt.Errorf("hook result %q exceeds %d bytes", k, maxHookTextBytes)
			}
		}
	}
	ctx.URL = obj.Get("url").String()
	ctx.Cancel = obj.Get("cancel").ToBoolean()
	ctx.Metadata = objToMap(vm, obj.Get("metadata"), ctx.Metadata)
	ctx.Headers = objToHeaders(vm, obj.Get("headers"), ctx.Headers)
	switch name {
	case hookRequest:
		ctx.Method = obj.Get("method").String()
		if synth != nil {
			SetSyntheticResponse(ctx, synth.StatusCode, synth.ContentType, synth.Body)
		}
	case hookResponse:
		ctx.StatusCode = int(obj.Get("statusCode").ToInteger())
		ctx.HTML = obj.Get("html").String()
		ctx.CSS = obj.Get("css").String()
	case hookDOM:
		ctx.HTML = obj.Get("html").String()
		ctx.CSS = obj.Get("css").String()
	}
	ctx.InjectedCSS = append(ctx.InjectedCSS, injected...)
	return nil
}

func findKey(o *goja.Object, k string) (string, bool) {
	for _, key := range o.Keys() {
		if strings.EqualFold(key, k) {
			return key, true
		}
	}
	return "", false
}

func mapToObj(vm *goja.Runtime, m map[string]string) *goja.Object {
	o := vm.NewObject()
	for k, v := range m {
		_ = o.Set(k, v)
	}
	return o
}

func objToMap(vm *goja.Runtime, v goja.Value, prev map[string]string) map[string]string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return prev
	}
	o := v.ToObject(vm)
	out := make(map[string]string, len(o.Keys()))
	for _, k := range o.Keys() {
		out[k] = o.Get(k).String()
	}
	return out
}

func headersToObj(vm *goja.Runtime, h http.Header) *goja.Object {
	o := vm.NewObject()
	for k, vs := range h {
		_ = o.Set(k, strings.Join(vs, ", "))
	}
	return o
}

func objToHeaders(vm *goja.Runtime, v goja.Value, prev http.Header) http.Header {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return prev
	}
	o := v.ToObject(vm)
	out := make(http.Header, len(o.Keys()))
	for _, k := range o.Keys() {
		val := o.Get(k).String()
		ck := http.CanonicalHeaderKey(k)
		if old, ok := prev[ck]; ok && strings.Join(old, ", ") == val {
			out[ck] = append([]string(nil), old...)
			continue
		}
		out.Set(k, val)
	}
	return out
}
