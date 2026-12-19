#!/usr/bin/env bash
# 원격 명령줄은 Mac에서 펼쳐 보낸다(값은 아래에서 셸 특수 문자를 거른다).
# shellcheck disable=SC2029
# Mac에서 io를 부하 시험을 돌릴 수 있는 상태로 만든다: 점검 → 빌드·복사 → 자격증명 → 설치 → 확인.
# 사용법은 deploy/io/README.md. macOS 기본 bash 3.2에서 돈다.
set -euo pipefail

usage() {
  cat <<'EOF'
사용법: deploy/io/install.sh <io SSH 호스트> [status] [옵션]

  (없음)                 점검 → 빌드·복사 → 자격증명 → 설치 → 확인
  status                 요약, 저장된 토큰 인증, 다른 저장소 약속 점검만 다시 보인다
  --dry-run              바꿀 것만 보이고 아무것도 바꾸지 않는다
  --fault-host <주소>    io에서 닿는 astra 주소. 붙으면 실행 서버에 -fault-host를 붙인다
  --vault-role-id <id>   자동 회차 AppRole role id. secret id·Vault CA가 있으면 붙인다
  --ask-optional         비어 있는 선택 값(Vault secret id, CDN Edge 토큰, 판정 알림 웹훅, 알림 감시 웹훅)도 묻는다
  --astra <SSH 호스트>   astra에 sudo로 들어가 orbit-fault kubeconfig 권한을 읽어 본다(auth can-i, 바꾸지 않음)
  --analysis             6 분석: 분석 계정·조회 래퍼·sudoers·쓰기 폴더를 설치하고 Grafana Viewer 토큰을 묻는다
  --es-url <주소>        조회 래퍼 Elasticsearch 주소 (--es-user와 함께, 비밀번호는 묻는다)
  --es-user <계정>       조회 래퍼 Elasticsearch 읽기 전용 계정
  --query-host <주소>    io에서 닿는 astra 주소(조회 강제 명령). 없으면 --fault-host
EOF
}

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)

host='' mode=install dry=0 fault_host='' role_id='' ask_optional=0 astra=''
analysis=0 es_url='' es_user='' query_host=''
while [ $# -gt 0 ]; do
  case $1 in
    -h | --help) usage; exit 0 ;;
    --dry-run) dry=1; shift ;;
    --ask-optional) ask_optional=1; shift ;;
    --analysis) analysis=1; shift ;;
    --fault-host | --vault-role-id | --astra | --es-url | --es-user | --query-host)
      [ $# -ge 2 ] || { usage >&2; exit 2; }
      case $1 in
        --fault-host) fault_host=$2 ;;
        --vault-role-id) role_id=$2 ;;
        --astra) astra=$2 ;;
        --es-url) es_url=$2 ;;
        --es-user) es_user=$2 ;;
        --query-host) query_host=$2 ;;
      esac
      shift 2
      ;;
    status) mode=status; shift ;;
    -*) usage >&2; exit 2 ;;
    *)
      [ -z "$host" ] || { usage >&2; exit 2; }
      host=$1
      shift
      ;;
  esac
done
[ -n "$host" ] || { usage >&2; exit 2; }

die() {
  printf '멈춤: %s\n' "$*" >&2
  exit 1
}
# 원격 명령줄에 그대로 들어가는 값은 셸 특수 문자를 받지 않는다
for v in "$host" "$fault_host" "$role_id" "$astra" "$es_user" "$query_host"; do
  case $v in *[!A-Za-z0-9.:@_-]*) die "허용하지 않는 문자가 있습니다: $v" ;; esac
done
case $es_url in *[!A-Za-z0-9.:/_-]*) die "허용하지 않는 문자가 있습니다: $es_url" ;; esac
[ -z "$es_url" ] || [ -n "$es_user" ] || die "--es-url에는 --es-user가 필요합니다"

STEP=io-step.sh
remote_dir=''
sudo_pw=''
nopasswd=0
work=$(mktemp -d)
# SSH 연결 하나를 여러 호출이 함께 쓴다. 소켓 경로는 길이 제한(104자) 때문에 /tmp 아래 짧게 둔다.
mux=$(mktemp -d /tmp/orbit-ssh.XXXXXX)
ssh() { command ssh -o ControlMaster=auto -o ControlPath="$mux/%C" -o ControlPersist=60 "$@"; }
cleanup() {
  rm -rf "$work"
  [ -z "$remote_dir" ] || ssh "$host" "rm -rf $remote_dir" </dev/null >/dev/null 2>&1 || true
  local h
  for h in "$host" $astra; do
    command ssh -o ControlPath="$mux/%C" -O exit "$h" >/dev/null 2>&1 || true
  done
  rm -rf "$mux"
}
trap cleanup EXIT

# root <단계 인자...>: io에서 단계 스크립트를 root로 부른다. 이 함수의 표준 입력이 단계의 표준 입력이 된다.
# sudo 비밀번호는 표준 입력 첫 줄로만 넘긴다(명령줄·환경 변수에 두지 않는다).
root() {
  local flags=''
  [ "$dry" = 0 ] || flags=--dry-run
  if [ "$nopasswd" = 1 ]; then
    ssh "$host" "sudo -n bash $remote_dir/$STEP $flags $*"
  else
    # -k: 남은 sudo 인증을 쓰지 않고 늘 비밀번호 줄을 읽게 해, 그 줄이 단계의 입력(비밀값)에 섞이지 않게 한다
    { printf '%s\n' "$sudo_pw"; cat; } | ssh "$host" "sudo -k -S -p '' bash $remote_dir/$STEP $flags $*"
  fi
}

# ask <안내>: 화면에 보이지 않게 한 줄을 받아 answer에 둔다
ask() {
  printf '%s: ' "$1" >&2
  IFS= read -r -s answer || answer=''
  printf '\n' >&2
}

connect() {
  ssh "$host" true </dev/null || die "io($host)에 SSH로 접속되지 않습니다"
  if ssh "$host" 'sudo -n true' </dev/null >/dev/null 2>&1; then
    nopasswd=1
  else
    ask "io sudo 비밀번호"
    sudo_pw=$answer
    printf '%s\n' "$sudo_pw" | ssh "$host" "sudo -S -p '' true" >/dev/null 2>&1 || die "io sudo 비밀번호가 맞지 않습니다"
  fi
  remote_dir=$(ssh "$host" 'mktemp -d /tmp/orbit-install.XXXXXX' </dev/null)
  case $remote_dir in /tmp/orbit-install.*) ;; *) die "io 임시 폴더를 만들지 못했습니다" ;; esac
}

# upload <로컬 파일> <원격 이름>
upload() {
  ssh "$host" "cat >$remote_dir/$2" <"$1" || die "${1}을 io로 복사하지 못했습니다"
}

# build: 커밋 버전이 io와 같으면 건너뛴다. 커밋하지 않은 변경(-dirty)이 있으면 늘 다시 올린다.
# 조회 래퍼(orbit-query)·분석 실행기(orbit-analysis)는 같은 커밋으로 함께 빌드하고, io는 6 분석을 켰을 때만 설치한다.
# --analysis면 버전이 같아도 둘을 올린다(io에 없거나 다르면 바꿈).
build() {
  local version installed cmds="orbit-runserver orbit-query orbit-analysis" c
  version=$(git -C "$REPO" describe --always --dirty)
  installed=$(ssh "$host" "bash $remote_dir/$STEP version" </dev/null || true)
  if [ "$installed" = "$version" ] && [ "${version%-dirty}" = "$version" ]; then
    cmds="orbit-query orbit-analysis"
    if [ "$analysis" = 0 ]; then
      echo "[빌드] io와 같은 버전($version), 건너뜀"
      return 0
    fi
  fi
  if [ "$dry" = 1 ]; then
    echo "[빌드] (dry-run) $cmds $version 빌드·복사 (io: ${installed:-없음})"
    return 0
  fi
  command -v go >/dev/null 2>&1 || die "go가 없습니다. app/go.mod의 Go를 설치하세요"
  for c in $cmds; do
    echo "[빌드] $c $version (io: ${installed:-없음})"
    (cd "$REPO/app" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
      -ldflags "-X main.version=$version" -o "$work/$c" "./cmd/$c") || die "빌드 실패: $c"
    upload "$work/$c" "$c"
  done
}

# credentials: 비어 있는 필수 값(OTA·Grafana, 새 io면 차량 등록 키)만 묻는다. 이미 채운 값은 묻지 않는다.
credentials() {
  local names name label opt=''
  [ "$ask_optional" = 0 ] || opt=--optional
  [ "$analysis" = 0 ] || opt="$opt --analysis"
  [ -z "$es_user" ] || opt="$opt --es"
  # shellcheck disable=SC2086 # 옵션 여러 개를 나눠 넘긴다
  names=$(root needs $opt </dev/null) || die "자격증명 상태를 읽지 못했습니다"
  echo "[자격증명]"
  [ -n "$names" ] || { echo "  모두 채워져 있음"; return 0; }
  for name in $names; do
    case $name in
      agent-env) label="차량 등록 키 ENROLLMENT_KEY (필수)" ;;
      ota-admin-token) label="OTA 관리자 토큰 (필수)" ;;
      grafana-token) label="Grafana 서비스 계정 토큰, annotation 쓰기·데이터 소스 조회 (필수)" ;;
      vault-secret-id) label="Vault AppRole secret id (선택, Enter로 건너뜀)" ;;
      cdn-edge-token) label="CDN Edge 토큰 (선택, Enter로 건너뜀)" ;;
      discord-webhook-url) label="판정 알림 Discord 웹훅 URL (선택, Enter로 건너뜀)" ;;
      query-grafana-token) label="조회 래퍼 Grafana 보기 전용(Viewer) 서비스 계정 토큰 (분석, Enter로 건너뜀)" ;;
      query-es-password) label="조회 래퍼 Elasticsearch 읽기 계정 비밀번호 (분석, Enter로 건너뜀)" ;;
      claude-token) label="분석 계정 Claude 무인 실행 토큰, claude setup-token 출력 (분석, Enter로 건너뜀)" ;;
      watchdog-webhook) label="알림 감시 장애 채널 Discord 웹훅, 끝에 /slack 없음 (선택, Enter로 건너뜀)" ;;
      *) die "모르는 값 이름: $name" ;;
    esac
    if [ "$dry" = 1 ]; then
      echo "  (dry-run) 물을 값: $label"
      continue
    fi
    ask_secret "$name" "$label"
  done
}

# ask_secret <이름> <안내>: 숨긴 입력으로 받아 io에 쓴다. io가 형식 확인으로 거부하면(3) 이유를 보인 뒤 다시 묻는다.
ask_secret() {
  local rc
  while :; do
    ask "$2"
    if [ -z "$answer" ]; then
      case $1 in
        agent-env | ota-admin-token | grafana-token) die "필수 값이 비었습니다: $1" ;;
      esac
      echo "  $1: 건너뜀(빈 파일)"
      return 0
    fi
    rc=0
    printf '%s' "$answer" | root write-secret "$1" || rc=$?
    answer=''
    [ "$rc" = 3 ] || break
  done
  [ "$rc" = 0 ] || die "${1}을 쓰지 못했습니다"
}

# astra_kube: astra에서 orbit-fault kubeconfig가 허용 동작만 되는지 읽어 본다(kubectl auth can-i, 바꾸지 않음).
astra_kube() {
  [ -n "$astra" ] || return 0
  echo "[astra orbit-fault kubeconfig 점검] (읽기만 함, 몫: orbit-infrastructure·orbit-gitops RBAC)"
  local c app checks='' verb res ns want got asked
  for c in ota-main ota-sub cdn-main cdn-sub; do
    case $c in ota-*) app=ota ;; *) app=cdn ;; esac
    # 기대: orbit-fault.sh가 쓰는 파드 조회·삭제, Deployment 조회·scale만 되고 나머지는 거부.
    # traefik은 kube-system에 있어 그곳에서도 같은 동작이 되어야 한다.
    for ns in "$app" kube-system; do
      checks="$checks$c get pods $ns yes
$c delete pods $ns yes
$c get deployments $ns yes
$c patch deployments/scale $ns yes
"
    done
    checks="$checks$c get secrets $app no
$c delete deployments $app no
$c create pods $app no
"
  done
  # 검사 목록을 한 번에 보내 astra에서 차례로 묻는다(auth can-i는 읽기만 한다).
  # 목록의 <리소스>/<하위 리소스>는 --subresource로 나눠 묻는다. auth can-i에서 TYPE/NAME은 이름이라
  # deployments/scale을 그대로 넘기면 이름이 scale인 Deployment를 묻게 된다.
  # shellcheck disable=SC2016
  printf '%s' "$checks" | ssh "$astra" 'while read -r c verb res ns want; do
    case $res in */*) set -- "${res%%/*}" "--subresource=${res#*/}" ;; *) set -- "$res" ;; esac
    got=$(sudo -n -u orbit-fault kubectl --kubeconfig "/etc/orbit-fault/kube/orbit-$c.yaml" auth can-i "$verb" "$@" -n "$ns" </dev/null 2>/dev/null)
    echo "$c $verb $res $ns $want ${got:-x}"
  done' >"$work/can-i" 2>/dev/null || true
  # 결과가 없으면(astra 접속·sudo 실패) grep은 1로 끝나 set -e가 루프를 멈추므로, 없어도 0으로 끝나는 awk로 찾는다
  printf '%s' "$checks" | while read -r c verb res ns want; do
    got=$(awk -v k="$c $verb $res $ns $want " 'index($0, k) == 1 { print $6 }' "$work/can-i")
    case $res in */*) asked="${res%%/*} --subresource=${res#*/}" ;; *) asked=$res ;; esac
    # 결과를 못 받은 항목은 권한이 실제로 다른 것과 구분해 [못 봄]으로 보인다
    if [ "$got" != yes ] && [ "$got" != no ]; then
      echo "  [못 봄] $c: $verb $asked -n $ns — 약속: $want / 실제: 못 봄(astra 접속·sudo -n 또는 kubeconfig 없음)"
    elif [ "$got" = "$want" ]; then
      echo "  [ok] $c: $verb $asked -n $ns → $got"
    else
      echo "  [다름] $c: $verb $asked -n $ns — 약속: $want / 실제: $got"
    fi
  done
}

connect
upload "$HERE/$STEP" "$STEP"
if [ "$mode" = status ]; then
  root status </dev/null
  astra_kube
  exit 0
fi

[ "$dry" = 0 ] || echo "dry-run: io를 바꾸지 않습니다"
root check </dev/null || exit 1
build
upload "$REPO/app/init/orbit-runserver.service" orbit-runserver.service
upload "$REPO/watchdog/alert_watchdog.py" alert_watchdog.py
upload "$REPO/watchdog/systemd/orbit-alert-watchdog.service" orbit-alert-watchdog.service
upload "$REPO/watchdog/systemd/orbit-alert-watchdog.timer" orbit-alert-watchdog.timer
# 차량 볼륨 SSD(/data) TRIM 타이머(#189). io는 /data가 마운트돼 있을 때만 설치한다
upload "$HERE/systemd/orbit-data-fstrim.service" orbit-data-fstrim.service
upload "$HERE/systemd/orbit-data-fstrim.timer" orbit-data-fstrim.timer
# 6 분석 호출(#108): 소켓·유닛과 분석 계정 Claude Code 지침·설정. io는 6 분석을 켰을 때만 설치한다
upload "$REPO/app/init/orbit-analysis.socket" orbit-analysis.socket
upload "$REPO/app/init/orbit-analysis@.service" orbit-analysis@.service
upload "$REPO/analysis/CLAUDE.md" claude-CLAUDE.md
upload "$REPO/analysis/settings.json" claude-settings.json
[ ! -f "$HOME/.orbit/vault-ca.crt" ] || upload "$HOME/.orbit/vault-ca.crt" vault-ca.crt
# 조회 래퍼 search가 Elasticsearch 인증서(efk role 내부 CA)를 확인할 때 쓴다. io는 6 분석을 켰을 때만 둔다
[ ! -f "$HOME/.orbit/efk-ca.crt" ] || upload "$HOME/.orbit/efk-ca.crt" efk-ca.crt
credentials
install_args="--bundle $remote_dir"
[ -z "$fault_host" ] || install_args="$install_args --fault-host $fault_host"
[ -z "$role_id" ] || install_args="$install_args --vault-role-id $role_id"
[ "$analysis" = 0 ] || install_args="$install_args --analysis"
[ -z "$es_url" ] || install_args="$install_args --es-url $es_url --es-user $es_user"
[ -z "$query_host" ] || install_args="$install_args --query-host $query_host"
# shellcheck disable=SC2086
root install $install_args </dev/null || exit 1
root status </dev/null
astra_kube
