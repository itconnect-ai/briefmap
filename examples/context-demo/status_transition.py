#!/usr/bin/env python3
"""Check search after status changes in a temporary, synthetic folder."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

QUERY = "월말 정산"
RULE = {
    "a.md": "월말 정산 마감은 마지막 영업일 오후 4시입니다.",
    "b.md": "월말 정산 마감은 마지막 영업일 오전 11시입니다.",
    "c.md": "월말 정산 마감은 마지막 영업일 오후 6시입니다.",
}


def put(root, name, status):
    header = f"status: {status}\n" if status else ""
    (root / name).write_text(f"---\n{header}type: policy\n---\n# {QUERY}\n\n{RULE[name]}\n", encoding="utf-8")


def run(binary, root, *args):
    command = [binary, *args, "--local-index"]
    result = subprocess.run(command, cwd=root, text=True, encoding="utf-8", capture_output=True,
                            env={**os.environ, "NO_COLOR": "1"}, check=True, timeout=30)
    return {"command": ["briefmap", *command[1:]],
            "stdout": result.stdout.replace(str(root), "<fixture>"),
            "stderr": result.stderr.replace(str(root), "<fixture>")}


def targets(record):
    return re.findall(r"^\d+\. (.+?) \[L\d", record["stdout"], re.MULTILINE)


def snapshot(binary, root, stage, expected):
    search = run(binary, root, "search", QUERY, "--limit", "5", "--budget", "400",
                 "--where", "status=active")
    hits = targets(search)
    detail = run(binary, root, "read", hits[0], "--max-tokens", "250") if hits else None
    paths = [hit.split("#", 1)[0] for hit in hits]
    output = search["stdout"] + (detail["stdout"] if detail else "")
    stale = [name for name, sentence in RULE.items() if name != expected and sentence in output]
    unfiltered = None
    if expected is None:
        unfiltered = run(binary, root, "search", QUERY, "--limit", "5", "--budget", "400")
    ok = (paths == [expected] and detail is not None and RULE[expected] in detail["stdout"] and not stale
          if expected else not hits and not stale and unfiltered is not None
          and any(hit.split("#", 1)[0] == "b.md" for hit in targets(unfiltered)))
    return {"stage": stage, "expected_path": expected, "found_paths": paths, "unexpected_values": stale,
            "search": search, "read": detail, "unfiltered_control": unfiltered, "pass": ok}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--briefmap", default="briefmap", help="path to the Briefmap executable")
    parser.add_argument("--json", type=Path, help="optional path for the complete report")
    args = parser.parse_args()
    binary = shutil.which(args.briefmap)
    if not binary:
        parser.error("briefmap is missing; use --briefmap or add it to PATH")
    binary = str(Path(binary).resolve())
    with tempfile.TemporaryDirectory(prefix="briefmap-status-demo-") as folder:
        root = Path(folder)
        put(root, "a.md", "active")
        put(root, "b.md", "draft")
        put(root, "c.md", None)
        initial_index = run(binary, root, "index")
        rows = [snapshot(binary, root, "active a / draft b / unlabelled c", "a.md")]
        put(root, "a.md", "draft")
        put(root, "b.md", "active")
        rows.append(snapshot(binary, root, "handover: draft a / active b / unlabelled c", "b.md"))
        put(root, "b.md", None)
        rows.append(snapshot(binary, root, "active status removed: no labelled active document", None))
    report = {"corpus": "three synthetic notes with conflicting values in one folder", "index": initial_index,
              "automatic_sync": True, "questions": rows}
    if args.json:
        args.json.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    for row in rows:
        print(f"{'PASS' if row['pass'] else 'FAIL'}: {row['stage']} => {row['found_paths']}")
    if not all(row["pass"] for row in rows):
        raise SystemExit("Status transition did not match the expected paths and values.")


if __name__ == "__main__":
    main()
