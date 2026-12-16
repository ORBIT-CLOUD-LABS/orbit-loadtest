#!/usr/bin/env python3
"""metric VM 밖(io)에서 알림 경로가 살아 있는지 본다.

metric VM 의 Alertmanager 에 항상 울리는 Watchdog 알림이 보이는지 한 번 확인하고, 정해 둔 시간
(기본 3분) 동안 안 보이면 Discord 로 직접 알린다. 알림이 metric VM 에서 나가므로 metric VM 이 죽으면
알림도 같이 죽기 때문이다. systemd timer 가 1분마다 실행한다. 설치·설정은 watchdog/README.md.

한 번 알리면 다시 보일 때까지 더 알리지 않고, 다시 보이면 복구를 한 번 알린다. 상태는 상태 폴더의
state.json 에 남긴다.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime
from pathlib import Path

DEFAULT_ALERTMANAGER_URL = "http://192.168.100.107:9093"
DEFAULT_DOWN_AFTER_SECONDS = 180
DEFAULT_STATE_DIR = "/var/lib/orbit-alert-watchdog"
WATCHDOG = "Watchdog"
HTTP_TIMEOUT_SECONDS = 10

DOWN = "down"
RECOVERED = "recovered"


def fetch_watchdog(alertmanager_url: str) -> tuple[bool, str | None]:
    """Alertmanager 에 Watchdog 알림이 있는지 본다. 읽지 못하면 (False, 이유)다."""
    query = urllib.parse.urlencode({"filter": f'alertname="{WATCHDOG}"'})
    url = alertmanager_url.rstrip("/") + "/api/v2/alerts?" + query
    try:
        with urllib.request.urlopen(url, timeout=HTTP_TIMEOUT_SECONDS) as resp:
            alerts = json.load(resp)
    except (OSError, ValueError) as e:  # 연결 실패·시간 초과·HTTP 오류·JSON 아님
        return False, f"Alertmanager 를 읽지 못함: {e}"
    if any(a.get("labels", {}).get("alertname") == WATCHDOG for a in alerts):
        return True, None
    return False, "Alertmanager 는 응답하지만 Watchdog 가 없음 (Prometheus 또는 Prometheus→Alertmanager 경로)"


def step(state: dict, seen: bool, now: float, down_after: float) -> tuple[dict, str | None]:
    """이번 확인 결과로 다음 상태와 보낼 알림(DOWN, RECOVERED, None)을 정한다.

    알림을 보낸 뒤의 표시(alerted_at)는 보내기에 성공했을 때 mark_sent 로 남긴다.
    보내지 못하면 다음 실행에서 다시 보낸다.
    """
    state = dict(state)
    if seen:
        state["last_seen"] = now
        return state, RECOVERED if state.get("alerted_at") else None
    # 처음 실행한 때부터 재기 시작한다. 켜자마자 끊겼다고 알리지 않는다.
    state.setdefault("last_seen", now)
    if not state.get("alerted_at") and now - state["last_seen"] >= down_after:
        return state, DOWN
    return state, None


def mark_sent(state: dict, action: str, now: float) -> dict:
    state = dict(state)
    state["alerted_at"] = now if action == DOWN else None
    return state


def fmt_time(ts: float) -> str:
    return datetime.fromtimestamp(ts).astimezone().strftime("%Y-%m-%d %H:%M:%S %Z")


def message(action: str, state: dict, now: float, alertmanager_url: str, reason: str | None) -> str:
    if action == DOWN:
        minutes = (now - state["last_seen"]) / 60
        return (
            f"**[io 알림 감시] 알림 경로가 끊겼습니다** — {alertmanager_url} 에서 Watchdog 가 {minutes:.0f}분째 보이지 않습니다.\n"
            f"마지막으로 본 시각: {fmt_time(state['last_seen'])}\n"
            f"이유: {reason}\n"
            "이 동안 metric VM 의 알림은 Discord 로 오지 않습니다. 복구되면 다시 알립니다."
        )
    gone = state["alerted_at"]
    return (
        f"**[io 알림 감시] 알림 경로가 복구되었습니다** — {alertmanager_url} 에서 Watchdog 가 다시 보입니다.\n"
        f"끊겼다고 알린 시각: {fmt_time(gone)}, 복구 확인: {fmt_time(now)}\n"
        "끊긴 동안 울렸어야 할 알림은 Grafana 에서 확인합니다."
    )


def notify(webhook_url: str, text: str) -> None:
    """Discord 웹후크(기본 엔드포인트, 끝에 /slack 없음)로 보낸다. 실패하면 예외를 올린다."""
    body = json.dumps({"content": text}).encode()
    req = urllib.request.Request(webhook_url, data=body, headers={"Content-Type": "application/json", "User-Agent": "orbit-alert-watchdog"})
    with urllib.request.urlopen(req, timeout=HTTP_TIMEOUT_SECONDS):
        pass


def load_state(path: Path) -> dict:
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {}
    except ValueError:
        print(f"상태 파일을 읽지 못해 새로 시작합니다: {path}", file=sys.stderr)
        return {}


def save_state(path: Path, state: dict) -> None:
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(state), encoding="utf-8")
    tmp.replace(path)


def parse_args(argv: list[str] | None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Alertmanager 의 Watchdog 가 보이는지 확인하고, 끊기면 Discord 로 알린다.")
    p.add_argument("--test-notify", action="store_true", help="확인하지 않고 Discord 로 시험 메시지만 보낸다")
    return p.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    webhook = os.environ.get("DISCORD_WEBHOOK_URL", "").strip()
    if not webhook:
        print("DISCORD_WEBHOOK_URL 이 비어 있습니다 (환경 파일을 확인)", file=sys.stderr)
        return 2
    alertmanager_url = os.environ.get("ALERTMANAGER_URL", DEFAULT_ALERTMANAGER_URL)
    if args.test_notify:
        notify(webhook, f"[io 알림 감시] 시험 메시지입니다. 감시 대상: {alertmanager_url}")
        return 0

    down_after = float(os.environ.get("DOWN_AFTER_SECONDS", DEFAULT_DOWN_AFTER_SECONDS))
    state_dir = Path(os.environ.get("STATE_DIRECTORY", DEFAULT_STATE_DIR))
    state_path = state_dir / "state.json"
    now = time.time()

    seen, reason = fetch_watchdog(alertmanager_url)
    state, action = step(load_state(state_path), seen, now, down_after)
    status = 0
    if reason:
        print(reason, file=sys.stderr)
    if action:
        try:
            notify(webhook, message(action, state, now, alertmanager_url, reason))
            state = mark_sent(state, action, now)
            print(f"Discord 로 보냄: {action}")
        except OSError as e:  # 보내지 못하면 표시를 남기지 않아 다음 실행에서 다시 보낸다
            print(f"Discord 로 보내지 못함 ({action}): {e}", file=sys.stderr)
            status = 1
    save_state(state_path, state)
    return status


if __name__ == "__main__":
    sys.exit(main())
