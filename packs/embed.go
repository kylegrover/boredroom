// Package packs embeds the content packs built into the binary.
package packs

import "embed"

// FS holds one folder per built-in pack.
//
//go:embed all:me all:world-flags all:world-map all:hangul all:spanish-a2
var FS embed.FS
