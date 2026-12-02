// Package js implements Cobalt's sandboxed per-page JavaScript and DOM engine
// built on github.com/dop251/goja.
package js

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/types"
	"github.com/dop251/goja"
)

// Security and resource limits enforced on every page JS runtime.
const (
	DefaultScriptTimeoutMs = 50
	DefaultPageBudgetMs    = 150
	DefaultMaxExternal     = 16
	MaxCallStackSize       = 256
	MaxDOMNodes            = 250000 // Matches html.MaxDOMNodes / COBALT-SEC-006.
	MaxStorageKeys         = 256
	MaxStorageBytes        = 512 * 1024 // 512 KiB per storage area.
	MaxConsoleLogs         = 256
	MaxConsoleEntryBytes   = 2048
	MaxScriptErrors        = 64
	MaxExternalScriptBytes = 2 * 1024 * 1024 // 2 MiB per external script.
	MaxFetchesPerPage      = 8
	MaxFetchBodyBytes      = 4 * 1024 * 1024 // 4 MiB per fetch response.
	MaxFetchReqBodyBytes   = 1 * 1024 * 1024 // 1 MiB per fetch request body.
	MaxTimerIterations     = 64
	MaxPendingTimers       = 256
	ShortTimerThresholdMs  = 50
	DefaultViewportWidth   = 1280
	DefaultViewportHeight  = 840
)

// Sentinel errors returned or thrown into JS for security/resource violations.
var (
	ErrBlockedURLScheme = errors.New("blocked URL scheme: only http and https are permitted")
	ErrDOMNodeLimit     = errors.New("DOM node limit exceeded")
	ErrStorageQuota     = errors.New("QuotaExceededError: storage quota exceeded")
	ErrPageBudget       = errors.New("js page execution budget exceeded")
	ErrScriptTimeout    = errors.New("js script timeout")
	ErrFetchLimit       = errors.New("fetch limit exceeded for page")
)

// ExecutionResult summarizes the outcome of executing a page's JavaScript.
type ExecutionResult struct {
	RedirectURL     string
	ScriptsExecuted int
	ScriptErrors    []string
	ConsoleLogs     []string
	Duration        time.Duration
	Mutated         bool
}

// eventTargetKey identifies a DOM event target in the per-page listener registry.
// Non-negative values correspond directly to dom.NodeID.
type eventTargetKey int32

const (
	targetWindow   eventTargetKey = -2
	targetDocument eventTargetKey = -1
)

type eventListenerEntry struct {
	fn      goja.Callable
	fnVal   goja.Value
	once    bool
	capture bool
}

type timerEntry struct {
	id         int
	fn         goja.Callable
	args       []goja.Value
	delayMs    int
	isInterval bool
	cancelled  bool
	ran        bool
}

type fetchCompletion struct {
	resp    *types.FetchResponse
	reqURL  string
	err     error
	resolve func(interface{}) error
	reject  func(interface{}) error
}

type pendingFetch struct {
	done chan fetchCompletion
}

// boundedStorage implements an isolated per-origin key-value store with strict
// key count and total byte size caps.
type boundedStorage struct {
	keys       []string
	data       map[string]string
	totalBytes int
	maxKeys    int
	maxBytes   int
}

func newBoundedStorage(maxKeys, maxBytes int) *boundedStorage {
	return &boundedStorage{
		data:     make(map[string]string),
		maxKeys:  maxKeys,
		maxBytes: maxBytes,
	}
}

func (s *boundedStorage) Get(k string) (string, bool) {
	v, ok := s.data[k]
	return v, ok
}

func (s *boundedStorage) Set(k, v string) error {
	if old, exists := s.data[k]; exists {
		newTotal := s.totalBytes - len(old) + len(v)
		if newTotal > s.maxBytes {
			return ErrStorageQuota
		}
		s.data[k] = v
		s.totalBytes = newTotal
		return nil
	}
	if len(s.data) >= s.maxKeys {
		return ErrStorageQuota
	}
	entryBytes := len(k) + len(v)
	if s.totalBytes+entryBytes > s.maxBytes {
		return ErrStorageQuota
	}
	s.keys = append(s.keys, k)
	s.data[k] = v
	s.totalBytes += entryBytes
	return nil
}

func (s *boundedStorage) Remove(k string) {
	old, exists := s.data[k]
	if !exists {
		return
	}
	delete(s.data, k)
	s.totalBytes -= len(k) + len(old)
	if s.totalBytes < 0 {
		s.totalBytes = 0
	}
	for i, key := range s.keys {
		if key == k {
			s.keys = append(s.keys[:i], s.keys[i+1:]...)
			break
		}
	}
}

func (s *boundedStorage) Clear() {
	s.keys = s.keys[:0]
	clear(s.data)
	s.totalBytes = 0
}

func (s *boundedStorage) Key(idx int) (string, bool) {
	if idx < 0 || idx >= len(s.keys) {
		return "", false
	}
	return s.keys[idx], true
}

func (s *boundedStorage) Len() int {
	return len(s.keys)
}

func (s *boundedStorage) Keys() []string {
	out := make([]string, len(s.keys))
	copy(out, s.keys)
	return out
}

// pageRuntime holds the strictly isolated goja VM and DOM/Web API state for a
// single page load. It is never shared across pages and never exposes Go host
// structs directly to JavaScript.
type pageRuntime struct {
	ctx        context.Context
	vm         *goja.Runtime
	doc        *dom.Document
	baseURL    string
	parsedBase *url.URL
	cfg        config.JSConfig
	netClient  types.NetClient
	mods       types.ModManager
	result     *ExecutionResult

	startTime       time.Time
	deadline        time.Time
	scriptTimeout   time.Duration
	pageBudget      time.Duration
	budgetExhausted bool

	documentObj *goja.Object
	locationObj *goja.Object

	nodeCache map[dom.NodeID]*goja.Object
	fragments map[dom.NodeID]bool
	listeners map[eventTargetKey]map[string][]*eventListenerEntry

	nextTimerID     int
	timers          []*timerEntry
	microtasks      []goja.Callable
	nextRAFID       int
	rafCallbacks    map[int]goja.Callable
	rafOrder        []int
	timerIterations int

	pendingFetches []*pendingFetch
	fetchCount     int

	localStorage   *boundedStorage
	sessionStorage *boundedStorage

	cookies     map[string]string
	cookieOrder []string

	readyState    string
	currentScript dom.NodeID

	viewportWidth  float32
	viewportHeight float32
	darkMode       bool

	// mu guards interrupt cancellation coordination between timer callbacks and VM turns.
	mu sync.Mutex
}

// Module registration hooks populated in init() by sibling files in package js.
// Keeping these as hooks lets each subsystem compile and test independently.
var (
	installGlobalsHook      func(r *pageRuntime)
	installDOMBridgeHook    func(r *pageRuntime)
	installFetchHook        func(r *pageRuntime)
	dispatchDocEventHook    func(r *pageRuntime, eventType string)
	dispatchWindowEventHook func(r *pageRuntime, eventType string)
	flushEventLoopHook      func(r *pageRuntime)
	drainPendingFetchesHook func(r *pageRuntime) bool
	execWithBudgetHook      func(r *pageRuntime, label string, fn func() (goja.Value, error)) (goja.Value, error)
)

// newPageRuntime creates a fresh, isolated goja.Runtime for one page load and
// installs all registered Web/DOM/Fetch globals.
func newPageRuntime(
	ctx context.Context,
	doc *dom.Document,
	baseURL string,
	cfg config.JSConfig,
	netClient types.NetClient,
	mods types.ModManager,
) *pageRuntime {
	if ctx == nil {
		ctx = context.Background()
	}
	scriptTimeoutMs := cfg.ScriptTimeoutMs
	if scriptTimeoutMs <= 0 {
		scriptTimeoutMs = DefaultScriptTimeoutMs
	}
	pageBudgetMs := cfg.PageBudgetMs
	if pageBudgetMs <= 0 {
		pageBudgetMs = DefaultPageBudgetMs
	}

	var parsedBase *url.URL
	if baseURL != "" {
		if u, err := validateHTTPURL(baseURL); err == nil {
			parsedBase = u
		}
	}

	vm := goja.New()
	vm.SetMaxCallStackSize(MaxCallStackSize)

	now := time.Now()
	r := &pageRuntime{
		ctx:            ctx,
		vm:             vm,
		doc:            doc,
		baseURL:        baseURL,
		parsedBase:     parsedBase,
		cfg:            cfg,
		netClient:      netClient,
		mods:           mods,
		result:         &ExecutionResult{},
		startTime:      now,
		scriptTimeout:  time.Duration(scriptTimeoutMs) * time.Millisecond,
		pageBudget:     time.Duration(pageBudgetMs) * time.Millisecond,
		nodeCache:      make(map[dom.NodeID]*goja.Object, 32),
		fragments:      make(map[dom.NodeID]bool),
		listeners:      make(map[eventTargetKey]map[string][]*eventListenerEntry),
		rafCallbacks:   make(map[int]goja.Callable),
		localStorage:   newBoundedStorage(MaxStorageKeys, MaxStorageBytes),
		sessionStorage: newBoundedStorage(MaxStorageKeys, MaxStorageBytes),
		cookies:        make(map[string]string),
		readyState:     "loading",
		currentScript:  dom.NoNode,
		viewportWidth:  DefaultViewportWidth,
		viewportHeight: DefaultViewportHeight,
		darkMode:       true,
	}

	// Install globals first so Event/location/window exist before DOM bridge binds to them.
	if installGlobalsHook != nil {
		installGlobalsHook(r)
	}
	if installDOMBridgeHook != nil {
		installDOMBridgeHook(r)
	}
	if installFetchHook != nil {
		installFetchHook(r)
	}

	return r
}

// startBudget initializes the page execution deadline. Called right before
// script execution begins so external script network fetch time does not eat
// the JS CPU budget.
func (r *pageRuntime) startBudget() {
	r.deadline = time.Now().Add(r.pageBudget)
}

// remainingBudget returns how much time remains in the page execution budget.
// If startBudget has not been called yet, it returns r.scriptTimeout.
func (r *pageRuntime) remainingBudget() time.Duration {
	if r.deadline.IsZero() {
		return r.scriptTimeout
	}
	rem := time.Until(r.deadline)
	if rem < 0 {
		return 0
	}
	return rem
}

// execGuarded executes fn inside the sandbox timeout, page budget, and panic
// recovery guard implemented in sandbox.go.
func (r *pageRuntime) execGuarded(label string, fn func() (goja.Value, error)) (goja.Value, error) {
	if execWithBudgetHook != nil {
		return execWithBudgetHook(r, label, fn)
	}
	return fn()
}

// canAllocNodes checks whether allocating n additional DOM nodes stays within
// Cobalt's 250,000-node DoS cap (COBALT-SEC-006).
func (r *pageRuntime) canAllocNodes(n int) bool {
	if r.doc == nil || n < 0 {
		return false
	}
	return r.doc.NodeCount()+n <= MaxDOMNodes
}

// throwDOMQuota throws a JS exception when the DOM node growth cap is exceeded.
func (r *pageRuntime) throwDOMQuota() {
	panic(r.vm.NewTypeError(ErrDOMNodeLimit.Error()))
}

// markMutated records that page JavaScript mutated the DOM.
func (r *pageRuntime) markMutated() {
	if r.result != nil {
		r.result.Mutated = true
	}
}

// recordError appends a bounded script error entry to ExecutionResult.
func (r *pageRuntime) recordError(msg string) {
	if r.result == nil || msg == "" {
		return
	}
	if len(r.result.ScriptErrors) >= MaxScriptErrors {
		return
	}
	if len(msg) > MaxConsoleEntryBytes {
		msg = msg[:MaxConsoleEntryBytes]
	}
	r.result.ScriptErrors = append(r.result.ScriptErrors, msg)
}

// appendConsoleLog appends a bounded console log entry to ExecutionResult.
func (r *pageRuntime) appendConsoleLog(level, msg string) {
	if r.result == nil {
		return
	}
	entry := msg
	if level != "" && level != "log" {
		entry = "[" + level + "] " + msg
	}
	if len(entry) > MaxConsoleEntryBytes {
		entry = entry[:MaxConsoleEntryBytes]
	}
	if len(r.result.ConsoleLogs) >= MaxConsoleLogs {
		// Bounded ring behavior: drop oldest entry.
		copy(r.result.ConsoleLogs, r.result.ConsoleLogs[1:])
		r.result.ConsoleLogs[len(r.result.ConsoleLogs)-1] = entry
		return
	}
	r.result.ConsoleLogs = append(r.result.ConsoleLogs, entry)
}

// setRedirect validates and records a page-initiated navigation redirect.
// Only http and https URLs are permitted.
func (r *pageRuntime) setRedirect(raw string) error {
	resolved, err := resolveHTTPURL(r.parsedBase, raw)
	if err != nil {
		return err
	}
	if r.result != nil {
		r.result.RedirectURL = resolved
	}
	return nil
}

// effectiveBaseURL returns the parsed http(s) base URL for resolving relative
// script/fetch/navigation URLs, honoring a valid <base href> if present.
func (r *pageRuntime) effectiveBaseURL() *url.URL {
	if r.doc != nil && r.doc.BaseHref != "" {
		if resolved, err := resolveHTTPURL(r.parsedBase, r.doc.BaseHref); err == nil {
			if u, err := validateHTTPURL(resolved); err == nil {
				return u
			}
		}
	}
	return r.parsedBase
}

// firefoxIdentity returns the Firefox 133 identity from netClient if available,
// falling back to Cobalt's default Firefox 133 Linux x86_64 identity.
func (r *pageRuntime) firefoxIdentity() types.FirefoxIdentity {
	var id types.FirefoxIdentity
	if r.netClient != nil {
		id = r.netClient.Identity()
	}
	if id.UserAgent == "" {
		id.UserAgent = config.DefaultFirefoxUA
	}
	if id.Platform == "" {
		id.Platform = config.DefaultFirefoxPlatform
	}
	if id.AppVersion == "" {
		id.AppVersion = config.DefaultFirefoxAppVersion
	}
	if id.DoNotTrack == "" {
		id.DoNotTrack = "1"
	}
	if id.AcceptLanguage == "" {
		id.AcceptLanguage = config.DefaultFirefoxAcceptLanguage
	}
	return id
}

// validateHTTPURL verifies that raw is a valid absolute http or https URL with
// a non-empty host and no ASCII control characters.
func validateHTTPURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChar(trimmed) {
		return nil, fmt.Errorf("%w: empty or malformed URL", ErrBlockedURLScheme)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBlockedURLScheme, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: %q", ErrBlockedURLScheme, u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrBlockedURLScheme)
	}
	u.Scheme = scheme
	return u, nil
}

// resolveHTTPURL resolves raw against base and strictly enforces that the
// resulting URL has an http or https scheme with a non-empty host.
// Non-http(s) schemes (cobalt://, file://, javascript:, data:, blob:, etc.)
// are always rejected.
func resolveHTTPURL(base *url.URL, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChar(trimmed) {
		return "", fmt.Errorf("%w: empty or malformed URL", ErrBlockedURLScheme)
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBlockedURLScheme, err)
	}
	if ref.Scheme != "" {
		u, err := validateHTTPURL(trimmed)
		if err != nil {
			return "", err
		}
		return u.String(), nil
	}
	if base == nil {
		return "", fmt.Errorf("%w: relative URL without http(s) base", ErrBlockedURLScheme)
	}
	baseScheme := strings.ToLower(base.Scheme)
	if (baseScheme != "http" && baseScheme != "https") || base.Host == "" {
		return "", fmt.Errorf("%w: non-http(s) base URL", ErrBlockedURLScheme)
	}
	resolved := base.ResolveReference(ref)
	u, err := validateHTTPURL(resolved.String())
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
