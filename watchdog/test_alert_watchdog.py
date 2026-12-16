"""alert_watchdog.py 테스트. 실행: python3 -m unittest discover -s watchdog"""

import http.server
import json
import tempfile
import threading
import unittest
from pathlib import Path
from unittest import mock

import alert_watchdog as aw

DOWN_AFTER = 180


class StepTest(unittest.TestCase):
    def test_first_run_without_watchdog_starts_counting(self):
        state, action = aw.step({}, False, 1000, DOWN_AFTER)
        self.assertEqual(state["last_seen"], 1000)
        self.assertIsNone(action)

    def test_down_after_three_minutes_unseen(self):
        state, action = aw.step({"last_seen": 1000}, False, 1000 + 120, DOWN_AFTER)
        self.assertIsNone(action)
        state, action = aw.step(state, False, 1000 + 180, DOWN_AFTER)
        self.assertEqual(action, aw.DOWN)

    def test_down_is_sent_once(self):
        state = aw.mark_sent({"last_seen": 1000}, aw.DOWN, 1180)
        for now in (1240, 1300, 5000):
            state, action = aw.step(state, False, now, DOWN_AFTER)
            self.assertIsNone(action)

    def test_failed_send_is_retried(self):
        state, action = aw.step({"last_seen": 1000}, False, 1180, DOWN_AFTER)
        self.assertEqual(action, aw.DOWN)  # 보내지 못해 mark_sent 를 하지 않았다
        _, action = aw.step(state, False, 1240, DOWN_AFTER)
        self.assertEqual(action, aw.DOWN)

    def test_recovered_once_after_down(self):
        state = aw.mark_sent({"last_seen": 1000}, aw.DOWN, 1180)
        state, action = aw.step(state, True, 1300, DOWN_AFTER)
        self.assertEqual(action, aw.RECOVERED)
        self.assertEqual(state["last_seen"], 1300)
        state = aw.mark_sent(state, action, 1300)
        _, action = aw.step(state, True, 1360, DOWN_AFTER)
        self.assertIsNone(action)

    def test_seen_without_down_sends_nothing(self):
        state, action = aw.step({"last_seen": 1000}, True, 1060, DOWN_AFTER)
        self.assertIsNone(action)
        self.assertEqual(state["last_seen"], 1060)


class FakeServer:
    """Alertmanager API 와 Discord 웹후크를 흉내 낸다."""

    def __init__(self):
        self.alerts: list = [{"labels": {"alertname": "Watchdog", "severity": "none"}}]
        self.alerts_status = 200
        self.sent: list[str] = []
        self.paths: list[str] = []
        fake = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                fake.paths.append(self.path)
                body = json.dumps(fake.alerts).encode()
                self.send_response(fake.alerts_status)
                self.end_headers()
                self.wfile.write(body)

            def do_POST(self):
                fake.sent.append(json.loads(self.rfile.read(int(self.headers["Content-Length"])))["content"])
                self.send_response(204)
                self.end_headers()

            def log_message(self, *args):
                pass

        self.httpd = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.httpd.server_port}"
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


class MainTest(unittest.TestCase):
    def setUp(self):
        self.server = FakeServer()
        self.addCleanup(self.server.close)
        self.state_dir = Path(tempfile.mkdtemp())
        self.env = {
            "ALERTMANAGER_URL": self.server.url,
            "DISCORD_WEBHOOK_URL": self.server.url + "/webhook",
            "STATE_DIRECTORY": str(self.state_dir),
        }

    def run_at(self, now: float) -> int:
        with mock.patch.dict("os.environ", self.env, clear=True), mock.patch("time.time", return_value=now):
            return aw.main([])

    def test_watchdog_seen(self):
        self.assertEqual(self.run_at(1000), 0)
        self.assertEqual(self.server.sent, [])
        self.assertIn("filter=alertname%3D%22Watchdog%22", self.server.paths[0])

    def test_alertmanager_gone_then_back(self):
        self.run_at(1000)
        self.server.alerts_status = 503
        for now in (1060, 1120, 1180, 1240):
            self.assertEqual(self.run_at(now), 0)
        self.assertEqual(len(self.server.sent), 1)
        self.assertIn("알림 경로가 끊겼습니다", self.server.sent[0])
        self.assertIn("Alertmanager 를 읽지 못함", self.server.sent[0])

        self.server.alerts_status = 200
        self.run_at(1300)
        self.run_at(1360)
        self.assertEqual(len(self.server.sent), 2)
        self.assertIn("복구되었습니다", self.server.sent[1])

    def test_watchdog_missing_reason(self):
        self.run_at(1000)
        self.server.alerts = [{"labels": {"alertname": "TargetDown"}}]
        self.run_at(1200)
        self.assertIn("Watchdog 가 없음", self.server.sent[0])

    def test_send_failure_retried_next_run(self):
        self.run_at(1000)
        self.server.alerts_status = 503
        self.env["DISCORD_WEBHOOK_URL"] = "http://127.0.0.1:1/webhook"
        self.assertEqual(self.run_at(1200), 1)
        self.env["DISCORD_WEBHOOK_URL"] = self.server.url + "/webhook"
        self.run_at(1260)
        self.assertEqual(len(self.server.sent), 1)

    def test_missing_webhook(self):
        self.env["DISCORD_WEBHOOK_URL"] = ""
        self.assertEqual(self.run_at(1000), 2)

    def test_test_notify(self):
        with mock.patch.dict("os.environ", self.env, clear=True):
            self.assertEqual(aw.main(["--test-notify"]), 0)
        self.assertIn("시험 메시지", self.server.sent[0])
        self.assertEqual(self.server.paths, [])


if __name__ == "__main__":
    unittest.main()
