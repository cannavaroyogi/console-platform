// Package webui embeds the static Next.js export (copied into dist/ at build time).
package webui

import "embed"

//go:embed all:dist
var FS embed.FS
