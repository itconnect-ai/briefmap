# Agent System Prompt / `AGENTS.md` Rules for `briefmap` (v0.2)

Drop one of the snippets below into your bot's system prompt, `AGENTS.md`, `CLAUDE.md`, or skill instructions (for CLI agents, custom bots, Claude Code, Codex, Cursor, etc.).

---

## English (Recommended Default)

```markdown
## Document Workspace Exploration (`briefmap`)

When searching, reading, or updating documents in the workspace, NEVER blindly read whole files with `cat` / `read_file` or run brute-force recursive `grep`.
Always follow the Progressive Disclosure loop via `briefmap` (CLI or MCP tools `briefmap_*`):

1. **Orient / Sync**: Run `briefmap changes --since-hours 48` (or `briefmap changes --since <rev>` / `briefmap map`) at session start to see active areas, changed sections, and latest slugs.
2. **Search**: Run `briefmap search "<query>" --where status=active` (add `--sort recent` or `--since-days 30` for latest policies). Inspect `mod:YYYY-MM-DD` and `status` before trusting older drafts.
3. **Inspect Structure**: Run `briefmap outline <doc>` BEFORE reading any body text (use `--tail 10` on chronological logs). Check per-section token sizes and any `NEWER_REFS` warning indicating a newer doc may have superseded it.
4. **Targeted Read**: Run `briefmap read <doc#slug> --max-tokens 800`. For append-only logs, meeting ledgers, or update histories, pass `--tail` to read the **latest entries first**. Use `--cursor <line>` only if more context is needed.
5. **Safe Impact Check & Edits**: Before modifying or moving shared docs, run `briefmap links <doc>` to check active backlinks. For concurrent multi-agent edits, use `briefmap patch <doc#slug> --expected-hash <hash> [--append]` using the `section_hash` from `read`.
```

---

## 한국어 (Korean Companion)

```markdown
## 문서 워크스페이스 탐색·편집 규칙 (`briefmap`)

문서 폴더를 탐색·조회·수정할 때 전체 파일을 통째로 읽거나(`cat` / `read_file`) 무작위 전체 검색을 하지 마세요.
항상 `briefmap` CLI(또는 MCP 도구 `briefmap_*`)로 다음 **점진적 탐색(Progressive Disclosure)** 절차를 따릅니다:

1. **현황·변경 파악**: 작업 시작 시 `briefmap changes --since-hours 48` (또는 `--since <rev>`, `briefmap map`)으로 최근 변경된 파일·섹션·최신 슬러그를 확인합니다.
2. **키워드·최신성 검색**: `briefmap search "<검색어>" --where status=active`를 우선 사용합니다(최신 기준 확인 시 `--sort recent` 또는 `--since-days 30` 추가). 결과의 `mod:YYYY-MM-DD`와 `status=draft` 여부를 반드시 확인합니다.
3. **목차 및 토큰 크기 확인**: 본문을 읽기 전에 반드시 `briefmap outline <문서>`로 섹션별 토큰 크기와 `NEWER_REFS`(더 최신 참조 문서 경고)를 확인합니다. 누적 로그 문서는 `briefmap outline <문서> --tail 10`으로 하단 최신 섹션부터 확인합니다.
4. **필요 섹션만 선택 로딩**: `briefmap read <문서#슬러그> --max-tokens 800`으로 필요한 부분만 읽습니다. **업데이트 기록·변경 요청·일일 로그처럼 새 항목이 아래에 쌓이는 문서는 반드시 `--tail`을 붙여 최신 항목부터 읽습니다.**
5. **수정 전 영향도 점검 & 안전 편집**: 공용 문서 수정 전 `briefmap links <문서>`로 활성 백링크를 확인합니다. 여러 봇이 함께 쓰는 문서에 추가/수정할 때는 `read`에서 받은 `section_hash`를 넣어 `briefmap patch <문서#슬러그> --expected-hash <hash> --append`로 충돌 없이 반영합니다.
```
