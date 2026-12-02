package mod

import "github.com/cinderflaer/cobalt/internal/types"

// NativeMod is a compiled-in Go extension with zero JS overhead.
type NativeMod struct {
	ID               string
	Name             string
	Version          string
	Author           string
	Description      string
	EnabledByDefault bool
	Permissions      []string
	Matches          []string
	CSS              string
	OnRequest        func(*types.ModHookContext) error
	OnResponse       func(*types.ModHookContext) error
	OnDOM            func(*types.ModHookContext) error
}
