# 부하 시험 관리 앱

io에서 차량 에이전트(`orbit-vehicle-agent`)를 차량마다 Docker 컨테이너 하나로 띄우고, Mac에서 띄우기·현황·로그·정리·장애 주입을 한다.
대규모 서버 부하는 k6(`../k6`)로 따로 준다.

## 구성

```
Mac 앱 (Go + Wails)
  └ ssh orbit@io.orbit-labs.space (키 접속) ─▶ io
       ├ 네트워크 fleet-0, fleet-1 … (172.30.x.0/22, 1,000대씩)
       ├ 볼륨 orbit-lt-<차량ID>  (/data, 상태 파일 state.json)
       ├ 컨테이너 <차량ID>       (--env-file /etc/orbit-loadtest/agent.env)
       └ 타이머 orbit-lt-timer-<묶음> (유지 시간이 지나면 묶음을 멈춤)
Mac 앱 ─▶ Grafana API (시험 구간 annotation)
```

- 앱은 io에 따로 서버를 두지 않는다. 모든 조작은 SSH로 `docker` 명령을 부른다. 연결 하나를 2분 동안 다시 쓴다(`~/.ssh/orbit-loadtest-*`).
- 앱이 만든 Docker 객체에는 `orbit.loadtest=1` 라벨이 붙고, 앱은 이 라벨이 붙은 것만 다룬다.
- io 준비는 [../docs/io-setup.md](../docs/io-setup.md).

## 차량 ID

`mmdd-차수-제목-NNNN` (예: `1207-1-LoadTest-0001`).

- `mmdd`: 띄운 날짜(KST)
- 차수: 그날 몇 번째 묶음인지. io에 남아 있는 묶음을 보고 앱이 올린다. 지운 묶음의 차수는 다시 쓰일 수 있다.
- 제목: 영문·숫자 1~24자. 에이전트가 ID에 영문·숫자·하이픈만 받고, 하이픈은 구분자라서다.
- `NNNN`: 묶음 안 번호. 9,999대를 넘으면 자리 수가 늘어난다.

## 기능

| 탭 | 하는 일 |
| --- | --- |
| 띄우기 | 제목, 대수, agent 버전(GHCR 태그), 차종·HW·지역·공장 분포(%), 시작 버전, 체크인 주기, 위치 모드, 띄우는 속도(초당 N대), 단계(1~10단계로 나눠 띄우고 단계 사이에 io CPU 부하가 기준 이하이고 그 묶음에 재시작 중인 차량이 없을 때까지, 최대 5분 대기), 띄우기 중단, 유지 시간, 메모리·CPU 상한. 프리셋으로 저장·불러오기 |
| 현황 | 묶음별 상태·버전·성공·실패·실패 이유·재시작, 차량 표(차종·HW·지역·공장, 가동 시간, 상태 유지 시간(다운로드·설치 10분 이상 주의·30분 이상 위험 표시), 업데이트 끝난 뒤 지난 시간, 거르기(묶음·상태·컨테이너·차종·실패·재시작 있음), ID 찾기, 열 눌러 정렬, 쪽 나누기 100~1,000줄, 행 눌러 고르기·Shift로 범위 고르기, 거른 차량 모두·번호 범위·앞/뒤/무작위 N대 고르기), io CPU·메모리·디스크·유선 네트워크(켜진 유선 NIC만, 링크 속도 기준)·CPU 온도. 묶음·차량 멈추기, 켜기, 지우기, 결과 요약 |
| 로그 | 차량 한 대 실시간 로그, 묶음 전체 경고·오류 모아 보기 |
| 장애 주입 | 대상(고른 차량, 묶음 무작위 %, 묶음의 특정 상태 차량)에 지연·손실·대역 제한(tc netem), 네트워크 끊기·다시 붙이기, 강제 종료 뒤 N초 후 다시 켜기. 자동 풀기는 io에서 `nohup`으로 돌아 앱을 닫아도 풀린다. 시나리오 7개(모바일망, 1Mbps, 패킷 손실, 터널, 다운로드 중 끊김, 설치 중 전원 꺼짐, 대량 재부팅) |
| 설정 | io SSH 호스트, Grafana 주소·토큰(키체인), OTA 서버 주소·관리자 토큰(키체인), 이미지, 결과 저장 폴더, Vault 주소·CA(펌웨어 서명), 시험용 펌웨어 만들기·서명 |

- **체크인 주기**: 에이전트는 서버가 체크인 응답에 준 `nextCheckInSeconds`를 따른다. 앱의 값은 서버가 주지 않거나 체크인이 실패했을 때만 쓰인다.
- **멈추기와 지우기**: 멈추기는 컨테이너만 멈추고 상태 볼륨을 남긴다. 다시 켜면 이전 상태에서 이어진다. 유지 시간이 끝날 때도 멈추기다. 지우기는 컨테이너와 볼륨을 50대씩 나눠 지우고(진행을 화면에 표시) 다 지운 뒤, OTA 관리자 토큰이 키체인에 있으면 그 차량들을 서버 DB에서도 지운다(`DELETE /api/v1/admin/vehicles/{id}`, 동시에 8개). 서버 삭제는 업데이트 결과·이벤트도 함께 지워 캠페인 집계가 바뀌고 되돌릴 수 없다. 컨테이너를 먼저 지우는 것은 지운 차량이 다시 체크인·등록하지 않게 하려는 것이다. 토큰이 없으면 서버 차량은 남는다.
- **결과 요약**: `설정 > 결과 저장 폴더`에 `<묶음>-<작성 시각>.md`, `.csv`를 쓴다(누를 때마다 새 파일). Markdown에는 업데이트 구간과 그 구간의 Grafana 링크, 조건, 결과, 단계별(전체·다운로드·설치) 소요 시간, Edge별·캠페인별 성공률, 분당 완료 수, 실패 이유와 실패한 업데이트, 재시작한 차량, io 자원이 들어간다. 소요 시간은 에이전트 로그의 `state changed`(→ `DOWNLOADING`, → `INSTALLING`)와 `update finished`로 잰다. CSV는 업데이트 한 건이 한 줄이다.
- **Grafana 구간**: 위쪽 `구간 시작`을 누르면 이름을 받아 지금 시각에 `loadtest` 태그 annotation을 남기고, 버튼이 `● 구간 마감 <경과 시간>`으로 바뀐다. 누르면 끝을 그 시각으로 바꿔 구간이 된다. 띄우기·멈추기·지우기는 구간을 만들거나 바꾸지 않는다. 열린 구간은 앱 설정 폴더의 `annotation.json`에 남아 앱을 껐다 켜도 이어서 마감할 수 있다. 토큰은 Grafana 서비스 계정(Editor, annotation 쓰기)에서 만든다.
- **유선 네트워크**: io의 `/sys/class/net`에서 실제 장치이고 무선이 아니며 켜진 NIC(io는 `enp0s31f6`)만 센다. USB 무선, `tailscale0`, Docker 가상 장치는 빼며, 100% 기준은 그 NIC의 링크 속도(모르면 1Gbps)다.
- **펌웨어 만들기**: 설정에서 차종·버전(쉼표로 여러 개)·크기(1~2,048MB)·저장 폴더를 정하고 `만들기`를 누르면 `<차종>-<버전>.bin`을 모든 짝으로 만들고 같은 폴더에 `firmware.csv`(차종, 버전, 파일, 크기, sha256, 키 버전, 서명)를 쓴다. 기본 폴더는 `~/Downloads/orbit-firmware`다. 내용은 차종·버전·크기로 정해지는 의사 난수라 같은 옵션이면 sha256이 같고, 0으로 채우지 않아 압축으로 전송량이 줄지 않는다. 서버 등록은 하지 않는다.
- **펌웨어 서명**: `Vault로 서명`을 켜면(기본) 파일마다 Vault Transit `transit/sign/firmware-signing`(ed25519)으로 서명한다. 서명 대상은 서버와 같은 다섯 줄 `orbit-firmware-v1`, 차종, 버전, sha256, 크기(바이트)이고, Vault가 준 `vault:v1:<base64>`를 키 버전 `v1`과 서명 `<base64>`로 나눠 표와 CSV에 넣는다. 받은 공개 키(`transit/keys/firmware-signing`)로 서명을 한 번 확인한 것만 넣는다. 로그인은 orbit-infrastructure의 `scripts/orbit-ssh-setup.sh`가 만든 것을 그대로 쓴다: `~/.orbit/vault-token`이 살아 있으면 그 토큰, 아니면 키체인 `orbit-github-pat`의 GitHub PAT로 로그인하고 새 토큰을 같은 파일에 둔다. Vault 주소(기본 `https://vault.orbit-labs.space:8200`)와 CA 파일(기본 `~/.orbit/vault-ca.crt`)은 설정에서 바꾼다. Tailscale이 연결돼 있어야 하고, GitHub `orbit` 팀의 `firmware-sign` 정책이 있어야 한다. 서명이 실패하면 그 파일에서 멈추고 그때까지 만든 목록을 CSV에 남긴다.
- **현황 갱신**: 기본 30초, 최소 5초. 현황 위쪽에서도 바꿀 수 있다. 현황 한 번에 io의 모든 차량 컨테이너를 훑으므로 수천 대에서 짧으면 io dockerd가 CPU를 다 쓴다. 상태 파일은 볼륨 폴더를 읽기 전용으로 붙인 `docker:29-cli` 컨테이너 하나로 한 번에 읽는다.

## 쓰기

### 내려받기

GitHub Release `app-v<버전>`의 `orbit-loadtest-mac.dmg`를 열고 앱을 `Applications`로 끌어 놓는다.
서명하지 않은 앱이라 처음 한 번은 아래를 실행하거나, Finder에서 우클릭 → 열기로 연다.

```bash
xattr -dr com.apple.quarantine "/Applications/ORBIT Load Test.app"
```

### 업데이트

앱은 켤 때와 6시간마다 GitHub Release에서 가장 높은 `app-v<x.y.z>`를 확인한다. 새 버전이 있으면 사이드바 아래에 **업데이트** 버튼이 뜬다. 누르면 dmg를 받아 지금 앱(`.app`)을 바꾸고 다시 연다. 띄운 차량은 io에서 계속 돈다. 사이드바 아래 버전 글자를 누르면 바로 다시 확인한다.

- 앱 버전은 `app-v` 태그 빌드 때 `-ldflags "-X main.version=<x.y.z>"`로 넣는다. 직접 빌드한 앱은 `dev`로 표시된다.
- dmg로 설치한 `.app`에서만 업데이트한다(`wails dev`에서는 실패로 알린다).
- 이 버튼은 이 변경이 들어간 버전부터 있다. 그 전 버전에서는 dmg로 한 번 직접 설치한다.

### 처음 설정

1. Mac 키를 io `orbit` 계정에 등록한다(`ssh-copy-id orbit@io.orbit-labs.space`). `ssh -o BatchMode=yes orbit@io.orbit-labs.space true`가 비밀번호 없이 끝나야 한다.
2. 앱 `설정`에서 SSH 호스트(기본 `orbit@io.orbit-labs.space`)를 보고 `io 연결 확인`을 누른다. Docker 버전과 `env-ok`가 나오면 된다.
3. `설정`의 기본 차량 분포에 캠페인을 만들 차종·HW·지역·공장을 넣고 저장한다.
4. Grafana 구간 표시를 쓰려면 토큰을 넣고 `키체인에 저장`을 누른다.
5. 지우기 때 서버 차량도 지우려면 OTA 관리자 토큰(Vault `secret/orbit/k3s/orbit-server`의 `ADMIN_TOKEN`)을 넣고 `키체인에 저장`을 누른다.

### 기본값

- 띄우기 화면은 제목·대수·유지 시간·agent 버전·차량 분포만 보이고, 나머지는 `고급 설정`에 기본값으로 들어 있다.
- agent 버전을 비우면 GHCR에 올라간 가장 높은 `x.y.z` 태그를 쓴다.
- 위도·경도를 비우면 차량을 번호 순서대로 서울·대전·부산 근처(약 5km 안)에 나눠 둔다. 캠페인 대시보드 지도에 보이고 Edge 선택도 나뉜다(`route`·`roam` 모드는 제외).
- `roam` 모드(agent 1.1.0 이상)는 차량 ID로 정한 남한 육지 안 무작위 지점에서 출발해 `roam 속도`(기본 90km/h)로 돌아다닌다. 위도·경도는 쓰지 않는다.
- 마지막에 띄운 값(`~/Library/Application Support/orbit-loadtest/last.json`)이 다음 실행 때 채워진다. `기본값으로`는 앱 기본값과 설정의 기본 차량 분포로 되돌린다.
- 앱 안 `사용법` 탭에 쓰는 순서가 있다.

## 개발

```bash
cd app
go test ./internal/...
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.1
wails dev     # 개발 실행
wails build   # build/bin/ 에 .app
```

- 화면은 `frontend/dist`의 HTML·JS·CSS 그대로다(npm 빌드 없음). Go 메서드는 `window.go.main.App.<이름>`으로 부른다.
- `app-v<버전>` 태그를 push하면 `.github/workflows/app.yml`이 macOS 러너에서 빌드해 Release에 올린다.
