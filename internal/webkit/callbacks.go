package webkit

/*
#cgo pkg-config: gtk4 webkitgtk-6.0
#include "bridge.h"
*/
import "C"

import (
	"sync"
	"sync/atomic"
)

var (
	nextAppID   atomic.Int64
	appRegistry sync.Map // int64 -> *App
)

func registerApp(a *App) int64 {
	id := nextAppID.Add(1)
	appRegistry.Store(id, a)
	return id
}

func unregisterApp(id int64) {
	appRegistry.Delete(id)
}

func lookupApp(id int64) *App {
	v, ok := appRegistry.Load(id)
	if !ok {
		return nil
	}
	return v.(*App)
}

//export cobaltOnActivate
func cobaltOnActivate(appID C.int64_t) {
	if a := lookupApp(int64(appID)); a != nil {
		a.onActivate()
	}
}

//export cobaltOnAction
func cobaltOnAction(appID C.int64_t, action C.int, arg1 C.int64_t, arg2 *C.char) {
	if a := lookupApp(int64(appID)); a != nil {
		var s string
		if arg2 != nil {
			s = C.GoString(arg2)
		}
		a.onAction(int(action), int64(arg1), s)
	}
}

//export cobaltOnKeyPressed
func cobaltOnKeyPressed(appID C.int64_t, keyval C.uint, state C.uint) C.int {
	if a := lookupApp(int64(appID)); a != nil {
		if a.onKeyPressed(uint(keyval), uint(state)) {
			return 1
		}
	}
	return 0
}

//export cobaltOnURISchemeRequest
func cobaltOnURISchemeRequest(appID C.int64_t, uri *C.char) *C.char {
	var rawURI string
	if uri != nil {
		rawURI = C.GoString(uri)
	}
	if a := lookupApp(int64(appID)); a != nil {
		return C.CString(a.renderCobaltURI(rawURI))
	}
	return C.CString(BuildCobaltPageHTML(rawURI, CobaltPageData{}))
}

//export cobaltOnWebViewEvent
func cobaltOnWebViewEvent(appID C.int64_t, tabID C.int64_t, event C.int, strVal *C.char, numVal C.double) {
	if a := lookupApp(int64(appID)); a != nil {
		var s string
		if strVal != nil {
			s = C.GoString(strVal)
		}
		a.onWebViewEvent(int64(tabID), int(event), s, float64(numVal))
	}
}

//export cobaltOnWebViewCreate
func cobaltOnWebViewCreate(appID C.int64_t, parentTabID C.int64_t, targetURI *C.char) *C.GtkWidget {
	if a := lookupApp(int64(appID)); a != nil {
		var uri string
		if targetURI != nil {
			uri = C.GoString(targetURI)
		}
		return a.onWebViewCreate(int64(parentTabID), uri)
	}
	return nil
}

//export cobaltOnDecideNavigation
func cobaltOnDecideNavigation(appID C.int64_t, tabID C.int64_t, targetURI *C.char) C.int {
	if a := lookupApp(int64(appID)); a != nil {
		var uri string
		if targetURI != nil {
			uri = C.GoString(targetURI)
		}
		if a.onDecideNavigation(int64(tabID), uri) {
			return 1
		}
		return 0
	}
	return 1
}

//export cobaltOnTick
func cobaltOnTick(appID C.int64_t) C.int {
	if a := lookupApp(int64(appID)); a != nil {
		if a.onTick() {
			return 1
		}
	}
	return 0
}

//export cobaltOnIdle
func cobaltOnIdle(appID C.int64_t, op C.int) {
	if a := lookupApp(int64(appID)); a != nil {
		a.onIdle(int(op))
	}
}
