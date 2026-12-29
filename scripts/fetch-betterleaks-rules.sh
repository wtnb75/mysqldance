#!/bin/sh
# Fetches the rule test inputs of betterleaks v2.0.3 from the source tarball
# of the pinned tag (MIT licensed, not kept in this repository) into
# internal/scan/betterleaks/tests.json. The scan tests read those inputs to
# compare their findings with the expected findings of the same betterleaks
# version (scripts/gen-betterleaks-expectations.py).
#
# The version and the SHA-256 of the source tarball are pinned in Taskfile.yml
# (BETTERLEAKS_VERSION and BETTERLEAKS_RULES_SHA256). `task
# fetch:betterleaks-rules` passes them in the environment; CI runs this script
# without task, so it reads the same two lines from Taskfile.yml when they are
# not set.
#
# To move to a new version: change BETTERLEAKS_VERSION and
# BETTERLEAKS_RULES_SHA256 in Taskfile.yml (the SHA-256 is that of
# https://github.com/betterleaks/betterleaks/archive/refs/tags/<tag>.tar.gz),
# regenerate internal/scan/betterleaks/expected.json with the new betterleaks
# binary (see scripts/gen-betterleaks-expectations.py), and run `task check`.
# A tarball that does not match the SHA-256 is removed and the script fails, so
# a changed upstream source never reaches the tests unnoticed.
set -eu

cd "$(dirname "$0")/.."

pinned() {
  sed -n "s/^  $1: '{{\.$1 | default \"\\([^\"]*\\)\"}}'\$/\\1/p" Taskfile.yml
}

# One of the two is the pin of the other: a version of one run needs its own SHA-256.
if [ -n "${BETTERLEAKS_VERSION:-}" ] && [ -z "${BETTERLEAKS_RULES_SHA256:-}" ] && [ "$BETTERLEAKS_VERSION" != "$(pinned BETTERLEAKS_VERSION)" ]; then
  echo "fetch-betterleaks-rules: BETTERLEAKS_VERSION is set to a version other than the pinned one; set BETTERLEAKS_RULES_SHA256 for it too" >&2
  exit 1
fi

version="${BETTERLEAKS_VERSION:-$(pinned BETTERLEAKS_VERSION)}"
want="${BETTERLEAKS_RULES_SHA256:-$(pinned BETTERLEAKS_RULES_SHA256)}"
if [ -z "$version" ] || [ -z "$want" ]; then
  echo "fetch-betterleaks-rules: BETTERLEAKS_VERSION and BETTERLEAKS_RULES_SHA256 are not set, and Taskfile.yml has no line '  BETTERLEAKS_VERSION: ...default \"...\"' / '  BETTERLEAKS_RULES_SHA256: ...' to read them from" >&2
  exit 1
fi

dest=internal/scan/betterleaks/tests.json
stamp="$dest.version"

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

# Already fetched, from the pinned version and source, and not empty.
if [ -s "$dest" ] && [ -f "$stamp" ] && [ "$(cat "$stamp")" = "$version $want" ]; then
  exit 0
fi

work=$(mktemp -d)
cleanup() {
  rm -rf "$work"
  rm -f "$dest.tmp" "$stamp.tmp"
}
trap cleanup EXIT HUP INT TERM

curl -fsSL --retry 3 --retry-all-errors --connect-timeout 20 --max-time 120 -o "$work/source.tar.gz" "https://github.com/betterleaks/betterleaks/archive/refs/tags/$version.tar.gz"
got="$(sha256 "$work/source.tar.gz")"
if [ "$got" != "$want" ]; then
  echo "fetch-betterleaks-rules: betterleaks $version source has SHA-256 $got, want $want (update BETTERLEAKS_RULES_SHA256 in Taskfile.yml if the version was changed on purpose)" >&2
  exit 1
fi

tar -xzf "$work/source.tar.gz" -C "$work"
src="$work/betterleaks-${version#v}"
if [ ! -d "$src" ]; then
  echo "fetch-betterleaks-rules: the source tarball has no directory betterleaks-${version#v}" >&2
  exit 1
fi
mkdir -p "$src/cmd/exportruletests"
cat > "$src/cmd/exportruletests/main.go" <<'GO'
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/betterleaks/betterleaks/v2/internal/rulebuilder"
	_ "github.com/betterleaks/betterleaks/v2/rules"
)

type ruleTest struct {
	RuleID     string            `json:"rule_id"`
	Name       string            `json:"name"`
	Mode       string            `json:"mode,omitempty"`
	Input      string            `json:"input"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type file struct {
	Version string     `json:"version"`
	Tests   []ruleTest `json:"tests"`
}

func main() {
	cfg, err := rulebuilder.Config()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out := file{Version: os.Getenv("BETTERLEAKS_VERSION")}
	for _, r := range cfg.Rules {
		for _, t := range r.Tests {
			rt := ruleTest{RuleID: r.ID, Name: t.Name, Mode: t.Mode, Input: t.Input}
			if len(t.Attributes) > 0 {
				rt.Attributes = t.Attributes
			}
			out.Tests = append(out.Tests, rt)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
GO

mkdir -p "$(dirname "$dest")"
(cd "$src" && BETTERLEAKS_VERSION="$version" go run ./cmd/exportruletests) > "$dest.tmp"
if [ ! -s "$dest.tmp" ]; then
  echo "fetch-betterleaks-rules: exporting the rule tests produced no output" >&2
  exit 1
fi
mv "$dest.tmp" "$dest"
printf '%s %s\n' "$version" "$want" > "$stamp.tmp"
mv "$stamp.tmp" "$stamp"
