//go:build prod_obf

package bidahub

import "embed"

const isProdObf = true
const staticEmbedPrefix = "static_dist/"

// StaticFS embeds the Mức 2 obfuscated SCADA Dual-Canvas SPA and Shop Owner Portal assets.
//
//go:embed static_dist/*
var StaticFS embed.FS
