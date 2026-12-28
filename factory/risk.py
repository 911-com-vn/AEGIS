#!/usr/bin/env python3
"""
AEGIS Deterministic Tamper-Proof Risk Sorter (factory/risk.py)

Intended to be executed from the trusted base branch so an agent cannot edit
this script in its own PR to downgrade its risk classification:

    git show origin/main:factory/risk.py | python3 - --base origin/main --head HEAD

Exit code is always 0 on valid classification (outputs JSON to stdout).
"""

import argparse
import json
import re
import subprocess
import sys

HIGH_RISK_LINE_LIMIT = 400

LOW_RISK_EXTENSIONS = (
    ".md",
    ".txt",
    ".css",
    ".scss",
    ".svg",
    ".png",
    ".jpg",
    ".jpeg",
    ".webp",
)

SENSITIVE_PATH_PATTERNS = (
    re.compile(r"(^|/)auth(/|$|\.)", re.IGNORECASE),
    re.compile(r"(^|/)pay(ment|ments)?(/|$|\.)", re.IGNORECASE),
    re.compile(r"(^|/)billing(/|$|\.)", re.IGNORECASE),
    re.compile(r"(^|/)db/migrations/", re.IGNORECASE),
    re.compile(r"(^|/)migrations/", re.IGNORECASE),
    re.compile(r"secret", re.IGNORECASE),
    re.compile(r"(^|/)\.github/", re.IGNORECASE),
    re.compile(r"(^|/)factory/risk\.py$", re.IGNORECASE),
    re.compile(r"(^|/)policy_gate\.go$", re.IGNORECASE),
    re.compile(r"(^|/)decision_auth\.go$", re.IGNORECASE),
    re.compile(r"(^|/)principal_tokens\.go$", re.IGNORECASE),
    re.compile(r"(^|/)vault_broker\.go$", re.IGNORECASE),
)

TEST_PATH_PATTERNS = (
    re.compile(r"(^|/)tests?/", re.IGNORECASE),
    re.compile(r"(^|/)test-fixtures/", re.IGNORECASE),
    re.compile(r"_test\.go$", re.IGNORECASE),
    re.compile(r"\.(test|spec)\.[cm]?[jt]sx?$", re.IGNORECASE),
    re.compile(r"_test\.py$", re.IGNORECASE),
)


def is_test_path(path: str) -> bool:
    norm = path.replace("\\", "/")
    return any(p.search(norm) for p in TEST_PATH_PATTERNS)


def is_sensitive_path(path: str) -> bool:
    norm = path.replace("\\", "/")
    return any(p.search(norm) for p in SENSITIVE_PATH_PATTERNS)


def is_low_risk_path(path: str) -> bool:
    norm = path.replace("\\", "/").lower()
    if is_sensitive_path(norm):
        return False
    return norm.endswith(LOW_RISK_EXTENSIONS)


def parse_numstat(text: str):
    entries = []
    for line in text.splitlines():
        line = line.strip()
        if not line:
            continue
        parts = line.split("\t")
        if len(parts) < 3:
            continue
        add_s, del_s, path = parts[0], parts[1], parts[2]
        added = 0 if add_s == "-" else int(add_s)
        deleted = 0 if del_s == "-" else int(del_s)
        entries.append({"path": path, "added": added, "deleted": deleted})
    return entries


def classify_entries(entries, max_lines: int = HIGH_RISK_LINE_LIMIT):
    added_lines = sum(e["added"] for e in entries)
    deleted_lines = sum(e["deleted"] for e in entries)
    total_lines = added_lines + deleted_lines
    deleted_test_lines = sum(e["deleted"] for e in entries if is_test_path(e["path"]))

    reasons = []
    sensitive_files = [e["path"] for e in entries if is_sensitive_path(e["path"])]
    if sensitive_files:
        reasons.append(f"sensitive_paths:{','.join(sorted(sensitive_files)[:5])}")
    if deleted_test_lines > 0:
        reasons.append(f"tests_lines_deleted:{deleted_test_lines}")
    if total_lines > max_lines:
        reasons.append(f"diff_exceeds_{max_lines}_lines:{total_lines}")

    if reasons:
        risk_level = "high"
    elif entries and all(is_low_risk_path(e["path"]) for e in entries):
        risk_level = "low"
        reasons.append("docs_or_static_only")
    elif not entries:
        risk_level = "low"
        reasons.append("empty_diff")
    else:
        risk_level = "medium"
        reasons.append("standard_code_change")

    return {
        "risk_level": risk_level,
        "total_lines": total_lines,
        "added_lines": added_lines,
        "deleted_lines": deleted_lines,
        "deleted_test_lines": deleted_test_lines,
        "file_count": len(entries),
        "reasons": reasons,
    }


SAFE_GIT_REF_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._/@~^-]{0,127}$")


def validate_git_ref(ref: str) -> str:
    val = (ref or "").strip()
    if not val or ".." in val or not SAFE_GIT_REF_RE.match(val):
        raise ValueError(f"unsafe_git_ref:{val!r}")
    return val


def collect_git_numstat(base_ref: str, head_ref: str) -> str:
    safe_base = validate_git_ref(base_ref)
    safe_head = validate_git_ref(head_ref)
    cmd = ["git", "diff", "--numstat", f"{safe_base}...{safe_head}", "--"]
    proc = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if proc.returncode != 0:
        # Fallback to two-dot diff for shallow/unborn merges
        proc = subprocess.run(
            ["git", "diff", "--numstat", safe_base, safe_head, "--"],
            capture_output=True,
            text=True,
            check=False,
        )
    if proc.returncode != 0:
        raise RuntimeError(proc.stderr.strip() or "git diff --numstat failed")
    return proc.stdout


def main() -> int:
    parser = argparse.ArgumentParser(description="AEGIS deterministic risk sorter")
    parser.add_argument("--base", default="origin/main", help="Base git ref")
    parser.add_argument("--head", default="HEAD", help="Head git ref")
    parser.add_argument("--max-lines", type=int, default=HIGH_RISK_LINE_LIMIT)
    parser.add_argument(
        "--stdin-numstat",
        action="store_true",
        help="Read git diff --numstat lines from stdin (for deterministic testing)",
    )
    args = parser.parse_args()

    try:
        if args.stdin_numstat:
            raw = sys.stdin.read()
        else:
            raw = collect_git_numstat(args.base, args.head)
        entries = parse_numstat(raw)
        result = classify_entries(entries, max_lines=args.max_lines)
        print(json.dumps(result, sort_keys=True))
        return 0
    except Exception as exc:
        # Fail-closed: if classification fails, force high risk.
        fallback = {
            "risk_level": "high",
            "total_lines": 0,
            "added_lines": 0,
            "deleted_lines": 0,
            "deleted_test_lines": 0,
            "file_count": 0,
            "reasons": [f"risk_sorter_error:{exc}"],
        }
        print(json.dumps(fallback, sort_keys=True))
        return 0


if __name__ == "__main__":
    sys.exit(main())
