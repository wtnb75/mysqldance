//go:build betterleaks_default

package scan

import _ "embed"

// betterleaksData is the betterleaks default configuration, fetched at a
// pinned version and checked against a pinned SHA-256 by
// scripts/fetch-betterleaks-config.sh (`task fetch:betterleaks-config`). The
// file is not kept in the repository, so a build with this tag needs it
// fetched first.
//
//go:embed betterleaks/betterleaks.toml
var betterleaksData []byte

const betterleaksBuilt = true
