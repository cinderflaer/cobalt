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

var _ types.ModManager = (*Manager)(nil)

// defaultBuiltinFS is wired to the embedded builtin mods at merge time.
var defaultBuiltinFS fs.FS

// Option configures a Manager.
type Option func(*Manager)

// WithStatePath overrides the persisted state file location.
func WithStatePath(path string) Option { return func(m *Manager) { m.statePath = path; m.statePathSet = true } }

// WithBuiltinFS sets the filesystem holding builtin mods.
func WithBuiltinFS(fsys fs.FS) Option { return func(m *Manager) { m.builtinFS = fsys } }

// WithDisableBuiltins skips loading builtin mods.
func WithDisableBuiltins() Option { return func(m *Manager) { m.noBuiltins = true } }

// WithLogger routes cobalt.log output.
func WithLogger(fn func(modID, msg string)) Option { return func(m *Manager) { m.logger = fn } }

// WithScriptTimeout overrides the per-execution JS timeout.
func WithScriptTimeout(d time.Duration) Option { return func(m *Manager) { m.timeout = d } }

// loadedMod is one runnable mod (JS, CSS-only, or native).
type loadedMod struct {
	manifest Manifest
	path     string
	globs    []*GlobPattern
	enabled  atomic.Bool
	sb       *sandbox
	native   *NativeMod
	css      string // static CSS (file or native)
	hasReq   bool
	hasResp  bool
	hasDOM   bool
	hasJS    bool
	lastErr  atomic.Value // string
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
	if lm.hasReq {
		h = append(h, hookRequest)
	}
	if lm.hasResp {
		h = append(h, hookResponse)
	}
	if lm.hasDOM {
		h = append(h, hookDOM)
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
}

// NewManager builds a Manager and loads all mods.
func NewManager(cfg config.ModsConfig, opts ...Option) (*Manager, error) {
	m := &Manager{cfg: cfg, builtinFS: defaultBuiltinFS, natives: map[string]NativeMod{}, byID: map[string]*loadedMod{}}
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
		m.scanFS(os.DirFS(dir), dir+string(os.PathSeparator), found)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, nm := range m.natives {
		nm := nm
		lm := &loadedMod{
			manifest: Manifest{ID: nm.ID, Name: nm.Name, Version: nm.Version, Author: nm.Author, Description: nm.Description,
				EnabledByDefault: nm.EnabledByDefault, Permissions: nm.Permissions, Matches: nm.Matches},
			path:   "native:" + nm.ID,
			globs:  compileMatches(nm.Matches),
			native: &nm,
			css:    nm.CSS,
			hasReq: nm.OnRequest != nil, hasResp: nm.OnResponse != nil, hasDOM: nm.OnDOM != nil,
		}
		if lm.manifest.Name == "" {
			lm.manifest.Name = nm.ID
		}
		found[nm.ID] = lm
	}
	mods := make([]*loadedMod, 0, len(found))
	byID := make(map[string]*loadedMod, len(found))
	for id, lm := range found {
		lm.enabled.Store(m.initialEnabled(id, lm.manifest.EnabledByDefault))
		mods = append(mods, lm)
		byID[id] = lm
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].manifest.ID < mods[j].manifest.ID })
	m.mods, m.byID = mods, byID
	return nil
}

// scanFS loads every subdirectory of root containing manifest.json into found (overriding by ID).
func (m *Manager) scanFS(root fs.FS, pathPrefix string, found map[string]*loadedMod) {
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub, err := fs.Sub(root, e.Name())
		if err != nil {
			continue
		}
		data, err := fs.ReadFile(sub, "manifest.json")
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
		mf.DetectFiles(sub)
		lm := &loadedMod{manifest: mf, path: pathPrefix + e.Name(), globs: compileMatches(mf.Matches)}
		if mf.Style != "" {
			if css, err := fs.ReadFile(sub, mf.Style); err == nil {
				lm.css = string(css)
			} else {
				lm.setErr(fmt.Errorf("style: %w", err))
			}
		}
		if mf.Script != "" {
			lm.hasJS = true
			src, err := fs.ReadFile(sub, mf.Script)
			if err != nil {
				lm.setErr(fmt.Errorf("script: %w", err))
			} else if sb, err := newSandbox(mf.ID, string(src), mf.Permissions, m.timeout, m.logger); err != nil {
				lm.setErr(err)
			} else {
				lm.sb = sb
				lm.hasReq, lm.hasResp, lm.hasDOM = sb.hasHook(hookRequest), sb.hasHook(hookResponse), sb.hasHook(hookDOM)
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
			Enabled: lm.enabled.Load(), Matches: append([]string(nil), lm.manifest.Matches...),
			HasJS: lm.hasJS, HasCSS: lm.css != "" || lm.manifest.Style != "", Hooks: lm.hooks(), LastError: lm.errString(),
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
	lm.enabled.Store(enabled)
	_ = m.state.set(id, enabled)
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
			registered = lm.hasReq
		case hookResponse:
			registered = lm.hasResp
		default:
			registered = lm.hasDOM
		}
		if !registered || !lm.MatchesURL(ctx.URL) {
			continue
		}
		var err error
		if lm.native != nil {
			err = runNative(lm.native, kind, ctx)
		} else {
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
		if lm.css != "" && hasPerm(lm.manifest.Permissions, "css", "ui") {
			out = append(out, lm.css)
		}
		if lm.sb != nil {
			out = append(out, lm.sb.dynamicCSS()...)
		}
	}
	return out
}
