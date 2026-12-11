#!/usr/bin/env python3
"""Compare document-retrieval flows on a synthetic workspace."""
import argparse
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time

import tiktoken  # pyright: ignore[reportMissingImports]  # optional demo dependency

TASKS = [
    ("vendor review", "playbooks/vendor.md", "PO-REVIEW-17",
     "Vendor review", "All vendor renewals must use form PO-REVIEW-17.", "Use archive form PO-OLD-41."),
    ("주간 보고", "playbooks/weekly.md", "목요일 오후 3시",
     "주간 보고", "주간 보고 제출 기한은 목요일 오후 3시입니다.", "주간 보고 제출 기한은 화요일 오전 9시입니다."),
    ("handoff checklist", "playbooks/handoff.md", "Release desk",
     "Handoff checklist", "The Release desk owns the handoff checklist.", "The Archive desk owns the handoff checklist."),
    ("운영 점검표", "playbooks/operations.md", "OPS-VERIFY-12",
     "운영 점검표", "운영 점검표 번호는 OPS-VERIFY-12입니다.", "운영 점검표 번호는 OPS-OLD-19입니다."),
]


def build_corpus(root, layout):
    for i, (query, source, _, heading, rule, old) in enumerate(TASKS, 1):
        # Neutral filenames in the mixed layout keep folder or filename rules
        # from revealing document status; the header is the source of truth.
        draft_path = root / (f"playbooks/memo-{i}.md" if layout == "mixed" else f"drafts/{i}.md")
        for variant, path, sentence in [
            ("active", root / source, rule),
            ("draft", draft_path, f"{query}: {old}"),
        ]:
            path.parent.mkdir(exist_ok=True, parents=True)
            path.write_text(f"---\nstatus: {variant}\n---\n# {heading}\n\n{sentence}\n", encoding="utf-8")
    for i, label in enumerate(("Logistics", "Training", "Inventory", "Reporting",
                               "Field support", "Scheduling", "Records", "Facilities"), 1):
        path = root / "notes" / f"{i:02d}.md"
        path.parent.mkdir(exist_ok=True, parents=True)
        path.write_text(f"---\nstatus: active\n---\n# {label}\n\n" + "\n\n".join(
            f"## {stage}\n\n{label} staff record the owner and due date. Review the incoming record, "
            "leave a concise note in the shared tracker, and flag missing evidence to the assigned owner. "
            "담당자가 기록을 확인하고 변경이 필요한 항목은 별도로 표시합니다."
            for stage in ("Intake", "Review", "Handoff", "Follow-up")), encoding="utf-8")


def invoke(args, root):
    return subprocess.run(args, cwd=root, text=True, encoding="utf-8", check=True,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=30).stdout


def measure(body, source, answer, stale, encode, calls):
    # Fixture answers are unique. Check retrieval, not an AI-generated answer.
    source_hit = any(source in line for line in body.splitlines())
    return {"tokens": len(encode(body)), "source_present": source_hit,
            "evidence_found": source_hit and answer.casefold() in body.casefold(),
            "stale_evidence_present": stale.casefold() in body.casefold(), "calls": calls}


def compare(binary, root, layout):
    enc = tiktoken.get_encoding("cl100k_base").encode
    start = time.monotonic()
    invoke([binary, "index", "--local-index"], root)
    index_ms = round((time.monotonic() - start) * 1000)
    files = sorted(root.glob("*/*.md"))
    docs = {p.relative_to(root).as_posix(): p.read_text(encoding="utf-8") for p in files}
    full = "\n".join(f"{name}\n{body}" for name, body in docs.items())
    # Match the generated fixture header exactly. This is not a general YAML parser.
    active = [name for name, body in docs.items() if body.startswith("---\nstatus: active\n---\n")]
    dirs = [d for d in ("playbooks", "drafts", "notes") if (root / d).is_dir()]
    rows = []
    examples = []
    for query, source, answer, _, _, stale in TASKS:
        # Same corpus and query. ripgrep gets nearby lines, not entire files.
        # Keep file order stable across runs; the default traversal can vary.
        rg = ["rg", "--sort", "path", "-n", "-H", "-i", "-F", "-C", "2", "-g", "*.md", "--", query]
        filtered = invoke(rg + dirs, root)
        scoped = invoke(rg + ["playbooks", "notes"], root)
        status_scoped = invoke(rg + active, root)
        search = invoke([binary, "search", query, "--local-index", "--no-sync",
                         "--where", "status=active", "--limit", "3", "--budget", "400"], root)
        hit = re.search(r"^1\. (.+?) \[L\d", search, re.M)
        target = hit.group(1) if hit else None
        detail = invoke([binary, "read", target, "--local-index", "--no-sync", "--max-tokens", "250"], root) if target else ""
        result = {"query": query, "expected_source": source, "selected_briefmap": target,
                  "whole_workspace": measure(full, source, answer, stale, enc, 1),
                  "ripgrep_context": measure(filtered, source, answer, stale, enc, 1),
                  "ripgrep_skip_draft_dir": measure(scoped, source, answer, stale, enc, 1),
                  "ripgrep_active_header": measure(status_scoped, source, answer, stale, enc, 1),
                  "briefmap": measure(search + "\n" + detail, source, answer, stale, enc, 1 + bool(target))}
        rows.append(result)
        examples.append({"query": query, "ripgrep": filtered, "ripgrep_skip_draft_dir": scoped,
                         "ripgrep_active_header": status_scoped,
                         "briefmap": search + "\n" + detail})
    names = ("whole_workspace", "ripgrep_context", "ripgrep_skip_draft_dir", "ripgrep_active_header", "briefmap")
    totals = {k: {"tokens": sum(row[k]["tokens"] for row in rows),
                  "evidence_found": sum(row[k]["evidence_found"] for row in rows),
                  "stale_evidence_present": sum(row[k]["stale_evidence_present"] for row in rows),
                  "calls": sum(row[k]["calls"] for row in rows)} for k in names}
    return {"corpus": "synthetic, no customer data", "layout": layout, "documents": len(files), "index_ms": index_ms,
            "tokenizer": "cl100k_base (output text only, not billing)", "totals": totals,
            "questions": rows, "sample_outputs": examples}


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--briefmap", default="briefmap", help="path to the briefmap executable")
    ap.add_argument("--layout", choices=("separate", "mixed"), default="separate",
                    help="store drafts apart from current documents or in the same folder")
    ap.add_argument("--json", type=Path, help="optional path for the complete report")
    args = ap.parse_args()
    binary = shutil.which(args.briefmap)
    if not binary:
        ap.error("briefmap is missing; pass --briefmap or put it on PATH")
    with tempfile.TemporaryDirectory(prefix="briefmap-context-demo-") as temp:
        root = Path(temp)
        build_corpus(root, args.layout)
        report = compare(str(Path(binary).resolve()), root, args.layout)
    if args.json:
        args.json.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"{report['documents']} synthetic Markdown docs; {len(report['questions'])} questions; {args.layout} layout")
    print(report["tokenizer"])
    for name, item in report["totals"].items():
        print(f"{name:24}: {item['tokens']:6} tokens, {item['evidence_found']} evidence hits, "
              f"{item['stale_evidence_present']} stale hits, {item['calls']} commands")
    if not all(r["briefmap"]["evidence_found"] and (r["selected_briefmap"] or "").split("#")[0] == r["expected_source"] for r in report["questions"]):
        raise SystemExit("Not all Briefmap questions selected the expected source and evidence. Check the JSON output.")


if __name__ == "__main__":
    main()
