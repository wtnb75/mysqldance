#!/usr/bin/env python3
"""Fail when docs/review-decisions.md has two entries with the same ID.

An entry heading is "## R-NNN ..." (legacy), "## R-B149-1 ..." (backlog item
plus branch number) or "## R-D20261201-1 ..." (date plus branch number).
Headings inside a code fence (the format sample at the top) are ignored.

Parallel PRs can add the same ID without a git conflict, so this runs in
`task check` and fails on main right after such a merge.

Usage: ledger_ids.py [FILE]   (default: docs/review-decisions.md)
Format: see the top of docs/review-decisions.md
"""

import re
import sys

HEADING = re.compile(r"^## (R-(?:\d+|[BD]\d+-\d+))(?:\s|$)")


def find_duplicates(text):
    """Return [(id, [line numbers])] for every ID that appears more than once."""
    seen = {}
    in_fence = False
    for n, line in enumerate(text.splitlines(), start=1):
        if line.startswith("```"):
            in_fence = not in_fence
            continue
        if in_fence:
            continue
        m = HEADING.match(line)
        if m:
            seen.setdefault(m.group(1), []).append(n)
    return [(i, lines) for i, lines in seen.items() if len(lines) > 1]


def main(argv):
    path = argv[0] if argv else "docs/review-decisions.md"
    with open(path, encoding="utf-8") as f:
        dups = find_duplicates(f.read())
    for rid, lines in dups:
        where = ", ".join(str(n) for n in lines)
        print(f"{path}: duplicate ID {rid} at lines {where}", file=sys.stderr)
    return 1 if dups else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
