# io 설치 스크립트

Mac에서 명령 하나로 io를 부하 시험을 돌릴 수 있는 상태로 만든다(#144). 다시 실행하면 갱신하고, 다른 저장소 준비가 끝난 단계는 다음 실행 때 이어서 붙는다.
astra·VM 쪽(`orbit-fault` 계정, sudoers, kubeconfig)은 orbit-infrastructure 범위라 하지 않는다. 손 절차는 [io 준비](../../docs/io-setup.md)에 참고로 남아 있다.

```bash
./deploy/io/install.sh <io SSH 호스트>             # 점검 → 빌드·복사 → 자격증명 → 설치 → 확인
./deploy/io/install.sh <io SSH 호스트> --dry-run   # 바꿀 것만 보인다
./deploy/io/install.sh <io SSH 호스트> status      # 요약, 저장된 토큰 인증, 다른 저장소 약속 점검만
```

| 옵션 | 하는 일 |
| --- | --- |
| `--fault-host <주소>` | io에서 닿는 astra 주소. 실행 서버 인프라 장애 키가 없으면 만들고 공개키를 보인다. 이 키로 `orbit-fault list`가 되면 `-fault-host`를 붙인다 |
| `--vault-role-id <id>` | 자동 회차 AppRole role id. `vault-secret-id`가 채워져 있고 Vault CA가 있으면 `-vault-role-id`를 붙인다 |
| `--ask-optional` | 비어 있는 선택 값(Vault secret id, CDN Edge 토큰, 판정 알림 웹훅, 알림 감시 장애 채널 웹훅)도 묻는다. Enter로 건너뛴다 |
| `--astra <SSH 호스트>` | astra에 들어가 `sudo -n -u orbit-fault kubectl auth can-i`로 장애 스크립트 kubeconfig 권한을 읽어 본다. astra 접속·`sudo -n`이 안 되어 답을 못 받은 항목은 `[다름]`이 아니라 `[못 봄]`으로 보인다 |
| `--analysis` | 6 분석을 켠다. 분석 계정·조회 래퍼·sudoers·분석 쓰기 폴더와 Claude 분석 호출(#108: 분석 실행기, 소켓·유닛, 분석 계정 Claude Code 지침·설정)을 설치하고, 비어 있으면 조회 래퍼 Grafana Viewer 토큰과 Claude 무인 실행 토큰(`claude setup-token`)을 묻는다. 한 번 설치하면 다음 실행부터는 없어도 갱신한다 |
| `--es-url <주소>`, `--es-user <계정>` | 조회 래퍼 Elasticsearch 주소·읽기 전용 계정. 비어 있으면 비밀번호를 묻는다 |
| `--query-host <주소>` | io에서 닿는 astra 주소(조회 강제 명령). 없으면 `--fault-host` |

필요한 것: Mac에 Go(`app/go.mod`), io에 SSH 접속과 sudo 권한. io는 Ubuntu다. `~/.orbit/vault-ca.crt`가 있으면 io에 없을 때만 올린다. `~/.orbit/efk-ca.crt`(Elasticsearch 내부 CA)가 있으면 6 분석이 `/etc/orbit-query/es-ca.crt`로 두고 조회 래퍼 `elasticsearch.caCert`가 비었을 때 채운다.

## 단계

| 단계 | 하는 일 | 건너뛰는 조건 |
| --- | --- | --- |
| 점검 | Ubuntu, Docker(없으면 공식 apt 저장소로 설치), 접속 계정 `docker` 그룹, `/etc/orbit-loadtest`, `agent.env`, `sch_netem`(모듈·부팅 설정), io → OTA·Grafana 접속 | 고칠 수 없으면(Ubuntu 아님, OTA·Grafana 접속 안 됨, 등록 키 없는 `agent.env`) 이유를 보이고 멈춘다 |
| 빌드·복사 | `orbit-runserver`·`orbit-query`·`orbit-analysis`를 `GOOS=linux`로 빌드해 올린다 | io의 `orbit-runserver -version`이 `git describe --always --dirty`와 같으면 건너뜀(`--analysis`면 `orbit-query`·`orbit-analysis`는 올림). `-dirty`는 늘 다시 올린다 |
| 자격증명 | 비어 있는 필수 값(OTA 관리자 토큰, Grafana 토큰, 새 io면 차량 등록 키)만 숨긴 입력으로 묻고 정한 소유·권한으로 쓴다. 나머지 실행 서버 파일은 빈 파일. 6 분석을 켰으면 조회 래퍼 Grafana Viewer 토큰·ES 비밀번호를 `/etc/orbit-query/config.json`(`orbit-query` 0600)에, Claude 무인 실행 토큰을 `/etc/orbit-analysis/claude-token`(root 0600)에 쓴다(분석 계정이 구독 로그인을 했으면 묻지 않음). 쓰기 전에 [형식과 인증](#형식과-인증-확인)을 확인하고, 틀리면 쓰지 않고 이유를 보인 뒤 다시 묻는다 | 이미 채운 값은 묻지도 덮어쓰지도 않는다 |
| 디스크 TRIM | 차량 볼륨 SSD `/data`를 매시 정각 `fstrim --verbose`하는 `orbit-data-fstrim.service`·`.timer`(`systemd/`) 설치·켜기(#189, [io 준비 6절](../../docs/io-setup.md#trim)). 실행 서버 단계가 멈춰도 걸리도록 설치 단계 맨 앞에서 한다 | `/data`가 마운트돼 있지 않으면 |
| 2 실행 서버 | 계정, 자격증명 파일 6개, 실행 파일, unit, `runserver.env`. 바뀐 것이 있을 때만 다시 시작하고 API 소켓(`/run/orbit-runserver/api.sock`)으로 `/v1/health`를 본다 | 자격증명 파일이 하나라도 없으면 unit을 적용하지 않고 멈춘다 |
| 3 알림 감시 | `watchdog/` 스크립트·타이머 설치 | io → metric VM 9093, io → `discord.com:443`, 장애 채널 웹훅 중 하나라도 없으면 |
| 4 인프라 장애 | `-fault-host` | `--fault-host`가 없거나 실행 서버 키로 astra `orbit-fault list`가 안 되면 |
| 5 자동 회차·일정 | `-vault-role-id`, `/etc/orbit-loadtest/schedule.json`·`criteria.json`이 있으면 `-schedule-file`·`-criteria-file` | 값·파일이 없으면 |
| 6 분석 호출 | `-analysis-socket /run/orbit-analysis.sock` | 분석 실행기·소켓이 없거나, 분석 계정에 Claude Code(`~/.local/bin/claude`)가 없거나, 인증(무인 실행 토큰 또는 구독 로그인)이 없으면. Claude Code 설치·인증은 사람이 한다([io 준비](../../docs/io-setup.md#claude-code-설치와-인증-사람이-함)) |
| 6 분석 | 분석 계정 `orbit-analysis`(홈 폴더, `orbit-runserver` 그룹, docker 그룹이면 뺌), 래퍼 계정 `orbit-query`, 조회 래퍼, sudoers(`/etc/sudoers.d/orbit-query`, `visudo -cf`로 검사), 분석 쓰기 폴더 4개(2770), 설정의 주소·계정, 래퍼 astra 키(비었으면 만들고 orbit-infrastructure `query_access_callers`에 등록할 공개키를 보임). 분석 호출: 실행기 `/usr/local/bin/orbit-analysis`, `orbit-analysis.socket`·`orbit-analysis@.service`(소켓 켜기), 빈 `/etc/orbit-analysis/claude-token`, `~/.claude/CLAUDE.md`·`settings.json`(root 0644, `analysis/`) | `--analysis`를 준 적이 없으면, io에 python3이 없으면. 설치 뒤에도 Grafana Viewer 토큰·ES 계정이 없거나 astra 강제 명령으로 `kubectl get namespaces`가 안 되면 그 조회를 못 한다고 이유를 보인다 |

끝에 단계별 설치됨·건너뜀·이유(디스크 TRIM 줄에 마지막 TRIM 시각·잘라 낸 양과 마지막 실행이 실패했으면 그 결과, 6 분석 아래 `Claude 분석 호출` 줄에 Claude Code 설치 버전·인증 방식을 읽기만 해서 보임), 지금 돌릴 수 있는 시험, [저장된 토큰 인증](#저장된-토큰-인증-확인), 다른 저장소 약속 점검, 분석 계정 권한 점검을 보인다. `status`는 이것만 다시 보인다.

## 분석 계정 권한 점검

분석 계정이 있으면 root가 `runuser -u orbit-analysis`로 그 계정이 되어 읽기·연결만 해 본다(아무것도 바꾸지 않는다). `[ok]`·`[다름]`으로 보인다.

| 항목 | 기대 |
| --- | --- |
| docker 그룹 | 아님 |
| 실행 서버 자격증명(`orbit-fault-key`, `vault-secret-id`, `ota-admin-token`), 조회 래퍼 설정·키 읽기 | 거부 |
| 실행 서버 API 소켓으로 `/v1/health`(작업 넣기와 같은 길) | 거부 |
| 보고서 폴더 `/var/lib/orbit-runserver` 읽기 | 됨 |
| 분석 쓰기 폴더 4개 쓰기 | 됨 |
| `sudo -u orbit-query orbit-query kubectl delete pod x` | 거부 |
| Claude 무인 실행 토큰 `/etc/orbit-analysis/claude-token` 읽기 | 거부 |
| 분석 소켓 `/run/orbit-analysis.sock`(분석 호출 시작) | 거부 |
| Claude Code 설정 `~/.claude/settings.json` 쓰기 | 거부 |
| `~/.claude/CLAUDE.md`·`settings.json`이 설치본(`/usr/local/share/orbit-analysis/`)과 같음 | 같음(다르면 분석 실행기가 부르지 않음. 다시 실행하면 되돌림) |

`runserver.env`의 `ORBIT_RUNSERVER_ARGS`는 플래그를 더하기만 하고 지우지 않는다. 손으로 넣은 플래그는 그대로 남는다.

## 다른 저장소 약속 점검

읽기만 하고 아무것도 바꾸지 않는다(장애를 넣거나 서비스를 멈추지 않는다). 결과는 `[ok]`·`[다름]`·`[못 봄]`과 어느 저장소 몫인지로 보인다.

| 항목 | 약속 | 몫 |
| --- | --- | --- |
| io → metric VM `10.10.30.2:9093` | Alertmanager에서 Watchdog 알림이 보인다 | orbit-infrastructure (lgtm `ORBIT-METRICS`, fw nftables) |
| io → `discord.com:443` | 나가기가 열려 있다 | orbit-infrastructure |
| astra `orbit-fault` 강제 명령 키 | 실행 서버 키로 `orbit-fault list`에 부품·대상 목록이 나온다 | orbit-infrastructure, 이 저장소 astra 등록 |
| `orbit-fault` kubeconfig | 파드 삭제·Deployment scale만 되고 secret 조회·Deployment 삭제는 안 된다(`--astra`일 때만, io 키로는 볼 수 없음) | orbit-infrastructure, orbit-gitops RBAC |
| Vault AppRole | io에서 role id·secret id로 로그인된다(받은 토큰은 찍지 않고 15분 TTL로 끝남) | orbit-infrastructure |
| `orbit_vip_owner` | `pair` label에 `fw`·`rp-core`·`rp-ota`·`rp-cdn`이 있다 | orbit-infrastructure (#228/#233) |
| `kube_deployment_status_replicas_available` | `cluster` label에 `ota-main`·`ota-sub`·`cdn-main`·`cdn-sub`가 있다 | orbit-gitops |
| `kube_pod_container_info` | namespace `ota`·`cdn`에 `image_spec` label이 있다(보고서의 server·Edge 이미지) | orbit-gitops |

Grafana 조회는 io의 Grafana 토큰으로 데이터 소스 프록시(`uid prometheus`)를 읽는다.

## 비밀값

- Mac에서 `read -s`로 받아 SSH 표준 입력으로 io 단계 스크립트에 넘기고, 단계 스크립트가 임시 파일에 쓴 뒤 권한을 정하고 옮긴다. 명령줄 인자·환경 변수·로그·화면에 남지 않는다.
- io sudo 비밀번호가 필요하면 Mac에서 같은 방식으로 한 번 받아, 부를 때마다 `sudo -S`의 표준 입력 첫 줄로만 넘긴다. NOPASSWD면 묻지 않는다.
- Grafana 토큰·Vault secret id를 쓰는 조회는 `curl -K -`·`--data-binary @-`로 표준 입력에 넘긴다.

### 형식과 인증 확인

`io-step.sh write-secret`이 쓰기 전에 본다. 틀리면 값을 쓰지 않고 종료 코드 3과 이유(값은 넣지 않음)를 내고, `install.sh`는 그 이유를 보인 뒤 같은 값을 다시 묻는다. 필수 값은 Enter(빈 값)로 멈추고, 선택 값은 Enter로 건너뛴다.

| 값 | 형식 | 인증(io에서, 실행 서버가 쓰는 주소로 읽기 요청만) |
| --- | --- | --- |
| 모든 값 | 줄바꿈 없음 | |
| ES 비밀번호 밖의 모든 값 | 공백·따옴표·역슬래시 없음(앞뒤 공백이나 다른 값을 붙여 넣은 경우) | |
| Grafana 토큰, 조회 래퍼 Grafana Viewer 토큰 | `glsa_`로 시작(서비스 계정 토큰) | Grafana 토큰만: 데이터 소스 프록시(`uid prometheus`) `query=1`이 200(401·403은 토큰·역할, 그 밖은 확인 못 함으로 보임), `/api/access-control/user/permissions`에 `annotations:create`·`annotations:write` |
| OTA 관리자 토큰 | (형식 기준 없음) | `GET /api/v1/admin/campaigns`가 2xx(401·403은 토큰·권한, 그 밖은 확인 못 함으로 보임) |
| 판정 알림·알림 감시 웹훅 | `https://`로 시작. 알림 감시 웹훅은 끝에 `/slack` 없음 | |

### 저장된 토큰 인증 확인

이미 io에 저장된 OTA 관리자 토큰·Grafana 토큰은 묻지 않으므로, 끝의 요약(`status`)에서 위 표와 같은 읽기 요청으로 다시 본다(#174). 토큰이 만료되거나 권한이 바뀐 것을 여기서 알 수 있다. 값을 바꾸지 않는다.

| 결과 | 뜻 |
| --- | --- |
| `[ok]` | 인증됨 |
| `[다름]` | 토큰·권한이 거부됨(401·403, annotation 쓰기 권한 없음). io의 `/etc/orbit-loadtest/<이름>` 파일을 비운 뒤 다시 실행하면 새 토큰을 묻고 인증을 확인한 뒤 쓴다 |
| `[못 봄]` | 비어 있거나, 서버가 답하지 않거나 오류로 답해 확인하지 못함 |

## 파일

| 파일 | 하는 일 |
| --- | --- |
| `install.sh` | Mac 진입 스크립트(bash 3.2). io에 임시 폴더를 만들어 단계 스크립트·unit·알림 감시 파일·실행 파일을 올리고, 끝나면 지운다 |
| `io-step.sh` | io에서 root로 도는 단계(`check`, `needs`, `write-secret`, `install`, `status`, `version`) |
| `test.sh` | 가짜 ssh·sudo·systemctl·docker·curl·useradd·visudo·runuser·mountpoint·journalctl로 돌리는 시험 |
| `systemd/orbit-data-fstrim.service`·`.timer` | 차량 볼륨 SSD `/data`를 매시 정각 TRIM하는 유닛(#189) |

io에 올리는 파일은 이 폴더 밖에도 있다: `app/init/orbit-runserver.service`·`orbit-analysis.socket`·`orbit-analysis@.service`, `watchdog/`, `analysis/CLAUDE.md`·`settings.json`.

## 시험

```bash
shellcheck deploy/io/*.sh
bash deploy/io/test.sh
```
