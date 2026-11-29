import pathlib
import sys

import pytest

sys.path.insert(0, str(pathlib.Path(__file__).parent))
import backlog_done  # noqa: E402

BACKLOG = """# Backlog

## B-120 [ready|P3] third
- 概要: c
- 受け入れ条件:
  - [ ] one
  - [x] two

## B-121 [todo|P3] not ready
- 受け入れ条件:
  - [ ] x

# Done

## B-100 [done|P2] first
## B-130 [done|P2] last
"""

DONE = """# Backlog: done items

intro

## B-100 [done|P2] first
- 概要: a
- 受け入れ条件:
  - [x] a

## B-130 [done|P2] last
- 概要: z
- 受け入れ条件:
  - [x] z
"""


def test_inserts_in_id_order_in_both_files():
    b, d = backlog_done.mark_done(BACKLOG, DONE, "B-120", mark_all=True)
    assert b == """# Backlog

## B-121 [todo|P3] not ready
- 受け入れ条件:
  - [ ] x

# Done

## B-100 [done|P2] first
## B-120 [done|P3] third
## B-130 [done|P2] last
"""
    assert d == """# Backlog: done items

intro

## B-100 [done|P2] first
- 概要: a
- 受け入れ条件:
  - [x] a

## B-120 [done|P3] third
- 概要: c
- 受け入れ条件:
  - [x] one
  - [x] two

## B-130 [done|P2] last
- 概要: z
- 受け入れ条件:
  - [x] z
"""


def test_appends_when_it_is_the_largest_id():
    backlog = BACKLOG.replace("B-120", "B-140")
    b, d = backlog_done.mark_done(backlog, DONE, "B-140", note="n", mark_all=True)
    assert b.endswith("## B-130 [done|P2] last\n## B-140 [done|P3] third\n")
    assert d.endswith("  - [x] z\n\n## B-140 [done|P3] third\n- 概要: c\n- 受け入れ条件:\n  - [x] one\n  - [x] two\n- 結果: n\n")


def test_heading_only_done_section_and_last_block():
    backlog = "# Backlog\n\n## B-005 [ready|P1] t\n- 受け入れ条件:\n  - [ ] a\n\n# Done\n"
    b, d = backlog_done.mark_done(backlog, "# Backlog: done items\n", "B-005", mark_all=True)
    assert b == "# Backlog\n\n# Done\n## B-005 [done|P1] t\n"
    assert d == "# Backlog: done items\n\n## B-005 [done|P1] t\n- 受け入れ条件:\n  - [x] a\n"


def test_numeric_not_lexical_order():
    done = "## B-99 [done|P3] a\n- x\n"
    backlog = "# Backlog\n\n## B-100 [ready|P3] b\n- x\n\n# Done\n\n## B-99 [done|P3] a\n"
    b, d = backlog_done.mark_done(backlog, done, "B-100", mark_all=True)
    assert b.endswith("## B-99 [done|P3] a\n## B-100 [done|P3] b\n")
    assert d.index("## B-99 ") < d.index("## B-100 ")


@pytest.mark.parametrize(
    "item, msg",
    [("B-121", "not ready"), ("B-999", "not in"), ("B-100", "not in")],
)
def test_refuses(item, msg):
    with pytest.raises(SystemExit, match=msg):
        backlog_done.mark_done(BACKLOG, DONE, item)


def test_refuses_an_unchecked_condition_without_all():
    with pytest.raises(SystemExit, match=r"1 unchecked condition\(s\)[\s\S]*- \[ \] one"):
        backlog_done.mark_done(BACKLOG, DONE, "B-120")


def test_without_all_accepts_a_block_that_is_all_checked():
    backlog = BACKLOG.replace("  - [ ] one", "  - [x] one")
    b, d = backlog_done.mark_done(backlog, DONE, "B-120")
    assert "## B-120 [done|P3] third" in b
    assert "  - [x] one\n  - [x] two" in d


def test_all_marks_only_checkbox_lines_at_the_line_start():
    backlog = (
        "# Backlog\n\n## B-001 [ready|P3] t\n- 仕様:\n  - 例: `- [ ]` と書く\n- 受け入れ条件:\n"
        "  - [ ] a\n  - [X] b\n    - [ ] nested\n\t- [ ] tab\n* [ ] star\n\n# Done\n"
    )
    _, d = backlog_done.mark_done(backlog, "# d\n", "B-001", mark_all=True)
    assert "  - 例: `- [ ]` と書く" in d
    assert "  - [x] a\n  - [X] b\n    - [x] nested\n\t- [x] tab\n* [ ] star" in d


def test_refuses_when_already_recorded():
    done = DONE + "\n## B-120 [done|P3] dup\n- x\n"
    with pytest.raises(SystemExit, match="already"):
        backlog_done.mark_done(BACKLOG, done, "B-120")
