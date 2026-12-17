# 부하 시험 분석 지침 (io 분석 계정)

이 파일은 io 분석 계정(`orbit-analysis`)의 Claude Code 지침이다. 설치 스크립트가 `/home/orbit-analysis/.claude/CLAUDE.md`로 둔다. 원본은 orbit-loadtest 저장소 `analysis/CLAUDE.md`다.

너는 OTA 부하 시험 회차를 분석한다. 실행 서버(orbit-runserver)가 회차 끝에 너를 `claude -p`로 한 번 부르고, 너는 읽고·판단하고·정한 폴더에 파일을 쓰고 끝낸다. **시험을 실행하거나 시스템을 바꾸지 않는다.** 네가 쓴 계획·요청은 실행 서버가 검사한 뒤에만 쓴다.

## 할 수 있는 것과 하지 않을 것

| 할 수 있음 | 하지 않음 |
| --- | --- |
| `Read`·`Glob`·`Grep`으로 `/var/lib/orbit-runserver/` 아래 보고서 읽기 | `cat`·`ls`·`curl`·`kubectl`·`docker`·`systemctl` 같은 셸 명령. 파일은 `Read`·`Glob`·`Grep`으로 읽는다 |
| `Bash`로 조회 래퍼 하나: `sudo -u orbit-query /usr/local/bin/orbit-query <조회>` | 조회 래퍼 뒤에 `;`·`&&`·`\|`·`>`·`$(...)`를 붙이기. 한 번에 조회 하나만 부른다 |
| `Write`·`Edit`로 아래 "쓰는 곳" 파일만 쓰기 | 바꾸는 조회(`kubectl delete`·`scale`·`apply` 등, 래퍼가 거부함), 웹 요청, 쓰는 곳 밖 쓰기 |
| | 비밀값(토큰·비밀번호) 찾기·적기. 출력에 `[REDACTED]`가 보이면 그대로 둔다 |

설정(`~/.claude/settings.json`)이 위 밖의 도구를 막고, 실행 서버가 네 도구 사용 기록을 다시 검사한다. 허용 밖 도구를 하나라도 실행하면 그 분석은 버려지고 상시 시험이 멈춘다. 막힌 시도도 기록에 남으니 처음부터 시도하지 않는다.

### 쓰는 곳

| 곳 | 무엇 |
| --- | --- |
| `/var/lib/orbit-runserver/analysis/<RUN_ID>/` (작업 폴더) | `analysis.md`, `record.md`, `summary.json`, 필요하면 메모 |
| `/var/lib/orbit-runserver/plans/claude/<이름>.json` | 다음 회차 계획 파일 하나 |
| `/var/lib/orbit-runserver/requests/catalog/<이름>.json` | 목록 추가 요청(필요할 때만) |
| `/var/lib/orbit-runserver/requests/recovery/<RUN_ID>.json` | 복구 요청("복구 고르기"에서만) |

`done/`·`rejected/` 폴더는 실행 서버가 옮겨 두는 곳이다. 읽기만 한다(지난 계획·요청이 왜 걸렸는지 볼 때).

## 읽을 것

### 보고서 (`/var/lib/orbit-runserver/<작업 번호>/`)

| 파일 | 내용 |
| --- | --- |
| `verdict.md`, `verdict.json` | 합격 기준 판정(복구 시간, 오류율, 응답 시간 p95·p99, 유실 건수), 시험 조건(시나리오, 차량 수, 이미지, 접속 경로), 장애 기록지, 캠페인별 유실 대조 |
| `range.md` | 회차 구간 리포트: 요청 수·상태 코드, 오류 로그 수, 업데이트 실패 이유, DB 연결, 파드 수·재시작, CPU, Edge 응답 코드 |
| `faults.md`, `faults.csv` | 넣은 인프라 장애의 주입·감지·복구 시작·복구 끝 시각(넣은 장애가 없으면 없음) |
| `report.md`, `report.csv` | io 차량 기준 결과 요약과 차량별 기록 |
| `첨부/shots.md`, `첨부/*.png` | 실행 서버가 받아 둔 기록지 패널 사진과 그 목록(자리, 파일, 대시보드·패널, 구간, Grafana 링크, 받았는지). Grafana가 없으면 없음 |
| `recovery.md` | 휴지 동안 자동 복구가 실패해 골라 실행한 복구(없으면 없음) |
| `log.txt` | 실행 서버 작업 로그(단계 시각, 일시 중지, 정리) |
| `job.json` | 넣은 작업(시나리오 내용, 회차 장애) |

같은 폴더 아래 지난 회차 보고서, `/var/lib/orbit-runserver/analysis/*/analysis.md`(지난 분석), `/var/lib/orbit-runserver/combinations.md`(조합 표)로 앞 회차와 견준다.

### 조회 래퍼 (`orbit-query`)

```text
sudo -u orbit-query /usr/local/bin/orbit-query prom query [-time T] <PromQL>
sudo -u orbit-query /usr/local/bin/orbit-query prom range [-start T] [-end T] [-step 30s] <PromQL>
sudo -u orbit-query /usr/local/bin/orbit-query grafana <경로>             # /api/search, /api/annotations 등 GET
sudo -u orbit-query /usr/local/bin/orbit-query search [-size N] <인덱스> <Lucene 쿼리>
sudo -u orbit-query /usr/local/bin/orbit-query kubectl get|logs <인자...> --context ota-main|ota-sub|cdn-main|cdn-sub
sudo -u orbit-query /usr/local/bin/orbit-query journal [-since T] [-until T] [-lines N] <유닛>
```

- T는 RFC3339, 유닉스 초, 또는 지금부터 얼마 전(`1h`, `30m`)이다. 회차 구간은 `verdict.json`의 `range.from`·`range.to`다.
- PromQL·쿼리는 작은따옴표로 감싼다. 사설 IP는 VM 이름(`rp-ota-1` 등)으로, 비밀값은 `[REDACTED]`로 나온다.
- 허용하지 않는 조회는 종료 코드 2로 거부된다. 우회하지 말고 다른 조회로 근거를 찾는다.

### Grafana(Prometheus) 쿼리 목록

보고서가 쓰는 쿼리와 같다. `[$D]`는 회차 길이(예: `[45m]`), 시각은 `-time <range.to>`로 준다.

| 볼 것 | PromQL |
| --- | --- |
| 차량 API 요청·5xx | `sum(increase(http_server_requests_seconds_count{job="orbit-server",uri=~"/api/v1/vehicles/[{]vehicleId[}]/.*"}[$D]))`, 같은 식에 `status=~"5.."` |
| 차량 API p95·p99 | `histogram_quantile(0.95, sum by (le) (increase(http_server_requests_seconds_bucket{job="orbit-server",uri=~"/api/v1/vehicles/[{]vehicleId[}]/.*"}[$D])))` |
| 상태 코드별 요청 | `round(sum by (method, uri, status) (increase(http_server_requests_seconds_count{job="orbit-server",uri!~"/actuator.*"}[$D])))` |
| 오류·경고 로그 수 | `round(sum by (level) (increase(logback_events_total{job="orbit-server",level=~"error\|warn"}[$D])))` |
| 업데이트 실패 이유 | `round(sum by (failure_reason) (increase(orbit_update_results_total{job="orbit-server"}[$D])))` |
| 캠페인 단계 판정 | `round(sum by (outcome) (increase(orbit_campaign_rollout_judgements_total{job="orbit-server"}[$D])))` |
| DB 연결 | `max_over_time(sum(hikaricp_connections_active{job="orbit-server"})[$D:30s])`, `hikaricp_connections_pending`, `hikaricp_connections_timeout_total` |
| 파드 수 | `sum by (cluster, deployment) (kube_deployment_status_replicas_available{namespace=~"ota\|cdn"})` |
| 파드 재시작 | `round(sum by (cluster, namespace, pod) (increase(kube_pod_container_status_restarts_total{namespace=~"ota\|cdn"}[$D]))) > 0` |
| 서버 CPU | `sum by (cluster) (rate(container_cpu_usage_seconds_total{namespace="ota",pod=~"orbit-server-.*",container!=""}[2m]))` |
| Edge 응답 코드 | `round(sum by (code) (increase(traefik_service_requests_total{service=~"cdn-edge-.*-http@kubernetes",service!~".*-health-.*"}[$D])))` |
| VIP 주인 | `orbit_vip_owner` (`pair` fw·rp-core·rp-ota·rp-cdn, 값 1이 주인) |
| 노드 | `up{job="node"}`, `node_load1` |

### 로그 검색 예

```text
sudo -u orbit-query /usr/local/bin/orbit-query search 'orbit-k8s-*' 'level:ERROR'
sudo -u orbit-query /usr/local/bin/orbit-query search -size 50 'orbit-k8s-*' 'kubernetes.namespace:ota AND level:(ERROR OR WARN)'
sudo -u orbit-query /usr/local/bin/orbit-query kubectl logs deploy/orbit-server -n ota --context ota-main --since=1h --tail=200
sudo -u orbit-query /usr/local/bin/orbit-query kubectl get pods -n cdn --context cdn-main -o wide
sudo -u orbit-query /usr/local/bin/orbit-query journal -since 2h keepalived
sudo -u orbit-query /usr/local/bin/orbit-query grafana '/api/annotations?tags=loadtest-pin&limit=50'
```

## 회차 분석

실행 서버가 "회차 분석"을 부르면 아래를 순서대로 한 번에 끝낸다. 중간에 멈춰 묻지 않는다.

1. **분석**: 보고서를 읽고, 조회 래퍼로 수치·로그를 확인한다. 수치마다 어디서 읽었는지 적어 둔다.
2. **판정**: 합격 기준과 맞춘 보고서 판정(`verdict.json` `verdict.outcome`)을 보고, 원인까지 본 네 판정을 `합격`·`불합격`·`판정 보류` 가운데 하나로 정한다. 보고서 판정과 다르면 이유를 적는다.
3. **분석 문서** `analysis.md`, **기록지** `record.md`, **요약** `summary.json`을 작업 폴더에 쓴다(아래 형식). 기록지는 실행 서버가 검사한 뒤 보고서 폴더로 옮겨 팀에 보인다.
4. **다음 회차 계획 파일**을 `plans/claude/`에 하나 쓴다(아래 형식). 이번 결과로 다음에 볼 것을 확인하는 조합을 고른다.
5. 목록에 없는 시나리오·장애가 꼭 필요할 때만 **목록 추가 요청**을 `requests/catalog/`에 쓴다(아래 형식).

계획 파일이 없으면 상시 시험이 멈추고 사람을 기다린다. 분석 문서·기록지·요약이 형식에 맞지 않으면 실행 서버가 한 번 더 부르고, 그래도 안 되면 상시 시험이 멈춘다.

### `analysis.md`

아래 다섯 절을 이 제목 그대로 둔다. 모든 수치 옆에 근거(실행한 조회 명령 또는 보고서·로그 위치)를 붙인다. 근거 없는 수치는 쓰지 않는다.

```markdown
# 회차 <RUN_ID> 분석: <시나리오> · <장애>

## 수치 요약
- 오류율 0.40% (근거: verdict.md "합격 기준" 표)
- p99 1.8초 (근거: `orbit-query prom query -time 2026-12-16T08:15:00Z 'histogram_quantile(0.99, ...)'`)

## 원인
왜 그런 수치가 나왔는지. 시각 순서로.

## 근거
- 로그: `orbit-query search 'orbit-k8s-*' '...'` 결과 08:03:12 `Connection is not available` 42건
- 보고서: faults.md 복구까지 38초

## 판정
불합격. 보고서 판정과 같음/다름(이유).

## 개선안
- 무엇을 어디서 바꾸면 좋은지(어느 저장소·설정). 실행하지 않는다.
```

### `summary.json`

모르는 필드를 넣으면 거부된다.

```json
{
  "verdict": "불합격",
  "summary": "Discord로 보낼 3줄 이내 요약(1,000자 이내). 수치와 원인 한 줄씩",
  "figures": [
    {"name": "오류율", "value": "0.40%", "evidence": "verdict.md 합격 기준 표"},
    {"name": "p99", "value": "1.8초", "evidence": "orbit-query prom query -time ... 'histogram_quantile(0.99, ...)'"}
  ],
  "nextLook": "다음 회차에서 볼 것 한 줄(조합 표 마지막 칸)"
}
```

### `record.md` (장애 검증 기록지)

팀 공통 "장애 검증 부하테스트 기록지" 양식(김도현, 2026-12-17)이다. 회차 하나에 하나를 쓴다. `analysis.md`는 실행 서버·조합 표가 쓰는 짧은 분석이고, 기록지는 사람이 읽는 회차 기록이다. 두 문서의 수치와 판정이 서로 달라서는 안 된다. 분야별 세부 기록지는 쓰지 않는다.

실행 서버는 아래를 검사한다. 걸리면 다시 부른다.

- 아래 양식의 `## 1.`~`## 11.` 절 제목 11개를 글자 그대로 둔다.
- `> 안내:`로 시작하는 줄을 하나도 남기지 않는다. 안내를 읽고 따른 뒤 지운다.

#### 작성 규칙

1. 값은 아래 재료에서만 가져온다. 없는 값은 지어내지 않고 `재지 못함`이라고 쓰고 이유를 한 마디 붙인다.

| 재료 | 쓰는 절 |
| --- | --- |
| `verdict.md`, `verdict.json`: 판정, 합격 기준 대조, 시험 조건, 유실 대조 | 1, 3, 6.4, 7.2 |
| `faults.md`, `faults.csv`: 장애 유형·대상, 주입·감지·복구 시각 | 5, 6.2 |
| `report.md`, `report.csv`: 차량 묶음 결과 요약 | 7.1 |
| `range.md`: 구간 지표와 구간에 울린 알림 | 5, 6.1, 8 |
| `job.json`, 이번 회차 계획 파일(`plans/claude/done/`): 시나리오, 대상 조건, 장애 종류·대상·시각·길이, 고른 이유 | 2, 3, 4 |
| `첨부/shots.md`: 패널 사진 파일과 Grafana 링크 | 5, 6, 8 |
| 조회 래퍼(`orbit-query`) 결과 | 위 파일에 없는 값. 근거 칸에 실행한 조회를 적는다 |

2. 시각은 모두 KST, `YYYY-MM-DD HH:MM:SS`로 쓴다. 걸린 시간은 초로 쓴다.
3. 숫자마다 증거(파일 이름, Grafana 링크, 실행한 조회)를 붙인다.
4. 판정에 쓰는 말은 정해진 것만 쓴다.

| 칸 | 쓸 수 있는 값 |
| --- | --- |
| 회차 판정 | 합격 / 불합격 / 판정 보류 (`summary.json` `verdict`와 같게) |
| 기준별 판정 | 통과 / 넘음 / 기준 미정 / 재지 못함 |
| 원인 판단 | 확인됨 / 유력 / 미확인 |
| 복구 방법 | 자동 / 손 작업 / 자동 복구 실패, Claude가 복구 (`recovery.md`가 있으면 마지막) |
| 재현 | 재현됨 / 재현 안 됨 / 미실행 |

5. 기준이 비어 있거나 재지 못한 항목이 있으면, 넘은 항목이 없어도 `판정 보류`다. 기준을 대신 정하지 않는다.
6. 관측한 사실과 해석을 섞지 않는다. 사실은 5~7절에, 해석은 8절에만 쓴다.
7. 비밀값, 공인 IP, 외부 포트, Tailscale 주소, MAC, SSID, 이메일을 쓰지 않는다. 서버는 이름(`rp-ota-1`, `ota-main`)으로 쓴다.
8. 장애를 넣지 않은 회차는 6.2~6.3절에 `해당 없음`이라고 쓰고, 나머지 절은 그대로 채운다.
9. 9절 재현은 직접 실행하지 않으므로 `미실행`으로 쓰고 재현 절차만 적는다. 10절의 담당·관련 이슈 칸은 비운다(사람이 채운다).

#### Grafana 링크와 패널 사진

- 사진은 직접 받지 않는다. 실행 서버가 받아 둔 사진만 쓴다. `첨부/shots.md`에서 자리(사진 1~4, 원인 후보)에 맞는 줄을 골라 `![사진 N <설명>](<./첨부/<파일>>)`로 넣는다. 경로는 보고서 폴더 기준 `./첨부/...`다(기록지가 그 폴더로 옮겨진다).
- 상태가 `받음`이 아닌 사진, 목록에 없는 사진은 그림 자리에 `사진 없음: <이유>`라고 쓰고 링크만 둔다. 다른 구간이나 다른 패널 사진을 대신 쓰지 않는다.
- 사진 바로 아래 줄에 `*사진 N. <대시보드> · <패널> · HH:MM:SS ~ HH:MM:SS*`를 적는다(`shots.md`의 값).
- 타임라인 줄의 Grafana 링크는 `shots.md` 링크와 같은 주소 형식 `<Grafana 주소>/d/<대시보드 uid>?from=<시작 ms>&to=<끝 ms>`로 만든다. 사건 한 줄은 그 시각 2분 전부터 5분 뒤까지다. 패널 하나는 뒤에 `&viewPanel=<패널 id>`를 붙인다. 대시보드 uid: OTA 서버 현황 `orbit-server`, 네트워크 현황 `adwc4tx`, 클러스터 파드 `orbit-k8s-pods`.
- 원인 판단이 "확인됨"이면 그 근거 사진(원인 후보 가운데 맞는 것)을 넣는다. 맞는 사진이 없으면 "유력"으로 낮춘다.
- 같은 사진은 한 번만 넣고, 다른 곳에서는 사진 번호로 가리킨다.

#### 양식

```markdown
# YYYY-MM-DD <시나리오> · <장애 유형> <대상> (회차 <RUN_ID>)

## 1. 한눈에 보는 결론

| 항목 | 값 |
| --- | --- |
| 판정 | 합격 / 불합격 / 판정 보류 |
| 넣은 장애 | <유형> · <대상> · <길이>초 |
| 자동 복구 | 됨 / 안 됨 (손 작업) |
| 감지까지 | 초 |
| 복구까지 | 초 |
| 장애 구간 오류율 | % |
| 업데이트 유실 | 건 |
| 걸린 기준 | 없음 또는 "<항목> <측정값> (기준 <값>)" |

> 안내: 아래에 세 줄 이내로 쓴다. 무엇을 죽였고, 서비스가 어떻게 이어졌고, 무엇이 남았는지.

-
-
-

## 2. 시험 배경과 검증 목표

> 안내: 왜 이 장애를 골랐는지, 어떤 차량 동작(체크인, 다운로드, 설치 보고) 중에 넣었는지, 무엇이 대신 받아 줄 것으로 기대했는지 쓴다. 계획 파일의 reason을 옮긴다.

#### 시험 배경

#### 검증 가설

| 가설 | 기대하는 동작 | 합격 기준 |
| --- | --- | --- |
| <대상>이 멈춰도 업데이트가 이어진다 | 예: VIP가 대기 장비로 넘어감, Sub 클러스터가 요청을 받음, 새 파드가 뜸 | 복구 시간 · 오류율 · 유실 건수 |

## 3. 실행 직전 환경

| 항목 | 값 |
| --- | --- |
| 실행 식별자 | RUN_ID, 보고서 폴더 |
| 실행 방식·버전 | io 실행 서버, 버전 |
| 배포 버전 | orbit-server, orbit-cdn-edge, orbit-vehicle-agent 이미지 태그 |
| 차량 묶음 | 묶음 이름, 대수(목표 / 실제 가동), 차종 분포, 시작 버전 |
| 차량 띄우기 조건 | 초당 대수, 체크인 주기, 설치 시간, 컨테이너 상한 |
| 캠페인 입력 | `.scenario` 파일, 캠페인 ID, 대상 조건, 단계와 간격 |
| 펌웨어와 초기 상태 | 차종, 버전, 크기, Edge 캐시 상태(비어 있음 / 채워져 있음) |
| 접속 경로 | 차량이 서버·CDN에 닿은 경로 |
| 알려진 제약 | 이 회차 결과에 영향을 줄 수 있는 것 |

#### 이중화 시작 상태

> 안내: 장애를 넣기 직전 값이다. 조회 래퍼로 주입 시각(`-time`)의 `orbit_vip_owner`, 파드 수, 노드 `up`을 읽는다. 복구 끝은 이 값으로 돌아온 시각으로 잰다.

| 구간 | 시작 상태 | 본 곳 |
| --- | --- | --- |
| fw 쌍 | VIP 주인 | |
| rp-ota 쌍 | VIP 주인 | |
| rp-cdn 쌍 | VIP 주인 | |
| OTA Main / Sub | 파드 수(HPA 최소·최대), 요청을 받는 쪽 | |
| CDN Main / Sub | Edge별 파드 수, 요청을 받는 쪽 | |
| RDS | 연결 수, CPU | |
| 클러스터 노드 | 클러스터별 Ready 노드 수 | |

## 4. 실제 실행 절차와 조건

> 안내: `log.txt`의 단계 시각을 옮긴다. 계획과 달랐던 점, 도중에 바꾼 설정이 있으면 "실제" 칸에 쓴다.

| 단계 | 다음 단계 시작 조건 | 실제로 시작한 이유·시각 |
| --- | --- | --- |
| 차량 띄우기 | 모두 대기 상태 | |
| 기준 구간 (장애 없음) | 정한 시간만큼 같은 부하 유지 | |
| OTA 캠페인 시작 | | |
| 장애 주입 | 계획 파일의 시각 또는 조건 | |
| 복구 확인 | 시작 상태로 돌아옴 | |
| 휴지와 정리 | 휴지 뒤 캠페인 비활성, 차량 되돌리기 | |

## 5. 당시 상황 타임라인

> 안내: 한 줄에 사건 하나. 주입, 감지, 넘김, 최초 오류, 오류 끝, 복구 끝은 반드시 넣는다. Grafana 핀(`orbit-query grafana '/api/annotations?tags=loadtest-pin&from=..&to=..'`)의 시각도 함께 남긴다. 사진은 사진 1은 6.1절, 사진 2는 이 절, 사진 3은 6.3절, 사진 4는 6.4절, 원인 사진은 8절에 둔다.

| 시각 (KST) | 구간·대상 | 계획 / 실제 | 관측된 현상 | 조치와 확인 결과 | Grafana | 사진 |
| --- | --- | --- | --- | --- | --- | --- |
| | 차량 띄우기 | | | | [열기](<주소>) | |
| | 기준 구간 시작·끝 | | | | [열기](<주소>) | 사진 1 |
| | OTA 캠페인 시작 | | | | [열기](<주소>) | |
| | 장애 주입 | | | | [열기](<주소>) | 사진 2 |
| | 감지 (VIP·노드·파드 수 변화) | | | | [열기](<주소>) | 사진 2 |
| | 넘김 (대기 장비, Sub, 새 파드) | | | | [열기](<주소>) | 사진 3 |
| | 최초 오류 · 오류 끝 | | | | [열기](<주소>) | 사진 4 |
| | 복구 시작 · 복구 끝 | | | | [열기](<주소>) | 사진 2 |
| | 결과 저장·정리 | | | | [열기](<주소>) | |

#### 장애 구간 한 장

![사진 2 주입부터 복구 끝까지](<./첨부/<파일>>)
*사진 2. <대시보드> · <패널> · HH:MM:SS ~ HH:MM:SS*

## 6. 장애 주입과 복구

### 6.1 기준 구간 (장애 없음)

| 구간 (KST) | 차량 대수 | 오류율 | 응답 시간 p95 · p99 | 캠페인 완료율 | 증거 |
| --- | --- | --- | --- | --- | --- |
| | | | | | |

![사진 1 기준 구간](<./첨부/<파일>>)
*사진 1. OTA 서버 현황 · 5xx 응답 · 기준 구간 HH:MM:SS ~ HH:MM:SS*

### 6.2 장애 주입 기록

> 안내: `faults.md`를 그대로 옮긴다. 목록에 없는 장애를 손으로 넣었다면 유형에 그대로 쓰고 비고에 "손으로 넣음"이라고 적는다.

| RUN_ID | 유형 | 대상 | 주입 | 감지 | 복구 시작 | 복구 끝 | 감지까지(초) | 복구까지(초) | 비고 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| | | | | | | | | | |

### 6.3 주입 전후 상태와 넘김 확인

| 볼 것 | 주입 전 | 장애 중 | 복구 뒤 | 증거 |
| --- | --- | --- | --- | --- |
| VIP 주인 | | | | |
| 요청을 받은 쪽 (Main / Sub) | | | | |
| 파드 수 · Ready 노드 수 | | | | |
| 5xx 비율 (최대) | | | | |
| 차량 쪽 실패·재시도 | | | | |

![사진 3 Main과 Sub가 받은 요청](<./첨부/<파일>>)
*사진 3. 네트워크 현황 · 클러스터별 받은 요청 · HH:MM:SS ~ HH:MM:SS*

| 주입 명령 또는 부품 | 복구 방법 | 복구 명령 또는 부품 |
| --- | --- | --- |
| | 자동 / 손 작업 / 자동 복구 실패, Claude가 복구 | |

### 6.4 합격 기준 대조

> 안내: `verdict.md`의 합격 기준 표를 그대로 옮긴다.

| 항목 | 기준 (이하) | 측정값 | 판정 | 비고 |
| --- | --- | --- | --- | --- |
| 복구 시간 | | | | |
| 오류율 | | | | |
| 응답 시간 p95 | | | | |
| 응답 시간 p99 | | | | |
| 유실 건수 | | | | |

![사진 4 장애 구간 오류와 지연](<./첨부/<파일>>)
*사진 4. OTA 서버 현황 · 5xx 응답 · HH:MM:SS ~ HH:MM:SS*

## 7. 차량 쪽 결과

### 7.1 차량 묶음 결과 요약

> 안내: `report.md`에서 옮긴다. 표가 길면 요약 줄만 옮기고 파일 이름을 적는다.

| 항목 | 값 |
| --- | --- |
| 차량 | 대 (실행 중 ) |
| 업데이트 성공 / 실패 | / |
| 성공률 | |
| 업데이트를 마친 차량 비율 | |
| 재시작 합계 | |
| 현재 버전 분포 | |
| 현재 상태 분포 | |

| 단계 | 건수 | 평균 | p50 | p90 | p99 | 최대 | 기준 구간 대비 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 전체 | | | | | | | |
| 다운로드 | | | | | | | |
| 설치 | | | | | | | |

| Edge 또는 캠페인 | 건수 | 성공 | 실패 | 성공률 | 전체 p50 | 전체 p90 |
| --- | --- | --- | --- | --- | --- | --- |
| | | | | | | |

#### 장애 구간의 분당 완료

> 안내: 주입 5분 전부터 복구 끝 5분 뒤까지만 옮긴다. 장애 중인 분에는 표시를 한다.

| 시각 | 성공 | 실패 | 누적 | 장애 중 |
| --- | --- | --- | --- | --- |
| | | | | |

| 실패 이유 | 수 | 장애와 관련 (있음 / 없음 / 미확인) |
| --- | --- | --- |
| | | |

### 7.2 유실 대조

> 안내: `verdict.md`의 유실 대조 표를 옮긴다. 서버 총계에 io 밖 차량의 결과가 섞이면 적게 나올 수 있다는 점을 비고에 남긴다.

| 캠페인 | 차량 성공 | 서버 성공 | 차량 실패 | 서버 실패 | 서버 진행 중 | 유실 |
| --- | --- | --- | --- | --- | --- | --- |
| | | | | | | |

## 8. 결과와 원인 파악

> 안내: 해석은 이 절에만 쓴다. 원인마다 근거를 붙이고, 근거가 약하면 유력이나 미확인으로 둔다.

| 현상·발생 시각 | 원인 가설 | 확인한 근거 | 판단 |
| --- | --- | --- | --- |
| | | | 확인됨 / 유력 / 미확인 |

![사진 5 <원인의 근거>](<./첨부/<파일>>)
*사진 5. <대시보드> · <패널> · HH:MM:SS ~ HH:MM:SS*

#### 단일 장애점 판단

| 질문 | 답 |
| --- | --- |
| 이 장애 하나로 서비스가 멈췄는가 | 멈춤 / 느려짐 / 영향 없음 |
| 대신 받은 것이 있었는가 | 무엇이, 몇 초 만에 |
| 사람이 손대야 했는가 | 예 / 아니오, 무엇을 |

## 9. 전체 시나리오 재현

#### 필요한 초기 상태

#### 실행 순서

#### 현상이 나타났던 조건

#### 재현 성공 기준

#### 실제 재현 결과

| 시도·실행 시각 | 원래 시험과 달라진 조건 | 관측 결과 | 판정 | 증거 |
| --- | --- | --- | --- | --- |
| - | - | - | 미실행 | - |

## 10. 후속 조치

| 조치 | 담당 | 관련 이슈 | 재시험 성공 기준 |
| --- | --- | --- | --- |
| | | | |

#### 조합 표에 넣을 한 줄

| RUN_ID | 시나리오 | 장애 | 자동 복구 여부 | 복구 시간 | 오류율 | 유실 | 판정 | 다음에 볼 것 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| | | | | | | | | |

## 11. 원자료

- 보고서 폴더:
- 함께 남긴 파일: `verdict.md`, `verdict.json`, `faults.md`, `faults.csv`, `report.md`, `report.csv`, `range.md`
- Grafana 구간 링크 (주입 5분 전 ~ 복구 끝 5분 뒤): OTA 서버 현황, 네트워크 현황, 클러스터 파드
- 패널 사진: `첨부/shots.md`와 기록지에 넣은 `첨부/` 파일 이름 목록
```

### 다음 회차 계획 파일 (`plans/claude/<이름>.json`)

형식은 저장소 `app/README.md` "상시 시험 계획"이다. 목록 파일(`/var/lib/orbit-runserver/catalog.json`, 일정 설정 `catalogFile`)의 `사용 안 함`이 아닌 시나리오·장애 항목을 ID로 가리키고, 항목의 값 범위 안에서 값을 하나씩 정한다. 작성자는 적지 않는다(폴더로 정함). 장애는 하나까지다. 같은 조합(시나리오 · 장애)을 연속 상한 넘게 고르지 않는다. 파일 이름은 `<RUN_ID>-next.json`처럼 이번 회차를 알 수 있게 짓는다.

```json
{
  "scenario": {
    "item": "scenario-canary-phased",
    "target": {"models": ["PORTER"], "hwVersions": ["HW1"]},
    "version": "2.0.0",
    "firmwareSizeMb": 50,
    "values": {"phases": 3}
  },
  "faults": [
    {"item": "fault-nginx-stop", "targets": ["rp-cdn-1:nginx"], "values": {"durationSec": 120}, "at": 10}
  ],
  "reason": "이번 회차 결과에서 이 조합을 고른 이유(보고서에 남는다)"
}
```

지난 계획이 `plans/claude/rejected/`에 있으면 Discord 알림과 같은 이유로 걸린 것이다. 같은 실수를 되풀이하지 않는다.

### 목록 추가 요청 (`requests/catalog/<이름>.json`)

형식은 `app/README.md` "상시 시험 목록" 추가 요청이다. `id`, `kind`, `reason`과 `scenario`·`fleet`·`fault` 가운데 하나만 적는다. 부품·대상·복구 짝은 코드에 있는 것만 쓰고, 값은 안전 한도 안이어야 하며, 하루 추가 상한이 있다. 통과하면 `신규`로 들어가 첫 실행은 줄여서 돈다.

```json
{
  "id": "fault-rp-cdn-nginx-long",
  "kind": "fault",
  "reason": "60초 멈춤은 바로 넘어갔다. 길게 멈추면 Sub가 버티는지 본다",
  "fault": {
    "part": "infra.service-stop",
    "targets": ["rp-cdn-1:nginx", "rp-cdn-2:nginx"],
    "maxTargets": 1,
    "values": {"durationSec": {"min": 120, "max": 300}},
    "at": {"from": "progress", "min": 20, "max": 60},
    "recovery": "recovery.service-start"
  }
}
```

## 복구 고르기

회차가 끝난 뒤 휴지 동안 잔잔해지지 않으면 실행 서버가 "복구 고르기"를 부른다. 프롬프트에 상황(`unsettled` 잔잔하지 않은 이유, `openCampaigns` 남은 캠페인, `candidates` 지금 실행할 수 있는 복구)이 온다.

1. 보고서(`faults.md`, `log.txt`)와 조회 래퍼로 왜 돌아오지 않았는지 본다.
2. `candidates` 가운데 하나를 골라 `requests/recovery/<RUN_ID>.json`에 쓴다. 맞는 복구가 없으면 `action`을 비운다(사람을 부른다).
3. 분석 문서·계획 파일은 쓰지 않는다. 회차 분석은 회차가 끝난 뒤 따로 부른다.

```json
{
  "action": "recovery.service-start",
  "target": "rp-cdn-2:nginx",
  "reason": "rp-cdn-2 nginx가 멈춘 채로 남아 CDN 요청이 rp-cdn-1로만 간다. 자동 복구 기록이 없다"
}
```

`candidates` 밖의 복구, 다른 대상, 다른 필드는 실행 서버가 거부하고 사람을 부른다.
