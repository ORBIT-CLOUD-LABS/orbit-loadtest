# io 알림 경로 감시 (Watchdog)

알림은 metric VM(10.10.30.2)의 Prometheus·Alertmanager 에서 나간다.
그래서 metric VM 이 죽으면 "죽었다" 는 알림도 같이 죽는다. 이 감시는 **metric VM 밖(io)에서**
알림 경로가 살아 있는지 보고, 끊기면 io 가 직접 Discord 로 알린다 (#111).

```text
Prometheus ──Watchdog(항상 발화)──▶ Alertmanager (10.10.30.2:9093)
                                         ▲
io: orbit-alert-watchdog.timer (1분) ──GET /api/v2/alerts?filter=alertname="Watchdog"
     └─ 3분 동안 안 보이면 ──▶ Discord 장애 채널 (웹후크 직접)
```

| 상황 | 동작 |
| --- | --- |
| Watchdog 가 보임 | 마지막으로 본 시각만 남긴다 |
| 3분(`DOWN_AFTER_SECONDS`) 동안 안 보임 | "알림 경로가 끊겼습니다" 를 **한 번** 보낸다. 이유(연결 실패 / Watchdog 없음)를 함께 적는다 |
| 끊긴 뒤 계속 안 보임 | 더 보내지 않는다 |
| 끊겼다고 알린 뒤 다시 보임 | "복구되었습니다" 를 한 번 보낸다 |
| Discord 로 보내지 못함 | 보냈다는 표시를 남기지 않아 다음 실행(1분 뒤)에 다시 보낸다. 서비스는 실패로 끝나 `journalctl` 에 남는다 |

1분마다 보므로 끊긴 뒤 알림까지 3~4분 걸린다. 처음 실행한 때부터 재기 시작하므로 io 를 켜자마자
알리지는 않는다.

알아 둘 점:

- **metric VM 이 꺼지면** Alertmanager 에 연결이 안 되므로 바로 재기 시작해 3~4분 뒤에 온다.
- **Prometheus 만 죽으면** Alertmanager 는 마지막으로 받은 Watchdog 를 그 알림의 `endsAt`
  (Prometheus 가 보낸 시각 + 4 × max(평가 간격, 1분) = 약 4분)까지 들고 있다. 그래서 Prometheus 가
  멈춘 뒤 알림까지 7~8분 걸린다.
- **Alertmanager → Discord 구간은 보지 않는다.** 이 감시가 보는 것은 Prometheus 가 살아 Alertmanager 까지
  알림을 넣고 있는지다. Alertmanager 의 Discord 웹후크 파일·수신처가 깨진 것은 잡지 못한다 (그 확인은
  `alertmanager/README.md` "전송 확인"). 그 구간까지 보려면 Watchdog 를 짧은 `repeat_interval` 로 io 의 수신기에
  밀어 넣고 끊기면 알리는 방식(dead man's switch)이 필요하다.
- silence 로 가려진 Watchdog 도 "보임" 으로 센다. Alertmanager 에서 모든 알림을 silence 해도 이 감시는
  울리지 않는다 (경로는 살아 있으므로).
- 시험 중 일부러 넣은 장애로 울리는 알림은 끄지 않는다. 이 감시는 Watchdog 만 보므로 그 알림과 무관하다.

## 설치 (io)

io 는 orbit-infrastructure 인벤토리에 없어 손으로 설치한다. 순서는 [`docs/io-setup.md`](../docs/io-setup.md)
"알림 경로 감시" 절에도 있다. io 의 Ubuntu 기본 `python3` 만 쓴다(표준 라이브러리만, 추가 패키지 없음).

```bash
# 이 저장소를 io 에 받아 둔 위치에서
sudo install -d -m 0755 /opt/orbit-alert-watchdog
sudo install -m 0755 watchdog/alert_watchdog.py /opt/orbit-alert-watchdog/alert_watchdog.py
sudo install -m 0644 watchdog/systemd/orbit-alert-watchdog.service watchdog/systemd/orbit-alert-watchdog.timer /etc/systemd/system/
```

### 환경 파일 (비밀값)

웹후크 URL 은 비밀값이라 저장소·문서에 적지 않고 io 의 환경 파일에만 둔다. systemd 가 root 로 읽으므로
root 만 읽게 둔다.

```bash
sudo install -d -m 0750 -o root -g docker /etc/orbit-loadtest   # io-setup.md 3절에서 이미 만들었으면 그대로
sudo install -m 0600 -o root -g root /dev/null /etc/orbit-loadtest/alert-watchdog.env
sudo editor /etc/orbit-loadtest/alert-watchdog.env
```

```
DISCORD_WEBHOOK_URL=https://discord.com/api/webhooks/<id>/<token>
ALERTMANAGER_URL=http://10.10.30.2:9093
DOWN_AFTER_SECONDS=180
```

- `DISCORD_WEBHOOK_URL`: 장애 채널의 Discord 웹후크. **끝에 `/slack` 을 붙이지 않는다.** 이 감시는
  Discord 기본 payload(`{"content": ...}`)를 보낸다. Alertmanager 용 웹후크(`/slack` 붙임,
  `alertmanager/README.md`)와는 따로 만든다.
- `ALERTMANAGER_URL`, `DOWN_AFTER_SECONDS`: 적지 않으면 위 값이 기본이다.

### 켜기

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now orbit-alert-watchdog.timer
```

## 확인

```bash
# io 에서 Alertmanager API 가 보이는지 (Watchdog 한 줄이 나와야 한다)
curl -sS 'http://10.10.30.2:9093/api/v2/alerts' -G --data-urlencode 'filter=alertname="Watchdog"' | python3 -m json.tool | grep alertname

# Discord 로 시험 메시지 보내기 (장애 채널에 "시험 메시지" 가 온다)
sudo sh -c 'set -a; . /etc/orbit-loadtest/alert-watchdog.env; python3 /opt/orbit-alert-watchdog/alert_watchdog.py --test-notify'

# 타이머가 1분마다 돌고 있는지, 최근 실행 결과
systemctl list-timers orbit-alert-watchdog.timer
journalctl -u orbit-alert-watchdog -n 20 --no-pager
sudo cat /var/lib/orbit-alert-watchdog/state.json
```

첫 번째 `curl` 이 시간 초과면 방화벽이다. metric VM 의 9093 은 orbit-infrastructure lgtm role 의
iptables 체인 `ORBIT-METRICS` 와 fw 쌍 nftables 가 막고, 출발지 astra 와 io(`10.10.10.207`)만 허용한다
(orbit-infrastructure `docs/lgtm.md` 방화벽 절, orbit-infrastructure#257). 규칙을 고치는 일은 orbit-infrastructure 에서 한다.

### 끝에서 끝까지 확인 (완료 기준)

metric VM 을 끄거나 Alertmanager 를 멈추면 3~4분 뒤 Discord 장애 채널에 "알림 경로가 끊겼습니다" 가 오고,
되살리면 1분 안에 "복구되었습니다" 가 온다.

```bash
# metric VM 에서
sudo systemctl stop prometheus-alertmanager
# 4분 기다려 Discord 확인 뒤
sudo systemctl start prometheus-alertmanager
```

## 테스트

```bash
python3 -m unittest discover -s watchdog
```

## 끄기

```bash
sudo systemctl disable --now orbit-alert-watchdog.timer
```
