#!/usr/bin/env python3
"""차량이 보고한 업데이트 결과와 서버에 기록된 결과를 맞춰 유실·불일치를 센다.

차량 쪽은 관리 앱 결과 요약이 내보낸 CSV(app/internal/report CSV)를, 서버 쪽은 DB 의
update_result(건별) 또는 캠페인 통계 API(총계)를 읽는다. 서버에서 읽은 자료는 결과 폴더의 server/ 에 남겨
--from-raw 로 같은 자료를 다시 돌릴 수 있다. 사용법은 ha/README.md.
"""

from __future__ import annotations

import argparse
import csv
import io
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import urllib.error
import urllib.request
from collections import Counter
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path

# 차량 ID 는 에이전트 VEHICLE_ID 형식이다. SQL 에 그대로 넣으므로 이 형식만 받는다.
VEHICLE_ID = re.compile(r"[A-Za-z0-9-]{1,64}")

MATCHED = "matched"
LOST = "lost"
RESULT_MISMATCH = "result_mismatch"
VERSION_MISMATCH = "version_mismatch"
STATUS_LABELS = {
    MATCHED: "서버에 있음",
    LOST: "서버에 없음(유실)",
    RESULT_MISMATCH: "결과가 다름",
    VERSION_MISMATCH: "버전이 다름",
}

CAMPAIGNS_FILE = "campaigns.csv"
RESULTS_FILE = "update_results.csv"
VEHICLES_FILE = "vehicles.csv"
SOURCE_FILE = "source.json"


@dataclass
class AgentResult:
    vehicle_id: str
    campaign_id: int
    result: str
    failure_reason: str
    finished_at: str


def parse_time(text: str) -> datetime:
    """RFC3339(Go RFC3339Nano 포함)·ISO8601 시각을 읽는다. 시간대가 없으면 이 컴퓨터의 시간대로 본다."""
    text = text.strip().replace("Z", "+00:00")
    # Python 3.10 의 fromisoformat 은 소수점 아래 3·6자리만 읽는다. Go RFC3339Nano 는 0~9자리라 6자리로 맞춘다
    text = re.sub(r"\.(\d+)", lambda m: "." + (m.group(1) + "000000")[:6], text)
    t = datetime.fromisoformat(text)
    return t if t.tzinfo else t.astimezone()


def read_agent_csv(path: Path, campaigns: set[int], start: datetime | None, end: datetime | None) -> list[AgentResult]:
    """결과 요약 CSV 에서 범위 안의 업데이트를 읽는다. 같은 차량·캠페인이 여러 번 있으면 마지막 결과를 쓴다.

    서버도 (차량, 캠페인)마다 결과 한 건을 덮어써 저장하므로 같은 기준으로 맞춘다.
    """
    latest: dict[tuple[str, int], AgentResult] = {}
    with path.open(newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            r = AgentResult(
                vehicle_id=row["vehicle_id"].strip(),
                campaign_id=int(row["campaign_id"]),
                result=row["result"].strip().upper(),
                failure_reason=row.get("failure_reason", "").strip().upper(),
                finished_at=row["finished_at"].strip(),
            )
            if not VEHICLE_ID.fullmatch(r.vehicle_id):
                raise ValueError(f"차량 ID 형식이 아님: {r.vehicle_id!r}")
            if campaigns and r.campaign_id not in campaigns:
                continue
            finished = parse_time(r.finished_at)
            if (start and finished < start) or (end and finished >= end):
                continue
            key = (r.vehicle_id, r.campaign_id)
            if key not in latest or parse_time(latest[key].finished_at) <= finished:
                latest[key] = r
    return sorted(latest.values(), key=lambda r: (r.campaign_id, r.vehicle_id))


# --- 서버 DB 읽기 -------------------------------------------------------------


def db_target() -> tuple[str, str]:
    """DB VM 주소와 DB 이름. 기본값은 k6/scripts/cleanup.sh 와 같다."""
    return os.environ.get("DB_HOST", "192.168.100.106"), os.environ.get("DB_NAME", "vehicle")


def run_sql(sql: str) -> str:
    """DB VM 에서 mysql 을 실행해 탭으로 나뉜 결과(머리글 포함)를 돌려준다.

    접속 방법은 k6/scripts/cleanup.sh 와 같다: JUMP_HOST(빈 값이면 직접) 경유 ssh 로 DB VM 에 들어가
    sudo mysql 을 쓴다. 차량 ID 목록이 길어도 명령 줄 길이에 걸리지 않게 SQL 은 stdin 으로 보낸다.
    """
    jump = os.environ.get("JUMP_HOST", "orbit-astra")
    user = os.environ.get("REMOTE_USER", "orbit")
    host, name = db_target()
    remote = f"sudo mysql --batch {shlex.quote(name)}"
    target = f"{user}@{host}"
    if jump:
        cmd = ["ssh", jump, f"ssh -o BatchMode=yes {target} {shlex.quote(remote)}"]
    else:
        cmd = ["ssh", "-o", "BatchMode=yes", target, remote]
    out = subprocess.run(cmd, input=sql, capture_output=True, text=True, check=False)
    if out.returncode != 0:
        raise RuntimeError(f"DB 조회 실패({' '.join(cmd[:2])} …): {out.stderr.strip()}")
    return out.stdout


def tsv_rows(text: str) -> list[dict[str, str]]:
    """mysql --batch 출력을 행 목록으로 바꾼다. NULL 은 빈 문자열로 둔다."""
    lines = [line for line in text.splitlines() if line]
    if not lines:
        return []
    header = lines[0].split("\t")
    rows = []
    for line in lines[1:]:
        values = ["" if v == "NULL" else v for v in line.split("\t")]
        rows.append(dict(zip(header, values)))
    return rows


def fetch_db(campaign_ids: list[int], vehicle_ids: list[str]) -> dict[str, list[dict[str, str]]]:
    """대조에 쓰는 캠페인·결과·차량 행을 DB 에서 읽는다."""
    ids = ",".join(str(i) for i in campaign_ids)
    vehicles = ",".join(f"'{v}'" for v in vehicle_ids)  # VEHICLE_ID 로 검사한 값만 들어온다
    return {
        CAMPAIGNS_FILE: tsv_rows(run_sql(
            "SELECT c.id AS campaign_id, c.name, c.model, a.version AS target_version, c.status "
            f"FROM campaign c JOIN artifact a ON a.id = c.artifact_id WHERE c.id IN ({ids}) ORDER BY c.id;"
        )),
        RESULTS_FILE: tsv_rows(run_sql(
            "SELECT v.external_id AS vehicle_id, r.campaign_id, r.result, r.failure_reason, r.finished_at, r.reported_at "
            "FROM update_result r JOIN vehicle v ON v.id = r.vehicle_id "
            f"WHERE r.campaign_id IN ({ids}) ORDER BY r.campaign_id, v.external_id;"
        )),
        VEHICLES_FILE: tsv_rows(run_sql(
            "SELECT v.external_id AS vehicle_id, v.model, s.current_version "
            "FROM vehicle v LEFT JOIN vehicle_state s ON s.vehicle_id = v.id "
            f"WHERE v.external_id IN ({vehicles}) ORDER BY v.external_id;"
        )) if vehicle_ids else [],
    }


# --- 원자료 저장·읽기 ---------------------------------------------------------


def write_rows(path: Path, rows: list[dict[str, str]], header: list[str]) -> None:
    with path.open("w", newline="", encoding="utf-8") as f:
        w = csv.DictWriter(f, fieldnames=header)
        w.writeheader()
        w.writerows(rows)


def read_rows(path: Path) -> list[dict[str, str]]:
    with path.open(newline="", encoding="utf-8") as f:
        return list(csv.DictReader(f))


RAW_HEADERS = {
    CAMPAIGNS_FILE: ["campaign_id", "name", "model", "target_version", "status"],
    RESULTS_FILE: ["vehicle_id", "campaign_id", "result", "failure_reason", "finished_at", "reported_at"],
    VEHICLES_FILE: ["vehicle_id", "model", "current_version"],
}


def save_raw(raw_dir: Path, tables: dict[str, list[dict[str, str]]], stats: dict[int, dict | None], source: dict) -> None:
    # 같은 결과 폴더를 다시 쓸 때 이전 실행(DB·API)의 원자료가 섞이지 않게 비운다
    shutil.rmtree(raw_dir, ignore_errors=True)
    raw_dir.mkdir(parents=True)
    for name, rows in tables.items():
        write_rows(raw_dir / name, rows, RAW_HEADERS[name])
    # 서버에 없는 캠페인(404)도 null 로 남겨 다시 돌릴 때 같은 결과가 나오게 한다
    for cid, data in stats.items():
        (raw_dir / f"stats-{cid}.json").write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    (raw_dir / SOURCE_FILE).write_text(json.dumps(source, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def load_raw(raw_dir: Path) -> tuple[dict[str, list[dict[str, str]]], dict[int, dict | None]]:
    tables = {name: read_rows(raw_dir / name) for name in RAW_HEADERS if (raw_dir / name).exists()}
    stats = {int(p.stem.removeprefix("stats-")): json.loads(p.read_text(encoding="utf-8")) for p in raw_dir.glob("stats-*.json")}
    return tables, stats


# --- 서버 통계 API 읽기 -------------------------------------------------------


def fetch_stats(api_url: str, token: str, campaign_ids: list[int]) -> dict[int, dict | None]:
    """캠페인 진행 현황(GET /api/v1/admin/campaigns/{id}/stats)의 data 를 읽는다. 없는 캠페인은 None 이다."""
    out: dict[int, dict | None] = {}
    for cid in campaign_ids:
        req = urllib.request.Request(
            f"{api_url.rstrip('/')}/api/v1/admin/campaigns/{cid}/stats",
            headers={"Authorization": f"Bearer {token}", "Accept": "application/json"},
        )
        try:
            with urllib.request.urlopen(req, timeout=30) as resp:
                out[cid] = json.load(resp)["data"]
        except urllib.error.HTTPError as e:
            if e.code != 404:
                raise RuntimeError(f"캠페인 {cid} 통계 조회 실패: HTTP {e.code} {e.read()[:200]!r}") from e
            out[cid] = None
    return out


# --- 대조 ---------------------------------------------------------------------


@dataclass
class Row:
    agent: AgentResult
    model: str
    server: dict[str, str] | None
    target_version: str
    current_version: str
    status: str


def classify(agent: list[AgentResult], tables: dict[str, list[dict[str, str]]]) -> tuple[list[Row], int, list[int]]:
    """차량 결과마다 서버 기록과 맞춰 분류한다.

    돌려주는 값: 건별 행, 서버에만 있는 결과 수(차량 CSV 에 있는 차량만), 서버에 없는 캠페인 ID.
    """
    campaigns = {int(c["campaign_id"]): c for c in tables[CAMPAIGNS_FILE]}
    vehicles = {v["vehicle_id"]: v for v in tables[VEHICLES_FILE]}
    server = {(r["vehicle_id"], int(r["campaign_id"])): r for r in tables[RESULTS_FILE]}

    rows = []
    for a in agent:
        s = server.get((a.vehicle_id, a.campaign_id))
        vehicle = vehicles.get(a.vehicle_id, {})
        campaign = campaigns.get(a.campaign_id, {})
        target = campaign.get("target_version", "")
        current = vehicle.get("current_version", "")
        if s is None:
            status = LOST
        elif (s["result"], s["failure_reason"]) != (a.result, a.failure_reason):
            status = RESULT_MISMATCH
        elif a.result == "SUCCEEDED" and target and current != target:
            status = VERSION_MISMATCH
        else:
            status = MATCHED
        rows.append(Row(a, vehicle.get("model", "") or campaign.get("model", ""), s, target, current, status))

    reported = {(a.vehicle_id, a.campaign_id) for a in agent}
    agent_vehicles = {a.vehicle_id for a in agent}
    server_only = sum(1 for k in server if k not in reported and k[0] in agent_vehicles)
    missing = sorted({a.campaign_id for a in agent} - set(campaigns))
    return rows, server_only, missing


# --- 결과물 -------------------------------------------------------------------

ROWS_HEADER = [
    "vehicle_id", "model", "campaign_id", "status",
    "agent_result", "agent_failure_reason", "agent_finished_at",
    "server_result", "server_failure_reason", "server_finished_at",
    "target_version", "current_version",
]


def rows_csv(rows: list[Row]) -> str:
    b = io.StringIO()
    w = csv.writer(b, lineterminator="\n")
    w.writerow(ROWS_HEADER)
    for r in rows:
        s = r.server or {}
        w.writerow([
            r.agent.vehicle_id, r.model, r.agent.campaign_id, r.status,
            r.agent.result, r.agent.failure_reason, r.agent.finished_at,
            s.get("result", ""), s.get("failure_reason", ""), s.get("finished_at", ""),
            r.target_version, r.current_version,
        ])
    return b.getvalue()


def db_section(rows: list[Row], server_only: int, missing: list[int]) -> list[str]:
    statuses = list(STATUS_LABELS)
    counts: dict[tuple[str, int], Counter] = {}
    for r in rows:
        counts.setdefault((r.model or "-", r.agent.campaign_id), Counter())[r.status] += 1
    total = Counter(r.status for r in rows)

    out = ["## 건별 대조 (서버 DB)", ""]
    out += [f"**유실 {total[LOST]}건**, 결과가 다름 {total[RESULT_MISMATCH]}건, 버전이 다름 {total[VERSION_MISMATCH]}건 (차량 보고 {len(rows)}건)", ""]
    if missing:
        out += [f"> 서버에 없는 캠페인: {', '.join(map(str, missing))}. 캠페인을 지우면 결과도 함께 지워지므로 이 캠페인의 차량 결과는 모두 유실로 센다.", ""]
    out += ["| 차종 | 캠페인 | 차량 보고 | " + " | ".join(STATUS_LABELS[s] for s in statuses) + " |"]
    out += ["| --- | --- | --- | " + " | ".join("---" for _ in statuses) + " |"]
    for (model, campaign), c in sorted(counts.items()):
        out += [f"| {model} | {campaign} | {sum(c.values())} | " + " | ".join(str(c[s]) for s in statuses) + " |"]
    out += [f"| 합계 | | {len(rows)} | " + " | ".join(str(total[s]) for s in statuses) + " |", ""]
    out += [
        f"서버에만 있는 결과(차량 CSV 에 있는 차량, 고른 범위 밖 포함): {server_only}건",
        "",
        "버전이 다름: 차량과 서버가 모두 성공으로 기록했지만 서버의 차량 현재 버전이 캠페인 목표 버전과 다르다."
        " 뒤이은 캠페인으로 버전이 다시 바뀐 차량도 여기에 든다.",
        "",
    ]
    return out


def api_section(agent: list[AgentResult], stats: dict[int, dict | None]) -> list[str]:
    """캠페인마다 차량이 보고한 성공·실패 수와 통계 API 의 총계를 견준다."""
    reported: dict[int, Counter] = {}
    for a in agent:
        reported.setdefault(a.campaign_id, Counter())[a.result] += 1
    rows, lost_total = [], 0
    for cid, c in sorted(reported.items()):
        s = stats.get(cid)
        if s is None:
            lost = c["SUCCEEDED"] + c["FAILED"]
            rows.append(f"| {cid} | {c['SUCCEEDED']} | - | {c['FAILED']} | - | - | {lost} (서버에 캠페인 없음) |")
        else:
            lost = max(0, c["SUCCEEDED"] - s["succeeded"]) + max(0, c["FAILED"] - s["failed"])
            rows.append(f"| {cid} | {c['SUCCEEDED']} | {s['succeeded']} | {c['FAILED']} | {s['failed']} | {s['inProgress']} | {lost} |")
        lost_total += lost
    return [
        "## 캠페인 총계 대조 (통계 API)", "",
        f"**유실(추정) {lost_total}건**", "",
        "| 캠페인 | 차량 성공 | 서버 성공 | 차량 실패 | 서버 실패 | 서버 진행 중 | 유실(추정) |",
        "| --- | --- | --- | --- | --- | --- | --- |",
        *rows, "",
        "통계 API 는 캠페인 전체의 총계만 준다. 서버 총계에 차량 CSV 밖 차량(다른 묶음, --from·--to 범위 밖)의 결과가"
        " 섞이면 유실이 적게 나오고, 결과가 다름·버전이 다름은 알 수 없다. 건별 대조는 서버 DB 로 한다.",
        "",
    ]


def summary_md(run_id: str, scope: list[str], sections: list[list[str]]) -> str:
    out = [f"# 업데이트 유실 집계: {run_id}", ""]
    out += [f"- {s}" for s in scope]
    out.append("")
    for section in sections:
        out += section
    return "\n".join(out)


# --- 실행 ---------------------------------------------------------------------


def parse_args(argv: list[str] | None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description="차량 결과 CSV 와 서버 기록을 맞춰 업데이트 유실·불일치를 센다.")
    p.add_argument("--run-id", required=True, help="시험 구분값. 결과 폴더 이름이 된다")
    p.add_argument("--agent-csv", required=True, type=Path, help="관리 앱 결과 요약이 저장한 CSV")
    p.add_argument("--campaign", type=int, action="append", default=[], help="대조할 캠페인 ID (여러 번 줄 수 있다)")
    p.add_argument("--from", dest="start", type=parse_time, help="차량 결과 완료 시각 하한(포함), ISO8601")
    p.add_argument("--to", dest="end", type=parse_time, help="차량 결과 완료 시각 상한(제외), ISO8601")
    p.add_argument("--api-url", help="DB 대신 캠페인 통계 API 로 총계만 견준다 (예: http://192.168.100.102:30080). 토큰은 ADMIN_TOKEN 환경 변수")
    p.add_argument("--from-raw", type=Path, help="서버에 붙지 않고 전에 저장한 server/ 폴더로 다시 돌린다")
    p.add_argument("--out", type=Path, help="결과 폴더 (기본: ha/runs/<run-id>)")
    args = p.parse_args(argv)
    if not args.campaign and not (args.start or args.end):
        p.error("--campaign 또는 --from·--to 로 범위를 정해 주십시오")
    if args.api_url and args.from_raw:
        p.error("--api-url 과 --from-raw 는 함께 쓸 수 없습니다")
    if args.api_url and not os.environ.get("ADMIN_TOKEN"):
        p.error("--api-url 을 쓰려면 ADMIN_TOKEN 환경 변수에 관리자 토큰을 넣어 주십시오")
    if args.out is None:
        args.out = Path(__file__).resolve().parent / "runs" / args.run_id
    return args


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    agent = read_agent_csv(args.agent_csv, set(args.campaign), args.start, args.end)
    if not agent:
        print("범위 안의 차량 결과가 없습니다", file=sys.stderr)
        return 1
    campaign_ids = sorted({a.campaign_id for a in agent})
    vehicle_ids = sorted({a.vehicle_id for a in agent})

    raw_dir = args.out / "server"
    now = datetime.now().astimezone().isoformat(timespec="seconds")
    fetched = {"fetched_at": now, "campaign_ids": campaign_ids}
    if args.from_raw:
        # 원자료에 없는 캠페인을 "서버에 없는 캠페인"으로 세지 않게, 원자료를 읽을 때 조회한 캠페인 안에서만 다시 돌린다
        saved = args.from_raw / SOURCE_FILE
        fetched_ids = json.loads(saved.read_text(encoding="utf-8")).get("campaign_ids") if saved.exists() else None
        if fetched_ids is not None and (extra := sorted(set(campaign_ids) - set(fetched_ids))):
            print(f"원자료에 조회하지 않은 캠페인이 있습니다: {', '.join(map(str, extra))}", file=sys.stderr)
            return 1
        if args.from_raw.resolve() != raw_dir.resolve():
            shutil.rmtree(raw_dir, ignore_errors=True)
            shutil.copytree(args.from_raw, raw_dir)
        source = "원자료 " + str(args.from_raw)
    elif args.api_url:
        stats = fetch_stats(args.api_url, os.environ["ADMIN_TOKEN"], campaign_ids)
        save_raw(raw_dir, {}, stats, {"api_url": args.api_url, **fetched})
        source = f"캠페인 통계 API {args.api_url} (server/ 에 저장)"
    else:
        host, name = db_target()
        save_raw(raw_dir, fetch_db(campaign_ids, vehicle_ids), {}, {"db_host": host, "db_name": name, **fetched})
        source = "서버 DB (server/ 에 저장)"
    tables, stats = load_raw(raw_dir)

    scope = [
        f"차량 결과: `{args.agent_csv}`",
        "범위: " + ", ".join(filter(None, [
            f"캠페인 {', '.join(map(str, args.campaign))}" if args.campaign else "",
            f"{args.start.isoformat() if args.start else '처음'} ~ {args.end.isoformat() if args.end else '끝'}" if (args.start or args.end) else "",
        ])),
        f"서버 기록: {source}",
        f"만든 시각: {now}",
    ]
    sections = []
    args.out.mkdir(parents=True, exist_ok=True)
    if RESULTS_FILE in tables:
        rows, server_only, missing = classify(agent, tables)
        (args.out / "updates.csv").write_text(rows_csv(rows), encoding="utf-8")
        sections.append(db_section(rows, server_only, missing))
    else:
        (args.out / "updates.csv").unlink(missing_ok=True)  # 이전 DB 실행의 건별 결과가 남지 않게 한다
    if stats:
        sections.append(api_section(agent, stats))
    if not sections:
        print(f"서버 원자료가 없습니다: {raw_dir}", file=sys.stderr)
        return 1
    summary = summary_md(args.run_id, scope, sections)
    (args.out / "summary.md").write_text(summary, encoding="utf-8")
    print(summary)
    print(f"결과 폴더: {args.out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
