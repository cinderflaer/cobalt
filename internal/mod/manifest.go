package mod

import (
	"errors"
	"io/fs"
	"strings"
)

// Manifest mirrors a mod's manifest.json.
type Manifest struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Version          string   `json:"version"`
	Author           string   `json:"author"`
	Description      string   `json:"description"`
	EnabledByDefault bool     `json:"enabled_by_default"`
	Permissions      []string `json:"permissions"`
	Matches          []string `json:"matches"`
	Script           string   `json:"script"`
	Style            string   `json:"style"`
	Filters          []string `json:"filters,omitempty"`
	Core             bool     `json:"core,omitempty"`
}

// Validate checks required fields.
func (m *Manifest) Validate() error {
	if strings.TrimSpace(m.ID) == "" {
		return errors.New("manifest: id is required")
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("manifest: name is required")
	}
	if strings.TrimSpace(m.Version) == "" {
		return errors.New("manifest: version is required")
	}
	for _, p := range append([]string{m.Script, m.Style}, m.Filters...) {
		if p != "" && !fs.ValidPath(p) {
			return errors.New("manifest: invalid file path " + p)
		}
	}
	return nil
}

// DetectFiles fills Script/Style with mod.js / mod.css when omitted and present in fsys.
func (m *Manifest) DetectFiles(fsys fs.FS) {
	if m.Script == "" {
		if st, err := fs.Stat(fsys, "mod.js"); err == nil && !st.IsDir() {
			m.Script = "mod.js"
		}
	}
	if m.Style == "" {
		if st, err := fs.Stat(fsys, "mod.css"); err == nil && !st.IsDir() {
			m.Style = "mod.css"
		}
	}
}

// hasPerm reports whether the manifest grants any of the named permissions;
// an empty permission list allows everything.
func hasPerm(perms []string, any ...string) bool {
	if len(perms) == 0 {
		return true
	}
	for _, p := range perms {
		if p == PermCore {
			return true // core modules are granted every capability
		}
		for _, a := range any {
			if p == a {
				return true
			}
		}
	}
	return false
}

// PermCore marks locked-on core engine modules (grants all capabilities).
const PermCore = "core"

// Permission groups (short names and deep engine names).
var (
	permsNet  = []string{"network", "poison", "engine.net", "engine.transport"}
	permsDOM  = []string{"dom", "engine.dom", "engine.layout"}
	permsCSS  = []string{"css", "ui", "engine.css", "engine.layout", "engine.ui"}
	permsDL   = []string{"engine.displaylist", "engine.layout", "engine.ui"}
	permsPage = []string{"ui", "engine.ui"}
)

// stripCorePerm removes the "core" permission. A non-empty list that becomes
// empty is replaced by an inert marker, since an empty list grants everything.
func stripCorePerm(perms []string) []string {
	if len(perms) == 0 {
		return perms
	}
	out := make([]string, 0, len(perms))
	for _, p := range perms {
		if p != PermCore {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = append(out, "none")
	}
	return out
}

func addCorePerm(perms []string) []string {
	for _, p := range perms {
		if p == PermCore {
			return perms
		}
	}
	return append(append([]string(nil), perms...), PermCore)
}

// compileMatches compiles match globs.
func compileMatches(matches []string) []*GlobPattern {
	out := make([]*GlobPattern, 0, len(matches))
	for _, m := range matches {
		out = append(out, CompileGlob(m))
	}
	return out
}

func matchAny(globs []*GlobPattern, url string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, g := range globs {
		if g.Match(url) {
			return true
		}
	}
	return false
}
