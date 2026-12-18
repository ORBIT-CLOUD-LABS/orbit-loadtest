# 분석 계정 Claude Code (#108)

io 분석 계정(`orbit-analysis`)이 회차 결과를 분석할 때 쓰는 Claude Code 지침과 설정이다. 설치 스크립트(`deploy/io/install.sh --analysis`)가 분석 계정 홈에 root 소유 0644로 두고, 설치본을 `/usr/local/share/orbit-analysis/`(root)에도 둔다. 분석 계정은 `~/.claude` 폴더 주인이라 파일을 바꿔 넣을 수 있으므로, 분석 실행기가 부를 때마다 설치본과 대조해 다르면 부르지 않는다. 분석 계정 권한·폴더는 [io 준비](../docs/io-setup.md#분석-계정과-조회-래퍼-orbit-analysis-orbit-query).

| 파일 | io 위치 | 내용 |
| --- | --- | --- |
| `CLAUDE.md` | `/home/orbit-analysis/.claude/CLAUDE.md` | 분석 지침: 읽을 것(보고서, 패널 사진 목록, Grafana 쿼리 목록, 로그 검색 예, `orbit-query` 사용법), 쓸 것(분석 문서·장애 검증 기록지·요약·계획·요청 형식), 하지 않을 것. 절차 "회차 분석"과 "복구 고르기" |
| `settings.json` | `/home/orbit-analysis/.claude/settings.json` | 권한: 조회 래퍼 명령과 분석 쓰기 폴더 쓰기만 허용, 나머지는 묻지 않고 거부(`dontAsk`). 웹 요청·자격증명 읽기 거부. 텔레메트리·자동 업데이트 끔 |

## 부르는 길

```text
orbit-runserver ──요청 한 줄──▶ /run/orbit-analysis.sock (orbit-runserver만 붙음)
                                   │ systemd가 붙을 때마다 띄움
                                   ▼
                     orbit-analysis@.service (User=orbit-analysis)
                     /usr/local/bin/orbit-analysis → claude -p (정한 인자·제한 시간)
                                   │ stream-json 기록 + 끝 줄
orbit-runserver ◀──────────────────┘ analysis-log/<RUN_ID>-<일>-<회>.jsonl에 남기고 도구 사용 검사
```

- 실행 서버는 `NoNewPrivileges=true`라 sudo로 분석 계정이 될 수 없다. 실행 서버 계정만 붙는 소켓(`app/init/orbit-analysis.socket`, 0600)과 분석 계정 유닛(`app/init/orbit-analysis@.service`)으로 부른다. 실행 서버가 할 수 있는 것은 요청 한 줄(일, RUN_ID, 작업 번호, 복구 상황)을 보내는 것뿐이고, 명령·인자·제한 시간은 유닛과 `app/cmd/orbit-analysis`에 고정이다.
- `claude -p --output-format stream-json --verbose --permission-mode dontAsk --setting-sources user --max-turns <N>`. 작업 폴더는 `/var/lib/orbit-runserver/analysis/<RUN_ID>/`이고, 설정은 사용자 설정(이 `settings.json`)만 읽는다.
- 제한 시간: 회차 분석 30분, 복구 고르기 10분(`orbit-analysis`가 Claude 프로세스 그룹을 끝냄), 유닛 `RuntimeMaxSec=40min`. 실행 서버가 연결을 끊어도(재시작 등) 바로 끝낸다. 실패하거나 결과 파일 검사에 걸리면 실행 서버가 10초 쉰 뒤 한 번 더 부르고, 그 전에 실패한 회가 새로 쓴 계획·목록 추가 요청은 `rejected/`로 옮긴다.
- 실행 서버는 기록의 도구 사용을 다시 본다(`internal/analysis` `Transcript.Violations`). 권한 설정이 막은 시도는 빼고, 실행된 것 가운데 조회 래퍼 밖 `Bash`, 쓰기 폴더 밖 `Write`·`Edit`, 그 밖의 도구가 하나라도 있으면 그 분석을 버리고 상시 시험을 멈춘다(다시 부르지 않음). 기록은 분석 계정이 쓰지 못하는 `/var/lib/orbit-runserver/analysis-log/`에 남는다.

## 사람이 볼 때

같은 계정으로 tmux에서 띄워도 된다. 설정이 같아 허용 밖 도구는 묻지 않고 거부된다.

```bash
sudo -iu orbit-analysis
tmux new -s analysis
claude
```

## 바꿀 때

- 쓰기 폴더를 바꾸면 `settings.json`의 `Edit` 허용, `app/internal/analysis` `Dirs`(검사), `deploy/io/io-step.sh` `ANALYSIS_DIRS`를 함께 바꾼다. `go test ./internal/analysis`가 `settings.json`과 `Dirs`가 맞는지 본다.
- 분석 문서 절·요약 필드를 바꾸면 `CLAUDE.md`와 `app/internal/analysis/result.go`를 함께 바꾼다.
- 기록지 양식은 팀 공통 "장애 검증 부하테스트 기록지 양식"을 `CLAUDE.md` "`record.md`" 절에 옮긴 것이다(분석 계정은 `~/.claude` 밖 파일을 읽지 못해 지침 안에 둔다). 양식이 바뀌면 그 절을 고치고, 절 제목이 바뀌면 `result.go` `RecordSections`도 바꾼다.
- 기록지 사진의 패널·구간을 바꾸려면 `app/internal/panelshot`을 고친다. 대시보드 패널 id는 orbit-infrastructure lgtm 대시보드 JSON과 같아야 한다.
- 다시 설치: `./deploy/io/install.sh <io>`(한 번 `--analysis`로 설치했으면 다음부터는 없어도 갱신).
