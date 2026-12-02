// Package builtinmods embeds Cobalt's built-in mods.
package builtinmods

import "embed"

// FS contains the built-in mod directories.
//
//go:embed ublock-origin data-poisoning cobalt-reader
var FS embed.FS
