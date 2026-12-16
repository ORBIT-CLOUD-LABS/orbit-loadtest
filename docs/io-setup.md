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

## 알림 경로 감시

알림은 metric VM에서 나가므로 metric VM이 죽으면 알림도 같이 죽는다. io가 1분마다 metric VM Alertmanager의 Watchdog 알림을 보고, 3분 동안 안 보이면 Discord 장애 채널로 직접 알린다(#111). 복구되면 한 번 더 알린다. 시험 중 일부러 넣은 장애의 알림은 끄지 않으며, 이 감시와 무관하다.

필요한 것: io → `192.168.100.107:9093`(Alertmanager API) 접속, io → `discord.com` 443 접속, 장애 채널 Discord 웹후크(끝에 `/slack` 없음).

```bash
curl -sS -m 5 'http://192.168.100.107:9093/api/v2/alerts' -G --data-urlencode 'filter=alertname="Watchdog"' | grep -c Watchdog
```

→ 기대: `1` 이상. 시간 초과면 metric VM 방화벽(9093은 Tailscale 출발지만 허용)에 io 주소를 추가해야 한다. 그 규칙은 orbit-infrastructure에서 관리한다.

설치(스크립트·systemd 타이머·환경 파일 `/etc/orbit-loadtest/alert-watchdog.env`)와 확인 방법은 [`watchdog/README.md`](../watchdog/README.md)를 따른다.

→ 기대: `systemctl list-timers orbit-alert-watchdog.timer`에 다음 실행이 1분 안으로 나오고, `--test-notify`로 보낸 시험 메시지가 장애 채널에 온다.
