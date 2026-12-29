#!/usr/bin/env python3
"""Generate internal/scan/betterleaks/expected.json from betterleaks itself (B-298).

The file holds, for every rule test input of betterleaks v2.0.3 (extracted by
scripts/fetch-betterleaks-rules.sh into internal/scan/betterleaks/tests.json),
the findings that betterleaks v2.0.3 reports for that input with its default
configuration, reduced the way internal/scan imports it. Each finding stores
the rule id and the SHA-256 of its secret value (not the value itself, so the
committed file carries no secret-shaped text):
  - the top-level prefilter is dropped (mysqldance does not skip files by path);
  - rule path keys and the path-only rule are dropped (mysqldance applies the
    regex to every column and leaves out the path-only rule);
  - decoding is disabled (--max-decode-depth=0) and allow markers are disabled
    (--no-allow-signatures), as mysqldance has neither.
Every other rule key of the default configuration that decides a detection is
kept: filter, components, specificity, skipReport and valueGroup.

The betterleaks binary at the pinned version (BETTERLEAKS_VERSION in
Taskfile.yml) must be on PATH. Run this script after scripts/
fetch-betterleaks-rules.sh, then commit the result:

    scripts/fetch-betterleaks-rules.sh
    scripts/gen-betterleaks-expectations.py

The test that compares mysqldance with this file runs without betterleaks. Any
difference that is not listed with a reason in internal/scan/betterleaks_compare_test.go
fails the test.
"""

import hashlib
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import tomllib


ROOT = pathlib.Path(__file__).resolve().parent.parent
TESTS = ROOT / "internal" / "scan" / "betterleaks" / "tests.json"
OUT = ROOT / "internal" / "scan" / "betterleaks" / "expected.json"


def pinned_version():
    text = (ROOT / "Taskfile.yml").read_text(encoding="utf-8")
    m = re.search(r"^  BETTERLEAKS_VERSION: '\{\{\.BETTERLEAKS_VERSION \| default \"([^\"]+)\"\}\}'$", text, re.M)
    if not m:
        raise SystemExit("BETTERLEAKS_VERSION is not pinned in Taskfile.yml")
    return m.group(1)


def toml_string(value):
    # JSON basic-string escapes are valid in a TOML basic string; non-ASCII
    # stays as UTF-8 (TOML allows it raw).
    return json.dumps(value, ensure_ascii=False)


def reduced_config(source):
    cfg = tomllib.loads(source)
    out = []
    if cfg.get("filter"):
        out.append("filter = " + toml_string(cfg["filter"]))
    for r in cfg.get("rules", []):
        if not r.get("regex"):
            # The path-only rule (pkcs12-file) has no regex; mysqldance leaves
            # it out too.
            continue
        out.append("")
        out.append("[[rules]]")
        out.append("id = " + toml_string(r["id"]))
        out.append("regex = " + toml_string(r["regex"]))
        if r.get("keywords"):
            out.append("keywords = [" + ", ".join(toml_string(k) for k in r["keywords"]) + "]")
        if r.get("valueGroup"):
            out.append("valueGroup = " + str(r["valueGroup"]))
        if r.get("specificity"):
            out.append("specificity = " + str(r["specificity"]))
        if r.get("skipReport"):
            out.append("skipReport = true")
        if r.get("filter"):
            out.append("filter = " + toml_string(r["filter"]))
        if r.get("components"):
            parts = []
            for c in r["components"]:
                fields = ["id = " + toml_string(c["id"])]
                if c.get("optional"):
                    fields.append("optional = true")
                if c.get("within"):
                    fields.append("within = " + toml_string(c["within"]))
                parts.append("{ " + ", ".join(fields) + " }")
            out.append("components = [" + ", ".join(parts) + "]")
    return "\n".join(out) + "\n"


def main():
    version = pinned_version()
    binary = shutil.which("betterleaks")
    if not binary:
        raise SystemExit("betterleaks is not on PATH; install " + version + " to regenerate the expectations")
    got = subprocess.run([binary, "version"], check=True, capture_output=True, text=True).stdout.strip()
    if got != version.lstrip("v"):
        raise SystemExit(f"betterleaks version is {got}, want {version.lstrip('v')} (pinned in Taskfile.yml)")
    if not TESTS.exists():
        raise SystemExit(f"{TESTS.relative_to(ROOT)} is missing; run scripts/fetch-betterleaks-rules.sh first")
    data = json.loads(TESTS.read_text(encoding="utf-8"))
    tests = data["tests"]

    resolved = subprocess.run([binary, "config", "show", "toml"], check=True, capture_output=True, text=True).stdout
    config_text = reduced_config(resolved)

    with tempfile.TemporaryDirectory(prefix="blcases.") as tmp:
        tmp_path = pathlib.Path(tmp)
        cfg_path = tmp_path / "reduced.toml"
        cfg_path.write_text(config_text, encoding="utf-8")
        cases = tmp_path / "cases"
        cases.mkdir()
        for i, t in enumerate(tests):
            (cases / f"case-{i:05d}").write_text(t["input"], encoding="utf-8")
        proc = subprocess.run(
            [
                binary,
                "fs",
                "--no-banner",
                "--jsonl",
                "--max-decode-depth=0",
                "--no-allow-signatures",
                "--exit-code=0",
                "-l",
                "error",
                "-c",
                str(cfg_path),
                str(cases),
            ],
            capture_output=True,
            text=True,
        )
        if proc.returncode != 0:
            sys.stderr.write(proc.stderr)
            raise SystemExit(f"betterleaks fs failed with exit status {proc.returncode}")

    by_index = {}
    for line in proc.stdout.splitlines():
        if not line.strip():
            continue
        obj = json.loads(line)
        finding = obj.get("finding")
        if not finding:
            continue
        path = finding["location"]["path"]
        name = pathlib.PurePath(path).name
        if not name.startswith("case-"):
            raise SystemExit(f"unexpected finding path {path!r}")
        idx = int(name[len("case-"):])
        value = finding["match"].get("value", "")
        by_index.setdefault(idx, []).append({
            "rule_id": finding["rule_id"],
            "value_sha256": hashlib.sha256(value.encode("utf-8")).hexdigest(),
        })

    cases_out = {}
    for i, t in enumerate(tests):
        findings = by_index.get(i)
        if not findings:
            continue
        key = f"{t['rule_id']}/{t['name']}"
        if key in cases_out:
            raise SystemExit(f"duplicate rule test name {key!r}")
        findings.sort(key=lambda f: (f["rule_id"], f["value_sha256"]))
        cases_out[key] = findings

    result = {
        "betterleaks_version": version,
        "generated_by": "scripts/gen-betterleaks-expectations.py",
        "source": "internal/scan/betterleaks/tests.json (scripts/fetch-betterleaks-rules.sh)",
        "betterleaks_command": "betterleaks fs --no-banner --jsonl --max-decode-depth=0 --no-allow-signatures --exit-code=0 -l error -c <reduced default config> <cases>",
        "cases": dict(sorted(cases_out.items())),
    }
    OUT.parent.mkdir(parents=True, exist_ok=True)
    text = json.dumps(result, ensure_ascii=False, sort_keys=True, indent=1) + "\n"
    OUT.write_text(text, encoding="utf-8")
    print(f"wrote {OUT.relative_to(ROOT)} ({len(cases_out)} cases with findings, {len(text)} bytes)")


if __name__ == "__main__":
    main()
