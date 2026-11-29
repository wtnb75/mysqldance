//go:build gitleaks_default

package scan

import _ "embed"

// defaultRulesData is the standard gitleaks.toml, fetched at a pinned version
// and checked against a pinned SHA-256 by scripts/fetch-gitleaks-config.sh
// (`task fetch:gitleaks-config`). The file is not kept in the repository, so a
// build with this tag needs it fetched first.
//
//go:embed gitleaks/gitleaks.toml
var defaultRulesData []byte

const defaultRulesBuilt = true
