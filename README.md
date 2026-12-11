# briefmap

> **A brief map before reading.** Search local Markdown and Obsidian notes, check which decisions are active, and read the relevant section instead of the whole file. CLI and MCP server for AI agents.

[![Go](https://img.shields.io/badge/Go-1.26.2%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Release](https://img.shields.io/badge/Version-v0.3.0-blue)](#roadmap)
[![CI](https://github.com/itconnect-ai/briefmap/actions/workflows/ci.yml/badge.svg)](https://github.com/itconnect-ai/briefmap/actions/workflows/ci.yml)
[![Zero CGO](https://img.shields.io/badge/Dependencies-Single%20Static%20Binary-2ea44f)](#installation)
[![MCP](https://img.shields.io/badge/MCP-stdio%20%26%20HTTP-purple)](#mcp-server-setup)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

[English](README.md) · [한국어](README.ko.md)

[Try the demo](examples/context-demo/README.md): switch the active note in a folder of synthetic records, or compare `rg` and Briefmap on the same English and Korean notes.

---

## The Problem

When humans and multiple AI agents collaborate inside a shared folder of Markdown notes, specs, meeting logs, or an Obsidian vault, files accumulate every day. Agents that rely on `grep` + full-file reads quickly hit a wall:

- **Context explosion**: Reading a 50k–80k token log file or 10 full documents just to verify one policy or decision.
- **Chronological log trap**: Reading append-only logs from line 1 returns months-old closed entries instead of today's updates.
- **Archive & draft pollution**: Outdated backups, archived folders, and stale drafts crowd out active decisions.
- **Heavy RAG friction**: Multi-GB local embedding models and LLM-based indexers stall or burn API budget when bots edit dozens of files daily.

Briefmap indexes supported local files and retrieves smaller sections. Default search and indexing need no model or API key. Semantic search is optional and depends on the embedding provider you choose.

```text
[1] briefmap map / changes  ──▶ Find active folders and changed sections
         │
[2] briefmap search "<q>"   ──▶ Search text and filter for labelled active notes
         │
[3] briefmap outline <doc>  ──▶ Inspect headings and estimated section size
         │
[4] briefmap read <doc#sec> ──▶ Read the cited section under a token cap
         │
[5] briefmap links / patch  ──▶ Check links and verify the section hash before edits
```

---

## Key Capabilities

- **Standalone & App-Agnostic**: Works on any project `docs/` folder, plain Markdown/text directory, or Obsidian vault (`[[wikilinks]]`, `![[embeds]]`, YAML frontmatter, `#tags`). No Obsidian plugin required.
- **Deterministic Structural Graph (Zero LLM at Index Time)**: Parses directory trees, heading hierarchies, frontmatter facets, links, and tags into SQLite WAL in milliseconds. Automatically chunks headingless files and truncates giant raw JSON/CSV datasets to previews.
- **Bilingual English + CJK/Korean Search Out of the Box**: Combines SQLite FTS5 `unicode61` (English word/prefix BM25) + `trigram` (Korean/CJK compound nouns & substrings) + 2-character CJK fallback, fused via RRF with backlink authority, recency, and `active` vs. `draft` status weighting.
- **Chronological Log & Freshness Intelligence (v0.2.x)**:
  - **Hit-Line Jumping**: `search` pinpoints the exact matched line (`hit:L584`) inside giant sections, and `read --around 584` jumps straight to surrounding context—zero cursor scrolling through 50k-token logs.
  - **Inline Query Operators**: Supports `mod:>=YYYY-MM-DD`, `after:`, `before:`, `status:`, `type:`, `tag:`, `dir:`, `sort:recent` directly inside search queries.
  - **Section-Level Dates & Drift Warnings**: Extracts `sec_date` per section, flags `META_DRIFT` when frontmatter `updated` lags disk `mtime`, and attaches link context snippets + change signals (`중단`/`대체`/`superseded`) to `NEWER_REFS`.
  - **Compact Outlines & Tail Reading**: `outline` automatically summarizes >25-section docs (head 8 + tail 12) with log entry counts; `read --tail` and `--tail-lines N` read the newest entries first.
  - **Honest Per-Command Telemetry**: `briefmap usage` breaks down token savings per command and excludes overview commands (`map`/`audit`) from distorting baseline totals.
- **Background Watcher Daemon & Native MCP Server (v0.2)**:
  - `briefmap daemon start|stop|status` runs a lightweight detached cross-platform file watcher (`fsnotify` + debounced incremental sync) recording exact section-level revisions in real time.
  - `briefmap mcp` exposes 8 Progressive Disclosure tools (`briefmap_*`) over `stdio` (with an embedded watcher) or Streamable HTTP (`--http 127.0.0.1:7742`).
  - `briefmap patch` / `briefmap_patch` applies optimistic-concurrency section edits (`replace` or `append`) verified against `section_hash` to prevent multi-agent overwrites.
- **Implicit Entity Graph (`MENTIONS`) & Project Config (v0.3)**:
  - Connects unlinked notes deterministically (zero LLM cost) via Aho-Corasick matching against unambiguous active document titles and Frontmatter `aliases`, exposed separately in `briefmap links` without polluting explicit backlinks.
  - Optional `.briefmap.toml` (`briefmap init`) lets teams customize `ignore_dirs`, `archive_dirs`, `archive_statuses`, `extra_exts`, and semantic settings while staying zero-config by default.
- **Opt-In Layer-2 Semantic Search (v0.3)**:
  - Core indexing stays 100% zero-model. When you want synonym/conceptual recall (`"authentication"` ↔ `"passkeys / sign-in"`), run `briefmap embed` against local **Ollama** (`bge-m3`, `nomic-embed-text`) or any **OpenAI-compatible API**, then search with `--semantic` to fuse vector cosine similarity with Dual-FTS5 via RRF.
- **Zero Folder Pollution**: Index and daemon files live outside your workspace in OS cache (`~/.cache/briefmap/` or `%LOCALAPPDATA%\briefmap\`), avoiding Git noise and cloud-sync (Obsidian Sync, Dropbox, OneDrive) SQLite corruption.

---

## What the demo measures

On four questions over 16 synthetic English and Korean notes, a folder filter excluded all conflicting drafts when drafts lived in their own directory. With drafts and active notes mixed, that filter returned four conflicts. A header prefilter plus `rg` and Briefmap's built-in `status=active` filter both returned the expected evidence with no conflicts, at 257 and 726 output tokens, respectively (`cl100k_base`). This is retrieved text, not model input, answer accuracy, or billing.

In a separate three-note check, the next search selected the newly active note after the status changed. With the label removed, the active-only search returned nothing. Briefmap follows the labels a team supplies; it cannot determine approval on its own. [Run both checks](examples/context-demo/README.md).

---

## Installation

### Option 1: Prebuilt Binaries (GitHub Releases — No Go Required)

Download the single static binary for Windows, macOS, or Linux from [GitHub Releases](https://github.com/itconnect-ai/briefmap/releases).

### Option 2: Install via Go (`Go 1.26.2+`, zero CGO)

```bash
go install github.com/itconnect-ai/briefmap/cmd/briefmap@latest
```

### Option 3: Zero-Install `npx` Wrapper (Node 18+)

```bash
npx -y briefmap map --dir /path/to/docs
```

### Option 4: Build from Source

```bash
git clone https://github.com/itconnect-ai/briefmap.git
cd briefmap
go build -o briefmap ./cmd/briefmap
```

---

## Quick Start (CLI)

Every query command automatically runs a fast incremental sync—no manual config required.

```bash
# 1. Diagnose corpus size, archive/duplicate waste, and oversized sections
briefmap audit --dir /path/to/docs

# 2. Orient an agent: active folders, top backlink hubs, and recent updates
briefmap map --dir /path/to/docs

# 3. Search with Dual FTS5 (EN + CJK) + frontmatter filters + freshness controls
briefmap search "auth policy" --dir /path/to/docs --where status=active --sort recent --budget 600

# 4. Inspect structure & per-section token size (use --tail N on long logs)
briefmap outline logs/updates.md --dir /path/to/docs --tail 10

# 5. Read ONLY the needed section under a strict token cap (--tail for newest entries!)
briefmap read "logs/updates.md#records" --dir /path/to/docs --tail --max-tokens 600

# 6. Check active backlinks before editing, then apply a hash-verified safe append
briefmap links specs/auth.md --dir /path/to/docs --hops 2
briefmap patch "logs/updates.md#records" --dir /path/to/docs --expected-hash 2745437a8eac3b62 --append --content "- 2026-12-06 Added rate limiting."

# 7. Start the background watcher for real-time section-level revision diffs
briefmap daemon start --dir /path/to/docs
briefmap changes --dir /path/to/docs --since 2

# 8. Optional: create .briefmap.toml or enable Layer-2 semantic search (local Ollama)
briefmap init --dir /path/to/docs
briefmap embed --dir /path/to/docs --provider ollama --model bge-m3
briefmap search "authentication" --dir /path/to/docs --semantic
```

---

## MCP Server Setup

`briefmap mcp` speaks standard **Model Context Protocol (JSON-RPC 2.0)** over `stdio` (with an embedded real-time file watcher) or Streamable HTTP.

### Claude Code / Cursor / Codex / Antigravity (`stdio`)

```json
{
  "mcpServers": {
    "briefmap": {
      "command": "briefmap",
      "args": ["mcp", "--dir", "/path/to/your/docs", "--log-usage"]
    }
  }
}
```

### Local Streamable HTTP Endpoint

```bash
briefmap mcp --dir /path/to/your/docs --http 127.0.0.1:7742 --token your-local-secret
```

Exposed MCP tools: `briefmap_map`, `briefmap_changes`, `briefmap_search`, `briefmap_outline`, `briefmap_read`, `briefmap_links`, `briefmap_audit`, `briefmap_patch`.

---

## Measuring Real-World Agent Savings

Add the drop-in rules from [`docs/agent-prompt.md`](docs/agent-prompt.md) (English & Korean) to your `AGENTS.md`, `CLAUDE.md`, or bot system prompt, then enable telemetry:

```bash
export BRIEFMAP_LOG_USAGE=1   # or pass --log-usage on any command
briefmap usage --dir /path/to/docs
```

---

## Command Reference

| Command | Purpose | Key Flags |
| :--- | :--- | :--- |
| `index` | Build or incrementally sync the workspace index | `--force`, `--local-index` |
| `init` | Generate an optional commented `.briefmap.toml` starter config | `--force` |
| `embed` | Opt-in Layer-2 incremental section embeddings (Ollama / OpenAI API) | `--provider`, `--endpoint`, `--model`, `--batch 32`, `--limit N` |
| `audit` | Diagnose corpus tokens, archive/duplicate waste, mentions, embeddings | `--top 10` |
| `map` | Compact workspace map (folders, backlink hubs, recent docs) | `--folders 12`, `--hubs 10`, `--recent 8` |
| `search <q>` | Hybrid bilingual search + inline operators (`mod:>=YYYY-MM-DD`) + `--semantic` | `--where k=v`, `--after`, `--before`, `--sort`, `--semantic`, `--budget 600` |
| `outline <doc>` | Frontmatter, `META_DRIFT`, compact heading tree with `sec_date`, `NEWER_REFS` | `--tail N`, `--limit N`, `--all` |
| `read <target>` | Token-capped section/slice reader (`doc#slug`) | `--max-tokens 800`, `--tail`, `--tail-lines N`, `--around <line>`, `--cursor N`, `--shallow` |
| `patch <target>` | Optimistic-lock section `replace` or `append` | `--expected-hash <h>`, `--append`, `--content <text>`, `--file <path>` |
| `links <doc>` | Outgoing links, unresolved links, active backlinks, 2-hop graph | `--hops 1\|2`, `--limit 15`, `--include-archive` |
| `changes` | Revision diffs (`--since`), git-diff sections, or recent files | `--since <rev>`, `--since-hours 24`, `--limit 30` |
| `watch` | Foreground file watcher for real-time incremental indexing | `--debounce-ms 250` |
| `daemon <act>` | Manage background watcher daemon (`start`, `stop`, `status`) | `--dir <path>`, `--format json` |
| `mcp` | Start native MCP server (`stdio` default, or `--http`) | `--http 127.0.0.1:7742`, `--token <t>`, `--no-watch` |
| `usage` | Summarize logged token savings from `usage.jsonl` | `--format agent\|json` |

---

## Roadmap

- [x] **v0.1**: Deterministic parser, Dual FTS5 (EN + CJK/Korean), archive/dedup hygiene, progressive CLI, usage telemetry, benchmark harness.
- [x] **v0.2**: `read --tail` & `outline --tail`, freshness & `active/draft` ranking + `NEWER_REFS`, `git diff` section attribution, background file watcher daemon, native MCP server (`stdio` + HTTP), `section_hash` safe section `patch`.
- [x] **v0.3**: Implicit title/alias entity graph (`MENTIONS`), optional `.briefmap.toml` project config, opt-in Layer-2 semantic embeddings & RRF hybrid search (Ollama + OpenAI-compatible API), GitHub Actions CI + GoReleaser cross-platform binaries + zero-dep `npx` wrapper.

---

## License

[MIT](LICENSE)
