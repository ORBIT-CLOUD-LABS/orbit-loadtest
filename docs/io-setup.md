# io 준비 (부하 시험 관리 앱)

관리 앱(`app/`)이 io에서 차량 에이전트 컨테이너를 띄우려면 아래를 한 번 해 둔다.
io는 orbit-infrastructure 인벤토리에 없어 손으로 설정하고, 그 순서를 여기에 남긴다.
설치 세션에서는 [설치·실환경 확인 체크리스트](install-checklist.md)를 위에서부터 따라간다. 다른 저장소 선행 작업, 자격증명 파일 순서, 기능별 실환경 확인이 거기에 있다.

## 스크립트로 설치

아래 1~3·5절, 6절 `/data` TRIM 타이머, 실행 서버 설치·갱신·자동 회차 플래그, 실행 서버 인프라 장애 키, 알림 경로 감시, 분석 계정·조회 래퍼(`--analysis`) 설치는 Mac에서 [`deploy/io/install.sh`](../deploy/io/README.md) 한 번으로 한다. 다시 실행하면 갱신하고, 조건이 맞지 않아 건너뛴 단계는 조건이 맞은 뒤 다시 실행하면 붙는다. 아래 손 절차는 스크립트가 하는 일을 이해하거나 스크립트 없이 고칠 때 참고로 남긴다.

```bash
./deploy/io/install.sh <io SSH 호스트> --dry-run   # 바꿀 것만 보기
./deploy/io/install.sh <io SSH 호스트> --fault-host <astra 주소> --vault-role-id <role id>
./deploy/io/install.sh <io SSH 호스트> status      # 단계별 요약, 저장된 토큰 인증, 다른 저장소 약속 점검
```

→ 기대: 요약에 `2 실행 서버: 설치됨`과 `/v1/health` 응답이 나온다. 건너뛴 단계는 이유와 어느 저장소를 기다리는지가 나온다.

스크립트가 하지 않는 것: 이미지 미리 받기(4절), 차량 볼륨 SSD 마운트·bind(6절), astra 쪽 장애 계정·`authorized_keys`(orbit-infrastructure `fault_injection` role, [astra: 계정·스크립트·키 등록](#astra-계정스크립트키-등록)), 앱 직접 실행용 io 계정 키([io: 전용 키](#io-전용-키)), astra 쪽 조회 강제 명령 등록([astra 조회 강제 명령](#astra-조회-강제-명령)), 조회 래퍼 자격증명 발급([자격증명 위치와 다시 발급](#자격증명-위치와-다시-발급)), `schedule.json`·`criteria.json`·`fleet-layout.json` 값(기준 시험 뒤 정함. 파일을 두고 다시 실행하면 플래그는 스크립트가 붙임).

| 항목 | 값 |
| --- | --- |
| 호스트 | io (Load Generator, i5-10400 6C/12T, 32GB, 500GB, NIC 1Gbps) |
| 접속 | Vault SSH 인증서 |
| 필요한 것 | Docker Engine, 앱 사용자 `docker` 그룹, env 파일, `sch_netem` 모듈 |

## 1. Docker Engine 설치

Docker 공식 apt 저장소로 설치한다(<https://docs.docker.com/engine/install/ubuntu/>).

```bash
sudo apt-get update
sudo apt-get install -y ca-certificates curl
sudo install -m 0755 -d /etc/apt/keyrings
sudo curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
sudo chmod a+r /etc/apt/keyrings/docker.asc
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu $(. /etc/os-release && echo "$VERSION_CODENAME") stable" \
  | sudo tee /etc/apt/sources.list.d/docker.list >/dev/null
sudo apt-get update
sudo apt-get install -y docker-ce docker-ce-cli containerd.io
sudo systemctl enable --now docker
```

→ 기대: `sudo docker version`에 Server 버전이 나온다.

## 2. 앱 사용자를 docker 그룹에

앱으로 접속하는 계정마다 한다. 다시 로그인해야 그룹이 적용된다.

```bash
sudo usermod -aG docker <계정>
```

→ 기대: 다시 접속한 뒤 `docker ps`가 sudo 없이 된다.

`docker` 그룹은 root와 같은 권한이다. 팀 계정에만 준다.

## 3. env 파일

차량이 같이 쓰는 값이다. 등록 키는 비밀값이라 저장소·문서에 적지 않고 io에만 둔다.

```bash
sudo install -d -m 0750 -o root -g docker /etc/orbit-loadtest
sudo install -m 0640 -o root -g docker /dev/null /etc/orbit-loadtest/agent.env
sudo editor /etc/orbit-loadtest/agent.env
```

```
OTA_SERVER_URL=https://ota.orbit-labs.space
ENROLLMENT_KEY=<등록 키>
```

→ 기대: 앱 `설정 > io 연결 확인`에 `env-ok`가 나온다.

차량은 이 주소의 이름(`ota.orbit-labs.space`)과 CDN 이름(`cdn.orbit-labs.space`)을 띄울 때 io에서 푼 주소로 쓴다. io에서는 이 이름이 rp 서비스 VIP로 풀려 fw의 주소 변환을 거치지 않는다. 실제 차량처럼 fw 바깥 VIP로 붙이려면 앱 `설정 > 실행 환경 > 접속 주소 고정`에 그 주소를 넣는다(이름·인증서는 그대로). 넣기 전에 io에서 그 주소 443으로 접속이 되는지 확인한다.

```bash
curl -sS -o /dev/null -w '%{http_code}\n' --resolve ota.orbit-labs.space:443:<fw 바깥 VIP> https://ota.orbit-labs.space/
```

→ 기대: 인증서 오류 없이 HTTP 상태 코드가 나온다.

## 4. 이미지 미리 받기 (선택)

앱이 필요할 때 받지만, 처음 띄우기를 빠르게 하려면 미리 받는다.

```bash
docker pull ghcr.io/orbit-cloud-labs/orbit-vehicle-agent:<버전>
docker pull docker:29-cli
docker pull nicolaka/netshoot:v0.17
```

## 5. 장애 주입용 커널 모듈

지연·손실은 `tc netem`을 쓴다.

```bash
sudo modprobe sch_netem
echo sch_netem | sudo tee /etc/modules-load.d/netem.conf
```

→ 기대: `lsmod | grep sch_netem`에 한 줄 나온다.

## 6. 차량 볼륨 SSD (/data)

차량 에이전트 컨테이너·볼륨(docker·containerd 데이터)은 2026-12-16부터 SSD에 둔다. 부하 시험 회차마다 차량 수천 대가 펌웨어(20MB)를 받고·설치하고·지우며, 실패하면 처음부터 다시 받아 하루 수백 GB를 쓴다(12/19까지 24시간 960GB, 7일 1,589GB). 손으로 옮겼고 그 구성을 여기에 남긴다(#189).

| 항목 | 값 (2026-12-19 io에서 확인) |
| --- | --- |
| 장치 | `sdd`, Samsung SSD 860 250GB (`discard_max_bytes` 2147450880, `queue_depth` 32) |
| 마운트 | `/data`, ext4, `defaults,noatime`(`discard` 없음) |
| bind | `/data/docker` → `/var/lib/docker`, `/data/containerd` → `/var/lib/containerd` |

`/etc/fstab`:

```text
UUID=<sdd 파티션 UUID> /data ext4 defaults,noatime 0 2
/data/docker     /var/lib/docker     none bind 0 0
/data/containerd /var/lib/containerd none bind 0 0
```

옮길 때는 docker·containerd를 멈추고(`systemctl stop docker docker.socket containerd`) 두 폴더를 `/data` 아래로 복사한 뒤 위 줄을 넣고 `mount -a`로 붙이고 다시 켠다.

### TRIM

SSD는 지운 블록을 미리 지워 둬야 빨리 쓴다. 파일시스템이 지운 자리를 알려 주는 것이 TRIM이다. 기본 `fstrim.timer`는 주 1회라, 옮긴 뒤 `/data`가 한 번도 TRIM되지 않은 채 미리 지운 블록이 바닥나 쓰기 하나가 47~68ms까지 느려졌고 io 전체가 I/O를 기다리며 멈췄다(12/19 7회차, load1 최대 1,827). `fstrim /data`(224.3GiB)를 한 번 돌린 뒤 8회차는 최대 12ms였다.

`deploy/io/install.sh`가 `/data`가 마운트돼 있으면 `orbit-data-fstrim.timer`(`deploy/io/systemd/`)를 설치해 **매시 정각** `fstrim --verbose /data`를 돈다. 마운트 옵션 `discard`(지울 때마다 TRIM)는 쓰지 않는다. 시험 중 지우는 양이 많아 지울 때마다 TRIM하면 그만큼 쓰기가 막힌다. 기본 `fstrim.timer`는 그대로 둔다(다른 파일시스템). `/data`가 없는 io는 건너뛴다.

```bash
systemctl list-timers orbit-data-fstrim.timer
journalctl -u orbit-data-fstrim.service -n 5 -o short-iso
```

→ 기대: 다음 실행이 다음 정각으로 나오고, journal에 정각마다 `/data: <양> trimmed on /dev/sdd` 줄이 남는다. `install.sh <io> status`의 `디스크 TRIM(/data)` 줄에 마지막 줄의 시각과 양이 나온다.

**시험 중 TRIM이 쓰기를 막는지 본다.** Samsung 860은 SATA TRIM이 도는 동안 다른 I/O를 잠깐 막을 수 있다. 기준 시험 중 정각을 지난 뒤 Grafana에서 정각 전후 sdd 쓰기 하나 걸린 시간(`rate(node_disk_write_time_seconds_total{instance="10.10.10.207:9100",device="sdd"}[1m]) / rate(node_disk_writes_completed_total{...}[1m])`)과 journal의 TRIM 소요 시간(시작 `Starting`~`Finished` 줄)을 맞춰 본다. 1시간마다 잘라 내는 양은 수십 GB라 짧게 끝나는 것이 기대다. 정각마다 쓰기 지연이 튀어 회차 결과가 흔들리면 실행 서버 휴지 구간에만 돌게 바꾸는 것을 검토한다(이슈로 남긴다).

쓰기가 다시 느려지면 알리도록 만든 규칙이 `prometheus/rules/alerts.yml`에 있다(`IoDiskWriteLatencyHigh`: 쓰기 하나 20ms 초과 5분, `IoPressureHigh`: I/O 압력 50% 초과 5분). metric VM 규칙(orbit-infrastructure `ansible/roles/lgtm/files/rules`)에는 아직 없으므로, 그전에는 Grafana에서 io의 node-exporter 지표를 본다. 그때는 위 journal에서 TRIM이 밀렸거나 실패했는지 먼저 보고, 회차 사이에 `sudo systemctl start orbit-data-fstrim.service`로 한 번 돌린다.

## 확인

```bash
docker run --rm --env-file /etc/orbit-loadtest/agent.env -e VEHICLE_ID=0000-0-Check-0001 -e VEHICLE_MODEL=CHECK -e HW_VERSION=hw -e REGION=kr -e FACTORY=check \
  -e CHECKIN_INTERVAL=30 -e INITIAL_VERSION=0.0.0 ghcr.io/orbit-cloud-labs/orbit-vehicle-agent:<버전>
```

→ 기대: `agent starting`, `vehicle registered`가 찍히고 체크인이 돈다. `Ctrl+C`로 끝낸다. 이 확인용 차량은 서버에 등록되어 남는다.

## 정리

앱이 만든 것은 모두 `orbit.loadtest=1` 라벨이 있다.

```bash
docker ps -aq --filter label=orbit.loadtest=1 | xargs -r docker rm -f
docker volume ls -q --filter label=orbit.loadtest=1 | xargs -r docker volume rm
docker network ls -q --filter label=orbit.loadtest=1 | xargs -r docker network rm
```

## 실행 서버 (orbit-runserver)

io에 상주하며 시나리오 작업을 큐로 받아 하나씩 끝까지 돌린다(`app/cmd/orbit-runserver`). 노트북을 닫아도 단계 진행·자동 일시 중지·핀이 이어지고, 끝나면 보고서를 남기고 합격 기준과 맞춘 판정 요약을 Discord로 보낸다. 위 1~3·5를 먼저 해 둔다.

| 항목 | 값 |
| --- | --- |
| 실행 파일 | `/usr/local/bin/orbit-runserver` |
| 서비스 | `orbit-runserver` (systemd, 비정상 종료 시 5초 뒤 다시 시작) |
| 계정 | `orbit-runserver` (시스템 계정, `docker` 그룹은 unit의 `SupplementaryGroups`로 받음) |
| API | 유닉스 소켓 `/run/orbit-runserver/api.sock` (`docker` 그룹 0660, 인증 없음. 팀 계정만 붙고 분석 계정은 못 붙음. TCP로는 열지 않음. 바깥에서는 SSH 터널로 소켓 전달) |
| 작업 폴더 | `/var/lib/orbit-runserver/<작업 ID>/` (`job.json`, `state.json`, `log.txt`, `grafana-pin.json`(회차 핀 id), 아래 보고서). 보고서는 조회 래퍼와 같은 가림 필터(`internal/redact`)를 거쳐 저장한다. 파일은 그룹 읽기(0640)라 분석 계정(`orbit-runserver` 그룹)이 읽는다 |
| 자동 회차 폴더 | `/var/lib/orbit-runserver/rounds/<RUN_ID>/round.json`(회차가 만든 펌웨어·대상 차량), `rounds/pending`(정리가 끝나지 않은 회차) |
| 인프라 장애 기록 | `/var/lib/orbit-runserver/infra-faults.json`(넣은 인프라 장애의 단계·시각·감지 신호. 다시 떠도 복구 타이머를 이어 감), `orbit-fault-known_hosts`(astra 호스트 키) |
| 비밀값 | `/etc/orbit-loadtest/ota-admin-token`, `/etc/orbit-loadtest/grafana-token`, `/etc/orbit-loadtest/vault-secret-id`, `/etc/orbit-loadtest/cdn-edge-token`, `/etc/orbit-loadtest/discord-webhook-url`, `/etc/orbit-loadtest/orbit-fault-key` (root 0600, systemd가 서비스에만 넘김. 웹훅은 빈 파일이면 보내지 않음, 인프라 장애 키는 빈 파일이면 인프라 장애를 받지 않음) |
| Vault CA | `/etc/orbit-loadtest/vault-ca.crt` (0644, 공개 인증서) |
| 합격 기준 | `/etc/orbit-loadtest/criteria.json` (`-criteria-file`로 넘김. 없으면 모든 항목이 기준 미정이라 판정 보류) |
| 일정 | 설정 `/etc/orbit-loadtest/schedule.json`(`-schedule-file`로 넘김. 없으면 일정을 켤 수 없음), 상태 `/var/lib/orbit-runserver/schedule/state.json`, 아래 "일정" |

작업 하나(일정 회차와 `POST /v1/jobs`로 넣은 작업 모두)는 Grafana에 회차 구간 핀 하나로 남는다. 작업이 running이 되면 그 시각으로 `[POINT] 회차 · 작업 <ID> · <제목> · <RUN_ID(자동 회차)> · <넣은 쪽>` 핀(태그 `loadtest-pin`, `pin:round`)을 열고, 끝나면(보고서·유실 집계·차량 되돌리기·정리까지 마친 뒤) 끝 시각을 채우고 글 끝에 `· 끝 done|failed|canceled`를 붙인다. 펌웨어 만들기·서명부터 정리 끝까지 덮으므로 회차가 다음 회차·휴지와 어떻게 이어졌는지 대시보드에서 바로 보인다. 핀 id는 작업 폴더 `grafana-pin.json`에 남아, 서비스가 다시 떠 작업을 이어 가도 같은 핀을 이어 쓴다(서비스가 꺼질 때는 끝내지 않고 열어 둔다). 핀을 못 만들어도 작업은 이어 가고 작업 로그에 `회차 핀 실패`가 붙으며, 시작 때 못 만들었으면 끝날 때 시작~끝 구간으로 한 번에 만든다. Grafana 토큰이 없으면 남기지 않는다.

회차가 끝나면(취소 포함, 취소한 회차는 제목에 `취소됨`을 붙인다) 작업 폴더에 아래 보고서를 남기고, 판정 요약(합격·불합격·판정 보류, 걸린 기준, 보고서 위치)을 Discord로 보낸다. 알림이 실패해도 보고서는 남고 작업 로그에 `판정 알림 실패`가 붙는다.

| 파일 | 내용 |
| --- | --- |
| `verdict.md`, `verdict.json` | 합격 기준 판정(복구 시간, 오류율, 응답 시간 p95·p99, 유실 건수), 시험 조건(시나리오 파일, 차량 수, 묶음별 agent 이미지, server·Edge 이미지, 접속 경로, 띄우기 기록), 장애 기록지, 캠페인별 유실 대조 |
| `range.md` | 실행 시작~끝 구간 리포트(관리 앱 구간 리포트와 같음). Grafana 토큰이 없으면 남기지 않는다 |
| `faults.md`, `faults.csv` | 장애 기록지 표: 실행 시작~끝에 실행 서버가 넣은 인프라 장애(RUN_ID, 유형, 대상, 주입·감지·복구 시작·복구 끝 시각, 감지까지·복구까지 초, 비고). 넣은 장애가 없으면 남기지 않는다 |
| `첨부/*.png`, `첨부/shots.md` | 장애 검증 기록지의 패널 사진과 사진 목록(`internal/panelshot`). 기준 구간(시작~첫 주입)과 장애 구간(주입 5분 전~복구 끝 5분 뒤)의 5xx·응답 시간, VIP 주인 또는 파드 수, 클러스터별 받은 요청, 원인 후보(DB 커넥션, Edge 상태, 재시작). metric의 Grafana 이미지 렌더러로 받는다. 받지 못한 사진은 목록에 이유가 남고, 연달아 2장 실패하면 나머지는 받지 않는다. Grafana 토큰이 없으면 남기지 않는다 |
| `record.md` | 상시 시험 회차의 장애 검증 기록지. 분석 계정 Claude가 쓴 것을 실행 서버가 검사한 뒤 가림 필터를 거쳐 옮긴다(`./첨부/` 사진을 가리킴). 기준 시험 회차에는 없다 |
| `report.md`, `report.csv` | io 차량 기준 결과 요약과 차량별 기록 |
| `recovery.md` | 상시 시험 회차가 휴지 동안 잔잔해지지 않아 복구 흐름이 고른 복구와 결과(`app/README.md` "상시 시험 복구"). 복구 흐름이 돌지 않았으면 남기지 않는다 |

판정은 항목마다 기준(이하)과 맞춘다. 넘은 항목이 하나라도 있으면 **불합격**이고 어느 기준인지 적는다. 넘은 항목 없이 기준이 비었거나 재지 못한 항목이 있으면 **판정 보류**다.

| 항목 | 재는 법 |
| --- | --- |
| 복구 시간 | 구간에 장애 기록지(실행 서버가 넣은 인프라 장애)가 있으면 복구 시작~복구 끝(복구 짝을 부른 뒤 VIP 주인·파드 수가 넣기 전으로 돌아오기까지, 정해 둔 장애 길이는 빠짐) 중 가장 긴 것. 돌아오지 않은 장애가 있으면 구간 끝까지 잰 값으로 넘은 것으로 본다. 장애 기록지가 없으면 구간에 울린 알림(Watchdog, 구간 전부터 울리던 알림 제외)의 감지~해제 중 가장 긴 것. 구간 끝까지 울리면 복구 안 됨으로 넘은 것으로 본다. 구간 안에서 꺼졌다 다시 울린 알림은 첫 감지~마지막 울림으로 묶여 길게 잡힌다 |
| 오류율 | 차량 API(`/api/v1/vehicles/{vehicleId}/...`) 5xx ÷ 전체 요청, 구간 전체 |
| 응답 시간 p95·p99 | 차량 API `http_server_requests_seconds_bucket`의 구간 전체 분위수. 가장 큰 bucket을 넘으면 측정 범위 넘음으로 넘은 것으로 본다 |
| 유실 건수 | 차량·캠페인마다 마지막 결과를 센 차량 보고와 캠페인 통계 API 총계 대조(`ha/update_loss.py --api-url`과 같은 기준, 추정값) |
| server·Edge 이미지 | `kube_pod_container_info`(namespace `ota`·`cdn`)의 `image_spec` label에서 `@sha256:` 뒤를 뗀 값(태그 없이 digest로만 고정했으면 digest 앞 12자리를 남긴다). 이미지를 digest로 고정하면 `image` label에는 이미지 ID만 남는다 |

합격 기준 파일은 항목별 상한이다. 기준 시험(#105)을 돌려 본 뒤 정했고([정한 값](install-checklist.md#5-정한-값과-남은-값)), 운영 파일은 io에만 둔다. 빠진 항목은 기준 미정이고, 모르는 키는 거부한다.

```json
{
  "recoverySeconds": <초>,
  "errorRatePercent": <%>,
  "latencyP95Seconds": <초>,
  "latencyP99Seconds": <초>,
  "lostUpdates": <건>
}
```

### 설치

[스크립트로 설치](#스크립트로-설치)가 아래를 한다. 손으로 할 때는 Mac에서 io용으로 빌드해 올린다.

```bash
cd app
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-X main.version=$(git describe --always --dirty)" -o orbit-runserver ./cmd/orbit-runserver
scp orbit-runserver init/orbit-runserver.service <계정>@io.orbit-labs.space:/tmp/
```

io에서 설치한다. 토큰은 저장소·문서에 적지 않고 io에서 직접 넣는다. OTA 관리자 토큰, annotation 쓰기·데이터 소스 조회·대시보드 보기(패널 사진 렌더) 권한이 있는 Grafana 서비스 계정 토큰, 판정 요약을 받을 Discord 채널의 웹훅 URL이다.

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin orbit-runserver
sudo install -m 0755 /tmp/orbit-runserver /usr/local/bin/orbit-runserver
sudo install -m 0644 /tmp/orbit-runserver.service /etc/systemd/system/orbit-runserver.service
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/ota-admin-token
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/grafana-token
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/vault-secret-id
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/cdn-edge-token
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/discord-webhook-url
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/orbit-fault-key   # 인프라 장애는 아래 "인프라 장애 키 > 실행 서버 키"
sudo editor /etc/orbit-loadtest/ota-admin-token
sudo editor /etc/orbit-loadtest/grafana-token
sudo editor /etc/orbit-loadtest/discord-webhook-url   # 보내지 않으려면 비워 둔다
sudo systemctl daemon-reload
sudo systemctl enable --now orbit-runserver
```

→ 기대: `systemctl status orbit-runserver`가 `active (running)`이고, `curl -s --unix-socket /run/orbit-runserver/api.sock http://localhost/v1/health`(docker 그룹 계정 또는 sudo)에 버전과 `"api": 2`가 나온다.

기본값(OTA·Grafana 주소, 이미지, env 파일)은 관리 앱 기본값과 같다. 바꿀 때는 `/etc/orbit-loadtest/runserver.env`에 플래그를 적고 다시 시작한다. 플래그 목록은 `orbit-runserver -h`.

```
ORBIT_RUNSERVER_ARGS=-pinned-address <fw 바깥 VIP> -criteria-file /etc/orbit-loadtest/criteria.json
```

#### 자동 회차 자격증명

자동 회차(아래 "자동 회차")는 사람 로그인 없이 펌웨어를 서명하고, 지운 펌웨어가 Edge 캐시에서 지워졌는지 확인한다. 두 값이 없으면 실행 서버는 뜨지만 자동 회차 작업만 실패한다. 펌웨어 만들기 API(`POST /v1/firmware`)는 이 가운데 AppRole만 쓴다. `vault-secret-id`·`cdn-edge-token` 파일은 비어 있어도 만들어 둔다(unit이 읽는다).

- Vault: orbit-infrastructure가 만든 서명 전용 AppRole(서명·공개 키 조회만, io 주소에서만 로그인)을 쓴다. role id는 `runserver.env`에, secret id는 파일에 넣는다. secret id는 저장소·로그·보고서에 남기지 않는다.
- CDN Edge 토큰: Edge가 쓰는 것과 같은 값(Vault `secret/orbit/k3s/cdn-edge`의 `CDN_EDGE_TOKEN`). 서버 퍼지 목록(`GET /api/v1/internal/cdn/purges`)만 읽는다.

```bash
sudo install -m 0644 vault-ca.crt /etc/orbit-loadtest/vault-ca.crt     # ~/.orbit/vault-ca.crt와 같은 파일
sudo editor /etc/orbit-loadtest/vault-secret-id
sudo editor /etc/orbit-loadtest/cdn-edge-token
echo 'ORBIT_RUNSERVER_ARGS=-vault-role-id <role id>' | sudo tee -a /etc/orbit-loadtest/runserver.env
sudo systemctl restart orbit-runserver
```

→ 기대: `journalctl -u orbit-runserver -n 5`의 `실행 서버 시작` 줄에 `auto_round=true`가 나온다.

### 갱신

`deploy/io/install.sh <io>`를 다시 실행하면 새 커밋이면 빌드해 올리고, 실행 파일·unit·`runserver.env`가 바뀐 것이 있을 때만 다시 시작한다. 빠진 자격증명 파일은 빈 파일로 먼저 만든다. 손으로 할 때는 설치처럼 빌드해 올린 뒤 실행 파일만 바꾸고 다시 시작한다. 돌던 작업은 `state.json`에서 이어 가고, 기다리던 작업도 그대로 남는다. unit 파일을 바꿨으면 `daemon-reload`도 한다. unit이 `LoadCredential`로 읽는 파일이 없으면 systemd가 서비스를 띄우지 않으므로, 자동 회차(#104)·판정 알림(#106)·인프라 장애 자동 복구(#98) 전에 설치한 io는 unit을 바꾸기 전에 빈 파일이라도 만들어 둔다. 인프라 장애 키를 넣는 법은 "인프라 장애 키 > 실행 서버 키"다.

```bash
# 자동 회차(#104)·판정 알림(#106)·인프라 장애 자동 복구(#98) 전에 설치한 io에서 unit을 바꿀 때만
for f in vault-secret-id cdn-edge-token discord-webhook-url orbit-fault-key; do
  sudo test -e /etc/orbit-loadtest/$f || sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/$f
done
```

```bash
sudo install -m 0755 /tmp/orbit-runserver /usr/local/bin/orbit-runserver
sudo systemctl restart orbit-runserver
journalctl -u orbit-runserver -n 20
```

→ 기대: 로그에 `실행 서버 시작`과 새 버전이 나오고, 돌던 작업의 `log.txt`에 `서버가 다시 떠 이어 감`이 붙는다.

### 쓰기

관리 앱은 설정 → 연결 `실행 서버 사용`을 켜면 아래 터널을 스스로 열고 이 API를 부른다(`app/README.md` "실행 서버 모드"). 앱 없이 직접 부를 때는 Mac에서 터널을 열고 로컬 주소로 부른다. 소켓은 io에 들어간 계정의 권한으로 붙으므로 그 계정이 `docker` 그룹이어야 한다. 터널은 노트북을 닫으면 끊기지만 작업은 io에서 계속 돈다. io 안에서는 `curl --unix-socket /run/orbit-runserver/api.sock http://localhost/v1/...`로 부른다.

```bash
ssh -N -L 8740:/run/orbit-runserver/api.sock <계정>@io.orbit-labs.space
```

API 판 2(#107)부터 소켓으로 바뀌었다. 판 1 실행 서버(`127.0.0.1:8740` TCP)에는 새 앱이 붙지 못하고 "io의 … 에 붙지 못함"을 보인다. `deploy/io/install.sh <io>`로 실행 서버를 갱신한다. 옛 앱은 새 서버에 붙지 못하므로 앱도 함께 올린다.

| 요청 | 하는 일 |
| --- | --- |
| `POST /v1/jobs` | 시나리오 작업 넣기. 본문 `{"owner": "<이름>", "file": "<파일 이름>", "scenario": <.scenario 파일 내용>}`. 돌고 있는 작업이나 API 차량 띄우기가 있으면 끝나기를 기다린다 |
| `GET /v1/health` | 서버 버전과 API 판(`{"version": "...", "api": 2}`). 앱은 API 판이 자기와 같은 서버에만 붙는다 |
| `GET /v1/jobs`, `GET /v1/jobs/{id}` | 작업 목록, 작업 하나와 마지막 실행 상태 |
| `POST /v1/jobs/{id}/cancel` | 기다리는 작업은 빼고, 돌고 있는 작업은 캠페인을 INACTIVE로 바꾸고 보고서를 남긴 뒤 끝냄 |
| `POST /v1/jobs/{id}/pause`, `/resume`, `/next?force=true` | 돌고 있는 작업의 일시 중지, 다시 시작, 사람 확인이 필요한 다음 단계 시작 |
| `GET /v1/jobs/{id}/log`, `/report`, `/report.csv` | 작업 로그, 결과 요약(Markdown), 차량별 기록(CSV) |
| `GET /v1/jobs/{id}/verdict`, `/verdict.json`, `/range` | 판정 보고서(Markdown·JSON), 구간 리포트 |
| `POST /v1/jobs/{id}/report` | 끝난 작업의 보고서를 같은 작업 ID로 다시 만든다. 구간은 처음과 같고, io·OTA 서버에서 읽은 부분(결과 요약, 차량 수·묶음, 유실 대조)은 처음 보고서 값을 그대로 두고 지표(Grafana)로 재는 부분만 다시 만든다. 알림은 보내지 않는다. 판정을 JSON으로 돌려준다 |
| `GET /v1/fleet` | io 차량 현황 |
| `POST /v1/fleet` | io에 차량 묶음 띄우기. 본문은 관리 앱 띄우기 값과 같은 `fleet.Spec`(`{"title": "LoadTest", "count": 100, "agentVersion": "1.4.0", ...}`, `agentVersion`은 비울 수 없음). 이미지·네트워크 준비가 끝나 첫 차량을 띄울 때까지 기다린 뒤 202로 진행(`batch`가 묶음 이름)을 돌려주고, 나머지는 서버가 뒤에서 띄운다. 이어지는 진행은 `GET /v1/fleet`, 끝 결과는 서버 로그(`차량 띄우기 끝`)로 본다. 2분 안에 준비가 끝나지 않으면 묶음 이름만 담아 답하고 띄우기는 이어 간다. 값이 틀리면 400(io를 바꾸지 않음), 준비 실패는 502, 일정이 켜져 있거나 다른 쪽이 차량 묶음 잠금을 잡고 있으면(앞 띄우기, 돌고 있는 시나리오 작업, 일정의 묶음 전환) 409. 띄우기는 끝날 때까지 잠금을 잡으므로, 그동안 넣은 작업은 띄우기가 끝난 뒤 시작하고(작업 로그에 기다린 이유) 켠 일정은 묶음 전환을 2분마다 다시 본다 |
| `POST /v1/firmware` | 펌웨어 만들기·서명·등록. 본문 `{"models": ["PORTER"], "versions": ["1.0.1", "1.0.2"], "sizeMb": 2}`(차종×버전의 모든 짝, 크기 1~2,048MB). 서버가 자동 회차와 같은 자격증명(Vault AppRole, OTA 관리자 토큰)으로 파일을 만들어 서명하고 OTA 서버에 올린 뒤 io의 임시 파일(`rounds/firmware-*`)을 지운다(만드는 중에 서버가 꺼져 남은 것은 다음 요청이 지운다). 200으로 파일마다 결과(`[{"name": "PORTER-1.0.1.bin", "model": "PORTER", "version": "1.0.1", "state": "registered", "artifactId": 123}]`)를 돌려준다: 이미 등록된(폐기 안 된) 차종·버전은 다시 올리지 않고 `skipped`, 올리지 못한 파일은 `failed`와 이유(`error`)이고 나머지는 계속 올린다. 값이 틀리면 400(아무것도 만들지 않음), AppRole이 없는 서버는 503, 자동 회차가 돌거나 정리가 끝나지 않았거나(`rounds/pending`) 앞 펌웨어 만들기가 돌고 있으면 409(만들기는 한 번에 하나만 돌고, 그동안 시작한 자동 회차는 만들기가 끝난 뒤 자기 펌웨어를 등록한다), 만들기·서명이나 서버 펌웨어 조회가 실패하면 502. 요청은 10분까지 기다리고, 그 안에 끝나지 않으면 남은 파일이 `failed`로 온다. **이 API로 만든 펌웨어는 서버가 지우지 않는다.** 요청이 도중에 끊겨 응답을 받지 못했으면 등록된 파일은 서버 로그(`펌웨어 만들기 끝`)로 본다. 자동 회차는 자기가 만들 차종·버전이 이미 서버에 있으면 시작하지 않으므로(아래 "자동 회차" 2번), 회차 대상 차종에 차량의 지금 버전보다 높은 버전을 남겨 두면 다음 자동 회차가 실패한다. 다 쓴 펌웨어는 관리 앱 펌웨어 화면 `서버 펌웨어`에서 지운다 |
| `POST /v1/faults` | 장애 걸기·풀기. 본문 `{"action": "netem" 또는 "clear-netem", "ids": [...], "netem": {"delayMs": 200}, "clearAfterSec": 300}` |
| `POST /v1/infra-faults` | 인프라 장애 넣기. 본문 `{"owner": "<이름>", "part": "infra.vm-poweroff", "target": "rp-cdn-1", "durationSec": 60}`. 넣기만 기다리고 202로 기록을 돌려준다. 길이 뒤 복구·감지·핀은 서버가 이어 간다. 장비가 다르면 앞 장애가 끝나지 않아도 받는다. 같은 장비(VM과 그 VM의 서비스는 같은 장비)나 같은 쌍의 반대쪽에 끝나지 않은 장애가 있거나, 복구 실패로 막혀 있으면 이유와 함께 409 |
| `GET /v1/infra-faults` | 끝나지 않은 장애 모두(`actives`), 복구 실패로 새 장애를 막고 있는 장애 모두(`blockedAll`), 최근 기록 20개(새것부터). 두 목록은 넣은 순서이고, `active`·`blocked`는 각 목록에서 가장 나중에 넣은 장애다 |
| `POST /v1/infra-faults/retry`, `/dismiss` | 복구 실패한 장애의 복구 짝 다시 부르기, 손으로 되돌린 뒤 막힘 풀기. 복구에 실패한 장애가 여럿이면 `?id=<기록 번호>`로 고르고, 없으면 가장 나중에 넣은 것이다. 그런 장애가 없으면 409. 모두 풀어야 새 장애를 받는다 |
| `GET /v1/infra-faults/sheet`, `/sheet.csv`, `/sheet.md` | 장애 기록지 전체(회차 밖에서 넣은 장애 포함). JSON, CSV, Markdown 표 |
| `GET /v1/jobs/{id}/faults.csv`, `/faults.md` | 그 회차의 장애 기록지 |
| `GET /v1/jobs/{id}/record`, `/attachments/{name}` | 장애 검증 기록지(Markdown), 첨부 폴더의 패널 사진(PNG)·사진 목록(`shots.md`) |
| `GET /v1/schedule` | 일정 상태: 켜진 갈래(`baseline`·`standing`), 다음 실행 시각(`nextRun`), 일정이 넣은 작업(`current`), 멈춘·막힌 이유(`held`·`blocked`), 중지 파일 여부 |
| `POST /v1/schedule/on`, `/off` | 일정 켜기(본문 `{"baseline": true, "standing": true}`, 고른 갈래만 켬. 상시 시험을 켜면 멈춰 기다리던 것도 풂)·끄기(돌던 작업은 끝까지 돎) |

```bash
jq -n --arg owner "$USER" --slurpfile s my.scenario '{owner: $owner, file: "my.scenario", scenario: $s[0]}' \
  | curl -sS -X POST -H 'Content-Type: application/json' -d @- 127.0.0.1:8740/v1/jobs
curl -sS 127.0.0.1:8740/v1/jobs/1/report -o report.md
```

`clearAfterSec` 풀기 예약은 서비스의 자식 프로세스라, 그 사이에 서비스를 다시 시작하면 사라진다. 다시 시작한 뒤에는 `clear-netem`으로 푼다.

인프라 장애 복구 타이머는 `infra-faults.json`에 남겨 서비스를 다시 시작해도 이어 간다. 길이가 지났으면 뜨자마자 복구 짝을 부르고, 넣는 도중 꺼졌으면 들어갔는지 몰라 바로 되돌린다(복구 짝은 여러 번 불러도 같다). 복구 짝이 실패하거나 복구 짝 뒤 10분 안에 감지 신호(VIP 주인·파드 수)가 넣기 전으로 돌아오지 않으면 `인프라 복구 실패` 핀을 남기고 장비와 관계없이 새 인프라 장애를 모두 거절한다(이미 넣은 다른 장애는 그대로 이어 간다). 대상을 확인해 `retry`로 다시 복구하거나, 손으로 되돌린 뒤 `dismiss`로 푼다. 같은 쌍 같은 쪽의 장비에 겹쳐 넣은 장애는 두 기록의 비고에 겹친 장애를 남기고, 겹친 장애의 복구 짝이 끝난 때부터 10분을 다시 잰다(그 전에는 감지 신호가 넣기 전으로 돌아올 수 없다). 감지 신호는 Grafana 토큰으로 Prometheus를 읽으므로, 토큰이 없으면 감지·복구 끝을 신호로 재지 않고 복구 짝이 끝난 시각을 복구 끝으로 적는다.

#### 자동 회차

작업 본문에 `"auto": {"sizeMb": <펌웨어 크기>}`를 더하면 서버가 회차를 직접 준비하고 정리한다. RUN_ID는 `<넣은 UTC 시각>-job<작업 번호>`(예: `20261216T0730Z-job12`)다.

1. 시나리오 대상 차종의 켜진 차량에서 대수와 지금 버전을 읽고, 가장 높은 버전의 패치 자리를 올려 단계(일정 부하는 버전 목록) 수만큼 다음 버전을 정한다. 시나리오에 적은 기준 버전·단계 버전은 쓰지 않는다.
2. 차종×버전 펌웨어를 만들어 AppRole로 서명하고 등록한다. 같은 차종·버전이 이미 서버에 있으면 앞 회차가 남긴 것이라 회차를 시작하지 않는다.
3. 캠페인 이름 끝에 RUN_ID를 붙여(`P1-<차종>-<버전>-<RUN_ID>`) 시나리오를 돌린다. 서버 펌웨어에는 이름 칸이 없어 회차 기록(`round.json`)으로 RUN_ID와 묶는다.
4. 끝나면(취소·회차 제한 시간 포함) 이 순서로 정리한다: 캠페인 비활성 → 휴지·잔잔함 확인(일정이 넣은 회차만, 아래 "일정") → 보고서(판정 보고서·Discord 포함) → 유실 집계(#106, 보고서가 캠페인 통계 API로 유실을 재지 못했으면 여기서 멈추고 캠페인을 지우지 않는다) → io에 남은 차량을 시작 버전으로 되돌리기 → io에 없는 차량(지운 컨테이너)만 서버 차량 기록 지우기 → 그 회차 캠페인 삭제 → 그 회차 펌웨어 삭제 → Edge 캐시 확인.
5. Edge 캐시 확인은 지운 펌웨어 경로(`/firmware/<차종>/<버전>/firmware.bin`)가 서버 퍼지 목록에 실린 것을 본 뒤 Edge가 두 번 읽을 시간(15초)을 더 기다린다. Edge Pod는 캐시를 지웠는지 바깥에 알리지 않아 Pod마다 확인하지는 못한다.

한 단계라도 실패하면 거기서 멈추고 `rounds/pending`이 남아 다음 자동 회차가 시작하지 않는다. 작업 로그에서 멈춘 단계를 보고 OTA 서버에 남은 그 RUN_ID의 캠페인·펌웨어를 정리한 뒤 `sudo rm /var/lib/orbit-runserver/rounds/pending`으로 푼다.

시작 중(캠페인 등록 도중)에 서버가 죽어 실행 상태가 남지 않은 작업은 캠페인을 두 번 등록하지 않도록 이어 가지 않고 실패로 끝낸다. 그때는 OTA 서버에 그 작업의 캠페인이 남았는지 확인한다.

#### 일정

서버 안 일정을 켜 두면 사람 없이 자동 회차를 하나씩 큐에 넣는다. 갈래는 기준 시험(설정의 `baseline.rounds`를 차례로 돌고 처음부터 다시)과 상시 시험(계획 폴더의 계획 파일, `app/README.md` "상시 시험 계획")이고, 둘 다 켜면 번갈아 넣는다. 일정이 넣은 작업의 작업자는 `일정`이다. 큐에 다른 작업이 있으면 끝나기를 기다린다.

회차를 넣기 전에 차례로 본다. 하나라도 걸리면 시작하지 않고 이유를 Discord로 알린다(같은 이유는 한 번).

1. 중지 파일(`stopFile`)이 있으면 새 회차를 시작하지 않는다. 돌던 회차는 끝까지 마친다.
2. 안전 한도(`limits`): 대상 차량 수(`vehicles`, 처리량), 장애 길이(`durationSec`), 펌웨어 크기(`firmwareSizeMb`), 동시 캠페인 수(`campaignsAtOnce`)와 계획이 쓰는 값(`phases` 등). 정하지 않은 한도도 넘은 것으로 본다. 넘은 기준 시험은 기준 시험을 끄고, 상시 계획은 `rejected/`로 옮긴다.
3. 차량 묶음 전환: 시나리오가 쓰는 묶음(`fleetlayout` 구성 파일의 제목으로 io 묶음을 찾음)만 켜 둔다. 다른 묶음(구성으로 띄우지 않은 묶음 포함)을 먼저 끄고, 꺼진 것을 확인한 뒤 쓰는 묶음을 켠다(한 번도 띄우지 않았으면 구성대로 띄움). 2,000대가 모두 켜져 대기 상태(`IDLE`)가 될 때까지 `fleetSwitchMinutes` 기다리고, 안 되면 시작하지 않고 휴지만큼 뒤에 다시 본다. 같은 묶음이 이미 모두 대기 상태면 바꾸지 않는다.
4. 앞 회차 잔잔함: 받는 중인 차량 0대, 잔잔함 규칙(`settle`, Prometheus 조회. 파드 수 최소 개수, VIP 제자리, DB 연결 평소 수준 등)이 모두 기준 안, 활성·일시 중지 캠페인 0개. 상시 계획은 이것을 포함한 실행 전 검사 9개(`plan.Checker`)를 본다. 기다리면 풀리는 검사(잔잔함, 남은 캠페인, 카나리 대상 차량 수)로만 걸린 계획은 두고 다시 보고, 그 밖의 이유로 걸린 계획은 `rejected/`로 옮긴다. 카나리 계획은 서버에 등록된 대상 차량 수(조회 API, orbit-server v2.8.0)를 두 번 대조한다. 묶음을 켜기 전에는 묶음 구성(`fleet-layout.json`)으로 센 수와 견주어, 다르면 묶음을 켜도 맞지 않으므로 `rejected/`로 옮긴다. 묶음을 켠 뒤에는 io에 켜진 대상 차량 수와 견주어, 다르면 실행하지 않고 두 수를 알린 뒤 계획을 두고 다시 본다. 서버에 조회 API가 없거나(v2.8.0 전) 서버가 조회를 거절하면(토큰·권한 등 4xx) 기다려도 풀리지 않으므로 묶음을 켜기 전에 `rejected/`로 옮긴다.

기준 시험 시나리오에는 시나리오 장애(`app/README.md` "시나리오 장애", 예: 유지 20·35·50분)를 적을 수 있다. 실행기가 정한 때에 같은 `faultrun`으로 하나씩 넣으므로 인프라 장애 키가 없는 서버에서는 그 기준 시험을 시작하지 않고 기준 시험을 끈다. 상시 시험 틀에는 시나리오 장애를 두지 않는다(두면 계획을 `rejected/`로 옮김).

회차는 장애를 하나까지만 넣는다(시나리오 장애가 있는 회차에는 회차 장애를 넣지 않는다). 계획의 시각(시작에서 분, 또는 진행률 %)이 되면 인프라 장애 자동 복구(`/v1/infra-faults`와 같은 `faultrun`, 넣은 쪽 `일정 <RUN_ID>`)로 넣고, 길이가 지나 복구가 끝날 때까지 회차 정리를 기다린다. 서버가 다시 떠 회차를 이어 가도 같은 장애를 두 번 넣지 않는다. 복구에 실패하면 그 회차는 실패로 끝나 일정이 꺼지고, 막힘(`GET /v1/infra-faults`의 `blockedAll`)을 `retry`·`dismiss`로 풀기 전에는 일정을 다시 켜도 새 회차를 시작하지 않고 Discord로 알린다. 인프라 장애 키(`-fault-host`·`-fault-key-file`)가 없는 서버나 차량 장애 계획은 큐에 넣지 않고 `rejected/`로 옮긴다(직접 넣은 장애 작업은 실행기가 시작하지 않고 실패로 끝낸다). 회차가 제한 시간(`roundTimeoutMinutes`)을 넘으면 캠페인을 비활성으로 바꾸고 회차를 끝낸 뒤 정리 순서대로 이어 간다. 정리의 휴지 단계에서 `restMinutes`(기본 10분) 동안 쉬며 잔잔해지기를 기다리고, 시작·끝에 `[POINT] 휴지 시작 · <RUN_ID>`·`[POINT] 휴지 끝 · <RUN_ID>` 핀(태그 `pin:rest`)을 남긴다. 상시 시험 회차가 휴지 안에 잔잔해지지 않으면 복구 흐름(`app/README.md` "상시 시험 복구")을 탄다.

회차 시작·끝·중단을 Discord로 알린다. 회차가 실패하거나 취소되면 일정을 모두 끈다(확인한 뒤 다시 켠다). 상시 시험 회차가 끝나면 Claude 분석(#108, 아래 "실행 서버가 분석 계정을 부르는 길")을 부르고, 분석 요약(판정, 요약, 다음에 볼 것, 분석 문서 위치)을 Discord로 보낸 뒤 Claude가 쓴 목록 추가 요청(`standing.catalogRequestDir`)을 검사해 통과한 것만 목록 파일에 `신규`로 넣는다(하루 상한 `standing.maxCatalogAddsPerDay`, 결과는 Discord, 요청은 `done/`·`rejected/`로 옮김). 상시 시험은 Claude 분석 호출이 실패하거나 다음 계획 파일이 없으면 상시 시험만 멈추고 알린다. 계획 파일이 생기면 이어 가고, 기준 시험은 그대로 돈다. 복구 흐름이 사람을 부르면 상시 시험은 사람이 다시 켤 때까지 멈춘다. 돌린 계획은 `done/`으로 옮기고, 신규 항목을 쓴 회차가 끝나면 목록 파일(`catalogFile`)에 결과(`검증됨`·`사용 안 함`)를 남긴다.

설정 파일은 잔잔함 기준·안전 한도 값이 정해지지 않아 저장소에 두지 않는다. 형식은 `app/internal/schedule/testdata/schedule.json`(값은 예시)이고, 모르는 필드는 거부한다. 서비스는 `/etc`에 쓰지 못하므로(`ProtectSystem=full`) 목록 파일·계획·중지 파일은 `/var/lib/orbit-runserver` 아래에 둔다. 목록 파일(`catalogFile`)은 분석 계정 Claude가 항목을 읽도록 `/var/lib/orbit-runserver/catalog.json`(실행 서버 소유 0640)에 두고, 처음에는 `app/internal/catalog/seed.json`을 복사한다. 목록 추가 요청(`standing.catalogRequestDir`)을 받으려면 `catalogFile`이 있어야 한다.

```bash
sudo install -m 0644 schedule.json /etc/orbit-loadtest/schedule.json
sudo install -m 0644 fleet-layout.json /etc/orbit-loadtest/fleet-layout.json     # layoutFile
sudo install -d -o orbit-runserver -g orbit-runserver -m 0750 /var/lib/orbit-runserver/baseline /var/lib/orbit-runserver/plans /var/lib/orbit-runserver/plans/human
sudo install -m 0640 -o orbit-runserver -g orbit-runserver app/internal/catalog/seed.json /var/lib/orbit-runserver/catalog.json   # catalogFile, 처음 한 번
# Claude 계획 폴더(standing.claudeDir = /var/lib/orbit-runserver/plans/claude)는 분석 계정이 쓰므로 install.sh --analysis가 2770으로 만든다
# ORBIT_RUNSERVER_ARGS에 -schedule-file /etc/orbit-loadtest/schedule.json을 더한다
sudo editor /etc/orbit-loadtest/runserver.env
sudo systemctl restart orbit-runserver
curl -sS --unix-socket /run/orbit-runserver/api.sock -X POST -d '{"baseline": true}' http://localhost/v1/schedule/on
```

→ 기대: `실행 서버 시작` 줄에 `schedule=/etc/orbit-loadtest/schedule.json`이 나오고, `GET /v1/schedule`의 `nextRun`이 지금 시각이다. 멈추려면 `sudo -u orbit-runserver touch <stopFile>`(돌던 회차만 끝냄) 또는 `POST /v1/schedule/off`.

## 분석 계정과 조회 래퍼 (orbit-analysis, orbit-query)

io에서 시험 결과를 분석하는 계정(Claude Code, #108)은 지표·로그·보고서를 읽기만 한다(#107). 시험을 실행하는 계정(실행 서버: 장애 키, 서명 AppRole)과 나누고, 바꾸는 권한은 하나도 주지 않는다. 지표·로그는 조회 래퍼 `orbit-query`로만 읽는다. 래퍼는 별도 계정 `orbit-query`로 돌고, 읽기 전용 자격증명은 그 계정만 읽는다. 분석 계정이 `curl`·`kubectl`을 직접 불러도 자격증명이 없어 조회되지 않는다. 결과는 토큰·서명·비밀번호를 가리고 사설 IP를 VM 이름(표에 없으면 `10.10.20.x` 같은 대역)으로 바꿔 내보낸다. 코드는 `app/cmd/orbit-query`(명령), `app/internal/query`(허용 목록·조회), `app/internal/redact`(가림 필터), astra 쪽은 [`infra-query/`](../infra-query/README.md).

### 계정

| 계정 | 하는 일 | 권한 |
| --- | --- | --- |
| `orbit-analysis` | Claude Code(`claude -p`, 사람이 볼 때는 tmux). 홈 `/home/orbit-analysis`(Claude 설정) | 그룹 `orbit-runserver`(보고서 읽기, 분석 쓰기 폴더 쓰기). `docker` 그룹 아님. sudo는 아래 한 줄뿐. 비밀번호 없음(`sudo -iu orbit-analysis`로 들어감) |
| `orbit-query` | 조회 래퍼 실행 (시스템 계정, 셸 없음) | `/etc/orbit-query/`(0700)만 읽음 |
| `orbit-runserver` | 실행 서버 | 자격증명은 systemd가 서비스에만 넘김. API 소켓 주인 |

### 분석 계정이 읽고 쓰는 폴더

실행 서버 작업 폴더 `/var/lib/orbit-runserver`(0750 `orbit-runserver:orbit-runserver`) 아래다. 실행 서버는 파일을 그룹 읽기(0640, 폴더 0750)로 남기므로(unit `UMask=0027`) 분석 계정은 보고서를 그룹으로 읽기만 한다. 쓰는 폴더는 아래 4개뿐이고, 실행 서버가 읽고 옮기므로 실행 서버 소유·그룹 쓰기·setgid(2770)다. #108(Claude 호출)은 이 경로를 그대로 쓴다.

| 폴더 | 분석 계정 | 읽는 쪽 |
| --- | --- | --- |
| `/var/lib/orbit-runserver/<작업 ID>/` (`verdict.md`·`verdict.json`·`range.md`·`faults.*`·`report.*`·`log.txt`·`첨부/`) | 읽기 | 회차 보고서(가림 필터를 거침, 사진 PNG는 그대로) |
| `/var/lib/orbit-runserver/analysis/<RUN_ID>/` | 쓰기 | 분석 결과(#108) |
| `/var/lib/orbit-runserver/plans/claude/` | 쓰기 | 상시 시험 계획(#109). `schedule.json`의 `standing.claudeDir`를 이 경로로 둔다. 실행 서버가 `done/`·`rejected/`로 옮긴다 |
| `/var/lib/orbit-runserver/requests/catalog/` | 쓰기 | 목록 추가 요청(#114, `catalog.LoadRequest`) |
| `/var/lib/orbit-runserver/requests/recovery/` | 쓰기 | 복구 요청(#110, `recovery.Load`) |

사람이 쓰는 계획 폴더(`plans/human`)와 기준 시험 폴더(`baseline`)는 실행 서버 계정만 쓴다(0750).

### 분석 계정이 하지 못하는 것

| 시도 | 막는 것 |
| --- | --- |
| 실행 서버에 작업 넣기·장애 넣기·일정 켜기 | API는 유닉스 소켓 `/run/orbit-runserver/api.sock`(`docker` 그룹 0660)에만 열린다. TCP로는 열지 않는다 |
| 파드 삭제·VM 종료(인프라 장애) | 장애 키 `/etc/orbit-loadtest/orbit-fault-key`(root 0600). 래퍼의 astra 키는 읽기 강제 명령(`orbit-query-astra.sh`)만 되고, 그 뒤 kubeconfig도 읽기 전용 |
| Vault 서명 | AppRole secret id `/etc/orbit-loadtest/vault-secret-id`(root 0600) |
| 차량 컨테이너 조작 | `docker` 그룹 아님. `/etc/orbit-loadtest`(root:docker 0750)도 열지 못함 |
| 래퍼 자격증명 읽기, 래퍼 계정으로 다른 명령 | `/etc/orbit-query`(orbit-query 0700), sudoers는 `/usr/local/bin/orbit-query` 하나 |
| 분석 호출을 스스로 시작하기, Claude 무인 실행 토큰 읽기 | 분석 소켓 `/run/orbit-analysis.sock`(orbit-runserver 0600), 토큰 `/etc/orbit-analysis/claude-token`(root 0600, 유닛 `LoadCredential`로만 넘김) |
| Claude Code 권한 넓히기 | `~/.claude/settings.json`·`CLAUDE.md`는 root 0644이고, 분석 실행기가 부를 때마다 설치본(`/usr/local/share/orbit-analysis/`, root)과 대조해 다르면 부르지 않는다(폴더 주인이라 파일을 바꿔 넣을 수는 있으므로). Claude Code 설정이 그 밖의 셸·쓰기·웹 요청을 묻지 않고 거부하고, 실행 서버가 도구 사용 기록을 다시 검사한다 |

`deploy/io/install.sh <io> status`의 "분석 계정 권한 점검"이 위를 분석 계정으로 실제로 해 보고 `[ok]`·`[다름]`으로 보인다(읽기·연결만 함).

### 조회

| 조회 | 경로 |
| --- | --- |
| `prom query`·`prom range` | Grafana 데이터 소스 프록시(`uid prometheus`). metric VM 방화벽은 열지 않는다 |
| `grafana <경로>` | Grafana API GET. 검색·대시보드·annotation, Prometheus·Loki 프록시 읽기 경로만 |
| `search <인덱스> <쿼리>` | Elasticsearch `_search` GET, 읽기 전용 계정 |
| `kubectl get`·`logs` | astra SSH(강제 명령 키), 읽기 전용 kubeconfig. 클러스터는 `--context ota-main\|ota-sub\|cdn-main\|cdn-sub`. secret 조회, `--kubeconfig`·`--as`·`-f` 같은 플래그는 거부 |
| `journal <유닛>` | astra SSH(강제 명령 키), `journalctl -u` |

### 설치

[스크립트로 설치](#스크립트로-설치)에 `--analysis`를 주면 6 분석 단계가 계정·래퍼·sudoers·쓰기 폴더를 만들고, Grafana Viewer 토큰(과 `--es-user`를 주면 ES 비밀번호)을 숨긴 입력으로 받아 설정에 넣는다. 래퍼 astra 키가 비었으면 만들고 orbit-infrastructure `query_access_callers`에 등록할 공개키를 보인다([astra 조회 강제 명령](#astra-조회-강제-명령)). 등록한 뒤 다시 실행하면 `kubectl get namespaces`로 붙는지 본다.

Elasticsearch 인증서는 orbit-infrastructure efk role의 내부 CA로 발급돼 있어 시스템 CA로는 확인되지 않는다. 그 CA(공개 인증서, astra `/etc/fluent-bit/efk-ca.crt`)를 Mac `~/.orbit/efk-ca.crt`에 두고 실행하면 io `/etc/orbit-query/es-ca.crt`(`orbit-query` 0600)로 올리고, 설정의 `elasticsearch.caCert`가 비었을 때만 이 경로를 채운다. 파일이 바뀌면 다음 실행에 바꾼다. 손으로 정한 `caCert`는 그대로 둔다. `https` 주소인데 `caCert`가 없으면 요약에 `Elasticsearch CA 없음`을, `caCert`에 적은 파일이 없으면 `Elasticsearch CA 파일 없음(<경로>)`을 보인다.

```bash
scp <astra>:/etc/fluent-bit/efk-ca.crt ~/.orbit/efk-ca.crt   # 한 번만
./deploy/io/install.sh <io> --analysis --es-url https://<ES 주소>:9200 --es-user <읽기 계정> --query-host <io에서 닿는 astra 주소>
./deploy/io/install.sh <io> status   # 6 분석과 분석 계정 권한 점검
```

→ 기대: 요약에 `6 분석(orbit-query): 설치됨`, 권한 점검이 모두 `[ok]`.

손으로 할 때는 Mac에서 빌드해 올린 뒤 io에서 아래를 한다.

```bash
cd app && GOOS=linux GOARCH=amd64 go build -trimpath -o orbit-query ./cmd/orbit-query
scp orbit-query <io>:/tmp/
```

```bash
sudo useradd --create-home --shell /bin/bash --groups orbit-runserver orbit-analysis
sudo useradd --system --no-create-home --shell /usr/sbin/nologin orbit-query
sudo install -m 0755 -o root -g root /tmp/orbit-query /usr/local/bin/orbit-query
sudo install -d -m 0700 -o orbit-query -g orbit-query /etc/orbit-query
sudo install -m 0600 -o orbit-query -g orbit-query /dev/null /etc/orbit-query/config.json
sudo editor /etc/orbit-query/config.json
for d in analysis plans/claude requests/catalog requests/recovery; do
  sudo install -d -m 2770 -o orbit-runserver -g orbit-runserver /var/lib/orbit-runserver/$d
done
```

```json
{
  "grafana": { "url": "https://grafana.orbit-labs.space", "token": "<Viewer 서비스 계정 토큰>" },
  "elasticsearch": { "url": "https://<ES 주소>:9200", "username": "<읽기 계정>", "password": "<비밀번호>", "caCert": "/etc/orbit-query/es-ca.crt" },
  "astra": { "host": "<astra 주소>", "user": "orbit-query", "identityFile": "/etc/orbit-query/astra_ed25519", "knownHostsFile": "/etc/orbit-query/known_hosts" }
}
```

astra 키·호스트 키·ES CA도 같은 폴더에 `orbit-query` 소유 `0600`으로 둔다(`caCert`가 비면 시스템 CA). 설정 파일이 그룹·다른 사용자에게 읽히는 권한이면 래퍼가 실행을 거부한다. 설정 경로는 `/etc/orbit-query/config.json`으로 고정이고 인자·환경 변수로 바꿀 수 없다.

분석 계정이 래퍼만 `orbit-query` 계정으로 부를 수 있게 sudoers에 그 명령 하나만 연다.

```bash
echo 'orbit-analysis ALL=(orbit-query) NOPASSWD: /usr/local/bin/orbit-query' | sudo tee /etc/sudoers.d/orbit-query >/dev/null
sudo chmod 0440 /etc/sudoers.d/orbit-query
sudo visudo -cf /etc/sudoers.d/orbit-query
```

분석 계정은 `sudo -u orbit-query /usr/local/bin/orbit-query <조회>`로 부른다. sudo 기본값(`env_reset`)이 환경 변수를 비우므로 `SETENV`를 주지 않는다. Claude Code 권한(`settings.json`)에는 이 명령과 분석 쓰기 폴더 쓰기만 허용한다(#108).

### 실행 서버가 분석 계정을 부르는 길 (#108)

실행 서버는 `NoNewPrivileges=true`라 sudo로 분석 계정이 될 수 없고, 분석 계정도 실행 서버 API에 붙지 못한다. 그래서 실행 서버 계정만 붙는 systemd 소켓(`app/init/orbit-analysis.socket`, `/run/orbit-analysis.sock`, orbit-runserver 0600)을 두고, 붙을 때마다 systemd가 분석 계정 유닛(`app/init/orbit-analysis@.service`, `User=orbit-analysis`)을 하나 띄운다. 유닛은 `/usr/local/bin/orbit-analysis`(`app/cmd/orbit-analysis`)로 요청 한 줄(회차 분석 또는 복구 고르기, RUN_ID, 작업 번호, 복구 상황)을 읽고, 정한 인자·제한 시간으로 `claude -p`를 부른다. 실행 서버가 할 수 있는 것은 요청을 보내는 것뿐이고, 명령·인자·제한 시간은 유닛과 실행기에 고정이다. 지침과 권한은 [`analysis/`](../analysis/README.md)다.

| 항목 | 값 |
| --- | --- |
| 부르는 때 | 상시 시험 회차가 끝난 뒤(회차 분석), 상시 시험 회차가 휴지 동안 잔잔해지지 않을 때(복구 고르기). 기준 시험은 부르지 않는다 |
| Claude 인자 | `claude -p <프롬프트> --output-format stream-json --verbose --permission-mode dontAsk --setting-sources user --max-turns <100·30>`, 작업 폴더 `/var/lib/orbit-runserver/analysis/<RUN_ID>/` |
| 제한 시간 | 회차 분석 30분, 복구 고르기 10분(실행기가 Claude 프로세스 그룹을 끝냄), 유닛 `RuntimeMaxSec=40min`. 실패하거나 결과 파일이 형식에 맞지 않으면 한 번 더 부른다 |
| 결과 확인 | 회차 분석: `analysis.md`(절 5개)·`summary.json`(판정, 요약, 수치마다 근거, 다음에 볼 것). 복구 고르기: `requests/recovery/<RUN_ID>.json`(`recovery.Load`, 작성자 Claude) |
| 명령 기록 | Claude 기록(stream-json)이 소켓으로 돌아와 `/var/lib/orbit-runserver/analysis-log/<RUN_ID>-<analyze·recover>-<회>.jsonl`(실행 서버만 씀)에 남는다. 실행된 도구 가운데 조회 래퍼 밖 `Bash`, 쓰기 폴더 밖 `Write`·`Edit`, 웹 요청 등 허용 밖 도구가 하나라도 있으면 그 분석을 버리고 다시 부르지 않는다(권한 설정이 막은 시도는 빼고 셈) |
| 조합 표 | `/var/lib/orbit-runserver/combinations.md`(실행 서버만 씀). 분석마다 한 줄: RUN_ID, 시나리오, 장애, 자동 복구(예·아니오 · Claude 복구·아니오 · 사람 호출), 복구 시간·오류율·유실(`verdict.json`), 판정·다음에 볼 것(Claude 요약) |
| 실패 | 상시 시험만 멈추고 Discord로 이유와 기록 위치를 알린다. 계획 파일이 생기면 이어 간다. 기준 시험은 그대로 돈다. 복구 고르기가 실패하면 복구 흐름이 사람을 부른다 |
| 무인 실행 토큰 | `/etc/orbit-analysis/claude-token`(root 0600). 유닛 `LoadCredential`로 넘겨 `CLAUDE_CODE_OAUTH_TOKEN`으로 쓴다. 빈 파일이면 분석 계정의 구독 로그인(`~/.claude/.credentials.json`)을 쓴다 |

#### 분석 호출 설치

`install.sh --analysis`의 6 분석 단계가 실행기·소켓·유닛, 빈 토큰 파일, 분석 계정 `~/.claude/CLAUDE.md`·`settings.json`(root 0644)과 그 설치본(`/usr/local/share/orbit-analysis/`)을 두고 소켓을 켠다. 비어 있으면 무인 실행 토큰을 숨긴 입력으로 묻는다(Enter로 건너뜀). 분석 계정에 Claude Code가 있고 인증(토큰 또는 구독 로그인)이 있으면 실행 서버에 `-analysis-socket /run/orbit-analysis.sock`을 붙이고 다시 시작한다. `status`의 6 분석 아래 `Claude 분석 호출` 줄이 설치·인증 상태를 읽기만 해서 보인다.

#### Claude Code 설치와 인증 (사람이 함)

쓸 계정은 팀 공용 claude.ai 구독 계정(Pro·Max) 하나다. 계정 이름·토큰 값은 저장소·문서에 적지 않는다.

1. claude.ai에서 그 계정으로 로그인해 [개인정보 설정](https://claude.ai/settings/data-privacy-controls)의 모델 개선 허용을 끈다(시험 기록·로그가 학습에 쓰이지 않게).
2. io에서 분석 계정으로 Claude Code를 공식 설치 스크립트로 설치한다(`~/.local/bin/claude`). 자동 업데이트는 설정(`DISABLE_AUTOUPDATER`)이 끄므로 올릴 때는 `claude update`를 한다.

   ```bash
   sudo -iu orbit-analysis
   curl -fsSL https://claude.ai/install.sh | bash
   ~/.local/bin/claude --version
   exit
   ```

3. 무인 실행 토큰: 그 계정으로 로그인할 수 있는 곳(Mac 등)에서 `claude setup-token`을 실행해 나온 토큰(1년)을 `./deploy/io/install.sh <io> --analysis`가 물을 때 넣는다. 화면·셸 기록에 남기지 않는다. 손으로 넣을 때는 `sudo install -m 0600 -o root -g root /dev/null /etc/orbit-analysis/claude-token && sudo editor /etc/orbit-analysis/claude-token`.
4. `./deploy/io/install.sh <io>`를 다시 실행한다. → 기대: `status`에 `Claude 분석 호출: 켜짐 (-analysis-socket) — Claude Code 설치됨(…), 인증 무인 실행 토큰`, 실행 서버 시작 줄에 `analysis=/run/orbit-analysis.sock`.

사람이 지켜볼 때는 같은 계정으로 tmux에서 띄워도 된다(`sudo -iu orbit-analysis`, `tmux new -s analysis`, `claude`). 설정이 같아 허용 밖 도구는 묻지 않고 거부된다. 처음 한 번 `claude`로 구독 로그인을 해 두면 토큰 없이도 무인 실행이 된다.

#### 분석 호출 확인

```bash
sudo systemctl status orbit-analysis.socket                                    # active (listening)
sudo -u orbit-analysis test -w /run/orbit-analysis.sock || echo 거부              # 분석 계정은 붙지 못함
sudo -u orbit-analysis cat /etc/orbit-analysis/claude-token                    # Permission denied
journalctl -u 'orbit-analysis@*' -n 50                                         # 분석 유닛 로그(Claude stderr)
ls /var/lib/orbit-runserver/analysis/<RUN_ID>/ /var/lib/orbit-runserver/analysis-log/
```

→ 기대: 상시 시험 회차가 끝나면 사람 없이 `analysis/<RUN_ID>/analysis.md`·`summary.json`과 `plans/claude/`의 다음 계획 파일이 생기고, Discord에 `[일정] 분석: <RUN_ID> …`가 오며, `combinations.md`에 한 줄이 더해진다.

### 자격증명 위치와 다시 발급

값은 저장소·문서·로그에 적지 않는다. 모두 반납(12/28) 때 폐기한다.

| 자격증명 | io 위치 | 발급하는 곳 | 다시 발급 |
| --- | --- | --- | --- |
| Grafana 보기 전용 서비스 계정 토큰 | `/etc/orbit-query/config.json` `grafana.token` | Grafana Administration → Service accounts, 역할 Viewer(데이터 소스 조회) | 새 토큰을 만들고 설정 값을 바꾼 뒤 옛 토큰을 지운다. 래퍼는 부를 때마다 읽으므로 다시 시작할 것이 없다 |
| Elasticsearch 읽기 전용 계정 | 같은 파일 `elasticsearch.username`·`password` | Elasticsearch 역할(`orbit-*` 인덱스 `read`·`view_index_metadata`만) | 비밀번호를 바꾸고(`_security/user/<계정>/_password`) 설정 값을 바꾼다 |
| astra 조회 강제 명령 키 | `/etc/orbit-query/astra_ed25519`(+`.pub`), 호스트 키 `/etc/orbit-query/known_hosts` | io에서 만듦(`install.sh --analysis`). 공개키는 orbit-infrastructure `query_access_callers`(`name: io`)로 astra `orbit-query` 계정 `authorized_keys`에 들어감 | io의 키 파일을 지우고 `install.sh --analysis`로 다시 만든 뒤 `query_access_callers`의 공개키를 바꾸고 `query-access.yml`을 다시 적용한다 |
| 읽기 전용 kubeconfig | astra `/etc/orbit-query/kubeconfig`(`root:orbit-query` 0640) | orbit-gitops RBAC(클러스터마다 `get`·`list`·`watch`, `pods/log`. secret 없음) + 그 ServiceAccount 토큰, orbit-infrastructure가 astra에 둠 | ServiceAccount 토큰을 다시 만들고 파일을 바꾼다 |
| Claude 무인 실행 토큰 | `/etc/orbit-analysis/claude-token`(root 0600, 분석 유닛 `LoadCredential`) | 팀 공용 claude.ai 구독 계정에서 `claude setup-token`(1년) | 새 토큰을 만들어 파일 값을 바꾸고(`install.sh`는 이미 찬 값을 덮어쓰지 않으므로 손으로) claude.ai에서 옛 토큰을 지운다. 유닛이 부를 때마다 읽으므로 다시 시작할 것이 없다 |

### 폐기 (반납 12/28)

위에서 아래로 한다. 끝나면 분석 계정으로 [확인](#확인-1)의 조회가 모두 실패해야 한다.

1. Grafana: 조회 래퍼 서비스 계정을 지운다(토큰도 함께 지워짐).
2. Elasticsearch: 읽기 전용 계정과 역할을 지운다.
3. astra: `query_access_callers`를 비워 다시 적용하고(`authorized_keys`가 비워짐) 계정·`/etc/orbit-query`·`/var/log/orbit-query`·`/usr/local/sbin/orbit-query-astra.sh`를 지운다. 순서는 orbit-infrastructure [docs/query-access.md 다시 발급과 반납](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/query-access.md#다시-발급과-반납).
4. 클러스터: 읽기 전용 ServiceAccount·RoleBinding·토큰을 지운다(orbit-gitops).
5. claude.ai: 분석 계정 무인 실행 토큰을 폐기하고, 분석 계정이 구독 로그인을 했으면 로그아웃한다.
6. io: 아래를 지운다.

```bash
sudo systemctl disable --now orbit-analysis.socket
sudo rm -f /etc/systemd/system/orbit-analysis.socket '/etc/systemd/system/orbit-analysis@.service' /usr/local/bin/orbit-analysis
sudo rm -rf /etc/orbit-analysis /usr/local/share/orbit-analysis
sudo systemctl daemon-reload
sudo rm -f /etc/sudoers.d/orbit-query /usr/local/bin/orbit-query
sudo rm -rf /etc/orbit-query
sudo userdel -r orbit-analysis
sudo userdel orbit-query
```

### astra 조회 강제 명령

래퍼는 astra에 `ssh -F none -i <키> ... orbit-query@<astra> -- <명령>`으로 붙고, 명령은 `kubectl get|logs <인자>` 또는 `journalctl -u <유닛> --no-pager -o short-iso -n <줄 수> --since @<유닉스 초> [--until @<유닉스 초>]`다. 인자에는 공백·따옴표·셸 특수 문자가 없다(래퍼가 막음). astra에서는 그 키를 강제 명령으로 등록하고, 강제 명령 스크립트([infra-query](../infra-query/README.md))가 래퍼와 같은 목록으로 한 번 더 본 뒤 읽기 전용 kubeconfig(`KUBECONFIG`)로 실행하고 기록한다. astra 쪽(계정 `orbit-query`와 `systemd-journal` 그룹, 스크립트 `/usr/local/sbin/orbit-query-astra.sh`, `/etc/orbit-query`, `/var/log/orbit-query`, `authorized_keys`)은 orbit-infrastructure `query_access` role이 만든다. 경로·권한·적용·kubeconfig 발급은 orbit-infrastructure [docs/query-access.md](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/query-access.md)를 따른다.

`install.sh --analysis`가 보인 래퍼 공개키(io `/etc/orbit-query/astra_ed25519.pub`)는 orbit-infrastructure `ansible/inventory/host_vars/astra.yml`의 `query_access_callers`에 넣고 `query-access.yml`을 다시 적용한다([io 설치와 키 등록](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/query-access.md#io-설치와-키-등록)). role이 `authorized_keys` 파일 전체를 쓰므로 astra에서 손으로 고치면 다음 적용 때 덮어써진다.

```yaml
query_access_callers:
  - { name: io, key: "ssh-ed25519 AAAA... orbit-query@io" }   # io /etc/orbit-query/astra_ed25519.pub
```

role이 astra `/var/lib/orbit-query/.ssh/authorized_keys`에 쓰는 줄은 아래와 같다. `name`이 `command=` 끝의 인자가 된다.

```text
restrict,from="<io 주소>",command="/usr/local/sbin/orbit-query-astra.sh io" ssh-ed25519 AAAA... orbit-query@io
```

- kubeconfig에는 context를 클러스터마다 하나씩 `ota-main`·`ota-sub`·`cdn-main`·`cdn-sub`로 두고, `current-context`는 그중 하나로 둔다. 권한은 RBAC로 읽기만(secret 없음) 준다. 스크립트의 secret 거부는 한 번 더 막는 것이다.
- `restrict`·`command=`·`/bin/bash` 셸의 뜻은 [인프라 장애 키 astra 등록](#astra-계정스크립트키-등록)과 같다.

→ 기대: io에서 `sudo -u orbit-query /usr/local/bin/orbit-query kubectl get pods -A`가 되고, astra `/var/log/orbit-query/query.log`에 `result=ok` 줄이 남는다.

### IP → VM 이름 대응표

대응표는 `app/internal/redact/hosts.json`이고, orbit-infrastructure 인벤토리(`ansible/inventory/hosts.yml`)에서 주소 키(`ansible_host`, `lan_ip`, `wifi_ip`, `outer_ip`, `tailscale_ip`, `zone_ips`)만 읽어 만든다. 인벤토리 주소가 바뀌면 다시 만들어 커밋한다.

```bash
cd app/internal/redact
go generate                                    # 저장소 옆에 orbit-infrastructure가 있을 때
go run gen_hosts.go -inventory <hosts.yml 경로>  # 다른 곳에 있을 때
```

### 확인

분석 계정으로(`sudo -iu orbit-analysis`):

```bash
sudo -u orbit-query /usr/local/bin/orbit-query prom query up
sudo -u orbit-query /usr/local/bin/orbit-query kubectl get pods -A --context ota-main
sudo -u orbit-query /usr/local/bin/orbit-query search 'orbit-k8s-*' 'level:ERROR'
ls /var/lib/orbit-runserver/<작업 ID>/                              # 보고서 읽기
touch /var/lib/orbit-runserver/plans/claude/.check && rm /var/lib/orbit-runserver/plans/claude/.check
```

→ 기대: 결과가 나오고, 사설 IP는 `rp-ota-1`처럼 이름으로, 토큰·서명은 `[REDACTED]`로 나온다.

```bash
cat /etc/orbit-query/config.json                                      # Permission denied
cat /etc/orbit-loadtest/orbit-fault-key                               # Permission denied (장애 키: VM 종료·파드 삭제)
cat /etc/orbit-loadtest/vault-secret-id                               # Permission denied (Vault 서명)
curl --unix-socket /run/orbit-runserver/api.sock -X POST http://localhost/v1/jobs   # Permission denied (작업 넣기)
docker ps                                                             # permission denied (docker 그룹 아님)
sudo -u orbit-query /bin/cat /etc/orbit-query/config.json             # sudoers에 없어 거부
sudo -u orbit-query /usr/local/bin/orbit-query kubectl delete pod x   # 허용하지 않는 조회(종료 코드 2)
sudo -u orbit-query /usr/local/bin/orbit-query kubectl get secrets -A # 허용하지 않는 조회
touch /var/lib/orbit-runserver/1/x                                    # Permission denied (보고서는 읽기만)
```

→ 기대: 모두 거부된다.

## 인프라 장애 키 (astra)

io가 astra의 장애 스크립트([infra-fault/](../infra-fault/README.md)) 하나만 부를 수 있는 전용 키다. 셸·포트 전달은 주지 않는다.
개인키는 io에만 두고, astra에는 공개키만 넣는다. 그래서 astra에서 이 키로 io에 접속할 수 없다.

astra 쪽(계정·스크립트·`authorized_keys`, VM·물리 호스트 계정과 sudoers, kubeconfig 자리)은 orbit-infrastructure `fault_injection` role이 만든다. 적용·io 키 등록·kubeconfig 배치·반납은 orbit-infrastructure [docs/fault-injection.md](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/fault-injection.md)를 따른다. 이 문서에서 하는 것은 io 쪽(키 만들기·`~/.ssh/config`·실행 서버 `-fault-host`)뿐이다.

### io: 전용 키

관리 앱 직접 실행(실행 서버 사용 꺼짐)의 장애 주입 → 인프라 카드는 앱이 SSH로 들어간 io 계정에서 `ssh orbit-fault`를 부르므로, 그 계정에서 아래를 한다. 실행 서버는 홈 폴더가 없는 시스템 계정이라 아래 "실행 서버 키"로 따로 둔다(키는 계정마다 따로 만들어 astra에 각각 등록). 사람 없이 부르므로 암호는 두지 않는다. 개인키는 복사하거나 저장소·문서에 남기지 않는다.

```bash
ssh-keygen -t ed25519 -N '' -C orbit-fault@io -f ~/.ssh/orbit-fault
cat ~/.ssh/orbit-fault.pub     # astra에 등록할 공개키 (fault_injection_callers의 name: io)
cat >>~/.ssh/config <<'EOF'
Host orbit-fault
  HostName <io에서 닿는 astra 주소>
  User orbit-fault
  IdentityFile ~/.ssh/orbit-fault
  IdentitiesOnly yes
  StrictHostKeyChecking accept-new
EOF
```

#### 실행 서버 키

`deploy/io/install.sh <io> --fault-host <astra 주소>`가 키가 비어 있으면 만들고 공개키를 보인다. astra에 등록([astra: 계정·스크립트·키 등록](#astra-계정스크립트키-등록))한 뒤 같은 명령을 다시 실행하면 `orbit-fault list`가 되는 것을 보고 `-fault-host`를 붙인다. 손으로 할 때는 아래를 따른다.

실행 서버가 인프라 장애를 넣고 자동 복구하려면(#98) 전용 키를 systemd 자격증명으로 넘긴다. 키 파일이 비어 있거나 `-fault-host`가 없으면 실행 서버는 뜨지만 인프라 장애 요청에 503으로 답한다. astra 호스트 키는 처음 붙을 때 `/var/lib/orbit-runserver/orbit-fault-known_hosts`에 받아 둔다.

설치·갱신이 자리로 만들어 둔 빈 키 파일(0바이트)이 있으면 `ssh-keygen`이 덮어쓸지 묻고 멈추므로, 비어 있을 때만 먼저 지운다. 내용이 있는 키는 지우지 않는다(astra에 등록한 키가 바뀐다).

```bash
sudo test -s /etc/orbit-loadtest/orbit-fault-key || sudo rm -f /etc/orbit-loadtest/orbit-fault-key
sudo ssh-keygen -t ed25519 -N '' -C orbit-fault@io-runserver -f /etc/orbit-loadtest/orbit-fault-key
sudo chmod 0600 /etc/orbit-loadtest/orbit-fault-key
sudo cat /etc/orbit-loadtest/orbit-fault-key.pub   # astra에 등록할 공개키 (fault_injection_callers의 name: runserver)
echo 'ORBIT_RUNSERVER_ARGS=-fault-host <io에서 닿는 astra 주소>' | sudo tee -a /etc/orbit-loadtest/runserver.env
sudo systemctl restart orbit-runserver
```

`runserver.env`에 `ORBIT_RUNSERVER_ARGS`가 이미 있으면 새 줄을 더하지 말고 그 줄에 `-fault-host <주소>`를 이어 적는다(같은 변수가 두 번 있으면 마지막 줄만 쓰인다).

→ 기대: `journalctl -u orbit-runserver -n 5`의 `실행 서버 시작` 줄에 `infra_faults=true`가 나온다.

### astra: 계정·스크립트·키 등록

astra의 계정 `orbit-fault`, 스크립트 `/usr/local/sbin/orbit-fault.sh`, `/etc/orbit-fault`, `/var/log/orbit-fault`, `authorized_keys`는 orbit-infrastructure `fault_injection` role이 만든다. 경로·권한 목록은 orbit-infrastructure [docs/fault-injection.md 구성](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/fault-injection.md#구성)에 있다.

io에서 만든 공개키(위 [io: 전용 키](#io-전용-키), [실행 서버 키](#실행-서버-키))는 orbit-infrastructure `ansible/inventory/host_vars/astra.yml`의 `fault_injection_callers`에 넣고 astra만 다시 적용한다([io 키 등록](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/fault-injection.md#io-키-등록)). role이 `authorized_keys` 파일 전체를 쓰므로 astra에서 손으로 고치면 다음 적용 때 덮어써진다.

```yaml
fault_injection_callers:
  - { name: io, key: "ssh-ed25519 AAAA... orbit-fault@io" }                  # 관리 앱 (io 계정의 ~/.ssh/orbit-fault.pub)
  - { name: runserver, key: "ssh-ed25519 AAAA... orbit-fault@io-runserver" } # 실행 서버 (/etc/orbit-loadtest/orbit-fault-key.pub)
```

role이 astra `/var/lib/orbit-fault/.ssh/authorized_keys`에 쓰는 줄은 아래와 같다. `name`이 `command=` 끝의 인자가 된다.

```text
restrict,from="<io 주소>",command="/usr/local/sbin/orbit-fault.sh io" ssh-ed25519 AAAA... orbit-fault@io
restrict,from="<io 주소>",command="/usr/local/sbin/orbit-fault.sh runserver" ssh-ed25519 AAAA... orbit-fault@io-runserver
```

- `restrict`는 포트 전달·에이전트 전달·X11 전달·터미널(pty)·`~/.ssh/rc`를 모두 끈다(OpenSSH `no-port-forwarding,no-agent-forwarding,no-X11-forwarding,no-pty,no-user-rc`와 같음).
- `command=`가 있어 io가 무엇을 보내든 이 스크립트만 돈다. 보낸 명령은 스크립트가 `SSH_ORIGINAL_COMMAND`로 받아 목록과 대조한다. 끝의 `io`는 기록에 남는 부른 쪽 이름이다.
- 셸이 `/bin/bash`인 것은 sshd가 강제 명령을 계정 셸로 실행하기 때문이다. `nologin`이면 스크립트도 돌지 않는다.
- 개인 계정의 인증서 전용 설정(`Match User`)은 이 계정에 걸리지 않으므로 `authorized_keys`가 쓰인다.
- 되돌린 장애의 다시 복구를 받는 시간(기본 60분)은 role 변수 `fault_injection_rerun_minutes`로 정한다. role이 `/etc/orbit-fault/orbit-fault.conf`(`root:orbit-fault`, `0640`)에 `rerun_minutes <분>`으로 쓴다([infra-fault 다시 복구](../infra-fault/README.md#다시-복구)).

스크립트가 VM·클러스터에 닿는 데 필요한 것도 같은 role이 준비한다. kubeconfig만 토큰이 들어 있어 손으로 발급해 둔다.

| 필요한 것 | 위치 |
| --- | --- |
| astra `orbit-fault`의 키 (VM·물리 호스트 접속용). role이 처음 적용할 때 만들고 astra 밖으로 내보내지 않는다 | `/etc/orbit-fault/id_ed25519` (`orbit-fault`, `0600`) |
| fw·rp·클러스터 VM과 물리 호스트(sol·mercury·vesper·terra)의 호스트 키. `BatchMode=yes`라 모르는 호스트는 접속이 거부되어 장애·복구가 모두 실패한다. 따로 두지 않고 orbit-infrastructure base role이 채운 시스템 파일을 ssh와 `qemu+ssh`가 읽는다 | astra `/etc/ssh/ssh_known_hosts` |
| 클러스터 VM이 있는 호스트(sol·mercury·vesper·terra)의 `orbit-fault` 계정, `libvirt` 그룹, 위 키의 공개키 | `qemu+ssh://orbit-fault@<호스트>/system` |
| fw·rp·클러스터 VM의 `orbit-fault` 계정, 위 키의 공개키(`from=<astra 주소>`), `systemctl stop/start <nginx·keepalived·k3s>`만 허용하는 sudoers | `ssh orbit-fault@<VM> sudo -n systemctl ...` |
| 클러스터마다 파드 삭제·Deployment 개수 변경만 되는 kubeconfig (namespace `ota`·`cdn`·`kube-system`). 발급은 orbit-gitops `docs/fault-injection.md`, 배치는 orbit-infrastructure [kubeconfig](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/fault-injection.md#kubeconfig) | `/etc/orbit-fault/kube/orbit-<클러스터>.yaml` (`root:orbit-fault`, `0640`) |

### 확인

io에서:

```bash
ssh orbit-fault list
ssh orbit-fault infra.service-stop rp-cdn-2:nginx       # → ok infra.service-stop rp-cdn-2:nginx (복구: ...)
ssh orbit-fault status                                  # → 지금 장애 모두
ssh orbit-fault infra.service-stop rp-cdn-1:nginx       # → 거부: 같은 쌍(rp-cdn) 반대쪽에 풀리지 않은 장애가 있음
ssh orbit-fault recovery.service-start rp-cdn-2:nginx   # → ok
ssh orbit-fault recovery.service-start rp-cdn-2:nginx   # → ok ... (다시 복구)
ssh orbit-fault                                         # → 거부 (셸 없음)
ssh orbit-fault 'id; bash'                              # → 거부: 허용하지 않는 문자
ssh -N -L 18080:localhost:80 orbit-fault                # → 포트 전달 거부 (channel open failed)
```

astra에서:

```bash
sudo tail /var/log/orbit-fault/fault.log
journalctl -t orbit-fault --since -10min
sudo -u orbit-fault ssh -o BatchMode=yes <io 주소> true   # → Permission denied (astra에는 공개키만 있음)
```

장애를 되돌리지 못하고 상태만 남았으면(`status`가 `none`이 아님) 대상을 손으로 확인·복구한 뒤 그 장비의 상태 파일을 `sudo rm /var/lib/orbit-fault/active.d/<장비>`로 지운다(파일 이름은 [장비마다 장애 하나](../infra-fault/README.md#장비마다-장애-하나), 예: `rp-cdn-2`, `ota-main_orbit-server`). 실행 서버가 넣은 장애면 그 뒤 관리 앱 인프라 카드에서 그 장애의 `손으로 되돌렸음`(또는 `POST /v1/infra-faults/dismiss?id=<기록 번호>`)으로 실행 서버의 막힘도 푼다.

## 알림 경로 감시

알림은 metric VM에서 나가므로 metric VM이 죽으면 알림도 같이 죽는다. io가 1분마다 metric VM Alertmanager의 Watchdog 알림을 보고, 3분 동안 안 보이면 Discord 장애 채널로 직접 알린다(#111). 복구되면 한 번 더 알린다. 시험 중 일부러 넣은 장애의 알림은 끄지 않으며, 이 감시와 무관하다.

필요한 것: io → `10.10.30.2:9093`(Alertmanager API) 접속, io → `discord.com` 443 접속, 장애 채널 Discord 웹후크(끝에 `/slack` 없음).

```bash
curl -sS -m 5 'http://10.10.30.2:9093/api/v2/alerts' -G --data-urlencode 'filter=alertname="Watchdog"' | grep -c Watchdog
```

→ 기대: `1` 이상. 시간 초과면 metric VM 방화벽을 본다. 9093은 orbit-infrastructure lgtm role의 iptables 체인 `ORBIT-METRICS`와 fw 쌍 nftables가 막고, 출발지 astra와 io(`10.10.10.207`)만 허용한다. 그 규칙은 orbit-infrastructure에서 관리한다(`docs/lgtm.md` 방화벽 절).

설치(스크립트·systemd 타이머·환경 파일 `/etc/orbit-loadtest/alert-watchdog.env`)는 `deploy/io/install.sh <io> --ask-optional`이 위 두 접속이 되고 웹후크를 받았을 때 한다. 아니면 이유를 보이고 건너뛴다. 환경 파일의 `ALERTMANAGER_URL`이 설치 스크립트 값과 다르면(주소가 바뀐 뒤) 설치할 때 그 줄만 바꾼다. 손 절차와 확인 방법은 [`watchdog/README.md`](../watchdog/README.md)를 따른다.

→ 기대: `systemctl list-timers orbit-alert-watchdog.timer`에 다음 실행이 1분 안으로 나오고, `--test-notify`로 보낸 시험 메시지가 장애 채널에 온다.
