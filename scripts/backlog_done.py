#!/usr/bin/env python3
"""Mark a backlog item done: BACKLOG.md and docs/backlog-done.md.

Moves the block of ID from the "# Backlog" section of BACKLOG.md to
docs/backlog-done.md, and leaves its heading line in the "# Done" section. Both
go in ascending ID order. The heading becomes [done|Pn] and every "- [ ]" in
the block becomes "- [x]" when --all is given.

An item with an unchecked "- [ ]" is refused unless --all is given.

Usage: backlog_done.py B-NNN [--all] [--note TEXT] [--backlog FILE] [--done-file FILE]
Format: see .claude/skills/mgmt-backlog/SKILL.md
"""

import argparse
import re
import sys

HEADING = re.compile(r"^## (B-(\d+)) \[(\w+)\|(P\d)\] ")


def split_sections(lines):
    """Return the index of the line "# Done", or len(lines) if there is none."""
    for i, line in enumerate(lines):
        if line.rstrip() == "# Done":
            return i
    return len(lines)


def find_block(lines, item, end):
    """Return (start, stop) of the block of item in lines[:end]; stop is exclusive and
    includes the blank line after the block."""
    start = next((i for i in range(end) if HEADING.match(lines[i]) and HEADING.match(lines[i]).group(1) == item), None)
    if start is None:
        raise SystemExit(f"{item} is not in the '# Backlog' section")
    stop = start + 1
    while stop < end and not lines[stop].startswith("## "):
        stop += 1
    return start, stop


def id_num(line):
    m = HEADING.match(line)
    return int(m.group(2)) if m else None


def insert_position(lines, lo, hi, num):
    """Index in lines[lo:hi] before which a block of number num goes: before the first
    heading with a larger number, else after the last line that belongs to the range."""
    for i in range(lo, hi):
        n = id_num(lines[i])
        if n is not None and n > num:
            return i
    return hi


UNCHECKED = re.compile(r"^(\s*- )\[ \]")


def mark_done(backlog, done, item, note=None, mark_all=False):
    """Return the new texts of BACKLOG.md and docs/backlog-done.md.

    A block with an unchecked "- [ ]" is refused unless mark_all is set: then they
    all become "- [x]". Without it the caller ticks the conditions that hold first,
    so that one that does not hold cannot be recorded as met by accident."""
    b = backlog.split("\n")
    d = done.split("\n")
    done_at = split_sections(b)
    start, stop = find_block(b, item, done_at)
    block = b[start:stop]
    m = HEADING.match(block[0])
    num, status = int(m.group(2)), m.group(3)
    if status != "ready":
        raise SystemExit(f"{item} is {status}, not ready")
    if any(id_num(x) == num for x in d if x.startswith("## ")) or any(id_num(x) == num for x in b[done_at:]):
        raise SystemExit(f"{item} is already in the Done records")
    open_lines = [x.strip() for x in block if UNCHECKED.match(x)]
    if open_lines and not mark_all:
        raise SystemExit(
            f"{item} has {len(open_lines)} unchecked condition(s); tick the ones that hold, "
            "or pass --all when all of them hold:\n  " + "\n  ".join(open_lines)
        )
    block[0] = block[0].replace("[ready|", "[done|", 1)
    block = [UNCHECKED.sub(r"\1[x]", x) for x in block]
    while block and block[-1] == "":
        block.pop()
    if note:
        block.append(f"- 結果: {note}")
    heading = block[0]

    # BACKLOG.md: drop the block, then add the heading to "# Done".
    del b[start:stop]
    done_at -= stop - start
    end = len(b)
    while end > done_at + 1 and b[end - 1] == "":
        end -= 1
    pos = insert_position(b, done_at + 1, end, num)
    b.insert(pos, heading)

    # docs/backlog-done.md: the block and one blank line before the next block.
    while d and d[-1] == "":
        d.pop()
    pos = insert_position(d, 0, len(d), num)
    if pos == len(d):
        d += [""] + block
    else:
        d[pos:pos] = block + [""]
    return "\n".join(b), "\n".join(d) + "\n"


def main():
    p = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    p.add_argument("item", help="B-NNN")
    p.add_argument("--all", action="store_true", dest="mark_all",
                   help="mark every unchecked condition [x] (use only when all of them hold)")
    p.add_argument("--note", help="a line '- 結果: ...' added to the block")
    p.add_argument("--backlog", default="BACKLOG.md")
    p.add_argument("--done-file", default="docs/backlog-done.md")
    a = p.parse_args()
    if not re.fullmatch(r"B-\d+", a.item):
        p.error("item must look like B-NNN")
    with open(a.backlog, encoding="utf-8") as f:
        backlog = f.read()
    with open(a.done_file, encoding="utf-8") as f:
        done = f.read()
    new_backlog, new_done = mark_done(backlog, done, a.item, a.note, a.mark_all)
    with open(a.backlog, "w", encoding="utf-8") as f:
        f.write(new_backlog)
    with open(a.done_file, "w", encoding="utf-8") as f:
        f.write(new_done)
    print(f"{a.item}: moved to Done ({a.backlog}, {a.done_file})")


if __name__ == "__main__":
    sys.exit(main())
