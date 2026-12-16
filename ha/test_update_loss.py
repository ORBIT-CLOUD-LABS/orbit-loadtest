"""update_loss.py 테스트. 실행: python3 -m unittest discover -s ha"""

import csv
import shutil
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import update_loss as ul

AGENT_HEADER = ["vehicle_id", "campaign_id", "result", "failure_reason", "edge_id", "started_at", "installing_at",
                "finished_at", "duration_seconds", "download_seconds", "install_seconds"]


def write_agent_csv(path: Path, rows: list[tuple[str, int, str, str, str]]) -> None:
    with path.open("w", newline="") as f:
        w = csv.writer(f)
        w.writerow(AGENT_HEADER)
        for vehicle, campaign, result, reason, finished in rows:
            w.writerow([vehicle, campaign, result, reason, "edge-1", "", "", finished, "", "", ""])


def write_raw(raw: Path, results: list[tuple[str, int, str, str]], vehicles: list[tuple[str, str, str]]) -> None:
    ul.save_raw(raw, {
        ul.CAMPAIGNS_FILE: [
            {"campaign_id": "7", "name": "avante", "model": "AVANTE", "target_version": "2.0.0", "status": "INACTIVE"},
        ],
        ul.RESULTS_FILE: [
            {"vehicle_id": v, "campaign_id": str(c), "result": r, "failure_reason": reason,
             "finished_at": "2026-12-14 05:00:00.000", "reported_at": "2026-12-14 05:00:01.000"}
            for v, c, r, reason in results
        ],
        ul.VEHICLES_FILE: [{"vehicle_id": v, "model": m, "current_version": cur} for v, m, cur in vehicles],
    }, {"test": True})


def read_updates(out: Path) -> dict[str, str]:
    with (out / "updates.csv").open(newline="") as f:
        return {r["vehicle_id"]: r["status"] for r in csv.DictReader(f)}


class UpdateLossTest(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)
        self.agent = self.dir / "agent.csv"
        self.raw = self.dir / "raw"
        self.out = self.dir / "out"

    def run_main(self, *extra: str) -> int:
        return ul.main(["--run-id", "t", "--agent-csv", str(self.agent), "--from-raw", str(self.raw),
                        "--out", str(self.out), *extra])

    def test_classifies_each_update(self):
        write_agent_csv(self.agent, [
            ("V-1", 7, "SUCCEEDED", "", "2026-12-14T05:00:00.123456789Z"),
            ("V-2", 7, "SUCCEEDED", "", "2026-12-14T05:00:00Z"),
            ("V-3", 7, "FAILED", "INSTALL_FAILED", "2026-12-14T05:00:00Z"),
            ("V-4", 7, "SUCCEEDED", "", "2026-12-14T05:00:00Z"),
        ])
        write_raw(self.raw,
                  results=[("V-1", 7, "SUCCEEDED", ""), ("V-3", 7, "FAILED", "DOWNLOAD_FAILED"),
                           ("V-4", 7, "SUCCEEDED", "")],
                  vehicles=[("V-1", "AVANTE", "2.0.0"), ("V-2", "AVANTE", "1.0.0"),
                            ("V-3", "AVANTE", "1.0.0"), ("V-4", "AVANTE", "1.0.0")])

        self.assertEqual(self.run_main("--campaign", "7"), 0)

        self.assertEqual(read_updates(self.out), {
            "V-1": ul.MATCHED, "V-2": ul.LOST, "V-3": ul.RESULT_MISMATCH, "V-4": ul.VERSION_MISMATCH,
        })
        summary = (self.out / "summary.md").read_text()
        self.assertIn("**유실 1건**", summary)
        self.assertIn("| AVANTE | 7 | 4 | 1 | 1 | 1 | 1 |", summary)
        self.assertTrue((self.out / "server" / ul.RESULTS_FILE).exists())

    def test_no_loss_counts_zero(self):
        write_agent_csv(self.agent, [("V-1", 7, "SUCCEEDED", "", "2026-12-14T05:00:00Z")])
        write_raw(self.raw, results=[("V-1", 7, "SUCCEEDED", "")], vehicles=[("V-1", "AVANTE", "2.0.0")])

        self.assertEqual(self.run_main("--campaign", "7"), 0)

        self.assertIn("**유실 0건**", (self.out / "summary.md").read_text())

    def test_time_range_and_latest_result(self):
        write_agent_csv(self.agent, [
            ("V-1", 7, "FAILED", "DOWNLOAD_FAILED", "2026-12-14T04:00:00Z"),
            ("V-1", 7, "SUCCEEDED", "", "2026-12-14T05:00:00Z"),
            ("V-2", 7, "SUCCEEDED", "", "2026-12-14T07:00:00Z"),
        ])
        write_raw(self.raw, results=[("V-1", 7, "SUCCEEDED", "")], vehicles=[("V-1", "AVANTE", "2.0.0")])

        self.run_main("--from", "2026-12-14T03:00:00Z", "--to", "2026-12-14T06:00:00Z")

        self.assertEqual(read_updates(self.out), {"V-1": ul.MATCHED})

    def test_deleted_campaign_is_reported(self):
        write_agent_csv(self.agent, [("V-1", 9, "SUCCEEDED", "", "2026-12-14T05:00:00Z")])
        write_raw(self.raw, results=[], vehicles=[("V-1", "AVANTE", "1.0.0")])

        self.run_main("--campaign", "9")

        self.assertEqual(read_updates(self.out), {"V-1": ul.LOST})
        self.assertIn("서버에 없는 캠페인: 9", (self.out / "summary.md").read_text())

    def test_fetch_db_saves_raw(self):
        write_agent_csv(self.agent, [("V-1", 7, "SUCCEEDED", "", "2026-12-14T05:00:00Z")])
        answers = {
            "FROM campaign": "campaign_id\tname\tmodel\ttarget_version\tstatus\n7\tavante\tAVANTE\t2.0.0\tACTIVE\n",
            "FROM update_result": "vehicle_id\tcampaign_id\tresult\tfailure_reason\tfinished_at\treported_at\n"
                                  "V-1\t7\tSUCCEEDED\tNULL\t2026-12-14 05:00:00.000\t2026-12-14 05:00:01.000\n",
            "FROM vehicle v": "vehicle_id\tmodel\tcurrent_version\nV-1\tAVANTE\t2.0.0\n",
        }

        def fake_sql(sql: str) -> str:
            return next(v for k, v in answers.items() if k in sql)

        with mock.patch.object(ul, "run_sql", side_effect=fake_sql):
            ul.main(["--run-id", "t", "--agent-csv", str(self.agent), "--campaign", "7", "--out", str(self.out)])

        self.assertEqual(read_updates(self.out), {"V-1": ul.MATCHED})
        self.assertTrue((self.out / "server" / ul.SOURCE_FILE).exists())

    def test_rejects_unsafe_vehicle_id(self):
        write_agent_csv(self.agent, [("V-1'; DROP", 7, "SUCCEEDED", "", "2026-12-14T05:00:00Z")])
        with self.assertRaises(ValueError):
            ul.read_agent_csv(self.agent, set(), None, None)


if __name__ == "__main__":
    unittest.main()
