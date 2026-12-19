// Package img embeds the wizard's application mark.
package img

import _ "embed"

// Icon is the PNG used by the desktop window and header.
//
//go:embed dvsplit-icon-256.png
var Icon []byte
