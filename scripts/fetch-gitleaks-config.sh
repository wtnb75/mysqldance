#!/bin/sh
# Fetches the standard gitleaks.toml (MIT licensed, not kept in this repository)
# into internal/scan/gitleaks/gitleaks.toml, where the scan tests read it and
# the gitleaks_default build embeds it, and checks it against a pinned SHA-256.
#
# The version and the SHA-256 are pinned in Taskfile.yml (GITLEAKS_VERSION and
# GITLEAKS_SHA256). `task fetch:gitleaks-config` passes them in the environment;
# CI and GoReleaser run this script without task, so it reads the same two
# lines from Taskfile.yml when they are not set.
#
# To move to a new version: change both vars in Taskfile.yml (the SHA-256 is
# that of config/gitleaks.toml at the tag), the version in THIRD_PARTY_LICENSES,
# and run the script. A file that does not match the SHA-256 is removed and the
# script fails, so a changed upstream file never reaches a build unnoticed.
set -eu

cd "$(dirname "$0")/.."

pinned() {
  sed -n "s/^  $1: '{{\.$1 | default \"\\([^\"]*\\)\"}}'\$/\\1/p" Taskfile.yml
}

# One of the two is the pin of the other: a version of one run needs its own SHA-256.
if [ -n "${GITLEAKS_VERSION:-}" ] && [ -z "${GITLEAKS_SHA256:-}" ] && [ "$GITLEAKS_VERSION" != "$(pinned GITLEAKS_VERSION)" ]; then
  echo "fetch-gitleaks-config: GITLEAKS_VERSION is set to a version other than the pinned one; set GITLEAKS_SHA256 for it too" >&2
  exit 1
fi

version="${GITLEAKS_VERSION:-$(pinned GITLEAKS_VERSION)}"
want="${GITLEAKS_SHA256:-$(pinned GITLEAKS_SHA256)}"
if [ -z "$version" ] || [ -z "$want" ]; then
  echo "fetch-gitleaks-config: GITLEAKS_VERSION and GITLEAKS_SHA256 are not set, and Taskfile.yml has no line '  GITLEAKS_VERSION: ...default \"...\"' / '  GITLEAKS_SHA256: ...' to read them from" >&2
  exit 1
fi

dest=internal/scan/gitleaks/gitleaks.toml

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
curl -fsSL --retry 3 --retry-all-errors --connect-timeout 20 --max-time 120 -o "$dest.tmp" "https://raw.githubusercontent.com/gitleaks/gitleaks/$version/config/gitleaks.toml"
got="$(sha256 "$dest.tmp")"
if [ "$got" != "$want" ]; then
  rm -f "$dest.tmp"
  echo "fetch-gitleaks-config: gitleaks.toml $version has SHA-256 $got, want $want (update GITLEAKS_SHA256 in Taskfile.yml if the version was changed on purpose)" >&2
  exit 1
fi
mv "$dest.tmp" "$dest"
