package js

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cinderflaer/cobalt/internal/css"
	"github.com/dop251/goja"
)

func init() {
	installGlobalsHook = installGlobals
	dispatchWindowEventHook = dispatchWindowEvent
	flushEventLoopHook = flushEventLoop
}

const (
	maxRandomBytes     = 65536
	maxPerfEntries     = 256
	maxPendingMicro    = 10000
	maxPendingRAF      = 256
	maxMicroPerFlush   = 10000
	maxURLStringLength = 1 << 20
)

// newCtor wraps fn as a JS constructor and returns it with its prototype.
func newCtor(vm *goja.Runtime, name string, fn func(call goja.ConstructorCall) *goja.Object) (*goja.Object, *goja.Object) {
	ctor := vm.ToValue(fn).(*goja.Object)
	var proto *goja.Object
	if pv := ctor.Get("prototype"); pv != nil {
		proto, _ = pv.(*goja.Object)
	}
	if proto == nil {
		proto = vm.NewObject()
		_ = ctor.DefineDataProperty("prototype", proto, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE)
	}
	defValue(proto, "constructor", ctor)
	_ = ctor.DefineDataProperty("name", vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	_ = vm.GlobalObject().DefineDataProperty(name, ctor, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	return ctor, proto
}

func defineNodeConstants(vm *goja.Runtime, o *goja.Object) {
	for k, v := range map[string]int{
		"ELEMENT_NODE": 1, "ATTRIBUTE_NODE": 2, "TEXT_NODE": 3, "CDATA_SECTION_NODE": 4,
		"PROCESSING_INSTRUCTION_NODE": 7, "COMMENT_NODE": 8, "DOCUMENT_NODE": 9,
		"DOCUMENT_TYPE_NODE": 10, "DOCUMENT_FRAGMENT_NODE": 11,
		"DOCUMENT_POSITION_DISCONNECTED": 1, "DOCUMENT_POSITION_PRECEDING": 2,
		"DOCUMENT_POSITION_FOLLOWING": 4, "DOCUMENT_POSITION_CONTAINS": 8,
		"DOCUMENT_POSITION_CONTAINED_BY": 16,
	} {
		_ = o.DefineDataProperty(k, vm.ToValue(v), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
}

func (r *pageRuntime) nowMs() float64 {
	return float64(time.Since(r.startTime).Nanoseconds()) / 1e6
}

func installGlobals(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()
	for _, n := range []string{"window", "self", "globalThis", "top", "parent", "frames"} {
		_ = g.Set(n, g)
	}
	_ = g.Set("opener", goja.Null())
	_ = g.Set("name", "")
	_ = g.Set("closed", false)
	for k, v := range map[string]int{
		"innerWidth": 1280, "innerHeight": 840, "outerWidth": 1280, "outerHeight": 840,
		"scrollX": 0, "scrollY": 0, "pageXOffset": 0, "pageYOffset": 0, "screenX": 0, "screenY": 0,
		"length": 0,
	} {
		_ = g.Set(k, v)
	}
	_ = g.Set("devicePixelRatio", 1)
	_ = g.Set("isSecureContext", r.parsedBase != nil && r.parsedBase.Scheme == "https")

	installWindowEvents(r)
	installEvents(r)
	installNavigator(r)
	installLocation(r)
	installConsole(r)
	installTimers(r)
	installURL(r)
	installBase64(r)
	installMatchMedia(r)
	installStorage(r)
	installPerformanceCrypto(r)
	installStubs(r)
}

// ---------------------------------------------------------------------------
// window events
// ---------------------------------------------------------------------------

func installWindowEvents(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()
	defMethod(vm, g, "addEventListener", func(call goja.FunctionCall) goja.Value {
		addListenerImpl(r, targetWindow, call)
		return goja.Undefined()
	})
	defMethod(vm, g, "removeEventListener", func(call goja.FunctionCall) goja.Value {
		removeListenerImpl(r, targetWindow, call)
		return goja.Undefined()
	})
	defMethod(vm, g, "dispatchEvent", func(call goja.FunctionCall) goja.Value {
		ev, ok := call.Argument(0).(*goja.Object)
		if !ok || ev == nil {
			panic(vm.NewTypeError("Argument 1 is not an Event"))
		}
		return vm.ToValue(dispatchEventCore(r, []pathEntry{{targetWindow, g, -1}}, ev, false))
	})
}

func dispatchWindowEvent(r *pageRuntime, eventType string) {
	if r == nil {
		return
	}
	ev := newGoEvent(r, eventType, false, false)
	dispatchEventCore(r, []pathEntry{{targetWindow, r.vm.GlobalObject(), -1}}, ev, true)
}

// ---------------------------------------------------------------------------
// Event / CustomEvent
// ---------------------------------------------------------------------------

func initEventProps(r *pageRuntime, o *goja.Object, typ string, bubbles, cancelable, composed bool) {
	vm := r.vm
	set := func(k string, v interface{}) {
		_ = o.DefineDataProperty(k, vm.ToValue(v), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	set("type", typ)
	set("bubbles", bubbles)
	set("cancelable", cancelable)
	set("composed", composed)
	set("defaultPrevented", false)
	set("eventPhase", 0)
	set("timeStamp", r.nowMs())
	set("isTrusted", false)
	set("cancelBubble", false)
	set("returnValue", true)
	_ = o.DefineDataProperty("target", goja.Null(), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	_ = o.DefineDataProperty("srcElement", goja.Null(), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	_ = o.DefineDataProperty("currentTarget", goja.Null(), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

func installEvents(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()

	build := func(name string, parentProto *goja.Object, custom bool, copyInit bool) *goja.Object {
		_, proto := newCtor(vm, name, func(call goja.ConstructorCall) *goja.Object {
			if len(call.Arguments) == 0 {
				panic(vm.NewTypeError("Failed to construct '" + name + "': 1 argument required, but only 0 present."))
			}
			this := call.This
			typ := call.Argument(0).String()
			var init *goja.Object
			if iv, ok := call.Argument(1).(*goja.Object); ok {
				init = iv
			}
			flag := func(k string) bool {
				if init == nil {
					return false
				}
				v := init.Get(k)
				return v != nil && !goja.IsUndefined(v) && v.ToBoolean()
			}
			initEventProps(r, this, typ, flag("bubbles"), flag("cancelable"), flag("composed"))
			if init != nil && copyInit {
				for _, k := range init.Keys() {
					switch k {
					case "bubbles", "cancelable", "composed":
						continue
					}
					_ = this.Set(k, init.Get(k))
				}
			}
			if custom {
				d := goja.Value(goja.Null())
				if init != nil {
					if dv := init.Get("detail"); dv != nil && !goja.IsUndefined(dv) {
						d = dv
					}
				}
				_ = this.Set("detail", d)
			}
			return this
		})
		if parentProto != nil {
			_ = proto.SetPrototype(parentProto)
		}
		return proto
	}

	eventProto := build("Event", nil, false, false)
	_ = g.DefineDataPropertySymbol(symEventProto, eventProto, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE)
	for k, v := range map[string]int{"NONE": 0, "CAPTURING_PHASE": 1, "AT_TARGET": 2, "BUBBLING_PHASE": 3} {
		defConst(eventProto, k, vm.ToValue(v))
	}
	thisObj := func(call goja.FunctionCall) *goja.Object {
		o, ok := call.This.(*goja.Object)
		if !ok {
			panic(vm.NewTypeError("Illegal invocation"))
		}
		return o
	}
	defMethod(vm, eventProto, "preventDefault", func(call goja.FunctionCall) goja.Value {
		o := thisObj(call)
		if eventFlag(o, "cancelable") {
			_ = o.Set("defaultPrevented", true)
			_ = o.Set("returnValue", false)
		}
		return goja.Undefined()
	})
	defMethod(vm, eventProto, "stopPropagation", func(call goja.FunctionCall) goja.Value {
		_ = thisObj(call).Set("cancelBubble", true)
		return goja.Undefined()
	})
	defMethod(vm, eventProto, "stopImmediatePropagation", func(call goja.FunctionCall) goja.Value {
		o := thisObj(call)
		_ = o.Set("cancelBubble", true)
		_ = o.DefineDataPropertySymbol(symImmediateStop, vm.ToValue(true), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
		return goja.Undefined()
	})
	defMethod(vm, eventProto, "composedPath", func(call goja.FunctionCall) goja.Value { return vm.NewArray() })
	defMethod(vm, eventProto, "initEvent", func(call goja.FunctionCall) goja.Value {
		o := thisObj(call)
		_ = o.Set("type", call.Argument(0).String())
		_ = o.Set("bubbles", call.Argument(1).ToBoolean())
		_ = o.Set("cancelable", call.Argument(2).ToBoolean())
		return goja.Undefined()
	})
	build("CustomEvent", eventProto, true, false)
	for _, n := range []string{"UIEvent", "MouseEvent", "PointerEvent", "KeyboardEvent", "FocusEvent", "InputEvent",
		"WheelEvent", "TouchEvent", "ErrorEvent", "MessageEvent", "PopStateEvent", "HashChangeEvent",
		"StorageEvent", "ProgressEvent", "TransitionEvent", "AnimationEvent", "ClipboardEvent", "DragEvent"} {
		build(n, eventProto, false, true)
	}
}

// ---------------------------------------------------------------------------
// navigator
// ---------------------------------------------------------------------------

func installNavigator(r *pageRuntime) {
	vm := r.vm
	id := r.firefoxIdentity()
	nav := vm.NewObject()
	ro := func(k string, v interface{}) {
		_ = nav.DefineDataProperty(k, vm.ToValue(v), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	ro("userAgent", id.UserAgent)
	ro("platform", id.Platform)
	ro("appVersion", id.AppVersion)
	ro("appName", "Netscape")
	ro("appCodeName", "Mozilla")
	ro("language", "en-US")
	ro("languages", vm.NewArray("en-US", "en"))
	ro("vendor", "")
	ro("vendorSub", "")
	ro("product", "Gecko")
	ro("productSub", "20100101")
	ro("hardwareConcurrency", 4)
	ro("doNotTrack", id.DoNotTrack)
	ro("webdriver", false)
	ro("cookieEnabled", true)
	ro("onLine", true)
	ro("maxTouchPoints", 0)
	ro("oscpu", "Linux x86_64")
	ro("buildID", "20181001000000")
	ro("pdfViewerEnabled", true)
	ro("plugins", vm.NewArray())
	ro("mimeTypes", vm.NewArray())
	if id.SecGPC == "1" {
		ro("globalPrivacyControl", true)
	}
	defMethod(vm, nav, "sendBeacon", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	defMethod(vm, nav, "javaEnabled", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	_ = vm.GlobalObject().DefineDataProperty("navigator", nav, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

// ---------------------------------------------------------------------------
// location
// ---------------------------------------------------------------------------

func installLocation(r *pageRuntime) {
	vm := r.vm
	var cur *url.URL
	if r.parsedBase != nil {
		c := *r.parsedBase
		cur = &c
	}
	loc := vm.NewObject()
	navigate := func(raw string) {
		if err := r.setRedirect(raw); err != nil {
			panic(vm.NewTypeError(err.Error()))
		}
	}
	derive := func(f func(u *url.URL)) {
		if cur == nil {
			navigate("")
			return
		}
		c := *cur
		f(&c)
		navigate(c.String())
	}
	str := func(f func(u *url.URL) string) func(call goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			if cur == nil {
				return vm.ToValue("")
			}
			return vm.ToValue(f(cur))
		}
	}
	acc := func(name string, get func(u *url.URL) string, set func(u *url.URL, v string)) {
		_ = loc.DefineAccessorProperty(name, vm.ToValue(str(get)), vm.ToValue(func(call goja.FunctionCall) goja.Value {
			v := call.Argument(0).String()
			derive(func(u *url.URL) { set(u, v) })
			return goja.Undefined()
		}), goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	_ = loc.DefineAccessorProperty("href", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if cur == nil {
			return vm.ToValue("about:blank")
		}
		return vm.ToValue(cur.String())
	}), vm.ToValue(func(call goja.FunctionCall) goja.Value {
		raw := call.Argument(0).String()
		if t := strings.TrimSpace(raw); strings.HasPrefix(t, "#") && cur != nil {
			cur.Fragment = strings.TrimPrefix(t, "#")
			return goja.Undefined()
		}
		navigate(raw)
		return goja.Undefined()
	}), goja.FLAG_TRUE, goja.FLAG_TRUE)
	acc("protocol", func(u *url.URL) string { return u.Scheme + ":" }, func(u *url.URL, v string) { u.Scheme = strings.TrimSuffix(v, ":") })
	acc("host", func(u *url.URL) string { return u.Host }, func(u *url.URL, v string) { u.Host = v })
	acc("hostname", func(u *url.URL) string { return u.Hostname() }, func(u *url.URL, v string) {
		if p := u.Port(); p != "" {
			u.Host = v + ":" + p
		} else {
			u.Host = v
		}
	})
	acc("port", func(u *url.URL) string { return u.Port() }, func(u *url.URL, v string) {
		if v == "" {
			u.Host = u.Hostname()
		} else {
			u.Host = u.Hostname() + ":" + v
		}
	})
	acc("pathname", func(u *url.URL) string {
		if p := u.EscapedPath(); p != "" {
			return p
		}
		return "/"
	}, func(u *url.URL, v string) {
		if !strings.HasPrefix(v, "/") {
			v = "/" + v
		}
		u.Path, u.RawPath = v, ""
	})
	acc("search", func(u *url.URL) string {
		if u.RawQuery == "" {
			return ""
		}
		return "?" + u.RawQuery
	}, func(u *url.URL, v string) { u.RawQuery = strings.TrimPrefix(v, "?") })
	// hash changes are local (no navigation)
	_ = loc.DefineAccessorProperty("hash", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if cur == nil || cur.Fragment == "" {
			return vm.ToValue("")
		}
		return vm.ToValue("#" + cur.EscapedFragment())
	}), vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if cur != nil {
			cur.Fragment = strings.TrimPrefix(call.Argument(0).String(), "#")
		}
		return goja.Undefined()
	}), goja.FLAG_TRUE, goja.FLAG_TRUE)
	defAccessor(vm, loc, "origin", str(func(u *url.URL) string { return u.Scheme + "://" + u.Host }), nil)
	toStr := func(call goja.FunctionCall) goja.Value {
		if cur == nil {
			return vm.ToValue("about:blank")
		}
		return vm.ToValue(cur.String())
	}
	defMethod(vm, loc, "toString", toStr)
	defMethod(vm, loc, "valueOf", toStr)
	defMethod(vm, loc, "assign", func(call goja.FunctionCall) goja.Value {
		navigate(call.Argument(0).String())
		return goja.Undefined()
	})
	defMethod(vm, loc, "replace", func(call goja.FunctionCall) goja.Value {
		navigate(call.Argument(0).String())
		return goja.Undefined()
	})
	defMethod(vm, loc, "reload", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	r.locationObj = loc

	g := vm.GlobalObject()
	_ = g.DefineAccessorProperty("location", vm.ToValue(func(call goja.FunctionCall) goja.Value { return loc }),
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			navigate(call.Argument(0).String())
			return goja.Undefined()
		}), goja.FLAG_FALSE, goja.FLAG_TRUE)
}

// ---------------------------------------------------------------------------
// console
// ---------------------------------------------------------------------------

func safeString(vm *goja.Runtime, v goja.Value) (out string) {
	defer func() {
		if rec := recover(); rec != nil {
			out = "[unprintable]"
		}
	}()
	if v == nil {
		return "undefined"
	}
	if o, ok := v.(*goja.Object); ok {
		if _, isFn := goja.AssertFunction(o); isFn {
			return o.String()
		}
		if o.ClassName() == "Error" {
			if st := o.Get("stack"); st != nil && !goja.IsUndefined(st) {
				return st.String()
			}
			return o.String()
		}
		if js, ok := vm.Get("JSON").(*goja.Object); ok {
			if fn, ok := goja.AssertFunction(js.Get("stringify")); ok {
				if res, err := fn(js, o); err == nil && res != nil && !goja.IsUndefined(res) {
					return res.String()
				}
			}
		}
	}
	return v.String()
}

func formatConsoleArgs(vm *goja.Runtime, args []goja.Value) string {
	if len(args) == 0 {
		return ""
	}
	var sb strings.Builder
	rest := args
	if f, ok := args[0].Export().(string); ok && strings.Contains(f, "%") {
		rest = args[1:]
		for i := 0; i < len(f); i++ {
			c := f[i]
			if c != '%' || i+1 >= len(f) {
				sb.WriteByte(c)
				continue
			}
			i++
			switch f[i] {
			case '%':
				sb.WriteByte('%')
			case 's', 'o', 'O', 'j', 'd', 'i', 'f':
				if len(rest) == 0 {
					sb.WriteByte('%')
					sb.WriteByte(f[i])
					continue
				}
				a := rest[0]
				rest = rest[1:]
				switch f[i] {
				case 'd', 'i':
					n := a.ToFloat()
					if math.IsNaN(n) {
						sb.WriteString("NaN")
					} else if f[i] == 'i' {
						sb.WriteString(strconv.FormatInt(int64(n), 10))
					} else {
						sb.WriteString(strconv.FormatFloat(n, 'f', -1, 64))
					}
				case 'f':
					sb.WriteString(strconv.FormatFloat(a.ToFloat(), 'f', -1, 64))
				default:
					sb.WriteString(safeString(vm, a))
				}
			default:
				sb.WriteByte('%')
				sb.WriteByte(f[i])
			}
		}
	} else {
		sb.WriteString(safeString(vm, args[0]))
		rest = args[1:]
	}
	for _, a := range rest {
		sb.WriteByte(' ')
		sb.WriteString(safeString(vm, a))
	}
	return sb.String()
}

func installConsole(r *pageRuntime) {
	vm := r.vm
	c := vm.NewObject()
	for _, lvl := range []string{"log", "warn", "error", "info", "debug", "trace"} {
		lvl := lvl
		defMethod(vm, c, lvl, func(call goja.FunctionCall) goja.Value {
			r.appendConsoleLog(lvl, formatConsoleArgs(vm, call.Arguments))
			return goja.Undefined()
		})
	}
	defMethod(vm, c, "assert", func(call goja.FunctionCall) goja.Value {
		if !call.Argument(0).ToBoolean() {
			msg := "Assertion failed"
			if len(call.Arguments) > 1 {
				msg += ": " + formatConsoleArgs(vm, call.Arguments[1:])
			}
			r.appendConsoleLog("error", msg)
		}
		return goja.Undefined()
	})
	defMethod(vm, c, "dir", func(call goja.FunctionCall) goja.Value {
		r.appendConsoleLog("log", formatConsoleArgs(vm, call.Arguments))
		return goja.Undefined()
	})
	defMethod(vm, c, "table", func(call goja.FunctionCall) goja.Value {
		r.appendConsoleLog("log", formatConsoleArgs(vm, call.Arguments))
		return goja.Undefined()
	})
	for _, n := range []string{"group", "groupCollapsed", "groupEnd", "time", "timeEnd", "timeLog", "count", "countReset", "clear", "profile", "profileEnd"} {
		defMethod(vm, c, n, func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	}
	_ = vm.GlobalObject().DefineDataProperty("console", c, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

// ---------------------------------------------------------------------------
// timers, microtasks, rAF, event loop
// ---------------------------------------------------------------------------

func installTimers(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()

	pending := func() int {
		n := 0
		for _, t := range r.timers {
			if !t.cancelled && !t.ran {
				n++
			}
		}
		return n
	}
	addTimer := func(call goja.FunctionCall, interval bool) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		r.nextTimerID++
		id := r.nextTimerID
		if !ok {
			return vm.ToValue(id) // string handlers are never evaluated (sandbox)
		}
		d := call.Argument(1).ToFloat()
		if math.IsNaN(d) || d < 0 {
			d = 0
		}
		if d > 1<<30 {
			d = 1 << 30
		}
		if pending() >= MaxPendingTimers {
			return vm.ToValue(id)
		}
		var args []goja.Value
		if len(call.Arguments) > 2 {
			args = append(args, call.Arguments[2:]...)
		}
		r.timers = append(r.timers, &timerEntry{id: id, fn: fn, args: args, delayMs: int(d), isInterval: interval})
		return vm.ToValue(id)
	}
	clearTimer := func(call goja.FunctionCall) goja.Value {
		if isNullish(call.Argument(0)) {
			return goja.Undefined()
		}
		id := int(call.Argument(0).ToInteger())
		for _, t := range r.timers {
			if t.id == id {
				t.cancelled = true
			}
		}
		return goja.Undefined()
	}
	defValue(g, "setTimeout", vm.ToValue(func(call goja.FunctionCall) goja.Value { return addTimer(call, false) }))
	defValue(g, "setInterval", vm.ToValue(func(call goja.FunctionCall) goja.Value { return addTimer(call, true) }))
	defValue(g, "clearTimeout", vm.ToValue(clearTimer))
	defValue(g, "clearInterval", vm.ToValue(clearTimer))
	defValue(g, "setImmediate", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		c := goja.FunctionCall{This: call.This, Arguments: append([]goja.Value{call.Argument(0), vm.ToValue(0)}, argsFrom(call, 1)...)}
		return addTimer(c, false)
	}))
	defValue(g, "clearImmediate", vm.ToValue(clearTimer))
	defValue(g, "requestIdleCallback", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		r.nextTimerID++
		id := r.nextTimerID
		if !ok || pending() >= MaxPendingTimers {
			return vm.ToValue(id)
		}
		deadline := vm.NewObject()
		defMethod(vm, deadline, "timeRemaining", func(goja.FunctionCall) goja.Value { return vm.ToValue(10) })
		_ = deadline.Set("didTimeout", false)
		wrapped := func(this goja.Value, a ...goja.Value) (goja.Value, error) { return fn(this, deadline) }
		r.timers = append(r.timers, &timerEntry{id: id, fn: wrapped, delayMs: 1})
		return vm.ToValue(id)
	}))
	defValue(g, "cancelIdleCallback", vm.ToValue(clearTimer))

	defValue(g, "queueMicrotask", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			panic(vm.NewTypeError("queueMicrotask: callback is not a function"))
		}
		if len(r.microtasks) < maxPendingMicro {
			r.microtasks = append(r.microtasks, fn)
		}
		return goja.Undefined()
	}))
	defValue(g, "requestAnimationFrame", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			panic(vm.NewTypeError("requestAnimationFrame: callback is not a function"))
		}
		r.nextRAFID++
		id := r.nextRAFID
		if len(r.rafCallbacks) < maxPendingRAF {
			r.rafCallbacks[id] = fn
			r.rafOrder = append(r.rafOrder, id)
		}
		return vm.ToValue(id)
	}))
	defValue(g, "cancelAnimationFrame", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		delete(r.rafCallbacks, int(call.Argument(0).ToInteger()))
		return goja.Undefined()
	}))
}

func argsFrom(call goja.FunctionCall, i int) []goja.Value {
	if len(call.Arguments) <= i {
		return nil
	}
	return call.Arguments[i:]
}

func loopOK(r *pageRuntime) bool {
	return !r.budgetExhausted && r.remainingBudget() > 0 && r.ctx.Err() == nil
}

func runLoopCallback(r *pageRuntime, label string, fn goja.Callable, args ...goja.Value) {
	_, err := r.execGuarded(label, func() (goja.Value, error) {
		return fn(r.vm.GlobalObject(), args...)
	})
	if err != nil {
		r.recordError(label + ": " + err.Error())
	}
}

func drainMicrotasks(r *pageRuntime) bool {
	ran := false
	for n := 0; len(r.microtasks) > 0 && n < maxMicroPerFlush && loopOK(r); n++ {
		t := r.microtasks[0]
		r.microtasks = r.microtasks[1:]
		runLoopCallback(r, "microtask", t)
		ran = true
	}
	return ran
}

func flushEventLoop(r *pageRuntime) {
	if r == nil {
		return
	}
	for r.timerIterations < MaxTimerIterations && loopOK(r) {
		progress := drainMicrotasks(r)
		if drainPendingFetchesHook != nil {
			if drainPendingFetchesHook(r) {
				progress = true
				drainMicrotasks(r)
			}
		}
		if !loopOK(r) {
			return
		}
		// requestAnimationFrame batch
		if len(r.rafOrder) > 0 {
			order := r.rafOrder
			r.rafOrder = nil
			ts := r.vm.ToValue(r.nowMs())
			for _, id := range order {
				cb, ok := r.rafCallbacks[id]
				if !ok {
					continue
				}
				delete(r.rafCallbacks, id)
				runLoopCallback(r, "requestAnimationFrame", cb, ts)
				if !loopOK(r) {
					return
				}
			}
			progress = true
			drainMicrotasks(r)
		}
		// next short timer: lowest delay, then FIFO (lowest id)
		var best *timerEntry
		for _, t := range r.timers {
			if t.cancelled || t.ran || t.delayMs > ShortTimerThresholdMs {
				continue
			}
			if best == nil || t.delayMs < best.delayMs || (t.delayMs == best.delayMs && t.id < best.id) {
				best = t
			}
		}
		if best != nil && loopOK(r) {
			best.ran = true // intervals fire at most once during initial load
			runLoopCallback(r, "timer", best.fn, best.args...)
			progress = true
			drainMicrotasks(r)
		}
		if progress {
			r.timerIterations++
		} else {
			break
		}
	}
	// compact finished timers
	live := r.timers[:0]
	for _, t := range r.timers {
		if !t.cancelled && !t.ran {
			live = append(live, t)
		}
	}
	r.timers = live
}

// ---------------------------------------------------------------------------
// URL / URLSearchParams
// ---------------------------------------------------------------------------

type paramsState struct {
	pairs    [][2]string
	onChange func()
}

func formEncode(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '*', c == '-', c == '.', c == '_':
			sb.WriteByte(c)
		case c == ' ':
			sb.WriteByte('+')
		default:
			sb.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return sb.String()
}

func formDecode(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b = append(b, byte(v))
				i += 2
				continue
			}
		}
		b = append(b, s[i])
	}
	if !utf8.Valid(b) {
		return strings.ToValidUTF8(string(b), "\uFFFD")
	}
	return string(b)
}

func (ps *paramsState) parse(q string) {
	q = strings.TrimPrefix(q, "?")
	ps.pairs = ps.pairs[:0]
	if q == "" {
		return
	}
	for _, part := range strings.Split(q, "&") {
		if part == "" {
			continue
		}
		k, v := part, ""
		if i := strings.IndexByte(part, '='); i >= 0 {
			k, v = part[:i], part[i+1:]
		}
		ps.pairs = append(ps.pairs, [2]string{formDecode(k), formDecode(v)})
	}
}

func (ps *paramsState) encode() string {
	parts := make([]string, len(ps.pairs))
	for i, p := range ps.pairs {
		parts[i] = formEncode(p[0]) + "=" + formEncode(p[1])
	}
	return strings.Join(parts, "&")
}

func (ps *paramsState) changed() {
	if ps.onChange != nil {
		ps.onChange()
	}
}

func initParamsObject(vm *goja.Runtime, o *goja.Object, ps *paramsState, symIter *goja.Symbol) {
	m := func(name string, fn func(call goja.FunctionCall) goja.Value) { defMethod(vm, o, name, fn) }
	m("append", func(call goja.FunctionCall) goja.Value {
		ps.pairs = append(ps.pairs, [2]string{call.Argument(0).String(), call.Argument(1).String()})
		ps.changed()
		return goja.Undefined()
	})
	m("delete", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		hasVal := len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1))
		val := call.Argument(1).String()
		out := ps.pairs[:0]
		for _, p := range ps.pairs {
			if p[0] == name && (!hasVal || p[1] == val) {
				continue
			}
			out = append(out, p)
		}
		ps.pairs = out
		ps.changed()
		return goja.Undefined()
	})
	m("get", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		for _, p := range ps.pairs {
			if p[0] == name {
				return vm.ToValue(p[1])
			}
		}
		return goja.Null()
	})
	m("getAll", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		var out []interface{}
		for _, p := range ps.pairs {
			if p[0] == name {
				out = append(out, p[1])
			}
		}
		return vm.NewArray(out...)
	})
	m("has", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		hasVal := len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1))
		for _, p := range ps.pairs {
			if p[0] == name && (!hasVal || p[1] == call.Argument(1).String()) {
				return vm.ToValue(true)
			}
		}
		return vm.ToValue(false)
	})
	m("set", func(call goja.FunctionCall) goja.Value {
		name, val := call.Argument(0).String(), call.Argument(1).String()
		found := false
		out := ps.pairs[:0]
		for _, p := range ps.pairs {
			if p[0] == name {
				if found {
					continue
				}
				found = true
				p[1] = val
			}
			out = append(out, p)
		}
		if !found {
			out = append(out, [2]string{name, val})
		}
		ps.pairs = out
		ps.changed()
		return goja.Undefined()
	})
	m("sort", func(call goja.FunctionCall) goja.Value {
		sort.SliceStable(ps.pairs, func(i, j int) bool { return ps.pairs[i][0] < ps.pairs[j][0] })
		ps.changed()
		return goja.Undefined()
	})
	m("toString", func(call goja.FunctionCall) goja.Value { return vm.ToValue(ps.encode()) })
	m("forEach", func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			panic(vm.NewTypeError("callback is not a function"))
		}
		snap := append([][2]string(nil), ps.pairs...)
		for _, p := range snap {
			if _, err := fn(call.Argument(1), vm.ToValue(p[1]), vm.ToValue(p[0]), o); err != nil {
				panic(err)
			}
		}
		return goja.Undefined()
	})
	iter := func(sel func(p [2]string) interface{}) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			items := make([]interface{}, len(ps.pairs))
			for i, p := range ps.pairs {
				items[i] = sel(p)
			}
			arr := vm.NewArray(items...)
			if symIter != nil {
				if fn, ok := goja.AssertFunction(arr.GetSymbol(symIter)); ok {
					if it, err := fn(arr); err == nil {
						return it
					}
				}
			}
			return arr
		}
	}
	m("keys", iter(func(p [2]string) interface{} { return p[0] }))
	m("values", iter(func(p [2]string) interface{} { return p[1] }))
	entries := iter(func(p [2]string) interface{} { return vm.NewArray(p[0], p[1]) })
	m("entries", entries)
	_ = o.DefineDataPropertySymbol(symIter, vm.ToValue(entries), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	defAccessor(vm, o, "size", func(call goja.FunctionCall) goja.Value { return vm.ToValue(len(ps.pairs)) }, nil)
}

func isSpecialScheme(s string) bool {
	switch s {
	case "http", "https", "ws", "wss", "ftp", "file":
		return true
	}
	return false
}

func parseWebURL(raw, base string, hasBase bool) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > maxURLStringLength {
		return nil, fmt.Errorf("URL too long")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" {
		if !hasBase {
			return nil, fmt.Errorf("relative URL without base")
		}
		b, err := url.Parse(strings.TrimSpace(base))
		if err != nil || b.Scheme == "" {
			return nil, fmt.Errorf("invalid base URL")
		}
		u = b.ResolveReference(u)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if isSpecialScheme(u.Scheme) && u.Scheme != "file" && u.Host == "" {
		return nil, fmt.Errorf("missing host")
	}
	normalizeWebURL(u)
	return u, nil
}

func normalizeWebURL(u *url.URL) {
	if u.Host != "" {
		host := strings.ToLower(u.Hostname())
		port := u.Port()
		if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
			port = ""
		}
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		if port != "" {
			host += ":" + port
		}
		u.Host = host
		if u.Path == "" && isSpecialScheme(u.Scheme) {
			u.Path = "/"
		}
	}
}

func installURL(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()
	var symIter *goja.Symbol
	if sv, ok := vm.Get("Symbol").(*goja.Object); ok {
		symIter, _ = sv.Get("iterator").Export().(*goja.Symbol)
	}
	if symIter == nil {
		symIter = goja.NewSymbol("iterator")
	}

	var paramsProto *goja.Object
	_, paramsProto = newCtor(vm, "URLSearchParams", func(call goja.ConstructorCall) *goja.Object {
		ps := &paramsState{}
		init := call.Argument(0)
		switch {
		case isNullish(init):
		default:
			if o, ok := init.(*goja.Object); ok {
				if fn, ok := goja.AssertFunction(o.GetSymbol(symIter)); ok {
					it, err := fn(o)
					if err != nil {
						panic(err)
					}
					itObj := it.(*goja.Object)
					next, _ := goja.AssertFunction(itObj.Get("next"))
					for n := 0; n < 100000 && next != nil; n++ {
						res, err := next(itObj)
						if err != nil {
							panic(err)
						}
						ro := res.(*goja.Object)
						if ro.Get("done").ToBoolean() {
							break
						}
						pair, ok := ro.Get("value").(*goja.Object)
						if !ok || pair.Get("length").ToInteger() != 2 {
							panic(vm.NewTypeError("Each query pair must be an iterable [name, value] tuple"))
						}
						ps.pairs = append(ps.pairs, [2]string{pair.Get("0").String(), pair.Get("1").String()})
					}
				} else {
					for _, k := range o.Keys() {
						ps.pairs = append(ps.pairs, [2]string{k, o.Get(k).String()})
					}
				}
			} else {
				ps.parse(init.String())
			}
		}
		initParamsObject(vm, call.This, ps, symIter)
		return call.This
	})

	_, _ = newCtor(vm, "URL", func(call goja.ConstructorCall) *goja.Object {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("URL constructor: 1 argument required"))
		}
		base, hasBase := "", false
		if bv := call.Argument(1); !isNullish(bv) {
			base, hasBase = bv.String(), true
		}
		u, err := parseWebURL(call.Argument(0).String(), base, hasBase)
		if err != nil {
			panic(vm.NewTypeError(call.Argument(0).String() + " is not a valid URL."))
		}
		o := call.This
		ps := &paramsState{}
		ps.parse(u.RawQuery)
		ps.onChange = func() { u.RawQuery = ps.encode() }
		spObj := vm.CreateObject(paramsProto)
		initParamsObject(vm, spObj, ps, symIter)

		acc := func(name string, get func() string, set func(v string)) {
			var s goja.Value
			if set != nil {
				s = vm.ToValue(func(c goja.FunctionCall) goja.Value {
					set(c.Argument(0).String())
					return goja.Undefined()
				})
			}
			_ = o.DefineAccessorProperty(name, vm.ToValue(func(c goja.FunctionCall) goja.Value { return vm.ToValue(get()) }), s, goja.FLAG_TRUE, goja.FLAG_TRUE)
		}
		acc("href", func() string { return u.String() }, func(v string) {
			nu, err := parseWebURL(v, "", false)
			if err != nil {
				panic(vm.NewTypeError(v + " is not a valid URL."))
			}
			*u = *nu
			ps.parse(u.RawQuery)
		})
		acc("origin", func() string {
			if isSpecialScheme(u.Scheme) && u.Scheme != "file" {
				return u.Scheme + "://" + u.Host
			}
			return "null"
		}, nil)
		acc("protocol", func() string { return u.Scheme + ":" }, func(v string) {
			if v = strings.ToLower(strings.TrimSuffix(v, ":")); v != "" {
				u.Scheme = v
			}
		})
		acc("username", func() string { return u.User.Username() }, func(v string) {
			pw, has := u.User.Password()
			if has {
				u.User = url.UserPassword(v, pw)
			} else {
				u.User = url.User(v)
			}
		})
		acc("password", func() string { p, _ := u.User.Password(); return p }, func(v string) {
			u.User = url.UserPassword(u.User.Username(), v)
		})
		acc("host", func() string { return u.Host }, func(v string) { u.Host = strings.ToLower(v); normalizeWebURL(u) })
		acc("hostname", func() string { return strings.TrimSuffix(strings.TrimPrefix(u.Hostname(), "["), "]") }, func(v string) {
			if p := u.Port(); p != "" {
				u.Host = strings.ToLower(v) + ":" + p
			} else {
				u.Host = strings.ToLower(v)
			}
		})
		acc("port", func() string { return u.Port() }, func(v string) {
			if v == "" {
				u.Host = u.Hostname()
			} else {
				u.Host = u.Hostname() + ":" + v
			}
			normalizeWebURL(u)
		})
		acc("pathname", func() string {
			if u.Opaque != "" {
				return u.Opaque
			}
			return u.EscapedPath()
		}, func(v string) {
			if u.Host != "" && !strings.HasPrefix(v, "/") {
				v = "/" + v
			}
			u.Path, u.RawPath = v, ""
		})
		acc("search", func() string {
			if u.RawQuery == "" {
				return ""
			}
			return "?" + u.RawQuery
		}, func(v string) {
			u.RawQuery = strings.TrimPrefix(v, "?")
			ps.parse(u.RawQuery)
		})
		acc("hash", func() string {
			if u.Fragment == "" {
				return ""
			}
			return "#" + u.EscapedFragment()
		}, func(v string) { u.Fragment = strings.TrimPrefix(v, "#"); u.RawFragment = "" })
		_ = o.DefineDataProperty("searchParams", spObj, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
		str := func(c goja.FunctionCall) goja.Value { return vm.ToValue(u.String()) }
		defMethod(vm, o, "toString", str)
		defMethod(vm, o, "toJSON", str)
		return o
	})
	urlCtor := g.Get("URL").(*goja.Object)
	defMethod(vm, urlCtor, "canParse", func(call goja.FunctionCall) goja.Value {
		base, hasBase := "", false
		if bv := call.Argument(1); !isNullish(bv) {
			base, hasBase = bv.String(), true
		}
		_, err := parseWebURL(call.Argument(0).String(), base, hasBase)
		return vm.ToValue(err == nil)
	})
}

// ---------------------------------------------------------------------------
// atob / btoa
// ---------------------------------------------------------------------------

func installBase64(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()
	defValue(g, "btoa", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("btoa: 1 argument required, but only 0 present."))
		}
		s := call.Argument(0).String()
		b := make([]byte, 0, len(s))
		for _, c := range s {
			if c > 255 {
				throwNamed(vm, "InvalidCharacterError", "The string to be encoded contains characters outside of the Latin1 range.")
			}
			b = append(b, byte(c))
		}
		return vm.ToValue(base64.StdEncoding.EncodeToString(b))
	}))
	defValue(g, "atob", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("atob: 1 argument required, but only 0 present."))
		}
		s := call.Argument(0).String()
		var clean strings.Builder
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case ' ', '\t', '\n', '\f', '\r':
			default:
				clean.WriteByte(s[i])
			}
		}
		c := clean.String()
		if len(c)%4 == 0 {
			c = strings.TrimSuffix(strings.TrimSuffix(c, "=="), "=")
		} else if strings.Contains(c, "=") {
			throwNamed(vm, "InvalidCharacterError", "The string to be decoded is not correctly encoded.")
		}
		if len(c)%4 == 1 {
			throwNamed(vm, "InvalidCharacterError", "The string to be decoded is not correctly encoded.")
		}
		b, err := base64.RawStdEncoding.DecodeString(c)
		if err != nil {
			throwNamed(vm, "InvalidCharacterError", "The string to be decoded is not correctly encoded.")
		}
		rs := make([]rune, len(b))
		for i, x := range b {
			rs[i] = rune(x)
		}
		return vm.ToValue(string(rs))
	}))
}

// ---------------------------------------------------------------------------
// matchMedia
// ---------------------------------------------------------------------------

func installMatchMedia(r *pageRuntime) {
	vm := r.vm
	defValue(vm.GlobalObject(), "matchMedia", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		q := call.Argument(0).String()
		qs := css.ParseMediaQueries(q)
		o := vm.NewObject()
		defAccessor(vm, o, "matches", func(goja.FunctionCall) goja.Value {
			return vm.ToValue(css.EvalMedia(qs, css.MediaEnv{Width: r.viewportWidth, Height: r.viewportHeight, Dark: r.darkMode}))
		}, nil)
		_ = o.DefineDataProperty("media", vm.ToValue(q), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
		_ = o.Set("onchange", goja.Null())
		for _, n := range []string{"addListener", "removeListener", "addEventListener", "removeEventListener"} {
			defMethod(vm, o, n, func(goja.FunctionCall) goja.Value { return goja.Undefined() })
		}
		defMethod(vm, o, "dispatchEvent", func(goja.FunctionCall) goja.Value { return vm.ToValue(false) })
		return o
	}))
}

// ---------------------------------------------------------------------------
// localStorage / sessionStorage
// ---------------------------------------------------------------------------

type storageHandler struct {
	vm    *goja.Runtime
	s     *boundedStorage
	funcs map[string]goja.Value
}

func (h *storageHandler) set(k, v string) {
	if err := h.s.Set(k, v); err != nil {
		throwNamed(h.vm, "QuotaExceededError", err.Error())
	}
}

func (h *storageHandler) Get(key string) goja.Value {
	vm := h.vm
	switch key {
	case "length":
		return vm.ToValue(h.s.Len())
	case "getItem", "setItem", "removeItem", "clear", "key":
		if f, ok := h.funcs[key]; ok {
			return f
		}
		var fn func(call goja.FunctionCall) goja.Value
		switch key {
		case "getItem":
			fn = func(call goja.FunctionCall) goja.Value {
				if v, ok := h.s.Get(call.Argument(0).String()); ok {
					return vm.ToValue(v)
				}
				return goja.Null()
			}
		case "setItem":
			fn = func(call goja.FunctionCall) goja.Value {
				h.set(call.Argument(0).String(), call.Argument(1).String())
				return goja.Undefined()
			}
		case "removeItem":
			fn = func(call goja.FunctionCall) goja.Value {
				h.s.Remove(call.Argument(0).String())
				return goja.Undefined()
			}
		case "clear":
			fn = func(call goja.FunctionCall) goja.Value { h.s.Clear(); return goja.Undefined() }
		case "key":
			fn = func(call goja.FunctionCall) goja.Value {
				if k, ok := h.s.Key(int(call.Argument(0).ToInteger())); ok {
					return vm.ToValue(k)
				}
				return goja.Null()
			}
		}
		v := vm.ToValue(fn)
		h.funcs[key] = v
		return v
	}
	if v, ok := h.s.Get(key); ok {
		return vm.ToValue(v)
	}
	return nil
}
func (h *storageHandler) Set(key string, val goja.Value) bool {
	switch key {
	case "length", "getItem", "setItem", "removeItem", "clear", "key":
		return false
	}
	h.set(key, val.String())
	return true
}
func (h *storageHandler) Has(key string) bool {
	switch key {
	case "length", "getItem", "setItem", "removeItem", "clear", "key":
		return true
	}
	_, ok := h.s.Get(key)
	return ok
}
func (h *storageHandler) Delete(key string) bool { h.s.Remove(key); return true }
func (h *storageHandler) Keys() []string         { return h.s.Keys() }

func installStorage(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()
	_, _ = newCtor(vm, "Storage", func(call goja.ConstructorCall) *goja.Object {
		panic(vm.NewTypeError("Illegal constructor"))
	})
	_ = g.DefineDataProperty("localStorage", vm.NewDynamicObject(&storageHandler{vm: vm, s: r.localStorage, funcs: map[string]goja.Value{}}), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	_ = g.DefineDataProperty("sessionStorage", vm.NewDynamicObject(&storageHandler{vm: vm, s: r.sessionStorage, funcs: map[string]goja.Value{}}), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

// ---------------------------------------------------------------------------
// performance & crypto
// ---------------------------------------------------------------------------

func installPerformanceCrypto(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()

	type perfEntry struct {
		name, typ  string
		start, dur float64
	}
	var entries []perfEntry
	perf := vm.NewObject()
	defMethod(vm, perf, "now", func(goja.FunctionCall) goja.Value { return vm.ToValue(r.nowMs()) })
	_ = perf.DefineDataProperty("timeOrigin", vm.ToValue(float64(r.startTime.UnixNano())/1e6), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	toObj := func(e perfEntry) goja.Value {
		o := vm.NewObject()
		_ = o.Set("name", e.name)
		_ = o.Set("entryType", e.typ)
		_ = o.Set("startTime", e.start)
		_ = o.Set("duration", e.dur)
		return o
	}
	add := func(e perfEntry) goja.Value {
		if len(entries) >= maxPerfEntries {
			entries = entries[1:]
		}
		entries = append(entries, e)
		return toObj(e)
	}
	markTime := func(v goja.Value, def float64) float64 {
		if isNullish(v) {
			return def
		}
		if n := v.ToFloat(); !math.IsNaN(n) && v.ExportType() != nil && v.ExportType().Kind().String() != "string" {
			return n
		}
		name := v.String()
		for i := len(entries) - 1; i >= 0; i-- {
			if entries[i].typ == "mark" && entries[i].name == name {
				return entries[i].start
			}
		}
		return def
	}
	defMethod(vm, perf, "mark", func(call goja.FunctionCall) goja.Value {
		return add(perfEntry{call.Argument(0).String(), "mark", r.nowMs(), 0})
	})
	defMethod(vm, perf, "measure", func(call goja.FunctionCall) goja.Value {
		now := r.nowMs()
		start := markTime(call.Argument(1), 0)
		end := markTime(call.Argument(2), now)
		return add(perfEntry{call.Argument(0).String(), "measure", start, end - start})
	})
	filter := func(pred func(e perfEntry) bool) goja.Value {
		var out []interface{}
		for _, e := range entries {
			if pred(e) {
				out = append(out, toObj(e))
			}
		}
		return vm.NewArray(out...)
	}
	defMethod(vm, perf, "getEntries", func(goja.FunctionCall) goja.Value { return filter(func(perfEntry) bool { return true }) })
	defMethod(vm, perf, "getEntriesByType", func(call goja.FunctionCall) goja.Value {
		t := call.Argument(0).String()
		return filter(func(e perfEntry) bool { return e.typ == t })
	})
	defMethod(vm, perf, "getEntriesByName", func(call goja.FunctionCall) goja.Value {
		n := call.Argument(0).String()
		return filter(func(e perfEntry) bool { return e.name == n })
	})
	clearer := func(typ string) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			out := entries[:0]
			for _, e := range entries {
				if e.typ == typ && (isNullish(call.Argument(0)) || e.name == call.Argument(0).String()) {
					continue
				}
				out = append(out, e)
			}
			entries = out
			return goja.Undefined()
		}
	}
	defMethod(vm, perf, "clearMarks", clearer("mark"))
	defMethod(vm, perf, "clearMeasures", clearer("measure"))
	defMethod(vm, perf, "toJSON", func(goja.FunctionCall) goja.Value { return vm.NewObject() })
	timing := vm.NewObject()
	_ = timing.Set("navigationStart", float64(r.startTime.UnixNano())/1e6)
	_ = perf.Set("timing", timing)
	_ = g.DefineDataProperty("performance", perf, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)

	cr := vm.NewObject()
	defMethod(vm, cr, "randomUUID", func(goja.FunctionCall) goja.Value {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		h := hex.EncodeToString(b)
		return vm.ToValue(h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32])
	})
	defMethod(vm, cr, "getRandomValues", func(call goja.FunctionCall) goja.Value {
		o, ok := call.Argument(0).(*goja.Object)
		if !ok {
			panic(vm.NewTypeError("crypto.getRandomValues: argument is not a typed array"))
		}
		bpe := int(o.Get("BYTES_PER_ELEMENT").ToInteger())
		n := int(o.Get("length").ToInteger())
		cname := ""
		if cv, ok := o.Get("constructor").(*goja.Object); ok {
			cname = cv.Get("name").String()
		}
		if bpe < 1 || bpe > 4 || strings.HasPrefix(cname, "Float") || n < 0 {
			throwNamed(vm, "TypeMismatchError", "The data argument must be an integer-type TypedArray")
		}
		if n*bpe > maxRandomBytes {
			throwNamed(vm, "QuotaExceededError", "The ArrayBufferView's byte length exceeds the number of bytes of entropy available via this API (65536)")
		}
		buf := make([]byte, n*bpe)
		_, _ = rand.Read(buf)
		signed := strings.HasPrefix(cname, "Int")
		for i := 0; i < n; i++ {
			var v uint64
			for j := 0; j < bpe; j++ {
				v |= uint64(buf[i*bpe+j]) << (8 * j)
			}
			var val int64 = int64(v)
			if signed {
				shift := uint(64 - 8*bpe)
				val = int64(v<<shift) >> shift
			}
			_ = o.Set(strconv.Itoa(i), val)
		}
		return o
	})
	_ = g.DefineDataProperty("crypto", cr, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

// ---------------------------------------------------------------------------
// misc stubs: observers, screen, history, dialogs, scrolling
// ---------------------------------------------------------------------------

func installStubs(r *pageRuntime) {
	vm := r.vm
	g := vm.GlobalObject()

	for _, name := range []string{"MutationObserver", "IntersectionObserver", "ResizeObserver", "PerformanceObserver"} {
		_, proto := newCtor(vm, name, func(call goja.ConstructorCall) *goja.Object {
			return call.This
		})
		for _, m := range []string{"observe", "unobserve", "disconnect"} {
			defMethod(vm, proto, m, func(goja.FunctionCall) goja.Value { return goja.Undefined() })
		}
		defMethod(vm, proto, "takeRecords", func(goja.FunctionCall) goja.Value { return vm.NewArray() })
	}
	// Node/Element/HTMLElement constructors are fully (re)defined by the DOM bridge;
	// install minimal guards here so scripts running without a bridge still see them.
	for _, name := range []string{"Node", "Element", "HTMLElement"} {
		if g.Get(name) == nil {
			ctor, _ := newCtor(vm, name, func(call goja.ConstructorCall) *goja.Object {
				panic(vm.NewTypeError("Illegal constructor"))
			})
			if name == "Node" {
				defineNodeConstants(vm, ctor)
			}
		}
	}

	screen := vm.NewObject()
	for k, v := range map[string]int{
		"width": 1280, "height": 840, "availWidth": 1280, "availHeight": 840,
		"availLeft": 0, "availTop": 0, "colorDepth": 24, "pixelDepth": 24,
	} {
		_ = screen.Set(k, v)
	}
	orient := vm.NewObject()
	_ = orient.Set("type", "landscape-primary")
	_ = orient.Set("angle", 0)
	_ = screen.Set("orientation", orient)
	_ = g.DefineDataProperty("screen", screen, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)

	hist := vm.NewObject()
	_ = hist.Set("length", 1)
	_ = hist.Set("state", goja.Null())
	_ = hist.Set("scrollRestoration", "auto")
	for _, n := range []string{"pushState", "replaceState", "back", "forward", "go"} {
		defMethod(vm, hist, n, func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	}
	_ = g.DefineDataProperty("history", hist, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)

	for _, n := range []string{"alert", "focus", "blur", "scrollTo", "scroll", "scrollBy", "stop", "print", "close", "postMessage"} {
		defValue(g, n, vm.ToValue(func(goja.FunctionCall) goja.Value { return goja.Undefined() }))
	}
	defValue(g, "confirm", vm.ToValue(func(goja.FunctionCall) goja.Value { return vm.ToValue(false) }))
	defValue(g, "prompt", vm.ToValue(func(goja.FunctionCall) goja.Value { return goja.Null() }))
	defValue(g, "open", vm.ToValue(func(goja.FunctionCall) goja.Value { return goja.Null() }))
	defValue(g, "getSelection", vm.ToValue(func(goja.FunctionCall) goja.Value { return goja.Null() }))

	ce := vm.NewObject()
	defMethod(vm, ce, "define", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	defMethod(vm, ce, "get", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	defMethod(vm, ce, "whenDefined", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	_ = g.DefineDataProperty("customElements", ce, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)

	cssObj := vm.NewObject()
	defMethod(vm, cssObj, "supports", func(goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	defMethod(vm, cssObj, "escape", func(call goja.FunctionCall) goja.Value {
		var sb strings.Builder
		for _, c := range call.Argument(0).String() {
			if c == '-' || c == '_' || c >= 0x80 || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				sb.WriteRune(c)
			} else {
				sb.WriteByte('\\')
				sb.WriteRune(c)
			}
		}
		return vm.ToValue(sb.String())
	})
	_ = g.DefineDataProperty("CSS", cssObj, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}
