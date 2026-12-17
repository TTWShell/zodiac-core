// Package skills embeds bundled ZodiacCore Agent Skills.
package skills

import "embed"

// Files contains bundled Agent Skills rooted at each skill's directory name
// (for example, "zodiac-check/SKILL.md").
//
//go:embed zodiac-check zodiac-docs
var Files embed.FS
