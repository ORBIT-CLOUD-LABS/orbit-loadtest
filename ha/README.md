# 장애 시험 집계 (ha)

장애 시험 합격 기준을 확인하는 스크립트다. Python 3.10 이상 표준 라이브러리만 쓴다.

## 업데이트 유실 집계 (`update_loss.py`)

합격 기준 "업데이트 결과 유실 0건"을 확인한다. 차량이 보고한 결과(관리 앱 결과 요약 CSV)와 서버에 기록된 결과(DB `update_result`)를 차량·캠페인마다 맞춰 본다.

| 분류 | 뜻 |
| --- | --- |
| 서버에 있음 | 서버에 같은 결과(성공·실패, 실패 사유)가 있다 |
| 서버에 없음(유실) | 차량은 결과를 보고했는데 서버에 기록이 없다 |
| 결과가 다름 | 서버의 결과나 실패 사유가 차량과 다르다 |
| 버전이 다름 | 둘 다 성공인데 서버의 차량 현재 버전이 캠페인 목표 버전과 다르다. 뒤이은 캠페인으로 버전이 다시 바뀐 차량도 여기에 든다 |

### 준비

- **차량 결과 CSV**: 관리 앱에서 시험한 묶음(또는 캠페인)의 결과 요약을 저장하면 Markdown 옆에 같은 이름의 `.csv` 가 생긴다. 한 줄이 업데이트 한 건이다(`vehicle_id`, `campaign_id`, `result`, `failure_reason`, `finished_at` 등). 같은 차량·캠페인이 여러 줄이면 `finished_at` 이 가장 늦은 줄을 쓴다(서버도 차량·캠페인마다 한 건을 덮어쓴다).
- **캠페인을 지우지 않는다**: 캠페인을 지우면 서버 결과도 함께 지워져 집계할 수 없다. 시험 중에는 캠페인을 비활성으로 끝낸다. 서버에 없는 캠페인은 요약에 따로 적고, 그 캠페인의 차량 결과는 모두 유실로 센다.
- **DB 접속**: `k6/scripts/cleanup.sh` 와 같다. `JUMP_HOST`(기본 `orbit-astra`, 빈 값이면 직접) 를 거쳐 `REMOTE_USER@DB_HOST`(기본 `orbit@192.168.100.106`) 에 ssh 로 들어가 `sudo mysql` 로 `DB_NAME`(기본 `vehicle`) 을 읽는다. 읽기(SELECT)만 한다. 이 기본값은 DB가 astra VM이던 Phase 1 것이다. 지금 DB는 RDS라 이 접속으로는 읽지 못한다. 아래 `--api-url`로 총계를 견주거나, 실행 서버 판정 보고서의 유실 집계를 본다(같은 통계 API를 쓴다).

### 실행

```bash
# 캠페인으로 범위를 정한다 (여러 번 줄 수 있다)
python3 ha/update_loss.py --run-id 20261214-ha --agent-csv ~/Downloads/묶음-20261214-150405.csv --campaign 31

# 차량 결과 완료 시각으로 범위를 정한다 (--from 포함, --to 제외, ISO8601, 시간대가 없으면 이 컴퓨터 시간대)
python3 ha/update_loss.py --run-id 20261214-ha --agent-csv results.csv --from 2026-12-14T14:00 --to 2026-12-14T16:00

# 저장해 둔 서버 원자료로 다시 돌린다 (DB 에 붙지 않는다)
python3 ha/update_loss.py --run-id 20261214-ha-again --agent-csv results.csv --campaign 31 --from-raw ha/runs/20261214-ha/server

# DB 에 붙을 수 없으면 캠페인 통계 API 로 총계만 견준다. 토큰은 환경 변수로만 받는다
ADMIN_TOKEN=... python3 ha/update_loss.py --run-id 20261214-ha --agent-csv results.csv --campaign 31 --api-url https://ota.orbit-labs.space
```

`--campaign` 이나 `--from`·`--to` 중 하나는 꼭 준다. 둘 다 주면 둘 다 맞는 결과만 센다.

### 결과물

`ha/runs/<run-id>/` (`--out` 으로 바꿀 수 있다, git 에 올리지 않는다)

| 파일 | 내용 |
| --- | --- |
| `summary.md` | 유실·불일치 합계와 차종·캠페인별 표. 터미널에도 출력한다 |
| `updates.csv` | 차량 결과 한 건마다 분류(`matched`, `lost`, `result_mismatch`, `version_mismatch`)와 차량·서버 값 (DB 로 읽었을 때만) |
| `server/` | 서버에서 읽은 원자료. `campaigns.csv`, `update_results.csv`, `vehicles.csv`(DB) 또는 `stats-<캠페인>.json`(API), 읽은 곳·시각을 적은 `source.json`. `--from-raw` 로 다시 돌릴 때 쓴다 |

결과 판정은 orbit 레포의 시험 결과 문서에 옮겨 적는다.

### 통계 API 로 볼 때의 한계

`GET /api/v1/admin/campaigns/{id}/stats` 는 캠페인 전체의 성공·실패·진행 중 차량 수만 준다. 스크립트는 차량이 보고한 성공·실패 수에서 서버 수를 빼 유실을 추정한다.

- 서버 총계에 차량 CSV 밖 차량(다른 묶음, `--from`·`--to` 범위 밖)의 결과가 섞이면 유실이 적게 나온다.
- 결과가 다름·버전이 다름은 알 수 없다.

건별 확인이 필요하면 DB 로 읽는다.

### 테스트

```bash
python3 -m unittest discover -s ha
```
