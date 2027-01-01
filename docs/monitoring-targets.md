# 부하 시험에서 보는 지표와 로그

시험 결과를 판정하고 원인을 찾을 때 보는 지표, 그 수집 경로와 화면을 정리한다.
지표와 로그를 모으고 저장하는 구성은 이 레포에 없다. 이 레포의 관리 앱과 실행 서버는 Grafana를 거쳐 읽기만 한다.

Phase 1 모니터링 VM 기준의 이전 내용(Alloy, Loki, k6)은 이 파일의 이전 커밋에 있다.

## 수집 경로

```text
클러스터 4개 (ota-main, ota-sub, cdn-main, cdn-sub)
  orbit-server, kubelet(cAdvisor), kube-state-metrics, Traefik, Edge exporter
     └─ Prometheus agent ── remote write ──▶ Prometheus (metric VM) ◀── scrape ── node-exporter
                                                │                                  물리 호스트, VM, io
                                                ├─ 규칙 평가 ──▶ Alertmanager ──▶ Discord
                                                └──────────────┐
  파드 로그, 이벤트, 노드 journald                                 ▼
     └─ Fluent Bit ──▶ Elasticsearch (log VM) ──────────────▶ Grafana ──▶ 관리 앱, 실행 서버 (io)
```

| 경로 | 설정 위치 | 간격 |
| --- | --- | --- |
| 클러스터 지표 → Prometheus | orbit-gitops `addons/monitoring/base/prometheus.yml` (`docs/monitoring.md`) | 5초 |
| node-exporter, Argo CD 지표 | orbit-infrastructure `ansible/roles/lgtm` (`docs/lgtm.md`). io는 `lgtm_extra_node_targets`로 더한다 | 5초 |
| 파드 로그, 이벤트, journald → Elasticsearch | orbit-gitops `addons/fluent-bit` (`docs/fluent-bit.md`) | - |
| 알림 규칙과 Discord 전달 | orbit-infrastructure `ansible/roles/lgtm/files/rules`, `grafana-alerting` (`docs/alerts.md`) | 5초 (Prometheus 규칙 평가) |
| VIP 주인 `orbit_vip_owner` | orbit-infrastructure (node-exporter textfile) | 5초 |

Grafana 데이터 소스는 Prometheus가 `prometheus`, 파드 로그가 `efk-k8s`(`orbit-k8s-*`), 호스트 로그가 `efk-host`(`orbit-host-*`)다.

## 판정에 쓰는 값

회차가 끝나면 실행 서버가 아래 다섯 가지를 재서 합격 기준 파일(`criteria.json`)과 비교한다(`app/internal/runreport`).
기준이 비었거나 재지 못한 항목이 있으면 판정 보류다.

| 항목 | 재는 법 |
| --- | --- |
| 복구 시간 | 장애 기록지의 복구 시작~복구 끝. 그 회차에 넣은 장애가 없으면 구간에 울린 알림의 감지~해제 |
| 오류율 | 차량 API 요청 가운데 5xx 비율 (`http_server_requests_seconds_count`) |
| 응답 시간 p95, p99 | 차량 API의 구간 전체 분포 (`http_server_requests_seconds_bucket`) |
| 유실 건수 | 차량이 보고한 결과와 캠페인 통계 API의 차이. 건별 대조는 [ha](../ha/README.md) |

장애의 감지와 복구는 `orbit_vip_owner`(VIP 주인)와 `kube_deployment_status_replicas_available`(준비된 파드 수)로 본다(`app/internal/faultrun`).

## 구간 리포트에 들어가는 값

구간 리포트(`app/internal/rangereport`)는 시험 구간 하나의 지표와 로그를 모은다.

| 질문 | 지표·로그 |
| --- | --- |
| 알림이 울렸는가 | `ALERTS` |
| 서버가 응답했는가 | `http_server_requests_seconds_*` (API별 요청 수, 평균, 최대, 상태 코드), `logback_events_total` |
| 업데이트가 성공했는가 | `orbit_update_results_total` (실패 사유별), `orbit_campaign_rollout_judgements_total` (카나리 판정) |
| DB 연결이 모자랐는가 | `hikaricp_connections_active`, `_max`, `_pending`, `_timeout_total` |
| 파드가 늘었거나 재시작했는가 | `kube_deployment_status_replicas_available`, `kube_pod_container_status_restarts_total`, `container_cpu_usage_seconds_total` |
| Edge가 파일을 내줬는가 | `traefik_service_requests_total` (상태 코드), Edge 접근 로그 `parsed.nginx.*` (캐시, 거부 이유, 전송량, 요청 시간) |
| 서버 로그에 오류가 있는가 | orbit-server 로그의 `level`, `parsed.server.failure_reason`, `parsed.server.error_type` |

## 화면

대시보드는 orbit-infrastructure `ansible/roles/lgtm/files/`에서 관리한다. 시험할 때 주로 보는 것은 아래 네 개이고, 구간 리포트에도 링크가 들어간다.

| 대시보드 | UID |
| --- | --- |
| OTA 서버 현황 | `orbit-server` |
| OTA 업데이트 진행 | `orbit-ota-update` |
| 클러스터 파드 | `orbit-k8s-pods` |
| 네트워크 현황 | `adwc4tx` |

시험 구간과 핀은 Grafana annotation으로 남긴다. 태그는 `loadtest`, `loadtest-pin`이다.

## 지표를 고를 때

- **io도 함께 본다.** 시험 결과가 나쁠 때 서버 쪽 한계인지 io가 부하를 다 만들지 못한 것인지 가른다. io의 CPU, 디스크 쓰기 시간, I/O 압력은 node-exporter로 본다.
- **CDN은 노드 CPU를 먼저 본다.** 다운로드가 몰리면 파드보다 노드의 패킷 처리(softirq)가 먼저 찬다.
- **차량 API만 잰다.** 서버 지표에는 health probe와 `/actuator` 요청도 섞이므로 `uri`로 거른다. SSE(`/stream`)는 응답 시간에서 뺀다.
- **값이 계속 늘어나는 label은 쓰지 않는다.** 차량 ID나 토큰은 label로 남기지 않는다.
- **새 지표가 필요하면** 클러스터 안은 orbit-gitops, VM과 물리 호스트는 orbit-infrastructure에서 수집 대상을 더한다.
