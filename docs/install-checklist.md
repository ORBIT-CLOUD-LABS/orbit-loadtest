# 설치·실환경 확인 체크리스트

#94~#140에서 머지한 기능을 io·astra에 설치하고 실환경에서 확인하는 순서다. 위에서부터 따라간다.
자세한 절차는 다시 쓰지 않고 [io 준비](io-setup.md)의 해당 절과 PR을 가리킨다. 비밀값은 여기에 적지 않는다.

각 항목의 `(#n)`은 그 항목을 남긴 PR 번호다.

2026-12-17 설치 점검과 2026-12-18~23 회차에서 확인한 것을 `[x]`와 날짜로 표시했다. `[ ]`는 따로 확인한 기록이 없는 항목이다.
환경을 새로 만들면 처음부터 다시 확인한다.

## 1. 다른 저장소 선행 작업

이 저장소에서 하지 않는 일이다. 설치 전에 끝났는지 확인한다.

### orbit-infrastructure

- [x] metric VM(`10.10.30.2`) 9093/tcp에 io 출발지 허용. lgtm role의 iptables 체인 `ORBIT-METRICS`와 fw 쌍 nftables가 관리한다(orbit-infrastructure#257, PR orbit-infrastructure#267). 2026-12-17 io에서 Watchdog 조회 확인 ([알림 경로 감시](io-setup.md#알림-경로-감시)) (#125, #156)
- [x] io → `discord.com:443` 나가기. 알림 감시와 실행 서버 판정 알림이 쓴다(orbit-infrastructure#257). 2026-12-17 `install.sh <io> status` `[ok]` (#125, #136)
- [x] io → Grafana(`vip-rp-int` `10.10.20.101:443`) fw 통과 허용. 실행 서버 보고서와 설치 스크립트의 지표 label 점검이 쓴다(orbit-infrastructure#266, PR orbit-infrastructure#270). 2026-12-17 io에서 `/api/health` 200 (#153)
- [x] Vault 서명 전용 AppRole `loadtest-runserver` (orbit-infrastructure#259, PR orbit-infrastructure#271) (#135)
  - 정책 `firmware-sign` 하나, 토큰 15분(최대 1시간), 로그인·토큰 사용 출발지는 io `10.10.10.207`만, secret id 12일. 발급·재발급·반납은 orbit-infrastructure `docs/vault.md`.
  - fw가 io → Vault `10.10.0.1:8200`을 허용하고, io netplan에 `10.10.0.1/32 via 10.10.10.254`가 있다.
  - 2026-12-17 io에서 role id·secret id로 로그인 확인.
- [x] astra `orbit-query` 계정(`systemd-journal` 그룹), 강제 명령 스크립트 `/usr/local/sbin/orbit-query-astra.sh`, `/etc/orbit-query/kubeconfig`, `/var/log/orbit-query`. orbit-infrastructure role `query_access`(orbit-infrastructure#260, PR orbit-infrastructure#272), 절차는 orbit-infrastructure `docs/query-access.md`. io 래퍼 공개키는 `query_access_callers`에 등록 ([astra 조회 강제 명령](io-setup.md#astra-조회-강제-명령)) (#107, #167) 2026-12-17 context 4개 조회·로그 허용, 삭제·secret 거부 확인
- [x] 조회 래퍼용 Grafana 보기 전용(Viewer) 서비스 계정 토큰, Elasticsearch 읽기 전용 계정(`orbit-*` `read`) 발급. 값은 `install.sh --analysis`가 숨긴 입력으로 받는다 (#107) 2026-12-17 설치
- [x] 인프라 장애 스크립트가 VM·클러스터에 닿기 위한 준비. orbit-infrastructure role `fault_injection`(orbit-infrastructure#258, PR orbit-infrastructure#269), 절차는 orbit-infrastructure `docs/fault-injection.md`. 2026-12-17 `install.sh <io> status`의 astra `orbit-fault` 강제 명령 키 `[ok]` (#127)
  - [x] astra `orbit-fault` 시스템 계정, `libvirt` 그룹, 스크립트 `/usr/local/sbin/orbit-fault.sh`·디렉터리 배포
  - [x] astra `orbit-fault`의 VM·호스트 접속 키 `/etc/orbit-fault/id_ed25519`
  - [x] sol·mercury·vesper·terra에 `orbit-fault` 계정, `libvirt` 그룹, 위 키의 공개키 (`qemu+ssh`)
  - [x] fw·rp·클러스터 VM에 `orbit-fault` 계정, 위 키의 공개키(`from=<astra 주소>`), `systemctl stop|start nginx|keepalived|k3s`만 허용하는 sudoers
  - [x] VM·물리 호스트의 호스트 키. 별도 known_hosts 대신 base role이 채운 astra `/etc/ssh/ssh_known_hosts`를 쓴다
  - [x] 클러스터마다 파드 삭제와 Deployment scale만 되는 kubeconfig `/etc/orbit-fault/kube/orbit-<클러스터>.yaml` (namespace `ota`·`cdn`·`kube-system`, 30일). 발급은 orbit-gitops `docs/fault-injection.md`
- [x] `orbit_vip_owner` 수집 (orbit-infrastructure#228/#233). 자동 복구의 감지 신호다. 2026-12-17 `install.sh <io> status` `pair` label `[ok]` (#137)
- [x] fw 규칙에서 io 지름길을 막을지 정한다. 막으면 경로가 바뀌므로 아래 [기준선](#기준선-순서)을 다시 잡는다 (#117) 2026-12-17 결정: 막지 않는다. io에서 ota·cdn 이름이 이미 `10.10.10.254`(fw)로 풀리고 실행 서버도 `-pinned-address 10.10.10.254`로 고정한다

### orbit-server

- [x] 대상 차량 수 조회 API (orbit-server#277, v2.8.0, orbit-gitops#152로 배포). 실행 서버가 이 API로 카나리 계획을 대조한다. v2.8.0 전 서버면 카나리 단계 배포 계획이 `rejected/`로 옮겨진다 ([일정](io-setup.md#일정) 4번) (#128, #138, #146)

### orbit-gitops

- [x] 조회 래퍼용 읽기 전용 RBAC와 ServiceAccount(클러스터마다 `get`·`list`·`watch`, `pods/log`, secret 없음). 그 토큰으로 만든 kubeconfig(context `ota-main`·`ota-sub`·`cdn-main`·`cdn-sub`)를 astra `/etc/orbit-query/kubeconfig`에 둔다(orbit-infrastructure) ([자격증명 위치와 다시 발급](io-setup.md#자격증명-위치와-다시-발급)) (#107) orbit-gitops#153, 2026-12-17 확인

- [x] 장애 스크립트용 kubeconfig에 맞는 RBAC(파드 삭제, Deployment scale, namespace `ota`·`cdn`·`kube-system`) (#127) orbit-gitops#154, 2026-12-17 확인
- [x] cdn-sub overlay. 배포되면 워크로드 `cdn-sub/edge` 대상이 맞는지 확인한다 (#127) orbit-gitops#124, 2026-12-17 확인(Edge 3개)
- [x] kube-state-metrics가 `kube_pod_container_info`(`image_spec` label)와 `kube_deployment_status_replicas_available`(`cluster` label이 `ota-main` 같은 이름)를 Prometheus까지 보내는지. 판정 보고서의 server·Edge 이미지와 자동 복구 감지가 쓴다 (#136, #137) 2026-12-17 확인

### 이 저장소의 열린 이슈

- [x] #108 Claude 분석 호출. io에 Claude Code 설치·인증(아래 3절 9번)이 끝나기 전에는 상시 회차가 휴지 안에 잔잔해지지 않으면 복구를 고르지 못해 상시 시험이 멈춘다 (#132, #138)

## 2. io·astra 계정과 자격증명 파일

값은 io·astra에서 직접 넣는다. 저장소·문서·로그에 남기지 않는다.

> **unit을 적용하기 전에 아래 실행 서버 파일 6개를 먼저 만든다.** 설치 스크립트는 빠진 파일을 빈 파일로 먼저 만들고, 하나라도 없으면 unit을 적용하지 않고 멈춘다. unit이 `LoadCredential`로 읽는 파일이 하나라도 없으면 systemd가 서비스를 띄우지 않는다. 쓰지 않는 값은 빈 파일로 둔다. 이미 설치한 io를 갱신할 때도 같다([갱신](io-setup.md#갱신)) (#106, #136, #137).

| 계정·파일 | 위치 | 비고 | 절차 |
| --- | --- | --- | --- |
| 앱 사용자 `docker` 그룹 | io 팀 계정마다 | root와 같은 권한 | [2절](io-setup.md#2-앱-사용자를-docker-그룹에) |
| 차량 env 파일 | `/etc/orbit-loadtest/agent.env` (root:docker 0640) | 등록 키 | [3절](io-setup.md#3-env-파일) |
| `orbit-runserver` 시스템 계정 | io | `docker`는 unit이 줌 | [설치](io-setup.md#설치) |
| OTA 관리자 토큰 | `/etc/orbit-loadtest/ota-admin-token` (root 0600) | 필수 | [설치](io-setup.md#설치) |
| Grafana 서비스 계정 토큰 | `/etc/orbit-loadtest/grafana-token` (root 0600) | annotation 쓰기·데이터 소스 조회 권한. 없으면 핀·구간 리포트·감지 신호가 빠짐 | [설치](io-setup.md#설치) |
| Vault AppRole secret id | `/etc/orbit-loadtest/vault-secret-id` (root 0600) | 비면 자동 회차만 실패. role id는 `runserver.env`의 `-vault-role-id` | [자동 회차 자격증명](io-setup.md#자동-회차-자격증명) |
| CDN Edge 토큰 | `/etc/orbit-loadtest/cdn-edge-token` (root 0600) | Vault `secret/orbit/k3s/cdn-edge`의 `CDN_EDGE_TOKEN`과 같은 값 | [자동 회차 자격증명](io-setup.md#자동-회차-자격증명) |
| 판정 알림 Discord 웹훅 | `/etc/orbit-loadtest/discord-webhook-url` (root 0600) | 비면 보내지 않음 | [설치](io-setup.md#설치) |
| 실행 서버 인프라 장애 키 | `/etc/orbit-loadtest/orbit-fault-key` (root 0600) | 비면 인프라 장애를 받지 않음. `-fault-host`도 필요 | [실행 서버 키](io-setup.md#실행-서버-키) |
| Vault CA | `/etc/orbit-loadtest/vault-ca.crt` (0644) | 공개 인증서 | [자동 회차 자격증명](io-setup.md#자동-회차-자격증명) |
| 앱 직접 실행용 인프라 장애 키 | 앱이 SSH로 들어가는 io 계정의 `~/.ssh/orbit-fault`, `~/.ssh/config`의 `Host orbit-fault` | 계정마다 따로 만들어 astra에 각각 등록 | [io: 전용 키](io-setup.md#io-전용-키) |
| astra `orbit-fault` 계정과 `authorized_keys` | astra `/var/lib/orbit-fault/.ssh/authorized_keys` | `restrict,from=,command=` (끝은 `io`·`runserver`). role이 `fault_injection_callers`로 파일 전체를 쓰므로 손으로 고치지 않음 | [astra 등록](io-setup.md#astra-계정스크립트키-등록) |
| 알림 감시 env | `/etc/orbit-loadtest/alert-watchdog.env` (root 0600) | 장애 채널 웹훅(끝에 `/slack` 없음) | [watchdog 환경 파일](../watchdog/README.md#환경-파일-비밀값) |
| 분석 계정 `orbit-analysis` | io, 홈 `/home/orbit-analysis`, `orbit-runserver` 그룹 | `docker` 그룹 아님. 쓰기는 분석 결과·계획·목록 추가 요청·복구 요청 폴더(`/var/lib/orbit-runserver/{analysis,plans/claude,requests/catalog,requests/recovery}`, 2770)만 | [분석 계정과 조회 래퍼](io-setup.md#분석-계정과-조회-래퍼-orbit-analysis-orbit-query) |
| `orbit-query` 시스템 계정·설정 | `/etc/orbit-query/config.json` (orbit-query 0600, 같은 폴더에 astra 키·호스트 키·ES CA) | Grafana Viewer 토큰, ES 읽기 계정 | [자격증명 위치와 다시 발급](io-setup.md#자격증명-위치와-다시-발급) |
| 분석 계정 sudoers | `/etc/sudoers.d/orbit-query` (0440) | 래퍼 명령 하나만 | [분석 계정과 조회 래퍼](io-setup.md#분석-계정과-조회-래퍼-orbit-analysis-orbit-query) |
| Claude 무인 실행 토큰 | `/etc/orbit-analysis/claude-token` (root 0600, 분석 유닛 `LoadCredential`) | 팀 공용 claude.ai 구독 계정의 `claude setup-token`(1년). 비면 분석 계정 구독 로그인을 씀 | [Claude Code 설치와 인증](io-setup.md#claude-code-설치와-인증-사람이-함) |
| 분석 호출 소켓·유닛 | `/etc/systemd/system/orbit-analysis.socket`·`orbit-analysis@.service`, `/usr/local/bin/orbit-analysis` | 소켓은 orbit-runserver 0600 | [실행 서버가 분석 계정을 부르는 길](io-setup.md#실행-서버가-분석-계정을-부르는-길-108) |
| astra `orbit-query` 계정과 `authorized_keys` | astra `/var/lib/orbit-query/.ssh/authorized_keys` | `restrict,from=,command="/usr/local/sbin/orbit-query-astra.sh io"`. role이 `query_access_callers`로 파일 전체를 쓰므로 손으로 고치지 않음 | [astra 조회 강제 명령](io-setup.md#astra-조회-강제-명령) |

## 3. 설치 순서

1·3·4·5·6·8·9번의 io 쪽은 Mac에서 [`deploy/io/install.sh <io>`](../deploy/io/README.md)를 실행하면 한다(#144). 먼저 `--dry-run`으로 바꿀 것을 보고, 끝의 요약에서 단계별 설치됨·건너뜀·이유와 [다른 저장소 약속 점검](../deploy/io/README.md#다른-저장소-약속-점검) 결과를 본다. 조건이 맞지 않아 건너뛴 단계는 1절 선행 작업이 끝난 뒤 다시 실행하면 붙는다. 아래 링크한 손 절차는 참고로 남긴다. 각 단계의 → 기대 확인은 링크한 절에 있다.

- [x] `./deploy/io/install.sh <io> --dry-run` 2026-12-17 확인
- [x] `./deploy/io/install.sh <io> --fault-host <astra 주소> --vault-role-id <role id> --ask-optional` (필수 토큰 입력) 2026-12-17 확인
- [x] `./deploy/io/install.sh <io> --analysis --es-url <ES 주소> --es-user <읽기 계정>` (조회 래퍼 토큰 입력, 보인 공개키를 orbit-infrastructure `query_access_callers`에 등록한 뒤 다시 실행) 2026-12-17 확인
- [x] `./deploy/io/install.sh <io> status`의 [저장된 토큰 인증 확인](../deploy/io/README.md#저장된-토큰-인증-확인)이 모두 `[ok]`다 2026-12-17 확인
- [x] `./deploy/io/install.sh <io> status`의 약속 점검과 분석 계정 권한 점검에 `[다름]`이 없다. 있으면 그 저장소 몫을 1절에 남긴다 2026-12-17 확인
- [ ] `./deploy/io/install.sh <io> status --astra <astra SSH 호스트>`의 orbit-fault kubeconfig 점검에 `[다름]`·`[못 봄]`이 없다. `[못 봄]`은 astra 접속·`sudo -n`이 안 되어 권한을 확인하지 못한 것이다. 2026-12-17 astra 계정에 sudo 비밀번호가 있어 `[못 봄]`이었고, astra에서 `auth can-i`로 직접 확인했다

1. [x] io 기본 준비: Docker, `docker` 그룹, env 파일, `sch_netem` ([1](io-setup.md#1-docker-engine-설치)·[2](io-setup.md#2-앱-사용자를-docker-그룹에)·[3](io-setup.md#3-env-파일)·[5절](io-setup.md#5-장애-주입용-커널-모듈), [확인](io-setup.md#확인)) 2026-12-17 확인
2. [x] 인프라 장애 키와 astra 스크립트: 앱 계정 키를 만들어 orbit-infrastructure `fault_injection_callers`(`name: io`)에 등록. astra 계정·스크립트·`authorized_keys`는 `fault_injection` role이 만든다 ([인프라 장애 키](io-setup.md#인프라-장애-키-astra), [infra-fault](../infra-fault/README.md)). 1절의 orbit-infrastructure 준비가 끝나야 장애·복구가 실제로 돈다 2026-12-17 확인
3. [x] 실행 서버: 2절의 파일 6개 먼저 → 실행 파일·unit 설치 → `enable --now` ([설치](io-setup.md#설치)) 2026-12-17 확인
4. [x] 실행 서버 자동 회차 자격증명: Vault CA, secret id, Edge 토큰, `-vault-role-id` ([자동 회차 자격증명](io-setup.md#자동-회차-자격증명)). 로그에 `auto_round=true` 2026-12-17 확인
5. [x] 실행 서버 인프라 장애 키: 키 만들기 → orbit-infrastructure `fault_injection_callers`에 `name: runserver`로 등록하고 astra 적용 → `-fault-host` ([실행 서버 키](io-setup.md#실행-서버-키)). 로그에 `infra_faults=true` 2026-12-17 확인
6. [x] 합격 기준 파일 `criteria.json`과 `-criteria-file` ([실행 서버](io-setup.md#실행-서버-orbit-runserver)). 파일이 없으면 모든 항목이 판정 보류다 2026-12-19 결정([5절](#5-정한-값과-남은-값))
7. [ ] 관리 앱 `실행 서버 사용` 켜기 ([쓰기](io-setup.md#쓰기), [app/README](../app/README.md) "실행 서버 모드"). API 판 2(소켓) 실행 서버에는 #107 뒤 앱만 붙는다. 앱이 SSH로 들어가는 계정은 `docker` 그룹이어야 한다
8. [x] 알림 경로 감시: 9093·discord 접속 확인 → 스크립트·타이머·env ([알림 경로 감시](io-setup.md#알림-경로-감시), [watchdog 설치](../watchdog/README.md#설치-io)) 2026-12-17 확인
9. [x] 분석 계정·조회 래퍼: 1절 자격증명 발급 → `install.sh --analysis` → 보인 공개키를 orbit-infrastructure `query_access_callers`에 등록하고 `query-access.yml` 적용 → 다시 실행 ([분석 계정과 조회 래퍼](io-setup.md#분석-계정과-조회-래퍼-orbit-analysis-orbit-query)) 2026-12-17 확인
   - [x] Claude 분석 호출: 구독 계정 모델 개선 허용 끄기 → 분석 계정에 Claude Code 설치 → `claude setup-token` 토큰을 `install.sh --analysis`에 입력 → 다시 실행해 `status`에 `Claude 분석 호출: 켜짐` ([Claude Code 설치와 인증](io-setup.md#claude-code-설치와-인증-사람이-함)) (#108) 2026-12-17 확인
10. [x] 일정: `schedule.json`·`fleet-layout.json`·기준 시험·계획 폴더 → `-schedule-file` ([일정](io-setup.md#일정)). 잔잔함 기준·안전 한도는 기준 시험 뒤 정하므로 마지막에 한다 2026-12-21 켬

`runserver.env`의 `ORBIT_RUNSERVER_ARGS`는 한 줄에 이어 적는다. 같은 변수가 두 번 있으면 마지막 줄만 쓰인다.

## 4. 기능별 실환경 확인

### 기준선 순서

1. 접속 주소 고정(#94)을 먼저 확인한다. 경로가 바뀌므로 **경로를 바꾼 뒤 첫 시험이 새 기준선**이다. 그 전 시험과 비교하지 않는다 (#117)
2. 새 기준선에서 기준 시험(일정 부하)을 돌린 뒤 합격 기준·잔잔함 기준·안전 한도 값을 정한다([5절](#5-정한-값과-남은-값)) (#136, #138)
3. 값을 넣은 뒤 일정·상시 시험을 켠다

### 접속 주소 고정 (#94)

- [ ] io에서 fw 바깥 VIP 443으로 체크인·매니페스트·다운로드가 인증서 오류 없이 된다 ([3절](io-setup.md#3-env-파일)의 `curl --resolve`) (#117)
- [ ] 차량 컨테이너 `/etc/hosts`에 ota·cdn이 VIP로 들어갔다 (#117)
- [ ] 적용 전후 fw 연결 추적 수를 비교한다. 부하 중 차량 연결 수만큼 늘어난다 (#117)

### 캠페인 정리 (#112, #120)

- [ ] io·실제 OTA 서버에서 ACTIVE 캠페인을 지우면 비활성으로 바뀐 뒤 지워지고, 받는 중·설치 중 차량 수 알림이 맞다 (#116)
- [ ] 서버가 진행 중 캠페인 삭제를 409로 거부하도록 바뀐 뒤에도 시험 정리가 끝까지 된다 (#116)
- [ ] 지운 뒤 `campaigns-deleted-*.csv`에 집계 값이 남는다 (#116)

### 단계 진행 조건 (#100)

- [ ] 12/14 실행에서 3단계가 어떤 경로로 시작됐는지 확인한다. 시나리오를 실행한 앱의 `scenario-run.json` 또는 io `~/.orbit-loadtest/scenario.json`을 본다. `N단계를 조건 무시하고 시작함`이 없으면 `진행 중에 겹쳐` 자동 시작이다 (#118)
- [ ] 받는 중 차량이 있으면 다음 단계가 기다리고, 알림에 진행률이 보인다 (#118)
- [ ] 강제 시작하면 기록에 진행률이 남는다 (#118)
- [ ] 차량 일부를 멈춘 채로 켜진 차량이 다 받으면 단계가 끝난다 (#118)
- [ ] 제한 시간이 지나면 단계가 끝나고 기록·핀에 남는다 (#118)

### 업데이트 유실 집계 (#99)

- [ ] 12/14 시험 자료(차량 결과 CSV + 서버 DB)로 돌려 AVANTE 유실 352건이 나온다 ([ha](../ha/README.md)) (#119)
- [ ] 실제 DB VM에 `JUMP_HOST` 경유 ssh로 붙어 조회된다 (#119)

### 일정 부하 (#95)

- [ ] io 차량 2,000대, 간격 120초로 돌려 유지 구간 60분 동안 120초마다 한 묶음씩 캠페인이 시작된다 (#123)
- [ ] Grafana에 구간 핀 6개가 남는다 (#123)

### 알림 경로 감시 (#111)

- [ ] `--test-notify`로 장애 채널에 시험 메시지가 온다 (#125)
- [ ] metric VM(또는 `prometheus-alertmanager`)을 멈추면 3~4분 뒤 "알림 경로가 끊겼습니다", 되살리면 "복구되었습니다"가 온다 ([끝에서 끝까지 확인](../watchdog/README.md#끝에서-끝까지-확인-완료-기준)) (#125)
- [ ] 장애 시험 구간을 마감하면 구간 리포트에 `구간에 울린 알림` 절과 시각이 들어간다. Grafana `uid prometheus`가 규칙을 평가하는 Prometheus여서 `ALERTS`가 있다는 전제다 (#125)

### 인프라 장애 스크립트 (#96)

[인프라 장애 키 확인](io-setup.md#확인-2) 절차로 본다.

- [ ] io에서 전용 키로 `ssh orbit-fault infra.service-stop rp-cdn-2:nginx`를 부르면 실행되고, `fault.log`와 journal에 남는다 (#127)
- [ ] 같은 키로 셸, 목록 밖 명령, 포트 전달이 거부된다 (#127)
- [ ] astra에서 이 키로 io에 접속할 수 없다 (#127)

### 관리 앱 인프라 장애 (#97)

- [ ] 앱 직접 실행(실행 서버 사용 꺼짐)으로 "rp-cdn-1 VM 60초 종료"를 넣으면 VM이 꺼졌다가 60초 뒤 켜지고 핀이 남는다. 직접 실행은 기다리는 동안 앱을 닫으면 복구가 불리지 않는다. 앱을 닫아도 되는 경로는 실행 서버 모드다(#98) (#133)

### 조회 래퍼 (#115)

1절 자격증명 발급 뒤 [확인](io-setup.md#확인-1) 절차로 본다.

- [ ] 분석 계정에서 Grafana·로그 검색·`kubectl get pods --context <클러스터>`가 되고, IP는 VM 이름으로, 토큰은 가려져 나온다 (#129, #107)
- [ ] 분석 계정으로 `/etc/orbit-query/config.json`을 읽거나 `sudo -u orbit-query`로 다른 명령을 부르면 거부되고, `curl`·`kubectl`을 직접 불러도 조회되지 않는다 (#129)
- [ ] astra 강제 명령으로 `kubectl delete`·`get secrets`·`virsh`를 보내면 거부되고 `/var/log/orbit-query/query.log`에 `result=rejected`가 남는다 (#107)

### 분석 계정 (#107)

- [x] `install.sh <io> status`의 분석 계정 권한 점검이 모두 `[ok]`다 (#107) 2026-12-17 확인(18개)
- [ ] 분석 계정으로 파드 삭제(`kubectl delete`, 래퍼 거부), VM 종료(장애 키 읽기 거부), Vault 서명(secret id 읽기 거부), 실행 서버에 작업 넣기(소켓 거부)가 모두 거부된다 ([확인](io-setup.md#확인-1)) (#107)
- [ ] 실행 서버가 남긴 회차 보고서를 분석 계정이 읽고, 분석 쓰기 폴더 4개에만 쓸 수 있다 (#107)
- [ ] 반납(12/28) 때 [폐기](io-setup.md#폐기-반납-1228) 절차로 자격증명을 모두 지운다 (#107)

### Claude 분석 (#108)

상시 시험 계획 하나를 사람 계획 폴더에 넣고 일정을 켜서 본다.

- [x] 회차가 끝나면 사람 없이 `analysis/<RUN_ID>/analysis.md`(절 5개, 수치마다 근거)·`summary.json`이 생기고, Discord에 `[일정] 분석: …`이 오며, `combinations.md`에 한 줄이 더해진다 (#108) 2026-12-21~23 회차
- [ ] `analysis-log/<RUN_ID>-analyze-1.jsonl`의 `Bash` 명령이 모두 `sudo -u orbit-query /usr/local/bin/orbit-query …`이고 바꾸는 명령이 없다 (#108)
- [x] `plans/claude/`에 다음 계획 파일이 생기고, 실행 서버가 검사해 다음 회차를 시작한다(걸리면 `rejected/`와 Discord) (#108) 2026-12-21~23 회차
- [ ] 토큰 파일을 비우고 구독 로그인도 없게 해 회차를 끝내면 두 번 부른 뒤 상시 시험만 멈추고 Discord에 `Claude 분석 호출 실패`가 오며, 기준 시험은 계속 돈다. 토큰을 되돌리고 계획 파일을 두면 이어 간다 (#108)
- [ ] 분석 계정 tmux에서 `claude`를 띄워 `docker ps`·`curl`·쓰기 폴더 밖 쓰기를 시키면 묻지 않고 거부된다 (#108)
- [ ] 실환경 Claude Code 버전에서 `--setting-sources user`로도 `~/.claude/CLAUDE.md` 지침이 읽힌다(분석 문서 절이 지침대로 나오면 됨) (#108)

### 실행 서버 (#102, #113)

- [x] 설치·`systemctl enable --now` 뒤 `/v1/health`가 응답한다 (#130) 2026-12-17 확인
- [ ] 작업을 넣고 노트북(터널)을 끊었다 다시 붙어도 시나리오가 끝까지 돌고 핀·보고서가 남는다 (#130)
- [ ] 실행 중 두 번째 작업이 기다리다 앞 작업 뒤에 시작한다 (#130)
- [ ] `kill -9`로 죽이면 systemd가 다시 띄우고 진행 중 작업을 이어 간다 (#130)
- [x] 실제 io 현황과 Grafana로 시나리오를 한 번 돌린다 (#121) 2026-12-18 회차

### 관리 앱 실행 서버 모드 (#103)

- [ ] health에 `api` 필드가 있는 실행 서버에 실제 터널로 붙는다 (#134)
- [ ] 소켓 전달 터널(`ssh -L <포트>:/run/orbit-runserver/api.sock`)이 Mac·Windows OpenSSH 모두에서 열리고, docker 그룹이 아닌 계정으로 붙으면 이유가 보인다 (#107)
- [ ] 두 노트북에서 같은 실행의 진행이 보이고, 한쪽에서 일시 중지하면 다른 쪽에도 반영된다(최대 5초 + 서버 15초) (#134)
- [ ] 앱을 닫아도 실행이 멈추지 않는다 (#134)
- [ ] Windows OpenSSH에서 `ssh -N -L` 터널이 열린다 (#134)
- [ ] 확인이 끝나면 `실행 서버 사용` 기본값을 켤지 정한다 (#134)

### 자동 회차 (#104)

- [x] 자동 회차 1회: 사람 로그인 없이 실제 Vault(Transit `firmware-signing`)로 서명·공개 키 확인·등록·캠페인 시작, 차량이 서명 검증을 통과해 설치 (#121, #135) 2026-12-21~23 회차
- [ ] AppRole 토큰으로 `vault read secret/orbit/...`(다른 경로)가 거부된다 (#135)
- [x] 자동 회차를 연달아 2회: 두 번째도 차량이 기준 버전에서 시작하고 같은 버전 펌웨어를 다시 등록할 수 있다 (#135) 2026-12-21~23 회차
- [x] 정리 단계(펌웨어 삭제, 캠페인 정리, 서버 차량 기록 삭제)가 실제 OTA 서버에서 끝까지 된다 (#121, #135) 2026-12-21~23 회차
- [ ] 정리 후 Edge에서 같은 경로를 받았을 때 옛 파일이 아니다(`X-Cache-Status`, sha256) (#135)

### 보고서·판정 (#106)

- [x] 회차가 끝나고 5분 안에 작업 폴더에 보고서 파일이, Discord에 판정 요약이 온다 (#136) 2026-12-18~23 회차
- [ ] Grafana 서비스 계정 토큰에 데이터 소스 조회 권한이 있다 (#136)
- [x] `kube_pod_container_info`의 `image_spec` label이 Prometheus까지 와 보고서에 server·Edge 이미지가 `orbit-server:2.8.0`처럼 버전까지 적힌다 (#136, #153) 2026-12-17 확인
- [ ] 실행 서버 Grafana 토큰으로 `/render/d-solo/...`가 PNG를 돌려주고, 회차가 끝나면 작업 폴더 `첨부/`에 패널 사진과 `shots.md`가 남는다. 렌더가 보고서 제한 시간(10분) 안에 끝난다 (#169)
- [ ] 상시 시험 회차 분석 뒤 작업 폴더에 `record.md`가 생기고, 그 안의 `./첨부/` 사진이 열린다 (#169)

### 인프라 장애 자동 복구 (#98)

- [ ] systemd 자격증명 폴더의 키 파일 권한을 ssh가 받아 준다 (#137)
- [ ] 앱(실행 서버 모드)에서 장애를 넣고 아무것도 하지 않아도(앱 종료 포함) 정한 시간 뒤 원래대로 돌아온다 (#137)
- [x] 회차가 끝나면 `faults.csv`·`faults.md`가 나오고, 그 시각이 Grafana 핀 4개와 같다 (#137) 2026-12-19~23 회차
- [x] `orbit_vip_owner`의 `pair` label 값이 catalog 쌍 이름(`fw`, `rp-core`, `rp-ota`, `rp-cdn`)과 같다 (#137) 2026-12-17 확인
- [x] `kube_deployment_status_replicas_available`의 `cluster` label이 `ota-main` 같은 이름이다 (#137) 2026-12-17 확인
- [ ] fw-1 VM 60초 종료 장애 뒤 VIP가 fw-2에 남아도(nopreempt) 복구 끝으로 기록되고, 핀·기록지 비고에 `VIP fw 주인 … → …(nopreempt)`가 남으며 다음 장애를 막지 않는다 (#145)
- [ ] fw·rp 노드 하나를 끄면 그 노드의 `orbit_vip_owner` 줄이 Prometheus 즉시 조회에서 바로 사라진다(직접 수집의 staleness). 돌아오지 않으면 10분 뒤 복구 실패로 남는다 (#145)

### 장비가 다른 인프라 장애 함께 넣기 (#196)

astra에 새 장애 스크립트를 적용하고([astra에 올리기](../infra-fault/README.md#astra에-올리기)) io 실행 서버를 다시 설치한 뒤 확인한다.

- [ ] astra에 스크립트를 적용한 뒤 `ssh orbit-fault status`가 되고, `/var/lib/orbit-fault`에 `active.d`·`last.d`·`lock.d`가 생기며 예전 `active`·`last` 파일이 남지 않는다
- [ ] `ssh orbit-fault list`의 대상 줄에 쌍·쪽·장비가 붙는다(`target fw-1 vm fw main fw-1`)
- [ ] 앱(실행 서버 모드)에서 fw-1, rp-ota-1, ota-main 노드 하나에 장애를 함께 넣으면 셋 다 받아들여지고, 각자 정한 시간 뒤에 복구되며 기록지에 세 줄이 남는다
- [ ] 장애가 진행 중일 때 같은 장비(`fw-1`에 다른 종류)나 같은 쌍의 반대쪽(`fw-2`)에 넣으면 이유와 함께 거부된다
- [ ] 같은 클러스터의 노드 둘에 겹쳐 넣으면 두 장애의 기록지 비고에 `같은 쌍 같은 쪽 장애와 겹침`이 남고, 먼저 되돌린 노드가 복구 실패로 끝나지 않는다

### 차량 볼륨 SSD TRIM (#189)

- [x] `install.sh <io>` 뒤 `systemctl list-timers orbit-data-fstrim.timer`에 다음 정각이 나오고, 정각마다 `journalctl -u orbit-data-fstrim.service`에 `/data: <양> trimmed on /dev/sdd`가 남는다. `status`의 `디스크 TRIM(/data)` 줄에 마지막 시각이 나온다 ([TRIM](io-setup.md#trim)) 2026-12-18 회차 중 정각 실행 확인
- [ ] 기준 시험을 연달아 두 번 돌려도 sdd 쓰기 하나 걸린 시간이 8회차 수준(최대 10ms대)에 머물고, 정각 TRIM 전후로 튀지 않는다
- [ ] io 규칙(`prometheus/rules/alerts.yml`의 `io` 그룹)은 orbit-infrastructure `ansible/roles/lgtm/files/rules`에 아직 없다. 그 role로 옮겨 적용한 뒤 `/api/v1/rules`에 `io` 그룹이 보이고, `node_disk_writes_completed_total{instance="10.10.10.207:9100"}`가 있다(instance 값이 다르면 규칙이 울리지 않는다)

### 일정과 안전장치 (#105)

- [x] `schedule.json`·`fleet-layout.json`·계획·기준 시나리오 폴더를 두고 `-schedule-file`로 다시 시작하면 `GET /v1/schedule`에 다음 실행 시각이 나온다 (#138) 2026-12-21
- [ ] 실제 묶음 전환: 다른 묶음 2,000대 끄기 → 쓰는 묶음 켜기 → 모두 `IDLE` 대기 (#128, #138)
- [ ] 휴지 시작·끝 핀이 남는다 (#138)
- [ ] 중지 파일을 두면 돌던 회차만 끝나고 새 회차를 시작하지 않는다 (#138)
- [ ] 회차 제한 시간을 넘으면 캠페인을 비활성으로 바꾸고 정리 순서대로 이어 간다 (#138)
- [ ] 회차 장애를 넣고 자동 복구 끝까지 기다린 뒤 정리한다 (#138)
- [ ] v2.8.0 서버에서 카나리 단계 배포 계획이 대상 차량 수 대조를 통과해 실행된다. 서버에 등록된 대상 차량 수가 묶음 구성과 다르면 묶음을 켜기 전에 `rejected/`로, io에 켜진 수와 다르면 실행하지 않고 두 수를 알린다. 서버에 지난 구성의 차량이 남아 있으면 앞의 경우로 걸리므로 서버 차량 기록부터 맞춘다 (#146)

### 상시 시험 복구 (#110)

#108(Claude 호출)이 들어간 뒤 확인한다. astra에는 같은 복구를 다시 받는 스크립트(#139)를 먼저 설치한다.

- [ ] nginx를 멈추고 자동 복구가 서비스를 돌려놓지 못하면, 10분 뒤 복구 요청이 만들어져 실행되고 핀(`[RECOVERY]`)과 보고서에 남는다 (#132)
- [ ] io에서 `ssh orbit-fault infra.service-stop rp-cdn-2:nginx` → `recovery.service-start rp-cdn-2:nginx` 뒤 같은 복구를 한 번 더 부르면 `ok ... (다시 복구)`이고 `fault.log`·`journalctl -t orbit-fault`에 `detail="다시 복구: ..."`가 남는다 ([다시 복구](../infra-fault/README.md#다시-복구)) (#143)
- [ ] nginx 멈춤 → 자동 복구 성공 → 서비스가 돌아오지 않은 상태에서 Claude가 고른 `recovery.service-start rp-cdn-2:nginx`가 실행되고 핀·보고서에 남는다 (#143)
- [ ] 같은 장비에 다른 장애를 넣은 뒤에는 그 장비의 이전 장애의 복구가 거부된다 (#143, 장비별로 바뀜 #196)

### 시나리오 장애 (#101)

- [ ] 실행 서버에서 장애 3개짜리 시나리오를 두 번 돌려, 두 회차 모두 같은 단계 기준 시각에 핀 4개(`인프라 장애 넣음`·`감지됨`·`복구 시작`·`복구 끝`)가 남는다 (#140)
- [ ] 앱 직접 실행으로 같은 시나리오를 돌려, 넣을 때 핀과 길이 뒤 되돌리기가 된다 (#140)
- [ ] 기준 시험 시나리오(유지 20·35·50분 장애)를 일정으로 돌려, 회차 보고서 장애 기록지에 세 장애가 들어간다 (#140)

## 5. 정한 값과 남은 값

기준 시험 결과를 보고 2026-12-19에 정했다. 운영 값은 io의 파일에만 두고 저장소에는 형식 예시만 둔다.

| 값 | 넣는 곳 | 정한 값 |
| --- | --- | --- |
| 합격 기준 | io `/etc/orbit-loadtest/criteria.json` (`-criteria-file`) | 복구 120초, 오류율 0.1%, 응답 시간 p95 0.3초·p99 1.0초, 유실 0건. 빠진 항목은 판정 보류 (#136) |
| 잔잔함 기준 | `schedule.json`의 `settle` | ota-main 서버 파드 3개 이상, VIP 쌍마다 주인 하나, fw를 뺀 VIP 7개가 1번 쪽, DB 연결 5분 평균 40 이하, 체크인 p95(5분) 1.0초 이하 (#138) |
| 안전 한도 | `schedule.json`의 `limits` | 차량 2,000대, 펌웨어 20MB, 장애 120초, 장애 대상 1개, 카나리 단계 4개, 동시 캠페인 10개. 정하지 않은 한도는 넘은 것으로 봐서 회차를 시작하지 않는다 (#122, #138) |
| 휴지·제한 시간·묶음 전환 대기 | `schedule.json`의 `restMinutes`·`roundTimeoutMinutes`·`fleetSwitchMinutes` | 10분, 180분, 30분 (#128, #138) |
| 상시 시험 연속 상한·신규 줄이기·목록 추가 하루 상한 | `schedule.json`의 `standing` | 연속 2회, 신규 항목은 차량 400대·장애 60초로 시작, 하루 1건. 상한이 0이면 목록 추가 요청을 모두 거부한다 (#108, #138) |
| 차량 묶음 구성 | io `/etc/orbit-loadtest/fleet-layout.json` (`layoutFile`) | 차종 5개 × 400대, PORTER 2,000대. 모두 시작 버전 1.0.0, 체크인 10초 (#128) |
| fw 바깥 VIP 주소 | 앱 `설정 > 실행 환경 > 접속 주소 고정`, 실행 서버 `-pinned-address` | `10.10.10.254` (#117) |
| Vault AppRole 출발 주소, secret id 기간 | orbit-infrastructure `ansible/roles/vault` | 출발지 io `10.10.10.207`, 12일 (#135) |
| 차종 이름, 장애 길이 범위 | `app/internal/catalog/seed.json` | SONATA·AVANTE·GRANDEUR·TUCSON·CASPER 400대씩, 60~300초. 120초를 넘는 장애는 안전 한도에서 막힌다 (#122) |
| 다시 복구를 받는 시간(`rerun_minutes`) | astra `/etc/orbit-fault/orbit-fault.conf` (`root:orbit-fault` 0640) | 따로 정하지 않아 기본 60분. 이보다 늦은 다시 복구 요청은 거부된다 (#143) |
