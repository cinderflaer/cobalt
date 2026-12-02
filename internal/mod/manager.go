package mod

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

// ErrCoreModLocked is returned when trying to disable a core module.
var ErrCoreModLocked = errors.New("core module cannot be disabled")

var _ types.ModManager = (*Manager)(nil)

// defaultBuiltinFS is wired to the embedded builtin mods at merge time.
var defaultBuiltinFS fs.FS

// Option configures a Manager.
type Option func(*Manager)

// WithStatePath overrides the persisted state file location.
func WithStatePath(path string) Option {
	return func(m *Manager) { m.statePath = path; m.statePathSet = true }
}

// WithBuiltinFS sets the filesystem holding builtin mods.
func WithBuiltinFS(fsys fs.FS) Option { return func(m *Manager) { m.builtinFS = fsys } }

// WithDisableBuiltins skips loading builtin mods.
func WithDisableBuiltins() Option { return func(m *Manager) { m.noBuiltins = true } }

// WithLogger routes cobalt.log output.
func WithLogger(fn func(modID, msg string)) Option { return func(m *Manager) { m.logger = fn } }

// WithScriptTimeout overrides the per-execution JS timeout.
func WithScriptTimeout(d time.Duration) Option { return func(m *Manager) { m.timeout = d } }

// loadedMod is one runnable mod (JS, CSS-only, filter list, or native).
type loadedMod struct {
	manifest     Manifest
	path         string
	globs        []*GlobPattern
	enabled      atomic.Bool
	sb           *sandbox
	native       *NativeMod
	filters      *FilterEngine
	css          string // static CSS (file or native)
	hasReq       bool
	hasFilterNet bool
	hasFilterCSS bool
	hasResp      bool
	hasDOM       bool
	hasDL        bool
	core         bool
	hasJS        bool
	lastErr      atomic.Value // string
}

func (lm *loadedMod) setErr(err error) {
	if err != nil {
		lm.lastErr.Store(err.Error())
	}
}

func (lm *loadedMod) errString() string {
	s, _ := lm.lastErr.Load().(string)
	return s
}

// MatchesURL reports whether the mod applies to url (empty matches = all).
func (lm *loadedMod) MatchesURL(url string) bool { return matchAny(lm.globs, url) }

func (lm *loadedMod) hooks() []string {
	var h []string
	if lm.core {
		h = append(h, PermCore)
	}
	if lm.hasReq || lm.hasFilterNet {
		h = append(h, hookRequest)
	}
	if lm.hasResp {
		h = append(h, hookResponse)
	}
	if lm.hasDOM {
		h = append(h, hookDOM)
	}
	if lm.hasDL {
		h = append(h, "onDisplayList")
	}
	if lm.native != nil && lm.native.OnUIPage != nil {
		h = append(h, "onUIPage")
	}
	return h
}

// Manager implements types.ModManager.
type Manager struct {
	cfg          config.ModsConfig
	statePath    string
	statePathSet bool
	builtinFS    fs.FS
	noBuiltins   bool
	logger       func(string, string)
	timeout      time.Duration

	state *stateStore

	mu      sync.RWMutex
	mods    []*loadedMod // sorted by ID
	byID    map[string]*loadedMod
	natives map[string]NativeMod

	toggleHooks map[string][]func(bool)
}

// NewManager builds a Manager and loads all mods.
func NewManager(cfg config.ModsConfig, opts ...Option) (*Manager, error) {
	m := &Manager{cfg: cfg, builtinFS: defaultBuiltinFS, natives: map[string]NativeMod{}, toggleHooks: map[string][]func(bool){}, byID: map[string]*loadedMod{}}
	for _, o := range opts {
		o(m)
	}
	if !m.statePathSet {
		m.statePath = defaultStatePath()
	}
	if m.timeout <= 0 {
		m.timeout = cfg.ScriptTimeout
	}
	if m.timeout <= 0 {
		m.timeout = DefaultScriptTimeout
	}
	m.state = newStateStore(m.statePath)
	if err := m.Reload(); err != nil {
		return nil, err
	}
	return m, nil
}

// ManifestOf returns the manifest for a loaded mod.
func (m *Manager) ManifestOf(id string) (Manifest, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	lm, ok := m.byID[id]
	if !ok {
		return Manifest{}, false
	}
	return lm.manifest, true
}

// RegisterNativeMod registers a compiled Go mod; it survives Reload.
func (m *Manager) RegisterNativeMod(nm NativeMod) error {
	if strings.TrimSpace(nm.ID) == "" {
		return errors.New("native mod: id is required")
	}
	m.mu.Lock()
	m.natives[nm.ID] = nm
	m.mu.Unlock()
	return m.Reload()
}

// UnregisterNativeMod removes a native mod.
func (m *Manager) UnregisterNativeMod(id string) {
	m.mu.Lock()
	_, ok := m.natives[id]
	delete(m.natives, id)
	m.mu.Unlock()
	if ok {
		_ = m.Reload()
	}
}

func (m *Manager) initialEnabled(id string, byDefault bool) bool {
	if v, ok := m.state.get(id); ok {
		return v
	}
	for _, d := range m.cfg.DisabledMods {
		if d == id {
			return false
		}
	}
	return byDefault
}

// Reload rescans all sources and rebuilds mods.
func (m *Manager) Reload() error {
	found := map[string]*loadedMod{}
	// Lowest precedence first: builtins, then dirs from last to first.
	if !m.noBuiltins && m.builtinFS != nil {
		m.scanFS(m.builtinFS, "builtin:", found)
		if st, err := fs.Stat(m.builtinFS, "mods"); err == nil && st.IsDir() {
			if sub, err := fs.Sub(m.builtinFS, "mods"); err == nil {
				m.scanFS(sub, "builtin:", found)
			}
		}
	}
	for i := len(m.cfg.Dirs) - 1; i >= 0; i-- {
		dir := m.cfg.Dirs[i]
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		root, err := newConfinedFS(dir)
		if err != nil {
			continue
		}
		m.scanFS(root, dir+string(os.PathSeparator), found)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, nm := range m.natives {
		nm := nm
		lm := &loadedMod{
			manifest: Manifest{ID: nm.ID, Name: nm.Name, Version: nm.Version, Author: nm.Author, Description: nm.Description,
				EnabledByDefault: nm.EnabledByDefault, Permissions: nm.Permissions, Matches: nm.Matches},
			path:    "native:" + nm.ID,
			globs:   compileMatches(nm.Matches),
			native:  &nm,
			css:     nm.CSS,
			core:    nm.Core,
			hasReq:  nm.OnRequest != nil && hasPerm(nm.Permissions, permsNet...),
			hasResp: nm.OnResponse != nil && hasPerm(nm.Permissions, permsNet...),
			hasDOM:  nm.OnDOM != nil && hasPerm(nm.Permissions, permsDOM...),
			hasDL:   nm.OnDisplayList != nil && hasPerm(nm.Permissions, permsDL...),
		}
		if nm.Core {
			lm.manifest.Core = true
			lm.manifest.Permissions = addCorePerm(nm.Permissions)
		}
		if lm.manifest.Name == "" {
			lm.manifest.Name = nm.ID
		}
		found[nm.ID] = lm
	}
	mods := make([]*loadedMod, 0, len(found))
	byID := make(map[string]*loadedMod, len(found))
	for id, lm := range found {
		if lm.core {
			lm.enabled.Store(true)
		} else {
			lm.enabled.Store(m.initialEnabled(id, lm.manifest.EnabledByDefault))
		}
		mods = append(mods, lm)
		byID[id] = lm
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].manifest.ID < mods[j].manifest.ID })
	m.mods, m.byID = mods, byID
	var syncs []func()
	for _, lm := range mods {
		en := lm.enabled.Load()
		if lm.native != nil && lm.native.OnToggle != nil {
			f := lm.native.OnToggle
			syncs = append(syncs, func() { safeToggle(f, en) })
		}
		for _, f := range m.toggleHooks[lm.manifest.ID] {
			f := f
			syncs = append(syncs, func() { safeToggle(f, en) })
		}
	}
	m.mu.Unlock()
	for _, s := range syncs {
		s()
	}
	m.mu.Lock() // balanced by the deferred Unlock
	return nil
}

func safeToggle(f func(bool), enabled bool) {
	defer func() { _ = recover() }()
	f(enabled)
}

// OnToggle registers an extra callback fired when the mod id is toggled (and synced on Reload).
func (m *Manager) OnToggle(id string, fn func(bool)) {
	m.mu.Lock()
	m.toggleHooks[id] = append(m.toggleHooks[id], fn)
	m.mu.Unlock()
}

// IsCore reports whether id is a locked-on core module.
func (m *Manager) IsCore(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	lm, ok := m.byID[id]
	return ok && lm.core
}

// RegisterCoreModule registers a locked-on core engine module on the shared mod API.
func (m *Manager) RegisterCoreModule(nm NativeMod) error {
	nm.Core = true
	nm.EnabledByDefault = true
	nm.Permissions = addCorePerm(nm.Permissions)
	return m.RegisterNativeMod(nm)
}

const corePoisoningID = "data-poisoning"

// BindCoreDataPoisoning binds onToggle to the "data-poisoning" mod without
// replacing a loaded disk/builtin implementation, and syncs the current state.
func (m *Manager) BindCoreDataPoisoning(onToggle func(bool)) {
	m.mu.Lock()
	m.toggleHooks[corePoisoningID] = []func(bool){onToggle}
	lm := m.byID[corePoisoningID]
	m.mu.Unlock()
	if lm != nil {
		safeToggle(onToggle, lm.enabled.Load())
	}
}

// RegisterCoreDataPoisoningMod makes the built-in data-poisoning mod drive the net client.
func (m *Manager) RegisterCoreDataPoisoningMod(client types.NetClient) error {
	if client == nil {
		return errors.New("nil net client")
	}
	m.BindCoreDataPoisoning(client.SetPoisoningEnabled)
	m.mu.RLock()
	_, loaded := m.byID[corePoisoningID]
	m.mu.RUnlock()
	if loaded {
		return nil
	}
	return m.RegisterNativeMod(NativeMod{
		ID: corePoisoningID, Name: "Data Poisoning", Version: "1.0.0", Author: "Cobalt",
		Description:      "Core data poisoning engine",
		Core:             true,
		EnabledByDefault: true,
		Permissions:      []string{"engine.net", "engine.transport", "engine.background", "poison", PermCore},
	})
}

// scanFS loads every subdirectory of root containing manifest.json into found (overriding by ID).
func (m *Manager) scanFS(root fs.FS, pathPrefix string, found map[string]*loadedMod) {
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return
	}
	trusted := strings.HasPrefix(pathPrefix, "builtin:")
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub, err := fs.Sub(root, e.Name())
		if err != nil {
			continue
		}
		data, err := readModFile(sub, "manifest.json", maxManifestBytes)
		if err != nil {
			continue
		}
		var mf Manifest
		if err := json.Unmarshal(data, &mf); err != nil {
			m.logf(e.Name(), "invalid manifest: "+err.Error())
			continue
		}
		if err := mf.Validate(); err != nil {
			m.logf(e.Name(), err.Error())
			continue
		}
		if !trusted {
			// Untrusted (disk) mods can never be core/locked-on, never carry the
			// all-powerful "core" permission, and can never shadow a core mod.
			mf.Core = false
			mf.Permissions = stripCorePerm(mf.Permissions)
			if prev := found[mf.ID]; prev != nil && prev.core {
				m.logf(mf.ID, "refusing to shadow core module")
				continue
			}
		}
		mf.DetectFiles(sub)
		if mf.Core {
			mf.Permissions = addCorePerm(mf.Permissions)
		}
		lm := &loadedMod{manifest: mf, path: pathPrefix + e.Name(), globs: compileMatches(mf.Matches), core: mf.Core}
		if mf.Style != "" {
			if css, err := readModFile(sub, mf.Style, maxStyleBytes); err == nil {
				lm.css = string(css)
			} else {
				lm.setErr(fmt.Errorf("style: %w", err))
			}
		}
		if mf.Script != "" {
			lm.hasJS = true
			src, err := readModFile(sub, mf.Script, maxScriptBytes)
			if err != nil {
				lm.setErr(fmt.Errorf("script: %w", err))
			} else if sb, err := newSandbox(mf.ID, string(src), mf.Permissions, m.timeout, m.logger); err != nil {
				lm.setErr(err)
			} else {
				lm.sb = sb
				lm.hasReq, lm.hasResp, lm.hasDOM = sb.hasHook(hookRequest), sb.hasHook(hookResponse), sb.hasHook(hookDOM)
			}
		}
		if len(mf.Filters) > 0 {
			fe := NewFilterEngine()
			for _, fpath := range mf.Filters {
				fdata, err := readModFile(sub, fpath, maxFilterBytes)
				if err != nil {
					lm.setErr(fmt.Errorf("filter %s: %w", fpath, err))
					continue
				}
				fe.Parse(string(fdata))
			}
			if fe.RuleCount() > 0 {
				lm.filters = fe
				lm.hasFilterNet = fe.HasNetworkRules() && hasPerm(mf.Permissions, permsNet...)
				lm.hasFilterCSS = fe.HasCosmeticRules() && hasPerm(mf.Permissions, permsCSS...)
			}
		}
		found[mf.ID] = lm
	}
}

func (m *Manager) logf(id, msg string) {
	if m.logger != nil {
		m.logger(id, msg)
	}
}

func (m *Manager) snapshot() []*loadedMod {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mods
}

// ListMods describes all mods.
func (m *Manager) ListMods() []types.ModInfo {
	mods := m.snapshot()
	out := make([]types.ModInfo, 0, len(mods))
	for _, lm := range mods {
		out = append(out, types.ModInfo{
			ID: lm.manifest.ID, Name: lm.manifest.Name, Version: lm.manifest.Version,
			Description: lm.manifest.Description, Author: lm.manifest.Author, Path: lm.path,
			Enabled: lm.enabled.Load() || lm.core, Matches: append([]string(nil), lm.manifest.Matches...),
			HasJS: lm.hasJS, HasCSS: lm.css != "" || lm.manifest.Style != "" || lm.hasFilterCSS, Hooks: lm.hooks(), LastError: lm.errString(),
		})
	}
	return out
}

// SetEnabled toggles a mod live and persists the choice (best effort).
func (m *Manager) SetEnabled(id string, enabled bool) error {
	m.mu.RLock()
	lm, ok := m.byID[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("mod %q not found", id)
	}
	if lm.core {
		if !enabled {
			return ErrCoreModLocked
		}
		return nil
	}
	lm.enabled.Store(enabled)
	_ = m.state.set(id, enabled)
	if lm.native != nil && lm.native.OnToggle != nil {
		safeToggle(lm.native.OnToggle, enabled)
	}
	m.mu.RLock()
	hooks := append([]func(bool){}, m.toggleHooks[id]...)
	m.mu.RUnlock()
	for _, f := range hooks {
		safeToggle(f, enabled)
	}
	return nil
}

type hookFn func(lm *loadedMod, ctx *types.ModHookContext) error

func (m *Manager) runHooks(kind string, ctx *types.ModHookContext, stopOnCancel bool) error {
	if !m.cfg.Enabled || ctx == nil {
		return nil
	}
	for _, lm := range m.snapshot() {
		if !lm.enabled.Load() {
			continue
		}
		var registered bool
		switch kind {
		case hookRequest:
			registered = lm.hasReq || lm.hasFilterNet
		case hookResponse:
			registered = lm.hasResp
		default:
			registered = lm.hasDOM
		}
		if !registered || !lm.MatchesURL(ctx.URL) {
			continue
		}
		if kind == hookRequest && lm.hasFilterNet && lm.filters != nil {
			match := lm.filters.MatchRequest(FilterRequestFromContext(ctx))
			if match.Blocked {
				ctx.Cancel = true
				if ctx.Metadata == nil {
					ctx.Metadata = map[string]string{}
				}
				ctx.Metadata["ublock_blocked"] = "true"
				ctx.Metadata["ublock_rule"] = match.Rule
				ctx.Metadata["blocked_by"] = lm.manifest.ID
				action := lm.manifest.ID + ": blocked by " + match.Rule
				if prev := ctx.Metadata["poison_actions"]; prev != "" {
					ctx.Metadata["poison_actions"] = prev + "; " + action
				} else {
					ctx.Metadata["poison_actions"] = action
				}
				if stopOnCancel {
					return nil
				}
			}
		}
		var err error
		if kind == hookRequest && !lm.hasReq {
			continue
		}
		if lm.native != nil {
			err = runNative(lm.native, kind, ctx)
		} else if lm.sb != nil {
			err = lm.sb.run(kind, ctx)
		}
		if err != nil {
			lm.setErr(fmt.Errorf("%s: %w", kind, err))
		}
		if stopOnCancel && ctx.Cancel {
			return nil
		}
	}
	return nil
}

func runNative(nm *NativeMod, kind string, ctx *types.ModHookContext) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	switch kind {
	case hookRequest:
		return nm.OnRequest(ctx)
	case hookResponse:
		return nm.OnResponse(ctx)
	default:
		return nm.OnDOM(ctx)
	}
}

// RunRequestHooks runs onRequest hooks, stopping once the request is cancelled.
func (m *Manager) RunRequestHooks(ctx *types.ModHookContext) error {
	return m.runHooks(hookRequest, ctx, true)
}

// RunResponseHooks runs onResponse hooks.
func (m *Manager) RunResponseHooks(ctx *types.ModHookContext) error {
	return m.runHooks(hookResponse, ctx, false)
}

// RunDOMHooks runs onDOM hooks.
func (m *Manager) RunDOMHooks(ctx *types.ModHookContext) error {
	return m.runHooks(hookDOM, ctx, false)
}

// CollectInjectedCSS returns static and dynamic CSS of enabled mods matching pageURL.
func (m *Manager) CollectInjectedCSS(pageURL string) []string {
	if !m.cfg.Enabled {
		return nil
	}
	var out []string
	for _, lm := range m.snapshot() {
		if !lm.enabled.Load() || !lm.MatchesURL(pageURL) {
			continue
		}
		if lm.css != "" && hasPerm(lm.manifest.Permissions, permsCSS...) {
			out = append(out, lm.css)
		}
		if lm.hasFilterCSS && lm.filters != nil {
			if c := lm.filters.CosmeticCSS(pageURL); c != "" {
				out = append(out, c)
			}
		}
		if lm.sb != nil {
			out = append(out, lm.sb.dynamicCSS()...)
		}
	}
	return out
}

// RunDisplayListHooks lets enabled mods post-process the rendered display list.
func (m *Manager) RunDisplayListHooks(dl *types.DisplayList, pageURL string) error {
	if !m.cfg.Enabled || dl == nil {
		return nil
	}
	for _, lm := range m.snapshot() {
		if !lm.hasDL || !lm.enabled.Load() || !lm.MatchesURL(pageURL) {
			continue
		}
		if err := safeCall(func() error { return lm.native.OnDisplayList(dl, pageURL) }); err != nil {
			lm.setErr(fmt.Errorf("onDisplayList: %w", err))
		}
	}
	return nil
}

// ResolveModPage returns HTML for a mod-provided cobalt:// route.
func (m *Manager) ResolveModPage(route string) (string, bool) {
	if !m.cfg.Enabled {
		return "", false
	}
	for _, lm := range m.snapshot() {
		if lm.native == nil || lm.native.OnUIPage == nil || !lm.enabled.Load() || !hasPerm(lm.manifest.Permissions, permsPage...) {
			continue
		}
		var html string
		var handled bool
		if err := safeCall(func() error { html, handled = lm.native.OnUIPage(route); return nil }); err != nil {
			lm.setErr(fmt.Errorf("onUIPage: %w", err))
			continue
		}
		if handled {
			return html, true
		}
	}
	return "", false
}

func safeCall(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return f()
}
