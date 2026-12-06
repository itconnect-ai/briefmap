# briefmap

> **A brief map before reading.** Zero-config, deterministic document graph and progressive-disclosure CLI that cuts AI agent context token usage by **90%+** on any local folder.

[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Zero CGO](https://img.shields.io/badge/Dependencies-Single%20Static%20Binary-2ea44f)](#installation)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

[English](README.md) · [한국어](README.ko.md)

---

## The Problem

When humans and multiple AI agents collaborate inside a shared folder of Markdown notes, specs, meeting logs, or an Obsidian vault, files accumulate every day. Agents that rely on `grep` + full-file reads quickly hit a wall:

- **Context explosion**: Reading a 50k–80k token log file or 10 full documents just to verify one policy or decision.
- **Archive & duplicate noise**: Old backups, archived folders, and duplicate snapshots pollute search results and cause conflicting answers.
- **Heavy RAG friction**: Multi-GB local embedding models and LLM-based indexers stall or burn API budget when bots edit dozens of files daily.

**`briefmap`** turns **any local directory** into a fast, token-budgeted knowledge graph with **zero external APIs, zero embedding models, and zero folder pollution**.

```text
[1] briefmap map / changes  ──▶ Orient on active folders, hub docs & recent edits (~250 tok)
         │
[2] briefmap search "<q>"   ──▶ Dual FTS5 (EN + CJK) + YAML facets, snippets only (~300–600 tok)
         │
[3] briefmap outline <doc>  ──▶ Frontmatter + heading tree + per-section est_tokens (~200 tok)
         │
[4] briefmap read <doc#sec> ──▶ Exact section slice with hard --max-tokens & --cursor (~300–800 tok)
         │
[5] briefmap links <doc>    ──▶ Active backlinks & 2-hop impact before editing (~250 tok)
```

---

## Key Capabilities

- **Standalone & App-Agnostic**: Works on any project `docs/` folder, plain Markdown/text directory, or Obsidian vault (`[[wikilinks]]`, `![[embeds]]`, YAML frontmatter, `#tags`). No Obsidian plugin or running app required.
- **Deterministic Structural Graph (Zero LLM at Index Time)**: Parses directory trees, heading hierarchies, frontmatter facets, links, and tags into SQLite WAL in milliseconds. Automatically chunks headingless files and truncates giant raw JSON/CSV datasets to previews.
- **Bilingual English + CJK/Korean Search Out of the Box**: Combines SQLite FTS5 `unicode61` (English word/prefix BM25) + `trigram` (Korean/CJK compound nouns & substrings) + 2-character CJK fallback, fused with Reciprocal Rank Fusion (RRF), backlink authority, and recency weighting.
- **Automatic Multi-Agent Hygiene**:
  - Separates archive/backup paths and `status: archived` documents from default search (opt in with `--include-archive`).
  - Deduplicates identical files by SHA-256 content hash, keeping the active canonical copy.
  - Disambiguates duplicate `[[wikilink]]` filenames deterministically (active → canonical → closest folder → newest).
  - Enforces `--max-tokens` ceilings on `read` so oversized sections never blow your context window.
- **Zero Folder Pollution**: Index files live outside your workspace in the OS cache directory (`~/.cache/briefmap/` or `%LOCALAPPDATA%\briefmap\`), avoiding Git noise and cloud-sync (Obsidian Sync, Dropbox, OneDrive) SQLite lock corruption.
- **Built-In Token Telemetry**: Track actual returned tokens vs. full-document baseline tokens across real bot turns with `BRIEFMAP_LOG_USAGE=1`.

---

## Measured Benchmark (Real 3,660-Document Workspace)

Measured on an active multi-agent + human collaborative workspace (**3,660 files**, **~13.0M total tokens**, mixed English & Korean, ~85 file edits/day):

- **Single static binary**: `~11 MB` (pure Go, zero runtime/CGO dependencies)
- **Archive/backup hygiene**: `41.8%` of total tokens automatically separated and excluded from default queries
- **Incremental no-op sync**: `~60–68 ms` across 3,660 indexed documents (4,800+ files on disk)

| Realistic Multi-Agent Task | Naive Full-File Read | `briefmap` Progressive Flow | Token Reduction | Query Latency |
| :--- | ---: | ---: | ---: | ---: |
| 1. Session Orientation (`map` + 48h `changes`) | 34,280 tok | 1,455 tok | **95.8%** | 26–33 ms |
| 2. Targeted Lookup (`search` → `outline` → `read`) | 41,556 tok | 2,169 tok | **94.8%** | 39–55 ms |
| 3. Giant Log Inspection (`outline` + 600-tok slice) | 77,358 tok | 1,741 tok | **97.7%** | 4–5 ms |
| 4. Pre-Edit Impact Check (`links` + `outline` on hub doc) | 13,789 tok | 4,709 tok | **65.8%** | 4–6 ms |
| 5. Facet Triage (`--where status=active` top 10) | 50,180 tok | 532 tok | **98.9%** | < 2 ms |
| **TOTAL (5 tasks combined)** | **217,163 tok** | **10,606 tok** | **95.1%** | — |

Verify the savings on your own folder in seconds:

```bash
go run ./bench --dir /path/to/your/docs --query "architecture"
```

---

## Installation

### Option 1: Install via Go (`Go 1.22+`, zero CGO)

```bash
go install github.com/itconnect-ai/briefmap/cmd/briefmap@latest
```

### Option 2: Build from Source

```bash
git clone https://github.com/itconnect-ai/briefmap.git
cd briefmap
go build -o briefmap ./cmd/briefmap
```

---

## Quick Start

Every query command automatically runs a fast incremental sync—no manual initialization or config file required.

```bash
# 1. Diagnose corpus size, archive/duplicate waste, and oversized sections
briefmap audit --dir /path/to/docs

# 2. Orient an agent: active folders, top backlink hubs, and recent updates
briefmap map --dir /path/to/docs

# 3. Search with Dual FTS5 (EN + CJK) + frontmatter filters within token budget
briefmap search "auth policy" --dir /path/to/docs --where status=active --budget 600

# 4. Inspect document structure & per-section token size BEFORE reading body text
briefmap outline specs/auth.md --dir /path/to/docs

# 5. Read ONLY the needed section under a strict token cap (resume with --cursor)
briefmap read "specs/auth.md#token-refresh" --dir /path/to/docs --max-tokens 600
briefmap read "specs/auth.md#token-refresh" --dir /path/to/docs --max-tokens 600 --cursor 142

# 6. Check active backlinks (editing blast radius) before modifying or moving a doc
briefmap links specs/auth.md --dir /path/to/docs --hops 2

# 7. Track what changed since last revision or within recent hours
briefmap changes --dir /path/to/docs --since-hours 24
briefmap changes --dir /path/to/docs --since 42
```

### Example `outline` Output (`--format agent`)

```text
DOC: specs/auth.md (rev:12 | 2026-12-06 11:20 | 310L | ~4,120 tok | tier:active)
META: status=active | type=decision-memo | owner=platform
OUTLINE:
  # Overview  [#overview | L1-24 | 180 tok]
  ## Auth Flow  [#auth-flow | L25-165 | own:640 / sub:1030 tok]
    -> specs/token-store.md#refresh
    ### Retry Policy  [#retry-policy | L111-165 | 390 tok]
  ## Raw Benchmark Dump  [#raw-benchmark-dump | L166-310 | 2,910 tok]
BACKLINKS (4):
  <- docs/architecture.md#security (~3,400 tok)
```

Agents see the exact token size of every heading and skip the 2,910-token dump automatically.

---

## Integrating with AI Agents & Measuring Real Savings

Add the drop-in rules from [`docs/agent-prompt.md`](docs/agent-prompt.md) (English & Korean) to your `AGENTS.md`, `CLAUDE.md`, or bot system prompt.

To measure real-world savings across your bots:

```bash
export BRIEFMAP_LOG_USAGE=1   # or pass --log-usage on any command
briefmap usage --dir /path/to/docs
```

---

## Command Reference

| Command | Purpose | Key Flags |
| :--- | :--- | :--- |
| `index` | Build or incrementally sync the workspace index | `--force`, `--local-index` |
| `audit` | Diagnose corpus tokens, archive/duplicate waste, oversized sections | `--top 10` |
| `map` | Compact workspace map (folders, backlink hubs, recent docs) | `--folders 12`, `--hubs 10`, `--recent 8` |
| `search <q>` | Hybrid bilingual search + frontmatter facet filtering | `--where k=v`, `--tag t`, `--dir-prefix p`, `--limit 10`, `--budget 600`, `--include-archive` |
| `outline <doc>` | Frontmatter, heading tree with `est_tokens`, outgoing & incoming links | `--format agent\|json` |
| `read <target>` | Token-capped section or line-range reader (`doc#slug`) | `--max-tokens 800`, `--cursor N`, `--shallow`, `--lines start:end` |
| `links <doc>` | Outgoing links, unresolved links, active backlinks, 2-hop graph | `--hops 1\|2`, `--limit 15`, `--include-archive` |
| `changes` | Revision-based diff (`--since`) or time-based recent edits | `--since <rev>`, `--since-hours 24`, `--limit 30` |
| `usage` | Summarize logged token savings from `usage.jsonl` | `--format agent\|json` |

**Common Flags**: `--dir <path>` (or `$BRIEFMAP_DIR`), `--format agent|json`, `--local-index`, `--db <path>`, `--no-sync`, `--log-usage`.

---

## Roadmap

- [x] **v0.1 (Core Engine & CLI)**: Deterministic parser (Markdown, YAML frontmatter, wikilinks, virtual chunks), Dual FTS5 (EN + CJK/Korean), archive/dedup hygiene, 9 CLI commands, usage telemetry, reproducible benchmark harness.
- [ ] **v0.2 (Real-Time Daemon & MCP)**: Auto-managed background file watcher daemon (IPC single-writer), native MCP server (`stdio` + Streamable HTTP), optimistic `section_hash` safe section patching (`patch`).
- [ ] **v0.3 (Graph Enrichment & Distribution)**: Implicit title/alias entity edges (`MENTIONS`), opt-in semantic embedding plugin (Layer 2 RRF), `brew` / `winget` / `scoop` / `npx` automated releases.

---

## License

[MIT](LICENSE)
