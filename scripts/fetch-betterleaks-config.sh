#!/bin/sh
# Fetches the betterleaks default configuration (MIT licensed, not kept in this
# repository) into internal/scan/betterleaks/betterleaks.toml, where the scan
# tests read it and the betterleaks_default build embeds it, and checks it
# against a pinned SHA-256.
#
# The version and the SHA-256 are pinned in Taskfile.yml (BETTERLEAKS_VERSION
# and BETTERLEAKS_SHA256). `task fetch:betterleaks-config` passes them in the
# environment; CI runs this script without task, so it reads the same two lines
# from Taskfile.yml when they are not set.
#
# To move to a new version: change both vars in Taskfile.yml (the SHA-256 is
# that of config/betterleaks.toml at the tag), the version in
# THIRD_PARTY_LICENSES, and run the script. A file that does not match the
# SHA-256 is removed and the script fails, so a changed upstream file never
# reaches a build unnoticed.
set -eu

cd "$(dirname "$0")/.."

pinned() {
  sed -n "s/^  $1: '{{\.$1 | default \"\\([^\"]*\\)\"}}'\$/\\1/p" Taskfile.yml
}

# One of the two is the pin of the other: a version of one run needs its own SHA-256.
if [ -n "${BETTERLEAKS_VERSION:-}" ] && [ -z "${BETTERLEAKS_SHA256:-}" ] && [ "$BETTERLEAKS_VERSION" != "$(pinned BETTERLEAKS_VERSION)" ]; then
  echo "fetch-betterleaks-config: BETTERLEAKS_VERSION is set to a version other than the pinned one; set BETTERLEAKS_SHA256 for it too" >&2
  exit 1
fi

version="${BETTERLEAKS_VERSION:-$(pinned BETTERLEAKS_VERSION)}"
want="${BETTERLEAKS_SHA256:-$(pinned BETTERLEAKS_SHA256)}"
if [ -z "$version" ] || [ -z "$want" ]; then
  echo "fetch-betterleaks-config: BETTERLEAKS_VERSION and BETTERLEAKS_SHA256 are not set, and Taskfile.yml has no line '  BETTERLEAKS_VERSION: ...default \"...\"' / '  BETTERLEAKS_SHA256: ...' to read them from" >&2
  exit 1
fi

dest=internal/scan/betterleaks/betterleaks.toml

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

# Already fetched, and the pinned one: nothing to do.
if [ -s "$dest" ] && [ "$(sha256 "$dest")" = "$want" ]; then
  exit 0
fi

mkdir -p "$(dirname "$dest")"
curl -fsSL --retry 3 --retry-all-errors --connect-timeout 20 --max-time 120 -o "$dest.tmp" "https://raw.githubusercontent.com/betterleaks/betterleaks/$version/config/betterleaks.toml"
got="$(sha256 "$dest.tmp")"
if [ "$got" != "$want" ]; then
  rm -f "$dest.tmp"
  echo "fetch-betterleaks-config: betterleaks.toml $version has SHA-256 $got, want $want (update BETTERLEAKS_SHA256 in Taskfile.yml if the version was changed on purpose)" >&2
  exit 1
fi
mv "$dest.tmp" "$dest"
