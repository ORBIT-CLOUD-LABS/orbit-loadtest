# io 준비 (부하 시험 관리 앱)

관리 앱(`app/`)이 io에서 차량 에이전트 컨테이너를 띄우려면 아래를 한 번 해 둔다.
io는 orbit-infrastructure 인벤토리에 없어 손으로 설정하고, 그 순서를 여기에 남긴다.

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

io에 상주하며 시나리오 작업을 큐로 받아 하나씩 끝까지 돌린다(`app/cmd/orbit-runserver`). 노트북을 닫아도 단계 진행·자동 일시 중지·핀이 이어지고, 끝나면 보고서를 남긴다. 위 1~3·5를 먼저 해 둔다.

| 항목 | 값 |
| --- | --- |
| 실행 파일 | `/usr/local/bin/orbit-runserver` |
| 서비스 | `orbit-runserver` (systemd, 비정상 종료 시 5초 뒤 다시 시작) |
| 계정 | `orbit-runserver` (시스템 계정, `docker` 그룹은 unit의 `SupplementaryGroups`로 받음) |
| API | `127.0.0.1:8740` (io 로컬 주소에만 엶, 인증 없음. 바깥에서는 SSH 터널) |
| 작업 폴더 | `/var/lib/orbit-runserver/<작업 ID>/` (`job.json`, `state.json`, `log.txt`, `report.md`, `report.csv`) |
| 비밀값 | `/etc/orbit-loadtest/ota-admin-token`, `/etc/orbit-loadtest/grafana-token` (root 0600, systemd가 서비스에만 넘김) |

### 설치

Mac에서 io용으로 빌드해 올린다.

```bash
cd app
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-X main.version=$(git describe --always --dirty)" -o orbit-runserver ./cmd/orbit-runserver
scp orbit-runserver init/orbit-runserver.service <계정>@io.orbit-labs.space:/tmp/
```

io에서 설치한다. 토큰은 저장소·문서에 적지 않고 io에서 직접 넣는다. OTA 관리자 토큰과, annotation 쓰기 권한이 있는 Grafana 서비스 계정 토큰이다.

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin orbit-runserver
sudo install -m 0755 /tmp/orbit-runserver /usr/local/bin/orbit-runserver
sudo install -m 0644 /tmp/orbit-runserver.service /etc/systemd/system/orbit-runserver.service
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/ota-admin-token
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/grafana-token
sudo editor /etc/orbit-loadtest/ota-admin-token
sudo editor /etc/orbit-loadtest/grafana-token
sudo systemctl daemon-reload
sudo systemctl enable --now orbit-runserver
```

→ 기대: `systemctl status orbit-runserver`가 `active (running)`이고, `curl -s 127.0.0.1:8740/v1/health`에 버전이 나온다.

기본값(OTA·Grafana 주소, 이미지, env 파일)은 관리 앱 기본값과 같다. 바꿀 때는 `/etc/orbit-loadtest/runserver.env`에 플래그를 적고 다시 시작한다. 플래그 목록은 `orbit-runserver -h`.

```
ORBIT_RUNSERVER_ARGS=-pinned-address <fw 바깥 VIP>
```

### 갱신

설치처럼 빌드해 올린 뒤 실행 파일만 바꾸고 다시 시작한다. 돌던 작업은 `state.json`에서 이어 가고, 기다리던 작업도 그대로 남는다. unit 파일을 바꿨으면 `daemon-reload`도 한다.

```bash
sudo install -m 0755 /tmp/orbit-runserver /usr/local/bin/orbit-runserver
sudo systemctl restart orbit-runserver
journalctl -u orbit-runserver -n 20
```

→ 기대: 로그에 `실행 서버 시작`과 새 버전이 나오고, 돌던 작업의 `log.txt`에 `서버가 다시 떠 이어 감`이 붙는다.

### 쓰기

Mac에서 터널을 열고 로컬 주소로 부른다. 터널은 노트북을 닫으면 끊기지만 작업은 io에서 계속 돈다.

```bash
ssh -N -L 8740:127.0.0.1:8740 <계정>@io.orbit-labs.space
```

| 요청 | 하는 일 |
| --- | --- |
| `POST /v1/jobs` | 시나리오 작업 넣기. 본문 `{"owner": "<이름>", "file": "<파일 이름>", "scenario": <.scenario 파일 내용>}`. 돌고 있는 작업이 있으면 기다린다 |
| `GET /v1/jobs`, `GET /v1/jobs/{id}` | 작업 목록, 작업 하나와 마지막 실행 상태 |
| `POST /v1/jobs/{id}/cancel` | 기다리는 작업은 빼고, 돌고 있는 작업은 캠페인을 INACTIVE로 바꾸고 보고서를 남긴 뒤 끝냄 |
| `POST /v1/jobs/{id}/pause`, `/resume`, `/next?force=true` | 돌고 있는 작업의 일시 중지, 다시 시작, 사람 확인이 필요한 다음 단계 시작 |
| `GET /v1/jobs/{id}/log`, `/report`, `/report.csv` | 작업 로그, 결과 요약(Markdown), 차량별 기록(CSV) |
| `GET /v1/fleet` | io 차량 현황 |
| `POST /v1/faults` | 장애 걸기·풀기. 본문 `{"action": "netem" 또는 "clear-netem", "ids": [...], "netem": {"delayMs": 200}, "clearAfterSec": 300}` |

```bash
jq -n --arg owner "$USER" --slurpfile s my.scenario '{owner: $owner, file: "my.scenario", scenario: $s[0]}' \
  | curl -sS -X POST -H 'Content-Type: application/json' -d @- 127.0.0.1:8740/v1/jobs
curl -sS 127.0.0.1:8740/v1/jobs/1/report -o report.md
```

`clearAfterSec` 풀기 예약은 서비스의 자식 프로세스라, 그 사이에 서비스를 다시 시작하면 사라진다. 다시 시작한 뒤에는 `clear-netem`으로 푼다.

시작 중(캠페인 등록 도중)에 서버가 죽어 실행 상태가 남지 않은 작업은 캠페인을 두 번 등록하지 않도록 이어 가지 않고 실패로 끝낸다. 그때는 OTA 서버에 그 작업의 캠페인이 남았는지 확인한다.
