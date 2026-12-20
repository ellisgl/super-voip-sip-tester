// Package frontend embeds the built UI (frontend/dist, produced by `bun run build`).
package frontend

import "embed"

//go:embed all:dist
var Assets embed.FS
