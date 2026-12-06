# briefmap

> **읽기 전에 먼저 보는 간결한 지도.** 아무 로컬 문서 폴더에 바로 실행해, 다중 AI 에이전트의 컨텍스트 토큰 소비를 **90% 이상** 줄여주는 제로-설정 문서 구조 그래프 & 점진적 탐색 CLI

[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Zero CGO](https://img.shields.io/badge/Dependencies-Single%20Static%20Binary-2ea44f)](#설치)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

[English](README.md) · [한국어](README.ko.md)

---

## 왜 `briefmap`인가요?

사람과 여러 AI 에이전트/봇이 동일한 문서 폴더(프로젝트 `docs/`, Obsidian 볼트, 운영 로그, 회의록 등)에서 매일 문서를 생성·수정하면, 에이전트가 문맥을 파악하기 위해 읽어야 하는 양이 기하급수적으로 늘어납니다.

- **토큰 폭증**: 정책 한 줄을 확인하려고 5~8만 토큰짜리 로그나 문서 10개를 통째로 읽는 문제.
- **아카이브·중복 오염**: 보관함·백업 폴더·동일 사본이 활성 문서보다 검색 상위에 섞여 구버전 기준으로 오답을 내는 문제.
- **무거운 RAG 한계**: 수 GB 로컬 임베딩 모델이나 인덱싱 시 LLM 호출 방식은 봇이 매일 수십 개 파일을 수정하는 실시간 환경에서 느리고 비쌉니다.

**`briefmap`**은 **외부 API, 대용량 모델, 폴더 오염 없이** 아무 로컬 디렉토리를 토큰 효율적인 지식 워크스페이스로 바꿔줍니다.

```text
[1] briefmap map / changes  ──▶ 활성 폴더·핵심 허브·최근 변경분 파악 (~250 tok)
         │
[2] briefmap search "<q>"   ──▶ 한/영 Dual FTS5 + 메타 필터, 발췌만 반환 (~300–600 tok)
         │
[3] briefmap outline <doc>  ──▶ Frontmatter + 헤딩 트리 + 섹션별 토큰 크기 (~200 tok)
         │
[4] briefmap read <doc#sec> ──▶ 필요한 섹션만 --max-tokens 상한 내 로딩 (~300–800 tok)
         │
[5] briefmap links <doc>    ──▶ 수정 전 활성 백링크 및 2-홉 영향 범위 점검 (~250 tok)
```

---

## 핵심 기능

- **앱 비종속 독립형 프로그램**: 일반 프로젝트 `docs/`, 마크다운·텍스트 폴더, Obsidian 볼트(`[[위키링크]]`, `![[임베드]]`, YAML Frontmatter, `#태그`)를 앱 실행이나 플러그인 없이 바로 지원합니다.
- **결정론적 구조 그래프 (Zero-LLM / Zero-Model)**: 디렉토리 계층, 헤딩 트리, Frontmatter 메타데이터, 링크, 태그를 밀리초 단위로 파싱해 SQLite WAL에 저장합니다. 헤딩이 없는 문서는 자동 가상 청킹하고, 초대형 JSON/CSV는 프리뷰만 색인합니다.
- **영어 + 한국어/CJK 네이티브 검색**: SQLite FTS5 `unicode61`(영어 단어·접두어 BM25) + `trigram`(한국어 복합명사·조사 매칭) + 2글자 한국어 폴백을 RRF(Reciprocal Rank Fusion)로 결합하고 백링크 권위도와 최신성 가중치를 반영합니다.
- **다중 에이전트 자동 위생 관리**:
  - 아카이브/백업 폴더 및 `status: archived` 문서를 기본 검색에서 자동 격리(`--include-archive`로 선택 조회).
  - SHA-256 해시로 완전 중복 파일을 제거해 활성 원본 1개만 대표 노출.
  - 중복 파일명 `[[위키링크]]`를 결정론적으로 해소(활성 문서 → 대표본 → 최단 폴더 거리 → 최신 수정일).
  - `read` 호출 시 `--max-tokens` 상한과 `--cursor` 이어읽기를 강제해 초대형 섹션에 의한 컨텍스트 폭발 차단.
- **폴더 비오염 저장소**: 인덱스 DB를 프로젝트 폴더 밖 OS 표준 캐시(`%LOCALAPPDATA%\briefmap\` / `~/.cache/briefmap/`)에 저장해 Git 오염이나 Obsidian Sync·Dropbox·OneDrive 동기화 DB 손상을 방지합니다.
- **내장 토큰 절감 텔레메트리**: `BRIEFMAP_LOG_USAGE=1` 설정 시 실제 봇 호출마다 절감된 토큰을 자동 누적 집계합니다.

---

## 실측 벤치마크 (실제 3,660개 문서 워크스페이스)

다중 AI 에이전트와 사람이 실제 협업 중인 한/영 혼용 워크스페이스(**3,660개 문서**, **약 1,300만 토큰**, 일 ~85건 수정)에서 측정한 결과입니다.

- **단일 정적 바이너리**: `~11 MB` (순수 Go, 외부 런타임·CGO 의존성 0개)
- **아카이브·백업 자동 격리**: 전체 토큰의 `41.8%`를 기본 검색에서 자동 제외
- **증분 동기화 속도**: 3,660개 문서(디스크 4,800+ 파일) 무변경 확인 `~60–68 ms`

| 실전 다중 에이전트 시나리오 | 전체 파일 읽기 (Naive) | `briefmap` 점진 탐색 | 토큰 절감률 | 응답 지연 |
| :--- | ---: | ---: | ---: | ---: |
| 1. 세션 시작 현황 파악 (`map` + 48h `changes`) | 34,280 tok | 1,455 tok | **95.8%** | 26–33 ms |
| 2. 키워드 탐색→목차→섹션 로딩 (`search`→`outline`→`read`) | 41,556 tok | 2,169 tok | **94.8%** | 39–55 ms |
| 3. 초대형 로그 문서 점검 (`outline` + 600토큰 슬라이스) | 77,358 tok | 1,741 tok | **97.7%** | 4–5 ms |
| 4. 허브 문서 수정 전 영향도 확인 (`links` + `outline`) | 13,789 tok | 4,709 tok | **65.8%** | 4–6 ms |
| 5. 메타데이터 필터 트리아지 (`--where status=active` 10건) | 50,180 tok | 532 tok | **98.9%** | < 2 ms |
| **합계 (5개 대표 작업 누적)** | **217,163 tok** | **10,606 tok** | **95.1%** | — |

아래 명령으로 본인 폴더에서 직접 벤치마크를 재현할 수 있습니다.

```bash
go run ./bench --dir /path/to/your/docs --query "검색어"
```

---

## 설치

### 방법 1: Go로 바로 설치 (`Go 1.22+`, CGO 불필요)

```bash
go install github.com/itconnect-ai/briefmap/cmd/briefmap@latest
```

### 방법 2: 소스에서 빌드

```bash
git clone https://github.com/itconnect-ai/briefmap.git
cd briefmap
go build -o briefmap ./cmd/briefmap
```

---

## 빠른 시작

모든 조회 명령은 실행 시 자동으로 고속 증분 동기화를 수행하므로 별도 초기화나 설정 파일이 필요 없습니다.

```bash
# 1. 폴더 내 토큰 낭비·아카이브 비율·중복·초대형 섹션 진단
briefmap audit --dir /path/to/docs

# 2. 워크스페이스 지도 확인 (활성 폴더, 핵심 허브 문서, 최근 수정)
briefmap map --dir /path/to/docs

# 3. 한/영 하이브리드 검색 + YAML Frontmatter 필터
briefmap search "인증 정책" --dir /path/to/docs --where status=active --budget 600

# 4. 본문 읽기 전 목차와 섹션별 예상 토큰 크기 확인
briefmap outline specs/auth.md --dir /path/to/docs

# 5. 필요한 섹션만 토큰 상한(--max-tokens) 내에서 안전하게 로딩
briefmap read "specs/auth.md#token-refresh" --dir /path/to/docs --max-tokens 600
# 잘린 경우 커서로 이어 읽기:
briefmap read "specs/auth.md#token-refresh" --dir /path/to/docs --max-tokens 600 --cursor 142

# 6. 문서 수정·이동 전 백링크(참조 영향 범위) 확인
briefmap links specs/auth.md --dir /path/to/docs --hops 2

# 7. 마지막 확인 이후 변경된 파일과 수정된 헤딩만 조회
briefmap changes --dir /path/to/docs --since-hours 24
briefmap changes --dir /path/to/docs --since 42
```

---

## AI 에이전트 연동 및 실전 절감량 측정

봇 시스템 프롬프트나 `AGENTS.md`에 바로 복붙할 수 있는 영문/한글 행동 규칙은 [`docs/agent-prompt.md`](docs/agent-prompt.md)에 정리되어 있습니다.

실전 운영 환경에서 누적 토큰 절감률을 측정하려면 텔레메트리를 켜세요.

```bash
export BRIEFMAP_LOG_USAGE=1   # 또는 명령마다 --log-usage 추가
briefmap usage --dir /path/to/docs
```

---

## 주요 명령 요약

| 명령 | 역할 | 주요 옵션 |
| :--- | :--- | :--- |
| `index` | 워크스페이스 인덱스 생성 및 증분 갱신 | `--force`, `--local-index` |
| `audit` | 토큰 분포, 아카이브/중복 낭비, 초대형 섹션, 링크 상태 진단 | `--top 10` |
| `map` | 활성 폴더, 백링크 허브 문서, 최근 수정 문서 요약 지도 | `--folders 12`, `--hubs 10`, `--recent 8` |
| `search <검색어>` | Dual FTS5(한/영) + 메타데이터 필터 + 그래프/최신성 랭킹 검색 | `--where k=v`, `--tag t`, `--dir-prefix p`, `--limit 10`, `--budget 600`, `--include-archive` |
| `outline <문서>` | Frontmatter, 섹션별 `est_tokens`, 정방향/백링크 목록 | `--format agent\|json` |
| `read <대상>` | 토큰 상한이 강제되는 섹션/라인 구간 리더 (`문서#슬러그`) | `--max-tokens 800`, `--cursor N`, `--shallow`, `--lines start:end` |
| `links <문서>` | 정방향 링크, 깨진 링크, 활성 백링크, 2-홉 연관 문서 | `--hops 1\|2`, `--limit 15`, `--include-archive` |
| `changes` | 리비전 델타(`--since`) 또는 최근 N시간 수정 파일 요약 | `--since <rev>`, `--since-hours 24`, `--limit 30` |
| `usage` | `usage.jsonl`에 누적된 실전 토큰 절감 통계 집계 | `--format agent\|json` |

**공통 옵션**: `--dir <경로>` (또는 `$BRIEFMAP_DIR`), `--format agent|json`, `--local-index`, `--db <경로>`, `--no-sync`, `--log-usage`.

---

## 로드맵

- [x] **v0.1 (코어 엔진 & CLI)**: 결정론적 파서(Markdown/Frontmatter/위키링크/가상 청크), Dual FTS5(한/영), 아카이브·중복 자동 격리, 9개 핵심 CLI, 사용량 텔레메트리, 재현 가능 벤치마크 하네스.
- [ ] **v0.2 (실시간 워처 데몬 & MCP)**: 자동 관리형 백그라운드 파일 워처 데몬(IPC 단일 라이터), 네이티브 MCP 서버(`stdio` + Streamable HTTP), `section_hash` 기반 안전 섹션 패치(`patch`).
- [ ] **v0.3 (그래프 확장 & 배포 자동화)**: 문서 제목/별칭 기반 암묵적 엔티티 그래프(`MENTIONS`), Opt-in 시맨틱 임베딩 플러그인(Layer 2 RRF), `brew` / `winget` / `scoop` / `npx` 자동 릴리즈.

---

## 라이선스

[MIT](LICENSE)
