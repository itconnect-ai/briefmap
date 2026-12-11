# briefmap

> **문서 전체를 읽기 전에, 필요한 구간부터 찾습니다.** 마크다운·Obsidian 노트에서 유효한 결정을 찾고 필요한 구간만 읽는 AI 에이전트용 도구입니다.

[![Go](https://img.shields.io/badge/Go-1.26.2%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Release](https://img.shields.io/badge/Version-v0.3.0-blue)](#로드맵)
[![CI](https://github.com/itconnect-ai/briefmap/actions/workflows/ci.yml/badge.svg)](https://github.com/itconnect-ai/briefmap/actions/workflows/ci.yml)
[![Zero CGO](https://img.shields.io/badge/Dependencies-Single%20Static%20Binary-2ea44f)](#설치)
[![MCP](https://img.shields.io/badge/MCP-stdio%20%26%20HTTP-purple)](#mcp-서버-연동)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

[English](README.md) · [한국어](README.ko.md)

[재현 데모](examples/context-demo/README.md)에서 합성 문서의 정본을 바꿔 다음 검색 결과를 확인하고, 같은 한·영 예제로 `rg`와 Briefmap을 비교할 수 있습니다.

---

## 왜 `briefmap`인가요?

사람과 여러 AI 에이전트/봇이 동일한 문서 폴더(프로젝트 `docs/`, Obsidian 볼트, 운영 로그, 회의록 등)에서 매일 문서를 생성·수정하면, 에이전트가 문맥을 파악하기 위해 읽어야 하는 양이 기하급수적으로 늘어납니다.

- **토큰 폭증**: 정책 한 줄을 확인하려고 5~8만 토큰짜리 로그나 문서 10개를 통째로 읽는 문제.
- **누적 로그 앞부분 함정**: 새 내용이 아래에 쌓이는 로그 문서를 1행부터 읽다가 몇 주 전 닫힌 과거 기록을 최신으로 오인하는 문제.
- **아카이브·초안 오염**: 보관함·백업·구버전 초안(`draft`)이 활성 정본(`active`)보다 상위에 노출되는 문제.
- **무거운 RAG 한계**: 수 GB 로컬 임베딩 모델이나 인덱싱 시 LLM 호출 방식은 봇이 매일 수십 개 파일을 수정하는 실시간 환경에서 느리고 비쌉니다.

Briefmap은 지원하는 로컬 파일을 색인하고 필요한 구간만 가져옵니다. 기본 색인과 검색에는 모델이나 API 키가 필요하지 않습니다. 선택 기능인 의미 검색은 지정한 임베딩 제공자를 사용합니다.

```text
[1] briefmap map / changes  ──▶ 활성 폴더와 변경 구간 확인
         │
[2] briefmap search "<q>"   ──▶ 검색어와 문서 상태로 결과 좁히기
         │
[3] briefmap outline <doc>  ──▶ 제목과 구간별 추정 분량 확인
         │
[4] briefmap read <doc#sec> ──▶ 필요한 구간만 정한 분량 안에서 읽기
         │
[5] briefmap links / patch  ──▶ 편집 전 연결 문서와 구간 해시 확인
```

---

## 핵심 기능

- **앱 비종속 독립형 프로그램**: 일반 프로젝트 `docs/`, 마크다운·텍스트 폴더, Obsidian 볼트(`[[위키링크]]`, `![[임베드]]`, YAML Frontmatter, `#태그`)를 앱 실행이나 플러그인 없이 바로 지원합니다.
- **결정론적 구조 그래프 (Zero-LLM / Zero-Model)**: 디렉토리 계층, 헤딩 트리, Frontmatter 메타데이터, 링크, 태그를 밀리초 단위로 파싱해 SQLite WAL에 저장합니다. 헤딩이 없는 문서는 자동 가상 청킹하고, 초대형 JSON/CSV는 프리뷰만 색인합니다.
- **영어 + 한국어/CJK 네이티브 검색**: SQLite FTS5 `unicode61`(영어 단어·접두어 BM25) + `trigram`(한국어 복합명사·조사 매칭) + 2글자 한국어 폴백을 RRF로 결합하고, 활성 백링크 권위도·최신성·`active`/`draft` 상태 가중치를 반영합니다.
- **누적 로그 & 신선도 지능 (v0.2.x)**:
  - **매칭 줄 직행 점프**: 초대형 섹션에서 `search`가 정확한 매칭 줄(`hit:L584`)을 표시하고, `read --around 584`로 커서 노가다 없이 해당 줄 앞뒤만 1회 호출로 로딩.
  - **인라인 쿼리 연산자**: 검색어 안에 `mod:>=2026-12-01`, `after:`, `before:`, `status:`, `type:`, `tag:`, `dir:`, `sort:recent`를 바로 사용 가능.
  - **섹션별 날짜 & 불일치 경고**: 각 섹션 내부 최신 날짜(`sec_date`)를 자동 추출하고, Frontmatter `updated`와 실제 수정일 괴리 시 `META_DRIFT` 경고, `NEWER_REFS`에 링크 문맥 스니펫과 `[중단/대체/변경]` 신호 표시.
  - **자동 압축 목차 & 꼬리 읽기**: 25개 초과 섹션 문서는 `outline`이 앞 8개 + 뒤 12개로 자동 압축하고 로그 항목 수(`~N entries`)를 노출; `read --tail` 및 `--tail-lines N`으로 최신 기록부터 읽기.
  - **투명한 명령별 텔레메트리**: `briefmap usage`가 명령별 절감률 표를 출력하고 `map`/`audit`를 기준선 합산에서 제외해 정직한 절감률을 집계.
- **백그라운드 파일 워처 데몬 & 네이티브 MCP 서버 (v0.2)**:
  - `briefmap daemon start|stop|status`: 크로스플랫폼 백그라운드 파일 워처(`fsnotify` + 디바운스)가 모든 실시간 수정을 섹션 단위 리비전으로 자동 추적.
  - `briefmap mcp`: `stdio`(내장 워처 포함) 및 로컬 Streamable HTTP(`--http 127.0.0.1:7742`)로 8개 MCP 도구(`briefmap_*`) 제공.
  - `briefmap patch` / `briefmap_patch`: `section_hash` 기반 낙관적 잠금으로 다중 봇 동시 편집 충돌 없이 안전하게 `replace`/`append`.
- **암묵적 엔티티 그래프 (`MENTIONS`) & 프로젝트 설정 (v0.3)**:
  - `[[위키링크]]`가 없는 문서도 명확한 문서 제목 및 Frontmatter `aliases`를 Aho-Corasick으로 초고속 매칭(LLM 호출 0회)해 `briefmap links`의 별도 `MENTIONS` 영역에 연결합니다.
  - 선택적 `.briefmap.toml`(`briefmap init`)으로 팀별 `ignore_dirs`, `archive_dirs`, `extra_exts`, 시맨틱 설정을 공유할 수 있으며 기본은 제로-설정입니다.
- **Opt-in Layer-2 시맨틱 하이브리드 검색 (v0.3)**:
  - 평소에는 제로-모델 코어로 초경량 동작하며, 유의어/추상 질의("인증" ↔ "로그인/패스키")가 필요할 때만 `briefmap embed`(로컬 **Ollama** `bge-m3` / `nomic-embed-text` 또는 **OpenAI 호환 API**) 후 `search --semantic`으로 코사인 유사도 + Dual-FTS5 RRF 융합 검색을 수행합니다.
- **폴더 비오염 저장소**: 인덱스·데몬 상태는 프로젝트 폴더 밖 OS 캐시(`%LOCALAPPDATA%\briefmap\` / `~/.cache/briefmap/`)에 저장되어 Git 오염과 Obsidian Sync·Dropbox·OneDrive 동기화 충돌을 방지합니다.

---

## 데모에서 확인한 결과

한·영 합성 문서 16개로 질문 4개를 비교했습니다. 검색 경로에서 초안 폴더를 빼면 초안이 분리된 경우에는 충돌한 내용이 없지만, 정본과 같은 폴더에 초안을 두면 4건이 섞입니다. 문서 머리말을 먼저 확인한 `rg`와 Briefmap의 `status=active` 필터는 모두 예상 근거를 찾았고 충돌한 내용은 없었습니다. 반환한 텍스트는 각각 257토큰과 726토큰입니다(`cl100k_base`). 모델 입력, 답변 정확도, API 청구량은 측정하지 않았습니다.

별도의 합성 문서 3개에서는 정본 표시를 옮기자 다음 검색이 바뀐 문서를 찾았습니다. 정본 표시를 지우자 활성 검색 결과는 없었습니다. Briefmap은 사람이 붙인 문서 상태로 검색 범위를 좁히며, 어느 문서가 실제로 승인됐는지 대신 판단하지 않습니다. [두 검증을 직접 실행할 수 있습니다](examples/context-demo/README.md).

---

## 설치

### 방법 1: GitHub Releases 사전 빌드 바이너리 (Go 불필요)

[GitHub Releases](https://github.com/itconnect-ai/briefmap/releases)에서 Windows / macOS / Linux 단일 실행 파일을 바로 내려받아 사용하세요.

### 방법 2: Go로 바로 설치 (`Go 1.26.2+`, CGO 불필요)

```bash
go install github.com/itconnect-ai/briefmap/cmd/briefmap@latest
```

### 방법 3: 무설치 `npx` 래퍼 (Node 18+)

```bash
npx -y briefmap map --dir /path/to/docs
```

### 방법 4: 소스에서 빌드

```bash
git clone https://github.com/itconnect-ai/briefmap.git
cd briefmap
go build -o briefmap ./cmd/briefmap
```

---

## 빠른 시작 (CLI)

```bash
# 1. 폴더 내 토큰 낭비·아카이브 비율·중복·초대형 섹션 진단
briefmap audit --dir /path/to/docs

# 2. 워크스페이스 지도 확인 (활성 폴더, 핵심 허브, 최근 수정)
briefmap map --dir /path/to/docs

# 3. 한/영 하이브리드 검색 + Frontmatter 필터 + 최신순 정렬
briefmap search "인증 정책" --dir /path/to/docs --where status=active --sort recent --budget 600

# 4. 본문 읽기 전 목차와 섹션별 토큰 크기 확인 (긴 로그는 --tail N)
briefmap outline logs/updates.md --dir /path/to/docs --tail 10

# 5. 누적 로그는 --tail로 최신 항목부터 토큰 상한 내 로딩
briefmap read "logs/updates.md#records" --dir /path/to/docs --tail --max-tokens 600

# 6. 수정 전 백링크 확인 후 section_hash 검증 기반 안전 추가
briefmap links specs/auth.md --dir /path/to/docs --hops 2
briefmap patch "logs/updates.md#records" --dir /path/to/docs --expected-hash 2745437a8eac3b62 --append --content "- 2026-12-06 정책 갱신 완료"

# 7. 실시간 섹션 변경 추적을 위한 백그라운드 파일 워처 데몬 시작
briefmap daemon start --dir /path/to/docs
briefmap changes --dir /path/to/docs --since 2

# 8. 선택 기능: .briefmap.toml 생성 또는 로컬 Ollama 기반 시맨틱 하이브리드 검색
briefmap init --dir /path/to/docs
briefmap embed --dir /path/to/docs --provider ollama --model bge-m3
briefmap search "로그인 인증 정책" --dir /path/to/docs --semantic
```

---

## MCP 서버 연동

`briefmap mcp`는 표준 **Model Context Protocol (JSON-RPC 2.0)**을 `stdio`(내장 실시간 파일 워처 포함) 및 로컬 Streamable HTTP로 지원합니다.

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

### 로컬 Streamable HTTP 서버

```bash
briefmap mcp --dir /path/to/your/docs --http 127.0.0.1:7742 --token your-local-secret
```

제공 MCP 도구 8종: `briefmap_map`, `briefmap_changes`, `briefmap_search`, `briefmap_outline`, `briefmap_read`, `briefmap_links`, `briefmap_audit`, `briefmap_patch`.

---

## AI 에이전트 연동 및 실전 절감량 측정

봇 시스템 프롬프트나 `AGENTS.md`에 바로 복붙할 수 있는 영문/한글 행동 규칙은 [`docs/agent-prompt.md`](docs/agent-prompt.md)에 정리되어 있습니다.

```bash
export BRIEFMAP_LOG_USAGE=1   # 또는 명령마다 --log-usage 추가
briefmap usage --dir /path/to/docs
```

---

## 주요 명령 요약

| 명령 | 역할 | 주요 옵션 |
| :--- | :--- | :--- |
| `index` | 워크스페이스 인덱스 생성 및 증분 갱신 | `--force`, `--local-index` |
| `init` | 선택적 `.briefmap.toml` 프로젝트 설정 파일 템플릿 생성 | `--force` |
| `embed` | Opt-in Layer-2 섹션 증분 임베딩 (로컬 Ollama / OpenAI 호환 API) | `--provider`, `--endpoint`, `--model`, `--batch 32`, `--limit N` |
| `audit` | 토큰 분포, 아카이브/중복 낭비, 암묵적 멘션, 임베딩 현황 진단 | `--top 10` |
| `map` | 활성 폴더, 백링크 허브 문서, 최근 수정 문서 요약 지도 | `--folders 12`, `--hubs 10`, `--recent 8` |
| `search <검색어>` | Dual FTS5(한/영) + 인라인 연산자 + Opt-in `--semantic` RRF | `--where k=v`, `--after`, `--before`, `--sort`, `--semantic`, `--budget 600` |
| `outline <문서>` | Frontmatter, `META_DRIFT`, 자동 압축 목차(`sec_date`), `NEWER_REFS` | `--tail N`, `--limit N`, `--all` |
| `read <대상>` | 토큰 상한 강제 섹션/라인 리더 (`문서#슬러그`) | `--max-tokens 800`, `--tail`, `--tail-lines N`, `--around <line>`, `--cursor N`, `--shallow` |
| `patch <대상>` | `section_hash` 기반 충돌 방지 섹션 수정/추가 | `--expected-hash <h>`, `--append`, `--content <text>`, `--file <path>` |
| `links <문서>` | 정방향 링크, 깨진 링크, 활성 백링크, 2-홉 연관 문서 | `--hops 1\|2`, `--limit 15`, `--include-archive` |
| `changes` | 리비전 델타(`--since`), Git 변경 섹션, 또는 최근 수정 파일 | `--since <rev>`, `--since-hours 24`, `--limit 30` |
| `watch` | 포그라운드 실시간 파일 워처 | `--debounce-ms 250` |
| `daemon <동작>` | 백그라운드 워처 데몬 관리 (`start`, `stop`, `status`) | `--dir <경로>`, `--format json` |
| `mcp` | 네이티브 MCP 서버 실행 (`stdio` 기본, `--http` 선택) | `--http 127.0.0.1:7742`, `--token <t>`, `--no-watch` |
| `usage` | `usage.jsonl`에 누적된 실전 토큰 절감 통계 집계 | `--format agent\|json` |

---

## 로드맵

- [x] **v0.1**: 결정론적 파서, Dual FTS5(한/영), 아카이브·중복 격리, 점진 탐색 CLI, 사용량 텔레메트리, 벤치마크 하네스.
- [x] **v0.2**: `read --tail` 및 `outline --tail`, 신선도·`active/draft` 랭킹 + `NEWER_REFS` 경고, `git diff` 섹션 감지, 백그라운드 파일 워처 데몬, 네이티브 MCP 서버(`stdio` + HTTP), `section_hash` 안전 섹션 `patch`.
- [x] **v0.3**: 문서 제목/별칭 기반 암묵적 엔티티 그래프(`MENTIONS`), 선택적 `.briefmap.toml` 설정, Opt-in Layer-2 시맨틱 임베딩 & RRF 하이브리드 검색(Ollama + OpenAI 호환 API), GitHub Actions CI + GoReleaser 크로스플랫폼 자동 릴리즈 + `npx` 래퍼 패키지.

---

## 라이선스

[MIT](LICENSE)
