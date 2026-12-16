//go:build !prod_obf

package bidahub

import "embed"

const isProdObf = false
const staticEmbedPrefix = "static/"

// StaticFS embeds the SCADA Dual-Canvas SPA and Shop Owner Portal assets.
//
//go:embed static/*
var StaticFS embed.FS
