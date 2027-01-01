<div align="center">

# orbit-loadtest

ORBIT의 부하 시험과 장애 시험을 실행하는 도구입니다.<br>
차량마다 에이전트 컨테이너를 하나씩 실행해 최대 4,000대의 차량을 재현하고, 펌웨어 업데이트 중에 장애를 주입합니다.<br>
시험이 끝나면 지표와 로그를 모아 합격 기준과 비교한 보고서를 생성합니다.

[구조](#구조) | [차량 관리 앱](#차량-관리-앱) | [시험 방법](#시험-방법) | [부하 시험 결과](#부하-시험-결과) | [장애 시험 결과](#장애-시험-결과) | [실행](#실행) | [테스트](#테스트) | [문서](#문서)

</div>

## 구조

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/overview-dark.svg">
  <img src="docs/images/overview-light.svg" alt="관리 앱이 SSH로 부하 시험 호스트의 실행 서버에 작업을 등록하면, 실행 서버가 차량 에이전트로 부하를 생성하고 장애를 주입한 뒤 Grafana에서 지표와 로그를 조회하는 구조" width="880">
</picture>

부하 시험 호스트(io)는 방화벽 바깥에 있어, 차량 요청이 실제 차량과 같이 방화벽과 리버스 프록시를 거쳐 들어갑니다.
작업은 실행 서버가 처리하므로, 등록한 뒤 관리 앱을 종료해도 시험이 계속됩니다.

```text
app/                차량 관리 앱 (Go, Wails)
├── cmd/            실행 서버와 조회, 분석 명령
├── internal/       차량, 시나리오, 장애, 판정, 보고서
└── frontend/       화면 (HTML, CSS, JavaScript)
deploy/io/          부하 시험 호스트 설치 스크립트
infra-fault/        인프라 장애 주입 스크립트
infra-query/        클러스터와 VM 로그 조회 스크립트
ha/                 업데이트 결과 유실 집계
watchdog/           알림 경로 감시
analysis/           시험 결과 분석 설정
k6/                 Phase 1 부하 시험 스크립트
```

기술: Go 1.27, Wails 2, Docker, tc netem, Bash, Python, k6

## 차량 관리 앱

macOS와 Windows에서 실행하는 데스크톱 앱입니다. 차량 실행부터 시나리오 작성, 장애 주입, 결과 확인까지 한 화면에서 진행합니다.

<table>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/images/screen-vehicles.webp" alt="차량 4,000대의 상태를 칸으로 표시한 화면"><br>
      <b>차량 상태</b><br>
      차량 한 대를 한 칸으로 표시하고, 다운로드, 설치, 성공, 실패를 색으로 구분합니다.
    </td>
    <td width="50%" valign="top">
      <img src="docs/images/screen-launch.webp" alt="차종, 지역, 대수를 지정해 차량을 실행하는 화면"><br>
      <b>차량 실행</b><br>
      차종, 하드웨어, 지역, 공장의 비율과 위치를 지정해 차량을 한 번에 실행합니다.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/images/screen-scenario.webp" alt="단계별 배포 시나리오를 작성하는 화면"><br>
      <b>시나리오</b><br>
      배포 단계와 장애 주입 시점을 파일로 저장하고, 실행 전에 펌웨어와 차량 준비 상태를 확인합니다.
    </td>
    <td width="50%" valign="top">
      <img src="docs/images/screen-faults.webp" alt="인프라 장애와 차량 장애를 주입하는 화면"><br>
      <b>장애 주입</b><br>
      대상과 지속 시간을 지정해 인프라 장애나 차량 장애를 주입하고 복구합니다.
    </td>
  </tr>
</table>

화면은 예시 데이터로 촬영했습니다. 이 밖에 차량 로그 조회, 펌웨어 생성과 서명, 구간 보고서, Grafana 시점 기록을 제공합니다.

## 시험 방법

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/round-dark.svg">
  <img src="docs/images/round-light.svg" alt="준비, 부하, 장애 주입, 복구, 판정, 정리 순서로 진행되는 시험 한 회차" width="880">
</picture>

시험 한 번을 회차라고 부르며, 실행 서버가 준비부터 정리까지 순서대로 진행합니다.

### 부하

| 종류 | 동작 |
| --- | --- |
| 단계별 배포 | 단계마다 새 버전을 대상 차량 전체에 배포합니다. 이전 단계가 끝나면 다음 단계를 시작합니다. |
| 일정 부하 | 차종별로 나눈 차량에 일정한 간격으로 새 캠페인을 시작합니다. 개선 전후를 같은 부하로 비교할 때 사용합니다. |

실패율이나 디스크 사용량이 기준을 초과하거나 진행이 중단되면 캠페인을 자동으로 일시 중지합니다. 기준은 시나리오에서 지정하며, 일정 부하에서는 디스크 사용량과 재시작 중인 차량 수만 확인합니다.

### 장애

| 대상 | 장애 |
| --- | --- |
| 차량 | 네트워크 지연과 손실, 대역폭 제한, 네트워크 단절, 강제 종료, 설치 중 전원 차단, 설치 검증 실패 |
| VM | 강제 종료, 네트워크 단절 |
| 서비스 | 방화벽, 리버스 프록시, 클러스터 노드의 서비스 중지 |
| 파드 | 강제 삭제, Deployment 복제 수 0개 |

인프라 장애는 정한 시간이 지나면 자동으로 복구합니다. 이중화된 장비의 양쪽에는 동시에 주입하지 않습니다.

### 판정

| 항목 | 기준 |
| --- | --- |
| 복구 시간 | 2분 이내 |
| 오류율 | 0.10% 이하 |
| 응답 시간 | p95 300ms 이하, p99 1초 이하 |
| 업데이트 결과 유실 | 0건 |

유실은 차량이 보고한 결과와 서버에 저장된 결과를 비교해 집계합니다.

## 부하 시험 결과

2026년 12월에 진행한 시험입니다. 모두 실제 차량 에이전트와 펌웨어 파일을 사용했습니다.

| 날짜 | 시험 | 결과 |
| --- | --- | --- |
| 12월 7일 | 2,250대 동시 업데이트, 1MB | 2분 52초에 모두 성공, Edge 캐시 적중률 99.8% |
| 12월 14일 | 2,500대 단계별 배포, 10MB, 20MB, 30MB | 10MB 단계에서 4개 차종 2,000대 성공, 1개 차종은 Edge에 남은 이전 파일로 실패 반복. 20MB 단계에서 Edge 메모리가 한도(256MiB)에 도달해 중단 |
| 12월 19일 | 2,000대 일정 부하, 20MB, 360초 간격 | 캠페인 11개 모두 완료, 유실 0건, 업데이트 시도 성공률 90.3% |
| 12월 21일 | 2,000대 동시 업데이트, 20MB | CDN 노드 CPU와 1Gbps 회선이 한계에 도달해 3분 만에 자동 일시 중지 |
| 12월 22일 | 2,000대 5단계 연속 배포, 2MB, 장애 4개 주입 | 업데이트 10,000건 모두 성공, 약 23분 소요 |

일정 부하는 240초 간격에서 성공률이 36.4%까지 낮아져, 안정적으로 처리되는 360초를 기준 간격으로 정했습니다.
12월 22일 시험에서는 OTA Main의 서버를 0개로 줄인 동안 OTA Sub가 요청을 처리했습니다. 이때 오류율(2.62%)과 응답 시간은 기준을 초과했습니다.

<details>
<summary>Phase 1 부하 시험 (k6, 2026-10-17)</summary>

<br>

k6로 차량 API와 CDN에 직접 요청을 보낸 시험입니다. 당시 인프라 기준이므로 현재 구성에는 적용되지 않습니다.

| 시험 | 스크립트 | 결과 |
| --- | --- | --- |
| 서버 부하 | [server-hpa.js](k6/scenarios/server-hpa.js) | DB 설정과 vCPU를 조정하며 처리량이 초당 약 290건에서 약 1,000건으로 증가 |
| CDN 캐시 | [cdn-download.js](k6/scenarios/cdn-download.js) | 20MB 파일 1,288건 다운로드 중 Origin 요청 2건 |
| 전체 흐름 | [smoke-e2e.js](k6/scenarios/smoke-e2e.js) | 등록부터 결과 보고까지 한 번씩 확인 |

</details>

## 장애 시험 결과

2026년 12월 21일과 22일에 차량 4,000대를 실행하고, 업데이트 중에 장애를 주입했습니다. 일곱 시험 모두 업데이트 결과 유실은 0건이었습니다.

| 주입한 장애 | 감지 시간 | 복구 시간 |
| --- | --- | --- |
| CDN 리버스 프록시 nginx 중지 | 10초 | 17초 |
| CDN Main 노드 강제 종료 | 50초 | 1분 20초 |
| CDN Main Edge 파드 0개 | 10초 | 2초 |
| OTA Main 노드 k3s 중지 | 50초 | 1분 13초 |
| 방화벽 강제 종료 | 8초 | 22초 |
| 카나리 배포 중 OTA 리버스 프록시 강제 종료 | 10초 | 26초 |
| 동시 캠페인 중 서버 파드 삭제 | 5초 | 52초 |

복구 시간은 장애 복구를 시작한 시점부터 이전 상태로 돌아온 시점까지이며, 장애 지속 시간은 포함하지 않습니다.
Edge 파드 0개 시험은 Argo CD가 파드 수를 먼저 되돌려 복구 시간이 짧게 측정되었습니다.
서버 파드 삭제 시험은 오류율(0.27%)과 응답 시간이 기준을 초과했으며, 나머지 여섯 시험은 모든 기준을 충족했습니다.

## 실행

### 앱 설치

[Releases](https://github.com/ORBIT-CLOUD-LABS/orbit-loadtest/releases)에서 `app-v`로 시작하는 최신 버전을 다운로드합니다.

| 운영체제 | 파일 |
| --- | --- |
| macOS | `orbit-loadtest-mac.dmg` |
| Windows 10, 11 | `orbit-loadtest-windows.exe` |

앱을 사용하려면 부하 시험 호스트의 SSH 접속 권한이 필요합니다. 처음 설정하는 방법은 [app/README.md](app/README.md#처음-설정)에 있습니다.

### 부하 시험 호스트 준비

Ubuntu 호스트에 SSH로 접속해 Docker, 실행 서버, 알림 감시를 설치합니다. `--dry-run`은 변경할 내용만 출력합니다.

```bash
./deploy/io/install.sh <SSH 호스트> --dry-run
./deploy/io/install.sh <SSH 호스트>
```

### 앱 개발

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.1
cd app
wails dev
```

`app-v<버전>` 태그를 push하면 GitHub Actions가 macOS와 Windows 앱을 빌드해 Release에 등록합니다.

## 테스트

```bash
(cd app && go vet ./internal/... && go test ./internal/...)
bash infra-fault/test.sh
python3 -m unittest discover -s ha
python3 -m unittest discover -s watchdog
```

## 문서

| 문서 | 내용 |
| --- | --- |
| [app/README.md](app/README.md) | 관리 앱의 기능, 설정, 개발 방법 |
| [docs/io-setup.md](docs/io-setup.md) | 부하 시험 호스트와 실행 서버 구성 |
| [docs/install-checklist.md](docs/install-checklist.md) | 설치 후 확인 순서 |
| [docs/monitoring-targets.md](docs/monitoring-targets.md) | 판정과 분석에 사용하는 지표와 로그 |
| [deploy/io/README.md](deploy/io/README.md) | 설치 스크립트의 단계와 옵션 |
| [infra-fault/README.md](infra-fault/README.md) | 인프라 장애 스크립트와 대상 |
| [ha/README.md](ha/README.md) | 업데이트 결과 유실 집계 방법 |
| [k6/README.md](k6/README.md) | Phase 1 부하 시험 방법 |

`prometheus/`, `alertmanager/`, `grafana/`는 Phase 1 기록이며 현재 구성은 [orbit-infrastructure](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure)에 있습니다.

전체 시스템은 [ORBIT 소개](https://github.com/ORBIT-CLOUD-LABS)에서 확인할 수 있습니다.
