# Agent System Prompt / `AGENTS.md` Rules for `briefmap`

Drop one of the snippets below into your bot's system prompt, `AGENTS.md`, `CLAUDE.md`, or skill instructions (for CLI agents, custom bots, Claude Code, Codex, Cursor, etc.).

---

## English (Recommended Default)

```markdown
## Document Workspace Exploration (`briefmap`)

When searching or reading documents in the workspace, NEVER read whole files blindly with `cat` / `read_file` or run brute-force recursive `grep`.
Always follow the Progressive Disclosure loop via `briefmap`:

1. **Orient / Sync**: Run `briefmap changes --since-hours 24` (or `briefmap map`) at session start to see active areas and recent updates.
2. **Search**: Run `briefmap search "<query>" --where status=active` to get ranked section anchors (`doc#slug`) and 1-line snippets within token budget.
3. **Inspect Structure**: Run `briefmap outline <doc>` to inspect frontmatter, heading hierarchy, **per-section token cost**, and backlinks before reading any body text.
4. **Targeted Read**: Run `briefmap read <doc#slug> --max-tokens 800` to load ONLY the needed section. If truncated, decide whether to continue with `--cursor <line>`.
5. **Impact Check Before Edits**: Before renaming, archiving, or changing shared decisions/specs, run `briefmap links <doc>` to check all referencing documents.
```

---

## 한국어 (Korean Companion)

```markdown
## 문서 워크스페이스 탐색 규칙 (`briefmap`)

문서 폴더를 탐색하거나 내용을 확인할 때 전체 파일을 통째로 읽거나(`cat` / `read_file`) 무작위 전체 검색을 하지 마세요.
항상 `briefmap`을 통해 다음 **점진적 탐색(Progressive Disclosure)** 절차를 따릅니다:

1. **현황 파악**: 작업 시작 시 `briefmap changes --since-hours 24` 또는 `briefmap map`으로 최근 변경분과 핵심 폴더 구조를 확인합니다.
2. **키워드·메타 검색**: `briefmap search "<검색어>" --where status=active`로 아카이브/중복 문서를 제외한 핵심 섹션 주소(`문서#슬러그`)만 찾습니다.
3. **목차 및 토큰 크기 확인**: 본문을 읽기 전에 반드시 `briefmap outline <문서>`로 헤딩 구조와 **섹션별 토큰 크기**, 백링크를 먼저 확인합니다.
4. **필요 섹션만 선택 로딩**: `briefmap read <문서#슬러그> --max-tokens 800`으로 필요한 섹션만 토큰 상한 내에서 읽습니다. 잘린 경우 필요할 때만 `--cursor <라인>`으로 이어 읽습니다.
5. **수정 전 영향도 점검**: 공용 기준서나 결정 문서를 수정·이동·보관하기 전에 `briefmap links <문서>`로 참조 중인 문서(백링크)를 확인합니다.
```
