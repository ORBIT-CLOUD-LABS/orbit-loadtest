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
| `/var/lib/orbit-runserver/analysis/<RUN_ID>/` (작업 폴더) | `analysis.md`, `summary.json`, 필요하면 메모 |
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
3. **분석 문서** `analysis.md`와 **요약** `summary.json`을 작업 폴더에 쓴다(아래 형식).
4. **다음 회차 계획 파일**을 `plans/claude/`에 하나 쓴다(아래 형식). 이번 결과로 다음에 볼 것을 확인하는 조합을 고른다.
5. 목록에 없는 시나리오·장애가 꼭 필요할 때만 **목록 추가 요청**을 `requests/catalog/`에 쓴다(아래 형식).

계획 파일이 없으면 상시 시험이 멈추고 사람을 기다린다. 분석 문서·요약이 형식에 맞지 않으면 실행 서버가 한 번 더 부르고, 그래도 안 되면 상시 시험이 멈춘다.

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
