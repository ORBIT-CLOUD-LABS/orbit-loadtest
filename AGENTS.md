# AGENTS.md

부하 시험과 장애 시험 도구(관리 앱, io 실행 서버, 장애 스크립트, 집계 스크립트)를 작성·수정·리뷰하는 AI 에이전트용 지침.
이 문서는 작업 범위와 어떤 문서를 언제 볼지를 정한다.

## 요구사항

요구사항의 원본(source of truth)은 orbit 레포에 있다. 이 레포에 복사하지 않는다.
작업 전에 읽는 방법과 규칙은 [docs/requirements.md](docs/requirements.md).

## 작업 전 읽을 문서

| 상황 | 문서 |
| --- | --- |
| 요구사항·부하 시험 기준 확인 (항상) | [docs/requirements.md](docs/requirements.md) |
| 구간 리포트·판정에 쓰는 지표와 로그 추가·변경 | [docs/monitoring-targets.md](docs/monitoring-targets.md) |
| 수집 대상·대시보드·알림 규칙 변경 | 이 레포가 아니다. orbit-infrastructure `docs/lgtm.md`·`docs/alerts.md`, orbit-gitops `docs/monitoring.md` |
| io 알림 경로 감시(`watchdog/`) 수정 | [watchdog/README.md](watchdog/README.md) |
| 관리 앱(`app/`) 수정 | [app/README.md](app/README.md), [docs/io-setup.md](docs/io-setup.md) |
| io 설치 스크립트(`deploy/io/`) 수정 | [deploy/io/README.md](deploy/io/README.md), [docs/io-setup.md](docs/io-setup.md) |
| io·astra 설치, 실환경 확인, 남은 확인 항목 추가 | [docs/install-checklist.md](docs/install-checklist.md) |
| 인프라 장애 스크립트(`infra-fault/`) 수정 | [infra-fault/README.md](infra-fault/README.md), [docs/io-setup.md](docs/io-setup.md) §인프라 장애 키 |
| 장애 시험 집계 스크립트(`ha/`) 수정 | [ha/README.md](ha/README.md) |
| Issue·Branch·커밋·PR·리뷰 | Org 공통 [CONTRIBUTING.md](https://github.com/ORBIT-CLOUD-LABS/.github/blob/main/CONTRIBUTING.md) |

## 범위

| 이 레포 | 다른 레포 |
| --- | --- |
| 부하 시험 관리 앱 (`app/`, Go + Wails)과 io 준비 문서 (`docs/io-setup.md`)·설치 스크립트 (`deploy/io/`) | 차량 에이전트 코드·이미지: orbit-vehicle-agent |
| io 에서 도는 알림 경로 감시 (`watchdog/`, Python + systemd timer) | Prometheus·Alertmanager·Grafana·Elasticsearch 구성, 대시보드, 알림 규칙, node-exporter, 방화벽 규칙: orbit-infrastructure |
| 장애 시험 합격 기준 집계 스크립트 (`ha/`) | 서버 메트릭 노출(`/actuator/prometheus`): orbit-server |
| astra에 설치하는 인프라 장애 스크립트 (`infra-fault/`) | astra·VM의 `orbit-fault` 계정·키·sudoers 배포: orbit-infrastructure |
| Phase 1 기록 (`prometheus/`, `alertmanager/`, `grafana/`, `k6/`). 지금 환경에는 적용하지 않는다 | 클러스터 안 수집기(Prometheus agent, Fluent Bit, kube-state-metrics) 배포 선언: orbit-gitops |

## 구조

```text
관리 앱(app/) ──SSH──▶ io: 실행 서버 orbit-runserver ──▶ 차량 에이전트 컨테이너 ──▶ fw 바깥 VIP ──▶ OTA·CDN
                        ├─ 인프라 장애 ──SSH──▶ astra orbit-fault ──▶ VM·서비스·파드
                        ├─ 보고서·판정 ──조회──▶ Grafana ──▶ Prometheus, Elasticsearch
                        ├─ Claude 분석(orbit-analysis) ──▶ 조회 래퍼 orbit-query
                        └─ 알림 경로 감시(watchdog/) ──▶ metric VM Alertmanager
```

지표와 로그의 수집·저장 구성은 [docs/monitoring-targets.md](docs/monitoring-targets.md)에 있다.

## 핵심 규칙 요약

- io·astra에 설치하는 것은 설치 스크립트(`deploy/io/`)와 절차 문서를 함께 고친다.
- 차량 ID·토큰처럼 값이 계속 늘어나는 항목을 지표 label 로 쓰지 않는다.
- 비밀번호·토큰을 커밋하지 않는다. io 실행 서버는 토큰을 systemd `LoadCredential` 로 읽는다.
- 미확정 공통 값은 확정된 것처럼 고정하지 말고 사용자에게 확인한다.
- 비교하는 회차는 차량 수, 묶음 구성, 이미지, 접속 경로를 같게 둔다. 회차는 한 번에 하나만 돌린다.

## 검증

PR 에는 실제로 실행한 검증만 적는다.

```bash
cd app && go vet ./... && go test ./...                # 관리 앱, 실행 서버
bash infra-fault/test.sh && shellcheck infra-fault/*.sh  # 인프라 장애 스크립트
```
