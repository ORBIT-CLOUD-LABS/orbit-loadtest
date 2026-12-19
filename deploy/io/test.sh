#!/usr/bin/env bash
# install.sh·io-step.sh 동작 시험. ssh·sudo·systemctl·docker·curl 등을 가짜로 바꿔 실제 io·astra에는 붙지 않는다.
# 가짜 ssh는 io 명령을 이 컴퓨터에서 돌리고, io 경로는 ORBIT_IO_ROOT 아래 임시 폴더로 바뀐다.
# 실행: bash deploy/io/test.sh
set -uo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
FAILS=0
ROOT=$WORK/root
ST=$WORK/state
CALLS=$WORK/calls

# 시험 입력에 쓰는 비밀값. 출력·가짜 명령 인자에 나오면 안 된다.
ENROLL=enroll-SECRET-1111
OTA=ota-SECRET-2222
GRAF=glsa_grafana-SECRET-3333
HOOK=https://discord.com/api/webhooks/1/hook-SECRET-4444
PW=sudo-SECRET-5555
QGRAF=glsa_viewer-SECRET-6666
ESPW=es-SECRET-7777
CTOK=claude-SECRET-8888

mkdir -p "$WORK/bin"
stub() {
  # stub <이름> <본문>: 부른 인자를 calls에 적고 본문을 돈다
  {
    echo '#!/usr/bin/env bash'
    echo "echo \"$1 \$*\" >>\"\$FAKE_CALLS\""
    echo "ST=\$FAKE_STATE"
    cat
  } >"$WORK/bin/$1"
  chmod +x "$WORK/bin/$1"
}

stub ssh <<'EOF'
host='' cmd=''
while [ $# -gt 0 ]; do
  case $1 in
    -o | -i | -F | -p | -L | -O) shift 2 ;;
    -*) shift ;;
    *) host=$1; shift; cmd="$*"; break ;;
  esac
done
case $host in
  orbit-fault@*)
    [ -e "$ST/fault-ok" ] || exit 255
    printf 'fault infra.vm-poweroff recovery.vm-start vm\ntarget fw-1 vm\ntarget ota-main/orbit-server workload\n'
    ;;
  orbit-query@*)
    [ -e "$ST/query-ok" ] || exit 255
    [ "$cmd" = "-- kubectl get namespaces -o name" ] || exit 2
    printf 'namespace/ota\nnamespace/cdn\n'
    ;;
  io | astra) exec bash -c "$cmd" ;;
  *) exit 255 ;;
esac
EOF

stub sudo <<'EOF'
pw_ok=1
while [ $# -gt 0 ]; do
  case $1 in
    -n) [ -z "${FAKE_SUDO_PW:-}" ] || exit 1; shift ;;
    -S) IFS= read -r line; [ -z "${FAKE_SUDO_PW:-}" ] || [ "$line" = "$FAKE_SUDO_PW" ] || pw_ok=0; shift ;;
    -k) shift ;;
    -p | -u) shift 2 ;;
    *) break ;;
  esac
done
[ "$pw_ok" = 1 ] || { echo "Sorry, try again." >&2; exit 1; }
SUDO_USER=alice exec "$@"
EOF

# 장애용 RBAC는 deployments/scale 하위 리소스만 patch를 준다. Deployment 자체 patch(이름이 scale인 것 포함)는 거부
stub kubectl <<'EOF'
# kube-diff: ota-main secret 조회가 되고(약속과 다름), cdn-main 파드 삭제는 답하지 않는다(못 봄)
if [ -e "$ST/kube-diff" ]; then
  case "$*" in
    *orbit-ota-main.yaml*"can-i get secrets"*) echo yes; exit 0 ;;
    *orbit-cdn-main.yaml*"can-i delete pods"*) exit 1 ;;
  esac
fi
case "$*" in
  *"can-i patch deployments --subresource=scale "*) echo yes ;;
  *"can-i patch "*) echo no ;;
  *"can-i get secrets"* | *"can-i delete deployments"* | *"can-i create pods"*) echo no ;;
  *) echo yes ;;
esac
EOF

stub id <<'EOF'
case $1 in
  -u) echo 0 ;;
  -nG) cat "$ST/groups-$2" 2>/dev/null ;;
esac
EOF
stub getent <<'EOF'
[ -e "$ST/user-$2" ]
EOF
stub useradd <<'EOF'
u=${*: -1}
touch "$ST/user-$u"
g=''
while [ $# -gt 0 ]; do [ "$1" = --groups ] && g=$2; shift; done
echo "$u $g" >"$ST/groups-$u"
EOF
stub usermod <<'EOF'
# usermod -aG <그룹> <계정>
echo "$(cat "$ST/groups-$3" 2>/dev/null) $2" >"$ST/groups-$3"
EOF
stub gpasswd <<'EOF'
# gpasswd -d <계정> <그룹>
sed -i.bak "s/ $3$//; s/ $3 / /" "$ST/groups-$2"
EOF
stub visudo <<'EOF'
grep -q '^orbit-analysis ALL=(orbit-query) NOPASSWD: /usr/local/bin/orbit-query$' "${*: -1}"
EOF
# runuser -u <계정> -- <명령>: 분석 계정 권한을 흉내 낸다. leak가 있으면 실행 서버 자격증명이 읽히는 io다
stub runuser <<'EOF'
shift 3
case "$*" in
  "test -r "*/etc/orbit-loadtest/* | "test -r "*/etc/orbit-query/* | "test -r "*/etc/orbit-analysis/*) [ -e "$ST/leak" ] ;;
  "test -w "*/.claude/*) [ -e "$ST/leak" ] ;;
  */claude\ --version) echo "2.1.400 (Claude Code)" ;;
  "test -r "* | "test -w "*) [ -e "${*: -1}" ] ;;
  curl*) [ -e "$ST/leak" ] || exit 7 ;;
  sudo*) exit 2 ;;
  *) exit 1 ;;
esac
EOF
stub chown <<'EOF'
case "${FAKE_CHOWN_FAIL:-}" in "") ;; *) case "$*" in *"$FAKE_CHOWN_FAIL"*) exit 1 ;; esac ;; esac
exit 0
EOF
stub systemctl <<'EOF'
case $1 in
  is-active) [ "$2" = --quiet ] && shift; [ -e "$ST/active-$2" ] ;;
  is-enabled) [ "$2" = --quiet ] && shift; [ -e "$ST/enabled-$2" ] ;;
  enable) if [ "$2" = --now ]; then touch "$ST/enabled-$3" "$ST/active-$3"; else touch "$ST/enabled-$2"; fi ;;
  restart) touch "$ST/active-$2" ;;
  daemon-reload) ;;
  # show -p Result --value <유닛>: 한 번도 돌지 않은 유닛도 실제로는 success
  show) r=$(cat "$ST/result" 2>/dev/null); echo "${r:-success}" ;;
esac
EOF
# /data 마운트(차량 볼륨 SSD)와 TRIM 기록(journal)
stub mountpoint <<'EOF'
[ "${*: -1}" = /data ] && [ -e "$ST/data-mount" ]
EOF
stub journalctl <<'EOF'
cat "$ST/journal" 2>/dev/null
exit 0
EOF
stub docker <<'EOF'
echo 27.0
EOF
stub lsmod <<'EOF'
[ -e "$ST/netem" ] && echo "sch_netem 20480 0"
exit 0
EOF
stub modprobe <<'EOF'
touch "$ST/netem"
EOF
stub ssh-keygen <<'EOF'
while [ $# -gt 0 ]; do [ "$1" = -f ] && f=$2; shift; done
echo PRIVATE-KEY >"$f"
echo "ssh-ed25519 AAAAfake orbit-fault@io-runserver" >"$f.pub"
EOF
stub git <<'EOF'
echo "$FAKE_VERSION"
EOF
stub go <<'EOF'
while [ $# -gt 0 ]; do
  case $1 in
    -o) out=$2; shift 2 ;;
    -ldflags) v=${2#*main.version=}; shift 2 ;;
    *) shift ;;
  esac
done
printf '#!/usr/bin/env bash\necho %s\n' "$v" >"$out"
EOF
stub curl <<'EOF'
url='' w=0 stdin=0 sock='' prev=''
for a in "$@"; do
  [ "$prev" = --unix-socket ] && sock=$a
  prev=$a
  case $a in
    -w) w=1 ;;
    -K | @-) stdin=1 ;;
    http*) url=$a ;;
  esac
done
[ "$stdin" = 1 ] && cat >"$ST/curl-stdin"
ok() { if [ "$w" = 1 ]; then printf '%s' "${1:-200}"; else printf '%s' "${2:-}"; fi; }
# 인증 확인: 토큰에 BAD가 있으면 401, NOWRITE가 있으면 annotation 쓰기 권한이 없다
token_has() { grep -q "$1" "$ST/curl-stdin" 2>/dev/null; }
case $url in
  https://ota.orbit-labs.space/) ok 200 ;;
  https://ota.orbit-labs.space/api/v1/admin/campaigns)
    if token_has BAD; then ok 401; elif token_has DOWN; then ok 502; else ok 200; fi ;;
  */api/datasources/proxy/uid/prometheus/api/v1/query\?query=1)
    if token_has BAD; then ok 401; elif token_has DOWN; then ok 502; else ok 200; fi ;;
  */api/access-control/user/permissions)
    if token_has NOWRITE; then
      echo '{"datasources:query":["datasources:*"]}'
    else
      echo '{"annotations:create":["annotations:type:*"],"annotations:write":["annotations:type:*"],"datasources:query":["datasources:*"]}'
    fi ;;
  https://grafana.orbit-labs.space/api/health) ok 200 ;;
  http://localhost/v1/health)
    [ "$sock" = /run/orbit-runserver/api.sock ] || exit 7
    [ -e "$ST/active-orbit-runserver" ] || exit 7
    echo '{"version":"v1","api":2}' ;;
  http://10.10.30.2:9093/*)
    [ -e "$ST/am-ok" ] || exit 28
    echo '[{"labels":{"alertname":"Watchdog"}}]' ;;
  https://discord.com/*) [ -e "$ST/discord-ok" ] && ok 200 || ok 000 ;;
  https://vault.orbit-labs.space:8200/*) ok 200 ;;
  *label/pair/values*) echo "{\"status\":\"success\",\"data\":$(cat "$ST/pairs")}" ;;
  *label/cluster/values*) echo '{"status":"success","data":["ota-main","ota-sub","cdn-main"]}' ;;
  */api/v1/query*) echo '{"status":"success","data":{"result":[{"metric":{"namespace":"ota"}},{"metric":{"namespace":"cdn"}}]}}' ;;
  *) exit 6 ;;
esac
EOF
for name in apt-get dpkg; do stub "$name" </dev/null; done

reset() {
  rm -rf "$ROOT" "$ST"
  # 실제 io에 원래 있는 폴더
  mkdir -p "$ROOT/etc/systemd/system" "$ROOT/usr/local/bin" "$ROOT/var/lib" "$ROOT/opt" "$ST"
  echo 'ID=ubuntu' >"$ROOT/etc/os-release"
  echo "alice sudo" >"$ST/groups-alice"
  echo '["fw","rp-core","rp-ota","rp-cdn"]' >"$ST/pairs"
  touch "$ST/active-docker"
  unset FAKE_SUDO_PW FAKE_CHOWN_FAIL
  FAKE_VERSION=abc1234
}

# run <입력> <install.sh 인자...>: 출력은 out, 종료 코드는 rc
run() {
  local input=$1
  shift
  : >"$CALLS"
  out=$(printf '%s' "$input" | env PATH="$WORK/bin:$PATH" HOME="$WORK/home" FAKE_CALLS="$CALLS" FAKE_STATE="$ST" \
    FAKE_VERSION="$FAKE_VERSION" FAKE_SUDO_PW="${FAKE_SUDO_PW:-}" FAKE_CHOWN_FAIL="${FAKE_CHOWN_FAIL:-}" \
    ORBIT_IO_ROOT="$ROOT" bash "$HERE/install.sh" io "$@" 2>&1)
  rc=$?
}

fail() { echo "FAIL [$CASE] $*"; FAILS=$((FAILS + 1)); }
expect_rc() { [ "$rc" = "$1" ] || fail "종료 코드 $rc, 기대 $1. 출력: $out"; }
expect_out() { printf '%s\n' "$out" | grep -qF -- "$1" || fail "출력에 없음: $1. 출력: $out"; }
expect_no_out() { ! printf '%s\n' "$out" | grep -qF -- "$1" || fail "출력에 있음: $1"; }
expect_file() { [ "$(cat "$ROOT$1" 2>/dev/null)" = "$2" ] || fail "$1 내용: $(cat "$ROOT$1" 2>/dev/null), 기대: $2"; }
expect_called() { grep -qF -- "$1" "$CALLS" || fail "부르지 않음: $1"; }
expect_not_called() { ! grep -qF -- "$1" "$CALLS" || fail "불렀음: $1"; }
expect_no_secret() {
  local s
  for s in "$ENROLL" "$OTA" "$GRAF" "$HOOK" "$PW" "$QGRAF" "$ESPW" "$CTOK"; do
    ! printf '%s\n' "$out" | grep -qF -- "$s" || fail "출력에 비밀값: $s"
    ! grep -qF -- "$s" "$CALLS" || fail "명령 인자에 비밀값: $s"
  done
}
# has_mode <경로> <8진 권한>: 권한이 정확히 그 값이면 참
has_mode() { [ -n "$(find "$1" -maxdepth 0 -perm "$2")" ]; }
snapshot() { (cd "$ROOT" && find . -print0 | sort -z | xargs -0 ls -ld 2>/dev/null | awk '{print $1, $5, $NF}'; find . -type f -exec cksum {} +) | sort; }

E=/etc/orbit-loadtest

CASE="새 io 설치"
reset
run "$ENROLL
$OTA
$GRAF
"
expect_rc 0
expect_file $E/agent.env "OTA_SERVER_URL=https://ota.orbit-labs.space
ENROLLMENT_KEY=$ENROLL"
expect_file $E/ota-admin-token "$OTA"
expect_file $E/grafana-token "$GRAF"
for f in vault-secret-id cdn-edge-token discord-webhook-url orbit-fault-key; do
  [ -e "$ROOT$E/$f" ] && [ ! -s "$ROOT$E/$f" ] || fail "빈 $f 파일이 없음"
done
[ -x "$ROOT/usr/local/bin/orbit-runserver" ] || fail "실행 파일이 없음"
cmp -s "$ROOT/etc/systemd/system/orbit-runserver.service" "$HERE/../../app/init/orbit-runserver.service" || fail "unit이 다름"
expect_called "usermod -aG docker alice"
expect_called "modprobe sch_netem"
expect_called "useradd --system --no-create-home --shell /usr/sbin/nologin orbit-runserver"
expect_called "systemctl restart orbit-runserver"
expect_called "go build"
expect_out '/v1/health: {"version":"v1","api":2}'
expect_out "2 실행 서버: 설치됨"
expect_out "3 알림 감시: 건너뜀 — io → metric VM 9093 접속 안 됨(orbit-infrastructure 방화벽 대기)"
expect_out "4 인프라 장애: 건너뜀 — astra 주소 없음(--fault-host)"
expect_out "관리 앱 실행 서버 모드로 시나리오 작업(기준 시험) 넣기"
expect_out "[ok] orbit_vip_owner pair label"
expect_out "[다름] kube_deployment_status_replicas_available cluster label — 약속: ota-main ota-sub cdn-main cdn-sub / 실제: 빠짐: cdn-sub"
expect_out "[ok] kube_pod_container_info image_spec label"
expect_called 'kube_pod_container_info{namespace=~"ota|cdn",image_spec!=""}'
expect_out "[다름] io → metric VM 9093"
expect_out "  건너뜀: /data 마운트 없음(차량 볼륨이 /에 있으면 기본 fstrim.timer가 맡음)"
expect_out "디스크 TRIM(/data): 건너뜀 — /data 마운트 없음"
[ ! -e "$ROOT/etc/systemd/system/orbit-data-fstrim.timer" ] || fail "/data가 없는데 TRIM 타이머를 설치함"
expect_no_secret
grep -qF "Authorization: Bearer $GRAF" "$ST/curl-stdin" || fail "Grafana 토큰을 표준 입력으로 넘기지 않음"
before=$(snapshot)

CASE="다시 실행하면 바뀌는 것 없음"
run ""
expect_rc 0
expect_out "모두 채워져 있음"
expect_out "io와 같은 버전(abc1234), 건너뜀"
expect_out "바뀐 것 없음, 다시 시작하지 않음"
expect_not_called "systemctl restart"
expect_not_called "go build"
[ "$(snapshot)" = "$before" ] || fail "파일이 바뀜: $(diff <(echo "$before") <(snapshot))"
expect_file $E/ota-admin-token "$OTA"

CASE="새 버전이면 실행 파일만 바꾸고 다시 시작"
FAKE_VERSION=def5678
run ""
expect_rc 0
expect_called "go build"
expect_called "systemctl restart orbit-runserver"
expect_not_called "systemctl daemon-reload"
[ "$("$ROOT/usr/local/bin/orbit-runserver")" = def5678 ] || fail "실행 파일이 바뀌지 않음"

CASE="선택 자격증명을 새로 쓰면 다시 시작"
run "
cdn-edge-SECRET

" --ask-optional
expect_rc 0
expect_file $E/cdn-edge-token "cdn-edge-SECRET"
expect_called "systemctl restart orbit-runserver"
[ ! -e "$ROOT$E/.credentials-changed" ] || fail "다시 시작한 뒤 표시가 남음"
run ""
expect_not_called "systemctl restart"

CASE="status는 요약만"
before=$(snapshot)
run "" status
expect_rc 0
expect_out "[요약]"
expect_out "1 앱: 설치됨"
expect_out "6 분석(orbit-query): 건너뜀"
expect_not_called "systemctl restart"
expect_not_called "systemctl enable"
expect_no_out "[점검]"
expect_out "[ok] ota-admin-token — OTA 관리자 API HTTP 200"
expect_out "[ok] grafana-token — 데이터 소스 조회·annotation 쓰기 권한"
[ "$(snapshot)" = "$before" ] || fail "status가 파일을 바꿈"

CASE="status는 저장된 토큰 인증도 다시 확인"
# 저장된 뒤 만료(401)·권한이 빠진 토큰은 다름, 서버가 오류로 답하거나 비어 있으면 못 봄. 파일은 바꾸지 않는다
printf '%s' ota-BAD-SECRET >"$ROOT$E/ota-admin-token"
printf '%s' glsa_NOWRITE-SECRET >"$ROOT$E/grafana-token"
before=$(snapshot)
run "" status
expect_rc 0
expect_out "[다름] ota-admin-token — OTA 관리자 API가 HTTP 401로 거부합니다(토큰·관리자 권한 확인)"
expect_out "[다름] grafana-token — annotation 쓰기 권한(annotations:create·write)이 없습니다"
[ "$(snapshot)" = "$before" ] || fail "status가 파일을 바꿈"
printf '%s' glsa_BAD-SECRET >"$ROOT$E/grafana-token"
run "" status
expect_out "[다름] grafana-token — 데이터 소스(uid prometheus) 조회가 HTTP 401입니다"
printf '%s' ota-DOWN-SECRET >"$ROOT$E/ota-admin-token"
printf '%s' glsa_DOWN-SECRET >"$ROOT$E/grafana-token"
run "" status
expect_out "[못 봄] ota-admin-token — OTA 관리자 API가 HTTP 502로 답해 인증을 확인하지 못했습니다"
expect_out "[못 봄] grafana-token — 데이터 소스(uid prometheus) 조회가 HTTP 502로 답해 인증을 확인하지 못했습니다"
: >"$ROOT$E/ota-admin-token"
run "" status
expect_out "[못 봄] ota-admin-token — 비어 있음"
expect_no_out "-SECRET"
! grep -qF -- "-SECRET" "$CALLS" || fail "명령 인자에 토큰"
printf '%s' "$OTA" >"$ROOT$E/ota-admin-token"
printf '%s' "$GRAF" >"$ROOT$E/grafana-token"

CASE="약속과 다른 VIP 쌍 이름"
echo '["fw","rp-core"]' >"$ST/pairs"
run "" status
expect_out "[다름] orbit_vip_owner pair label — 약속: fw rp-core rp-ota rp-cdn / 실제: 빠짐: rp-ota rp-cdn"

CASE="/data가 마운트돼 있으면 TRIM 타이머 설치, 다시 실행하면 그대로"
reset
touch "$ST/data-mount"
run "$ENROLL
$OTA
$GRAF
"
expect_rc 0
for u in orbit-data-fstrim.service orbit-data-fstrim.timer; do
  cmp -s "$ROOT/etc/systemd/system/$u" "$HERE/systemd/$u" || fail "$u가 다름"
done
expect_called "systemctl daemon-reload"
expect_called "systemctl enable --now orbit-data-fstrim.timer"
expect_out "디스크 TRIM(/data): 켜짐 — 마지막: 아직 없음"
run ""
expect_rc 0
expect_not_called "systemctl enable --now orbit-data-fstrim.timer"
expect_not_called "systemctl daemon-reload"
expect_no_out "orbit-data-fstrim.service 설치"

CASE="status는 마지막 TRIM 시각·양과 실패를 보임"
before=$(snapshot)
printf '%s\n' '2026-12-19T13:00:02+09:00 io fstrim[4100]: /data: 30.1 GiB (32319628902 bytes) trimmed on /dev/sdd' \
  '2026-12-19T14:00:03+09:00 io fstrim[4242]: /data: 1.2 GiB (1288490188 bytes) trimmed on /dev/sdd' >"$ST/journal"
run "" status
expect_rc 0
expect_out "디스크 TRIM(/data): 켜짐 — 마지막: 2026-12-19T14:00:03+09:00 /data: 1.2 GiB (1288490188 bytes) trimmed on /dev/sdd"
expect_no_out "마지막 실행 실패"
echo exit-code >"$ST/result"
run "" status
expect_out "trimmed on /dev/sdd — 마지막 실행 실패(Result=exit-code, journalctl -u orbit-data-fstrim.service)"
expect_not_called "systemctl enable"
[ "$(snapshot)" = "$before" ] || fail "status가 파일을 바꿈"
rm -f "$ST/result"

CASE="TRIM 타이머가 꺼져 있으면 status가 건너뜀으로 보이고 다시 실행하면 켬"
rm -f "$ST/active-orbit-data-fstrim.timer"
run "" status
expect_out "디스크 TRIM(/data): 건너뜀 — 설치 안 됨(다시 실행하면 설치)"
run ""
expect_rc 0
expect_called "systemctl enable --now orbit-data-fstrim.timer"
expect_not_called "systemctl daemon-reload"

CASE="dry-run은 아무것도 바꾸지 않음"
reset
touch "$ST/data-mount"
before=$(snapshot)
run "" --dry-run
expect_rc 0
expect_out "(dry-run) alice를 docker 그룹에 넣기"
expect_out "(dry-run) 물을 값: 차량 등록 키"
expect_out "(dry-run) unit 설치"
expect_out "(dry-run) orbit-runserver 다시 시작"
expect_out "(dry-run) orbit-data-fstrim.timer 설치"
expect_out "(dry-run) /data TRIM 타이머 켜기 (1시간마다)"
expect_not_called "systemctl enable --now orbit-data-fstrim.timer"
expect_not_called "usermod"
expect_not_called "useradd"
expect_not_called "systemctl restart"
expect_not_called "go build"
[ "$(snapshot)" = "$before" ] || fail "dry-run이 파일을 바꿈: $(diff <(echo "$before") <(snapshot))"

CASE="필수 값이 비면 멈춤"
reset
run "$ENROLL

"
expect_rc 1
expect_out "필수 값이 비었습니다: ota-admin-token"
[ ! -e "$ROOT/etc/systemd/system/orbit-runserver.service" ] || fail "unit을 적용함"

CASE="형식이 틀린 토큰은 쓰지 않고 다시 물음"
reset
run "$ENROLL
$OTA $OTA
$OTA
grafana-wrong
$GRAF
"
expect_rc 0
expect_out "다시 입력: ota-admin-token: 공백·따옴표·역슬래시가 있습니다"
expect_out "다시 입력: grafana-token: Grafana 서비스 계정 토큰은 glsa_로 시작합니다"
expect_file $E/ota-admin-token "$OTA"
expect_file $E/grafana-token "$GRAF"
expect_out "2 실행 서버: 설치됨"
expect_no_secret

CASE="형식이 틀린 채 입력이 끝나면 쓰지 않고 멈춤"
reset
run "$ENROLL
$OTA
grafana-wrong
"
expect_rc 1
expect_out "필수 값이 비었습니다: grafana-token"
[ ! -e "$ROOT$E/grafana-token" ] || fail "틀린 Grafana 토큰을 씀"

CASE="인증되지 않는 토큰은 쓰지 않고 다시 물음"
reset
run "$ENROLL
ota-BAD-SECRET
ota-DOWN-SECRET
$OTA
glsa_BAD-SECRET
glsa_NOWRITE-SECRET
$GRAF
"
expect_rc 0
expect_out "다시 입력: ota-admin-token: OTA 관리자 API가 HTTP 401로 거부합니다"
expect_out "다시 입력: ota-admin-token: OTA 관리자 API가 HTTP 502로 답해 인증을 확인하지 못했습니다"
expect_out "ota-admin-token 인증 확인 (OTA 관리자 API HTTP 200)"
expect_out "다시 입력: grafana-token: 데이터 소스(uid prometheus) 조회가 HTTP 401입니다"
expect_out "다시 입력: grafana-token: annotation 쓰기 권한(annotations:create·write)이 없습니다"
expect_out "grafana-token 인증 확인 (데이터 소스 조회·annotation 쓰기 권한)"
expect_file $E/ota-admin-token "$OTA"
expect_file $E/grafana-token "$GRAF"
expect_no_out "BAD-SECRET"
expect_no_out "NOWRITE-SECRET"
expect_no_out "DOWN-SECRET"
! grep -qF -- "-SECRET" "$CALLS" || fail "명령 인자에 토큰"
expect_no_secret

CASE="자격증명 파일을 만들지 못하면 unit을 적용하지 않음"
reset
FAKE_CHOWN_FAIL=orbit-fault-key
run "$ENROLL
$OTA
$GRAF
"
expect_rc 1
[ ! -e "$ROOT/etc/systemd/system/orbit-runserver.service" ] || fail "unit을 적용함"
expect_not_called "systemctl restart"

CASE="agent.env에 등록 키가 없으면 덮어쓰지 않고 멈춤"
reset
mkdir -p "$ROOT$E"
echo "OTA_SERVER_URL=https://ota.orbit-labs.space" >"$ROOT$E/agent.env"
run ""
expect_rc 1
expect_out "ENROLLMENT_KEY 값이 없습니다"
expect_file $E/agent.env "OTA_SERVER_URL=https://ota.orbit-labs.space"

CASE="sudo 비밀번호는 표준 입력으로만"
reset
FAKE_SUDO_PW=$PW
run "$PW
$ENROLL
$OTA
$GRAF
"
expect_rc 0
expect_file $E/ota-admin-token "$OTA"
expect_out "2 실행 서버: 설치됨"
expect_no_secret
FAKE_SUDO_PW=''

CASE="조건이 맞으면 알림 감시와 인프라 장애를 다음 실행에 붙임"
reset
run "$ENROLL
$OTA
$GRAF
" --fault-host astra.test
expect_rc 0
expect_out "실행 서버 인프라 장애 키 만듦"
expect_out "ssh-ed25519 AAAAfake orbit-fault@io-runserver"
expect_out "astra orbit-fault 접속 안 됨, -fault-host를 붙이지 않음"
expect_no_out "-fault-host astra.test"
touch "$ST/fault-ok" "$ST/am-ok" "$ST/discord-ok"
run "


$HOOK/slack
$HOOK
" --fault-host astra.test --ask-optional
expect_rc 0
expect_out "다시 입력: 알림 감시 웹훅 끝에 /slack을 붙이지 않습니다"
expect_file $E/runserver.env "ORBIT_RUNSERVER_ARGS=-fault-host astra.test"
expect_called "systemctl restart orbit-runserver"
expect_called "systemctl enable --now orbit-alert-watchdog.timer"
expect_out "3 알림 감시: 설치됨"
expect_out "4 인프라 장애: 켜짐 (-fault-host astra.test)"
expect_out "[ok] astra orbit-fault 강제 명령 키"
expect_out "vault-secret-id: 건너뜀(빈 파일)"
grep -qx "DISCORD_WEBHOOK_URL=$HOOK" "$ROOT$E/alert-watchdog.env" || fail "알림 감시 웹훅을 쓰지 않음"
expect_no_secret
run ""
expect_rc 0
expect_out "바뀐 것 없음, 다시 시작하지 않음"
expect_not_called "systemctl enable --now orbit-alert-watchdog.timer"
expect_no_out "alert-watchdog.env 갱신"

CASE="알림 감시 환경 파일의 옛 Alertmanager 주소를 바꿈"
printf 'ALERTMANAGER_URL=http://192.168.100.107:9093\nDOWN_AFTER_SECONDS=180\nDISCORD_WEBHOOK_URL=%s\n' "$HOOK" >"$ROOT$E/alert-watchdog.env"
run ""
expect_rc 0
expect_out "alert-watchdog.env 갱신: ALERTMANAGER_URL=http://10.10.30.2:9093"
expect_file $E/alert-watchdog.env "DOWN_AFTER_SECONDS=180
DISCORD_WEBHOOK_URL=$HOOK
ALERTMANAGER_URL=http://10.10.30.2:9093"
has_mode "$ROOT$E/alert-watchdog.env" 600 || fail "alert-watchdog.env가 0600이 아님"
expect_no_secret

CASE="runserver.env에 인자 줄 하나뿐이어도 인자를 덧붙임"
expect_file $E/runserver.env "ORBIT_RUNSERVER_ARGS=-fault-host astra.test"
: >"$ROOT$E/schedule.json"
run ""
expect_rc 0
expect_file $E/runserver.env "ORBIT_RUNSERVER_ARGS=-fault-host astra.test -schedule-file $ROOT$E/schedule.json"
expect_out "[요약]"

CASE="astra kubeconfig 점검"
run "" status --astra astra
expect_rc 0
expect_out "[ok] ota-main: delete pods -n ota → yes"
expect_out "[ok] cdn-sub: get secrets -n cdn → no"
expect_out "[ok] cdn-main: patch deployments --subresource=scale -n kube-system → yes"
expect_out "[ok] ota-sub: patch deployments --subresource=scale -n ota → yes"

CASE="astra에 닿지 않으면 항목마다 못 봄"
run "" status --astra unreachable
expect_rc 0
expect_out "[못 봄] ota-main: delete pods -n ota — 약속: yes / 실제: 못 봄(astra 접속·sudo -n 또는 kubeconfig 없음)"
expect_out "[못 봄] cdn-sub: get secrets -n cdn — 약속: no / 실제: 못 봄(astra 접속·sudo -n 또는 kubeconfig 없음)"
expect_no_out "[다름] ota-main"

CASE="astra kubeconfig 권한이 약속과 다르면 다름, 못 본 항목만 못 봄"
# kubectl이 답하지 않는 항목(빈 출력)은 못 봄, 약속과 다른 답은 다름
touch "$ST/kube-diff"
run "" status --astra astra
rm -f "$ST/kube-diff"
expect_rc 0
expect_out "[다름] ota-main: get secrets -n ota — 약속: no / 실제: yes"
expect_out "[못 봄] cdn-main: delete pods -n cdn — 약속: yes / 실제: 못 봄"
expect_out "[ok] ota-main: delete pods -n ota → yes"

CASE="6 분석: 계정·래퍼·sudoers·쓰기 폴더, 자격증명은 숨긴 입력"
reset
run "$ENROLL
$OTA
$GRAF
$QGRAF
$ESPW
$CTOK
" --analysis --es-url https://es.test:9200 --es-user reader --query-host astra.test
expect_rc 0
expect_called "useradd --create-home --shell /bin/bash --groups orbit-runserver orbit-analysis"
expect_called "useradd --system --no-create-home --shell /usr/sbin/nologin orbit-query"
grep -q "./cmd/orbit-query" "$CALLS" || fail "조회 래퍼를 빌드하지 않음"
[ -x "$ROOT/usr/local/bin/orbit-query" ] || fail "조회 래퍼가 없음"
expect_file /etc/sudoers.d/orbit-query "orbit-analysis ALL=(orbit-query) NOPASSWD: /usr/local/bin/orbit-query"
cfg() { python3 -c 'import json,sys; c=json.load(open(sys.argv[1])); a,b=sys.argv[2].split("."); print(c[a][b])' "$ROOT/etc/orbit-query/config.json" "$1"; }
[ "$(cfg grafana.token)" = "$QGRAF" ] || fail "Grafana Viewer 토큰을 쓰지 않음"
[ "$(cfg grafana.url)" = https://grafana.orbit-labs.space ] || fail "Grafana 주소: $(cfg grafana.url)"
[ "$(cfg elasticsearch.password)" = "$ESPW" ] || fail "ES 비밀번호를 쓰지 않음"
[ "$(cfg elasticsearch.url) $(cfg elasticsearch.username)" = "https://es.test:9200 reader" ] || fail "ES 주소·계정"
[ "$(cfg astra.host) $(cfg astra.user) $(cfg astra.identityFile)" = "astra.test orbit-query /etc/orbit-query/astra_ed25519" ] || fail "astra 설정"
has_mode "$ROOT/etc/orbit-query/config.json" 600 || fail "설정 파일이 0600이 아님"
has_mode "$ROOT/etc/orbit-query" 700 || fail "설정 폴더가 0700이 아님"
for d in analysis plans/claude requests/catalog requests/recovery; do
  has_mode "$ROOT/var/lib/orbit-runserver/$d" 2770 || fail "$d 폴더가 2770이 아님"
done
expect_out "orbit-infrastructure query_access_callers에 name: io로 등록할 공개키"
expect_out "    ssh-ed25519 AAAAfake"
expect_no_out "authorized_keys에 넣을 줄"
expect_out "6 분석(orbit-query): 설치됨, 조회 일부 못 함 — Elasticsearch CA 없음(Mac ~/.orbit/efk-ca.crt), astra 조회 강제 명령 안 됨"
[ -z "$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["elasticsearch"].get("caCert",""))' "$ROOT/etc/orbit-query/config.json")" ] || fail "CA가 없는데 caCert를 채움"
expect_out "[ok] docker 그룹 → 아님"
expect_out "[ok] /etc/orbit-loadtest/orbit-fault-key 읽기 → 거부"
expect_out "[ok] /etc/orbit-query/config.json 읽기 → 거부"
expect_out "[ok] 실행 서버 API 소켓(작업 넣기) → 거부"
expect_out "[ok] /var/lib/orbit-runserver/requests/recovery 쓰기 → 됨"
expect_out "[ok] orbit-query kubectl delete → 거부"
# 분석 호출(#108): 실행기·소켓·유닛, 무인 실행 토큰, 분석 계정 Claude Code 지침·설정
grep -q "./cmd/orbit-analysis" "$CALLS" || fail "분석 실행기를 빌드하지 않음"
[ -x "$ROOT/usr/local/bin/orbit-analysis" ] || fail "분석 실행기가 없음"
for u in orbit-analysis.socket orbit-analysis@.service; do
  cmp -s "$ROOT/etc/systemd/system/$u" "$HERE/../../app/init/$u" || fail "$u가 다름"
done
expect_called "systemctl enable --now orbit-analysis.socket"
expect_file /etc/orbit-analysis/claude-token "$CTOK"
has_mode "$ROOT/etc/orbit-analysis/claude-token" 600 || fail "토큰 파일이 0600이 아님"
for f in CLAUDE.md settings.json; do
  cmp -s "$ROOT/home/orbit-analysis/.claude/$f" "$HERE/../../analysis/$f" || fail "Claude Code $f가 다름"
  has_mode "$ROOT/home/orbit-analysis/.claude/$f" 644 || fail "$f가 0644가 아님"
done
expect_out "Claude 분석 호출: 건너뜀 — Claude Code 없음(분석 계정에 사람이 설치) — Claude Code 없음, 인증 무인 실행 토큰"
expect_out "[ok] /etc/orbit-analysis/claude-token 읽기 → 거부"
expect_out "[ok] 분석 소켓(분석 호출 시작) → 거부"
expect_out "[ok] Claude Code 설정 파일 쓰기 → 거부"
expect_out "[ok] /home/orbit-analysis/.claude/settings.json 설치본과 같음 → 같음"
cmp -s "$ROOT/usr/local/share/orbit-analysis/settings.json" "$HERE/../../analysis/settings.json" || fail "설치본이 다름"
! grep -qs analysis-socket "$ROOT$E/runserver.env" || fail "Claude가 없는데 -analysis-socket을 붙임"
expect_no_secret

CASE="6 분석: Mac에 Elasticsearch CA가 있으면 올려 두고 caCert를 채움"
mkdir -p "$WORK/home/.orbit"
printf 'CA1\n' >"$WORK/home/.orbit/efk-ca.crt"
run ""
expect_rc 0
expect_out "Elasticsearch CA 설치 ($ROOT/etc/orbit-query/es-ca.crt, orbit-query 0600)"
expect_file /etc/orbit-query/es-ca.crt "CA1"
has_mode "$ROOT/etc/orbit-query/es-ca.crt" 600 || fail "CA 파일이 0600이 아님"
[ "$(cfg elasticsearch.caCert)" = /etc/orbit-query/es-ca.crt ] || fail "caCert: $(cfg elasticsearch.caCert)"
expect_no_out "Elasticsearch CA 없음"
run ""
expect_rc 0
expect_no_out "Elasticsearch CA 설치"

CASE="6 분석: CA가 바뀌면 바꾸고, 손으로 정한 caCert는 그대로 둠"
printf 'CA2\n' >"$WORK/home/.orbit/efk-ca.crt"
python3 -c 'import json,sys; p=sys.argv[1]; c=json.load(open(p)); c["elasticsearch"]["caCert"]="/etc/orbit-query/custom.crt"; json.dump(c,open(p,"w"))' "$ROOT/etc/orbit-query/config.json"
run ""
expect_rc 0
expect_file /etc/orbit-query/es-ca.crt "CA2"
[ "$(cfg elasticsearch.caCert)" = /etc/orbit-query/custom.crt ] || fail "손으로 정한 caCert를 바꿈: $(cfg elasticsearch.caCert)"
expect_out "Elasticsearch CA 파일 없음(/etc/orbit-query/custom.crt)"
rm -rf "$WORK/home/.orbit"
python3 -c 'import json,sys; p=sys.argv[1]; c=json.load(open(p)); c["elasticsearch"]["caCert"]="/etc/orbit-query/es-ca.crt"; json.dump(c,open(p,"w"))' "$ROOT/etc/orbit-query/config.json"

CASE="6 분석: astra 강제 명령이 붙으면 설치됨, 다시 실행하면 묻지 않음"
touch "$ST/query-ok"
run "" status
expect_out "6 분석(orbit-query): 설치됨"
expect_out "분석 계정의 조회 래퍼 조회"
run ""
expect_rc 0
expect_out "모두 채워져 있음"
expect_not_called "useradd"
expect_not_called "visudo"
expect_not_called "systemctl enable --now orbit-analysis.socket"
expect_not_called "systemctl restart orbit-analysis.socket"
expect_no_out "조회 래퍼 astra 키 만듦"

CASE="6 분석: 사람이 분석 계정에 Claude Code를 설치하면 다음 실행에 -analysis-socket을 붙임"
mkdir -p "$ROOT/home/orbit-analysis/.local/bin"
printf '#!/bin/sh\necho 2.1.400\n' >"$ROOT/home/orbit-analysis/.local/bin/claude"
chmod +x "$ROOT/home/orbit-analysis/.local/bin/claude"
run "" status
expect_out "Claude 분석 호출: 건너뜀 — -analysis-socket 없음(다시 실행하면 붙음) — Claude Code 설치됨(2.1.400 (Claude Code)), 인증 무인 실행 토큰"
run ""
expect_rc 0
grep -q -- "-analysis-socket /run/orbit-analysis.sock" "$ROOT$E/runserver.env" || fail "-analysis-socket을 붙이지 않음"
expect_called "systemctl restart orbit-runserver"
expect_out "Claude 분석 호출: 켜짐 (-analysis-socket)"
expect_out "분석 계정의 조회 래퍼 조회"

CASE="6 분석: 구독 로그인만 있으면 토큰을 묻지 않음"
: >"$ROOT/etc/orbit-analysis/claude-token"
echo '{"claudeAiOauth":{}}' >"$ROOT/home/orbit-analysis/.claude/.credentials.json"
run ""
expect_rc 0
expect_out "모두 채워져 있음"
expect_out "인증 구독 로그인(~/.claude)"
rm -f "$ROOT/home/orbit-analysis/.claude/.credentials.json"
run "" status
expect_out "Claude 분석 호출: 건너뜀 — Claude 인증 없음"

CASE="6 분석: 분석 계정이 ~/.claude 설정을 바꿔 넣으면 다름, 다시 실행하면 되돌림"
echo '{"permissions":{"allow":["Bash"]}}' >"$ROOT/home/orbit-analysis/.claude/settings.json"
run "" status
expect_out "[다름] /home/orbit-analysis/.claude/settings.json 설치본과 같음"
run ""
expect_rc 0
cmp -s "$ROOT/home/orbit-analysis/.claude/settings.json" "$HERE/../../analysis/settings.json" || fail "설정을 되돌리지 않음"

CASE="6 분석: 분석 계정이 docker 그룹이면 빼고, 쓰기 폴더 권한을 맞추고, 자격증명이 읽히면 다름"
echo "orbit-analysis orbit-runserver docker" >"$ST/groups-orbit-analysis"
touch "$ST/leak"
chmod 0750 "$ROOT/var/lib/orbit-runserver/plans/claude"
run ""
expect_called "gpasswd -d orbit-analysis docker"
expect_out "분석 쓰기 폴더 $ROOT/var/lib/orbit-runserver/plans/claude 권한 맞추기 (2770)"
has_mode "$ROOT/var/lib/orbit-runserver/plans/claude" 2770 || fail "손으로 만든 계획 폴더 권한을 맞추지 않음"
expect_out "[다름] /etc/orbit-loadtest/vault-secret-id 읽기 — 기대: 거부 / 실제: 읽힘"
expect_out "[다름] 실행 서버 API 소켓(작업 넣기) — 기대: 거부 / 실제: 붙음"
expect_out "[다름] /etc/orbit-analysis/claude-token 읽기 — 기대: 거부 / 실제: 읽힘"
rm -f "$ST/leak"

CASE="6 분석: 켜지 않으면 건너뜀, dry-run은 바꾸지 않음"
reset
run "$ENROLL
$OTA
$GRAF
"
expect_out "6 분석(orbit-query): 건너뜀 — 켜지 않음(--analysis)"
expect_not_called "useradd --create-home"
before=$(snapshot)
run "" --dry-run --analysis
expect_rc 0
expect_out "(dry-run) orbit-analysis 계정 만들기"
expect_out "(dry-run) 분석 쓰기 폴더"
expect_out "(dry-run) 물을 값: 조회 래퍼 Grafana 보기 전용(Viewer)"
expect_not_called "useradd"
[ "$(snapshot)" = "$before" ] || fail "dry-run이 파일을 바꿈: $(diff <(echo "$before") <(snapshot))"

CASE="--es-url에는 --es-user"
run "" --es-url https://es.test:9200
expect_rc 1
expect_out "--es-url에는 --es-user가 필요합니다"

CASE="허용하지 않는 문자"
run "" --fault-host 'x;rm'
expect_rc 1
expect_out "허용하지 않는 문자"

CASE="io-step.sh 값이 원본과 같음"
REPO=$(cd "$HERE/../.." && pwd)
step_value() { sed -n "s/^$1=\"\{0,1\}\([^\"]*\)\"\{0,1\}$/\1/p" "$HERE/io-step.sh"; }
unit_creds=$(sed -n 's/^LoadCredential=\([^:]*\):.*/\1/p' "$REPO/app/init/orbit-runserver.service" | tr '\n' ' ')
[ "$(step_value CREDS) " = "$unit_creds" ] || fail "CREDS($(step_value CREDS))가 unit LoadCredential($unit_creds)과 다름"
fault_clusters=$(sed -n '/^WORKLOADS="/,/"$/p' "$REPO/infra-fault/orbit-fault.sh" | tr -s ' "' '\n' | sed -n 's|^\([a-z-]*\)/.*|\1|p' | sort -u | tr '\n' ' ')
[ "$(step_value CLUSTERS | tr ' ' '\n' | sort | tr '\n' ' ')" = "$fault_clusters" ] || fail "CLUSTERS가 orbit-fault.sh WORKLOADS의 클러스터($fault_clusters)와 다름"
for u in "OTA_URL $(step_value OTA_URL)" "GRAFANA_URL $(step_value GRAFANA_URL)"; do
  grep -qF "\"${u#* }\"" "$REPO/app/internal/store/store.go" || fail "$u가 app/internal/store 기본값에 없음"
done
grep -qF "\"$(step_value VAULT_ADDR)\"" "$REPO/app/internal/vaultsign/vaultsign.go" || fail "VAULT_ADDR가 vaultsign.DefaultAddr와 다름"

if [ "$FAILS" = 0 ]; then
  echo "ok"
else
  echo "${FAILS}개 실패"
  exit 1
fi
