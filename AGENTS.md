# AGENTS.md

모니터링 VM(`astra-monitoring`)의 수집·저장·조회 구성과 k6 부하 실험 스크립트를 작성·수정·리뷰하는 AI 에이전트용 지침.
이 문서는 작업 범위와 어떤 문서를 언제 볼지를 정한다.

## 요구사항

요구사항의 원본(source of truth)은 orbit 레포에 있다. 이 레포에 복사하지 않는다.
작업 전에 읽는 방법과 규칙은 [docs/requirements.md](docs/requirements.md).
Phase1 작업은 orbit `docs/phase1.md` 를 먼저 읽는다.

## 작업 전 읽을 문서

| 상황 | 문서 |
| --- | --- |
| 수집 구조·공통 값 확인 (항상) | [docs/requirements.md](docs/requirements.md) |
| 수집 대상·대시보드 패널 추가·변경 | [docs/monitoring-targets.md](docs/monitoring-targets.md) |
| 알림 규칙·통지 설정 추가·변경 | [docs/monitoring-targets.md](docs/monitoring-targets.md) §알림 규칙, [alertmanager/README.md](alertmanager/README.md) |
| io 알림 경로 감시(`watchdog/`) 수정 | [watchdog/README.md](watchdog/README.md) |
| k6 시나리오·fixture 작성 | [docs/requirements.md](docs/requirements.md) §k6 부하 실험, orbit `docs/api.md` |
| 관리 앱(`app/`) 수정 | [app/README.md](app/README.md), [docs/io-setup.md](docs/io-setup.md) |
| io 설치 스크립트(`deploy/io/`) 수정 | [deploy/io/README.md](deploy/io/README.md), [docs/io-setup.md](docs/io-setup.md) |
| io·astra 설치, 실환경 확인, 남은 확인 항목 추가 | [docs/install-checklist.md](docs/install-checklist.md) |
| 인프라 장애 스크립트(`infra-fault/`) 수정 | [infra-fault/README.md](infra-fault/README.md), [docs/io-setup.md](docs/io-setup.md) §인프라 장애 키 |
| 장애 시험 집계 스크립트(`ha/`) 수정 | [ha/README.md](ha/README.md) |
| Issue·Branch·커밋·PR·리뷰 | Org 공통 [CONTRIBUTING.md](https://github.com/ORBIT-CLOUD-LABS/.github/blob/main/CONTRIBUTING.md) |

## 범위

| 이 레포 | 다른 레포 |
| --- | --- |
| 모니터링 VM 의 Prometheus·Loki·Grafana·Alertmanager 설정, 수집 대상, 보존 기간, 대시보드, 알림 규칙 | 클러스터 안 수집기(Alloy, kube-state-metrics) 배포 선언: orbit-gitops |
| k6 부하 실험 시나리오·fixture·실행 스크립트 (`k6/`) | VM·호스트의 node_exporter 설치: orbit-infrastructure |
| 부하 시험 관리 Mac 앱 (`app/`, Go + Wails)과 io 준비 문서 (`docs/io-setup.md`)·설치 스크립트 (`deploy/io/`) | 차량 에이전트 코드·이미지: orbit-vehicle-agent |
| io 에서 도는 알림 경로 감시 (`watchdog/`, Python + systemd timer) | metric VM 방화벽(ufw) 규칙: orbit-infrastructure |
| 장애 시험 합격 기준 집계 스크립트 (`ha/`) | 서버 메트릭 노출(`/actuator/prometheus`): orbit-server |
| astra에 설치하는 인프라 장애 스크립트 (`infra-fault/`) | astra·VM의 `orbit-fault` 계정·키·sudoers 배포: orbit-infrastructure |
| | 실험 결과 문서(run ID 별 조건·원시 결과·판정): orbit |

## 수집 구조 (Phase1)

```text
클러스터 안 Alloy ──remote write──▶ Prometheus (192.168.100.107:9090)
                 └──push─────────▶ Loki       (192.168.100.107:3100)
VM·호스트 node_exporter (:9100) ◀──scrape── Prometheus
k6 (ASTRA 호스트·ASTRA 밖 장비) ──remote write──▶ Prometheus
Grafana (:3000) ──조회──▶ Prometheus, Loki
Prometheus ──규칙 평가──▶ Alertmanager (localhost:9093)
```

## 핵심 규칙 요약

- 모니터링 VM 은 apt 패키지 + systemd 로 구성한다. Docker Compose 를 쓰지 않는다.
- 설정 파일은 이 레포에 두고, VM 에 적용하는 절차를 함께 남긴다.
- label 은 namespace·app·pod·instance 수준으로 둔다. 차량 ID·토큰처럼 값이 계속 늘어나는 항목을 label 로 쓰지 않는다.
- 비밀번호·토큰을 커밋하지 않는다. k6 는 토큰을 `-e` 환경 변수로만 받는다.
- 미확정 공통 값은 확정된 것처럼 고정하지 말고 사용자에게 확인한다.
- k6 실행 위치는 실험 조건으로 기록하고, 비교하는 run 은 같은 위치에서 실행한다 (`k6/README.md` 실행 위치). 서버 실험과 CDN 실험은 동시에 실행하지 않는다.
- k6 가 만드는 데이터는 차종(model)을 `K6-` 로 시작해 실제 데이터와 구분한다.

## 검증

PR 에는 실제로 실행한 검증만 적는다.

```bash
promtool check config <prometheus.yml>   # Prometheus 설정
promtool check rules <rules.yml>          # 알림 규칙
promtool test rules prometheus/tests/alerts_test.yml  # 알림 규칙 시험
amtool check-config <alertmanager.yml>    # Alertmanager 설정
loki -verify-config -config.file=<config> # Loki 설정
bash infra-fault/test.sh && shellcheck infra-fault/*.sh  # 인프라 장애 스크립트
```
