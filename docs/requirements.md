# 요구사항 참조

요구사항의 원본(source of truth)은 orbit 레포에 있다. 이 레포에 복사하지 않는다.

## 위치

| 항목 | 값 |
| --- | --- |
| 레포 | https://github.com/ORBIT-CLOUD-LABS/orbit |
| 경로 | `docs/` |

## 읽는 방법

1. 로컬 경로가 있으면 읽기 전에 `git -C ../orbit pull` 로 최신화한다.
2. 로컬에 없으면 GitHub 에서 읽는다.

   ```bash
   # 파일 목록
   gh api repos/ORBIT-CLOUD-LABS/orbit/contents/docs --jq '.[].name'
   # 파일 내용
   gh api repos/ORBIT-CLOUD-LABS/orbit/contents/docs/<파일명> -H 'Accept: application/vnd.github.raw'
   ```

3. 둘 다 안 되면 추측해서 작성하지 말고 사용자에게 요구사항을 요청한다.

## 이 레포에서 보는 문서

| 문서 | 이 레포에서 보는 내용 |
| --- | --- |
| `flow.md` | 차량이 거치는 순서(체크인 → 매니페스트 → 다운로드 → 설치 → 보고), 재시도와 예비 Edge 동작, 카나리 판정, 다운로드 차단과 퍼지 |
| `api.md`, `api-spec.md` | 관리 앱과 실행 서버가 부르는 관리자 API의 요청·응답 |
| `infrastructure.md` | 부하 발생기 io(§6), 클러스터·VM·VIP 배치(§1~2, §7), 모니터링 VM(§3) |

서버 동작은 문서와 함께 orbit-server 코드로 확인한다.

## 부하 시험 기준

| 항목 | 기준 |
| --- | --- |
| 부하를 주는 것 | io에서 실제 차량 에이전트(`orbit-vehicle-agent`) 컨테이너. 관리 앱(`app/`) 또는 실행 서버(`orbit-runserver`)가 띄운다 |
| 경로 | 차량과 같은 길. io → fw 바깥 VIP → 리버스 프록시 → 클러스터 입구. 실행 서버는 `-pinned-address`로 이 주소를 고정한다 |
| 시험 조건 기록 | 차량 수, 묶음 구성, 에이전트·서버·Edge 이미지, 접속 경로. 판정 보고서가 함께 적는다. 비교하는 회차는 조건을 같게 둔다 |
| 합격 기준 | 복구 시간, 오류율, 응답 시간 p95·p99, 유실 건수. io의 `criteria.json`에서 읽는다 |
| 동시 실행 | 회차는 한 번에 하나만 돌린다. 실행 서버가 작업을 순서대로 처리한다 |
| 시험 데이터 정리 | 관리자 API로 캠페인, 펌웨어, 차량을 지운다. 진행 중인 캠페인은 비활성으로 바꾼 뒤 지운다 |
| 지표와 로그 | metric VM의 Prometheus와 log VM의 Elasticsearch. Grafana를 거쳐 읽는다 ([monitoring-targets.md](monitoring-targets.md)) |
| label | 차량 ID·토큰을 지표 label로 남기지 않는다 |

Phase 1의 k6 실험 기준(orbit#23, orbit#24)과 스크립트는 [k6/README.md](../k6/README.md)에 있다. 지금 환경에서는 쓰지 않는다.

## 규칙

- 설정을 작성하기 전에 관련 요구사항을 먼저 읽는다.
- 요구사항 문서는 읽기만 한다. orbit 레포를 수정하지 않는다.
- 요구사항이 모호하거나 실제 구성과 다르면 임의로 해석하지 말고 질문한다.
