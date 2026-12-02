// Package builtinmods embeds Cobalt's built-in mods.
package builtinmods

import "embed"

// FS contains the built-in mod directories.
//
//go:embed ublock-origin data-poisoning clean-links cobalt-reader youtube-native
var FS embed.FS
