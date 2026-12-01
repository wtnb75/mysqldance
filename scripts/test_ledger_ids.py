import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).parent))
import ledger_ids  # noqa: E402


def test_no_duplicates():
    text = "## R-001 a\n\n## R-002 b\n\n## R-B149-1 c\n\n## R-D20261201-1 d\n"
    assert ledger_ids.find_duplicates(text) == []


def test_duplicate_legacy_id():
    text = "## R-299 a\n- x\n\n## R-300 b\n\n## R-299 c\n"
    assert ledger_ids.find_duplicates(text) == [("R-299", [1, 6])]


def test_duplicate_new_id():
    text = "## R-B148-1 a\n\n## R-B148-1 b\n"
    assert ledger_ids.find_duplicates(text) == [("R-B148-1", [1, 3])]


def test_different_branch_numbers_are_distinct():
    text = "## R-B148-1 a\n\n## R-B148-2 b\n\n## R-B14-81 c\n"
    assert ledger_ids.find_duplicates(text) == []


def test_ignores_code_fence_and_non_headings():
    text = "```markdown\n## R-NNN sample\n## R-NNN sample\n```\n\nR-001 in prose\nR-001 again\n"
    assert ledger_ids.find_duplicates(text) == []


def test_ids_in_a_fence_do_not_count_even_when_well_formed():
    text = "```\n## R-001 a\n```\n\n## R-001 b\n"
    assert ledger_ids.find_duplicates(text) == []


def test_main_exit_codes(tmp_path, capsys):
    ok = tmp_path / "ok.md"
    ok.write_text("## R-001 a\n## R-002 b\n")
    bad = tmp_path / "bad.md"
    bad.write_text("## R-001 a\n## R-001 b\n")
    assert ledger_ids.main([str(ok)]) == 0
    assert ledger_ids.main([str(bad)]) == 1
    assert "R-001" in capsys.readouterr().err
