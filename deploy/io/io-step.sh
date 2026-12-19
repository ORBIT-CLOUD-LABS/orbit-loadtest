#!/usr/bin/env bash
# io에서 root로 도는 설치 단계. Mac의 deploy/io/install.sh가 io에 올려 SSH로 부른다(직접 부를 일은 없다).
# 사용법: io-step.sh [--dry-run] <check|needs|write-secret <이름>|install [옵션]|status|version>
# 비밀값은 write-secret의 표준 입력으로만 받고, 화면·로그에 내보내지 않는다.
set -euo pipefail
umask 022

# 시험(deploy/io/test.sh)에서만 쓰는 경로 앞자리. 실제 io에서는 비어 있다.
R=${ORBIT_IO_ROOT:-}
ETC=$R/etc/orbit-loadtest
AGENT_ENV=$ETC/agent.env
RUN_ENV=$ETC/runserver.env
WD_ENV=$ETC/alert-watchdog.env
VAULT_CA=$ETC/vault-ca.crt
BIN=$R/usr/local/bin/orbit-runserver
SYSTEMD=$R/etc/systemd/system
UNIT=$SYSTEMD/orbit-runserver.service
DATA=$R/var/lib/orbit-runserver
FAULT_KEY=$ETC/orbit-fault-key
FAULT_KNOWN_HOSTS=$DATA/orbit-fault-known_hosts
WD_DIR=$R/opt/orbit-alert-watchdog
NETEM_CONF=$R/etc/modules-load.d/netem.conf
# 차량 볼륨 SSD(#189): docker·containerd 데이터를 bind한 파일시스템. 실제 마운트를 보므로 R을 붙이지 않는다.
DATA_MOUNT=/data
TRIM_UNIT=orbit-data-fstrim
OS_RELEASE=$R/etc/os-release
APT_KEYRING=$R/etc/apt/keyrings/docker.asc
APT_LIST=$R/etc/apt/sources.list.d/docker.list
# 6 분석(#107): 조회 래퍼와 그 계정만 읽는 설정, 분석 계정 sudoers. 설정 안 경로는 io에서 본 경로다.
QUERY_BIN=$R/usr/local/bin/orbit-query
QUERY_DIR=$R/etc/orbit-query
QUERY_CONFIG=$QUERY_DIR/config.json
QUERY_KEY=$QUERY_DIR/astra_ed25519
QUERY_KNOWN_HOSTS=$QUERY_DIR/known_hosts
QUERY_ES_CA=$QUERY_DIR/es-ca.crt
SUDOERS_QUERY=$R/etc/sudoers.d/orbit-query
QUERY_USER=orbit-query
ANALYSIS_USER=orbit-analysis
# 분석 계정이 쓸 수 있는 폴더(실행 서버 작업 폴더 아래, 실행 서버 그룹 2770). #108이 이 경로를 그대로 쓴다.
# 분석 결과(RUN_ID별), 상시 시험 계획(schedule.json standing.claudeDir), 목록 추가 요청, 복구 요청.
ANALYSIS_DIRS="analysis plans/claude requests/catalog requests/recovery"
# 분석 호출(#108): 실행 서버가 소켓으로 분석 계정 유닛을 띄워 Claude Code를 부른다(app/init/orbit-analysis*).
ANALYSIS_BIN=$R/usr/local/bin/orbit-analysis
ANALYSIS_UNITS="orbit-analysis.socket orbit-analysis@.service"
ANALYSIS_SOCKET=/run/orbit-analysis.sock
# 무인 실행 토큰(claude setup-token). root 0600, 유닛 LoadCredential로만 넘긴다.
ANALYSIS_ETC=$R/etc/orbit-analysis
CLAUDE_TOKEN=$ANALYSIS_ETC/claude-token
# 분석 계정 Claude Code: 사람이 설치한 실행 파일(공식 설치 스크립트 위치), 지침·설정(analysis/)
ANALYSIS_HOME=$R/home/orbit-analysis
CLAUDE_BIN=$ANALYSIS_HOME/.local/bin/claude
CLAUDE_DIR=$ANALYSIS_HOME/.claude
CLAUDE_FILES="CLAUDE.md settings.json"
# 지침·설정 설치본(root 소유). 분석 계정은 ~/.claude 폴더 주인이라 그 안 파일을 바꿔 넣을 수 있으므로,
# 분석 실행기가 부를 때마다 ~/.claude의 파일을 이것과 대조한다(orbit-analysis -reference 기본값).
ANALYSIS_SHARE=$R/usr/local/share/orbit-analysis
# 실행 서버 자격증명을 새로 쓰면 남기는 표시. systemd는 LoadCredential 파일을 서비스가 뜰 때만 복사하므로
# install이 이 표시를 보고 다시 시작한다.
CREDS_CHANGED=$ETC/.credentials-changed

# 기본 주소는 관리 앱·실행 서버 기본값과 같다(app/internal/store, internal/vaultsign).
OTA_URL=https://ota.orbit-labs.space
GRAFANA_URL=https://grafana.orbit-labs.space
VAULT_ADDR=https://vault.orbit-labs.space:8200
ALERTMANAGER_URL=http://10.10.30.2:9093
DISCORD_PROBE=https://discord.com/api/v10/gateway
# 실행 서버 API 소켓(unit RuntimeDirectory, orbit-runserver -socket 기본값). root는 그룹과 상관없이 붙는다.
API_SOCKET=/run/orbit-runserver/api.sock
HEALTH_URL=http://localhost/v1/health

# unit이 LoadCredential로 읽는 파일. 하나라도 없으면 systemd가 서비스를 띄우지 않는다.
CREDS="ota-admin-token grafana-token vault-secret-id cdn-edge-token discord-webhook-url orbit-fault-key"
# 인프라 장애 스크립트가 받는 클러스터(infra-fault/orbit-fault.sh의 WORKLOADS)와 VIP 쌍(catalog)
CLUSTERS="ota-main ota-sub cdn-main cdn-sub"
VIP_PAIRS="fw rp-core rp-ota rp-cdn"

DRY=0
# analysis_call_why가 채우는 이유(실행 서버가 아직 분석을 부르지 못하는 이유)
why_call=''
say() { printf '%s\n' "$*"; }
die() {
  printf '멈춤: %s\n' "$*" >&2
  exit 1
}
# act <설명> <명령...>: io를 바꾸는 명령. dry-run이면 할 일만 보이고 실행하지 않는다.
act() {
  local what=$1
  shift
  if [ "$DRY" = 1 ]; then
    say "  (dry-run) $what"
    return 0
  fi
  say "  $what"
  "$@"
}
# put <모드> <소유자:그룹> <원본> <대상>, mkd <모드> <소유자:그룹> <폴더>
put() { install -m "$1" "$3" "$4" && chown "$2" "$4"; }
mkd() { install -d -m "$1" "$3" && chown "$2" "$3"; }
filled() { [ -s "$1" ]; }

# env_value <파일> <변수>: 마지막 줄의 값(systemd EnvironmentFile처럼 마지막이 이김)
env_value() {
  [ -r "$1" ] || return 0
  sed -n "s/^$2=//p" "$1" | tail -n 1
}
run_args() { env_value "$RUN_ENV" ORBIT_RUNSERVER_ARGS; }
# arg_value <플래그>: ORBIT_RUNSERVER_ARGS에서 플래그 값
arg_value() {
  local prev='' a
  for a in $(run_args); do
    [ "$prev" = "$1" ] && { printf '%s\n' "$a"; return 0; }
    prev=$a
  done
}

# http_code <URL> [curl 옵션...]: 연결이 안 되면 000
http_code() {
  local url=$1
  shift
  curl -sS -m 10 -o /dev/null -w '%{http_code}' "$@" "$url" 2>/dev/null || true
}

app_user() { printf '%s\n' "${SUDO_USER:-}"; }
# in_group <계정> <그룹>, user_exists <계정>
in_group() { id -nG "$1" 2>/dev/null | tr ' ' '\n' | grep -qx "$2"; }
in_docker_group() { in_group "$1" docker; }
user_exists() { getent passwd "$1" >/dev/null 2>&1; }
netem_loaded() { lsmod 2>/dev/null | grep -q '^sch_netem'; }
agent_env_ok() { grep -q '^OTA_SERVER_URL=.' "$AGENT_ENV" 2>/dev/null && grep -q '^ENROLLMENT_KEY=.' "$AGENT_ENV"; }
# health_body: /v1/health 응답. 서버 버전이 있으면 0
health_body() {
  body=$(curl -fsS -m 3 --unix-socket "$API_SOCKET" "$HEALTH_URL" 2>/dev/null || true)
  case $body in *'"version"'*) return 0 ;; *) return 1 ;; esac
}
# add_why <이유>: 부른 쪽의 why에 이유를 덧붙인다
add_why() { why="${why:+$why, }$1"; }

# 알림 경로 접속은 한 실행에서 한 번만 본다(시간 초과가 길어 install·status에서 되풀이하지 않게)
AM_OK='' DISCORD_OK=''
am_ok() {
  if [ -z "$AM_OK" ]; then
    AM_OK=0
    [ "$(curl -sS -m 5 -G --data-urlencode 'filter=alertname="Watchdog"' "$ALERTMANAGER_URL/api/v2/alerts" 2>/dev/null | grep -c Watchdog || true)" -ge 1 ] && AM_OK=1
  fi
  [ "$AM_OK" = 1 ]
}
discord_ok() {
  if [ -z "$DISCORD_OK" ]; then
    DISCORD_OK=0
    [ "$(http_code "$DISCORD_PROBE")" = 000 ] || DISCORD_OK=1
  fi
  [ "$DISCORD_OK" = 1 ]
}

# ---------------------------------------------------------------- 1 점검

install_docker() {
  # Docker 공식 apt 저장소 (docs/io-setup.md 1절)
  apt-get update -q
  apt-get install -y -q ca-certificates curl
  install -m 0755 -d "$(dirname "$APT_KEYRING")"
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o "$APT_KEYRING"
  chmod a+r "$APT_KEYRING"
  # shellcheck disable=SC1090
  printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu %s stable\n' \
    "$(dpkg --print-architecture)" "$(. "$OS_RELEASE" && echo "$VERSION_CODENAME")" >"$APT_LIST"
  apt-get update -q
  apt-get install -y -q docker-ce docker-ce-cli containerd.io
  systemctl enable --now docker
}

cmd_check() {
  say "[점검]"
  local id=
  # shellcheck disable=SC1090
  [ -r "$OS_RELEASE" ] && id=$(. "$OS_RELEASE" && echo "${ID:-}")
  [ "$id" = ubuntu ] || die "io가 Ubuntu가 아닙니다(ID=$id). docs/io-setup.md는 Ubuntu 기준입니다"

  if ! command -v docker >/dev/null 2>&1; then
    act "Docker Engine 설치 (Docker 공식 apt 저장소)" install_docker
  elif ! systemctl is-active --quiet docker; then
    act "docker 서비스 켜기" systemctl enable --now docker
  fi
  if [ "$DRY" = 0 ]; then
    docker version --format '{{.Server.Version}}' >/dev/null 2>&1 || die "docker version에 Server가 나오지 않습니다. systemctl status docker를 확인하세요"
  fi
  say "  Docker 확인"

  local user
  user=$(app_user)
  if [ -z "$user" ] || [ "$user" = root ]; then
    say "  앱 계정을 알 수 없어 docker 그룹은 건너뜀 (sudo로 부르지 않음)"
  elif in_docker_group "$user"; then
    say "  $user: docker 그룹 확인"
  else
    act "${user}를 docker 그룹에 넣기 (다시 접속해야 적용)" usermod -aG docker "$user"
  fi

  [ -d "$ETC" ] || act "$ETC 만들기 (root:docker 0750)" mkd 0750 root:docker "$ETC"
  if [ -e "$AGENT_ENV" ]; then
    agent_env_ok ||
      die "${AGENT_ENV}에 OTA_SERVER_URL·ENROLLMENT_KEY 값이 없습니다. 이미 있는 파일은 덮어쓰지 않으므로 직접 고친 뒤 다시 실행하세요 (docs/io-setup.md 3절)"
    say "  agent.env 확인"
  else
    say "  agent.env 없음: 등록 키를 묻습니다"
  fi

  if ! netem_loaded; then
    act "sch_netem 모듈 올리기" modprobe sch_netem
  fi
  if ! grep -qx sch_netem "$NETEM_CONF" 2>/dev/null; then
    act "부팅 때 sch_netem 올리기 ($NETEM_CONF)" sh -c "mkdir -p '$(dirname "$NETEM_CONF")' && echo sch_netem >'$NETEM_CONF'"
  fi
  say "  sch_netem 확인"

  [ "$(http_code "$OTA_URL/")" != 000 ] || die "io에서 OTA 서버($OTA_URL)에 접속되지 않습니다"
  say "  io → OTA 접속"
  [ "$(http_code "$GRAFANA_URL/api/health")" = 200 ] || die "io에서 Grafana($GRAFANA_URL/api/health)가 200으로 답하지 않습니다"
  say "  io → Grafana 접속"
}

# ---------------------------------------------------------------- 자격증명

# needs [--optional]: 비어 있어 물어야 하는 값 이름. 이미 채운 값은 내보내지 않는다.
# needs [--optional] [--analysis] [--es]: --analysis면 조회 래퍼의 Grafana Viewer 토큰, --es면 Elasticsearch 비밀번호도.
cmd_needs() {
  local optional=0 analysis=0 es=0 f
  while [ $# -gt 0 ]; do
    case $1 in
      --optional) optional=1 ;;
      --analysis) analysis=1 ;;
      --es) es=1 ;;
      *) die "모르는 needs 인자: $1" ;;
    esac
    shift
  done
  [ -e "$AGENT_ENV" ] || say agent-env
  for f in ota-admin-token grafana-token; do
    filled "$ETC/$f" || say "$f"
  done
  # python3이 없으면 6 분석은 건너뛰므로(install_analysis) 조회 래퍼 값도 묻지 않는다
  if { [ "$analysis" = 1 ] || analysis_installed; } && command -v python3 >/dev/null 2>&1; then
    [ -n "$(query_get grafana.token)" ] || say query-grafana-token
    if [ "$es" = 1 ] || [ -n "$(query_get elasticsearch.username)" ]; then
      [ -n "$(query_get elasticsearch.password)" ] || say query-es-password
    fi
    # 구독 로그인(~/.claude)으로 돌리는 io에는 묻지 않는다
    claude_authed || say claude-token
  fi
  [ "$optional" = 1 ] || return 0
  for f in vault-secret-id cdn-edge-token discord-webhook-url; do
    filled "$ETC/$f" || say "$f"
  done
  [ -n "$(env_value "$WD_ENV" DISCORD_WEBHOOK_URL)" ] || say watchdog-webhook
}

# write_new <모드> <소유자:그룹> <대상>: 표준 입력을 대상에 쓴다. 다 쓴 뒤 옮겨 반쯤 쓴 파일이 남지 않는다.
write_new() {
  local tmp
  tmp=$(mktemp "$3.new.XXXXXX")
  cat >"$tmp"
  chmod "$1" "$tmp"
  chown "$2" "$tmp"
  mv -f "$tmp" "$3"
}

# reject <이유>: 값을 쓰지 않고 3으로 끝낸다. install.sh는 이유를 보이고 다시 묻는다.
reject() {
  printf '  다시 입력: %s\n' "$*" >&2
  exit 3
}

# check_format <이름> <값>: 형식이 틀리면 reject. 이유에 값 자체는 넣지 않는다.
check_format() {
  local name=$1 value=$2
  case $value in *$'\n'* | *$'\r'*) reject "$name: 값에 줄바꿈이 있습니다" ;; esac
  # 비밀번호는 공백·따옴표도 쓸 수 있다
  [ "$name" = query-es-password ] && return 0
  # 토큰·URL에는 공백이 없다. 따옴표·역슬래시는 curl 설정(-K -) 헤더 줄을 깨뜨린다
  case $value in *[[:space:]\"\\]*) reject "$name: 공백·따옴표·역슬래시가 있습니다(앞뒤 공백, 다른 값을 함께 붙여 넣었는지 확인)" ;; esac
  case $name in
    grafana-token | query-grafana-token)
      case $value in glsa_?*) ;; *) reject "$name: Grafana 서비스 계정 토큰은 glsa_로 시작합니다" ;; esac
      ;;
    discord-webhook-url | watchdog-webhook)
      case $value in https://?*) ;; *) reject "$name: https://로 시작하는 웹훅 URL이어야 합니다" ;; esac
      ;;
  esac
  case $name:$value in
    watchdog-webhook:https://discord.com/api/webhooks/*/slack) reject "알림 감시 웹훅 끝에 /slack을 붙이지 않습니다 (watchdog/README.md)" ;;
  esac
}

# bearer <토큰>: curl 설정(-K -)의 인증 헤더 줄. 토큰을 명령줄에 두지 않도록 표준 입력으로 넘긴다
bearer() { printf 'header = "Authorization: Bearer %s"\n' "$1"; }
# grafana_get_as <토큰> <경로> [curl -G 인자...]: 주어진 Grafana 토큰으로 GET
grafana_get_as() {
  local token=$1 path=$2
  shift 2
  bearer "$token" | curl -sS -m 15 -K - -G "$@" "$GRAFANA_URL$path" 2>/dev/null
}

# token_auth <ota-admin-token|grafana-token> <값>: 실행 서버가 쓰는 주소로 읽기 요청만 보내 토큰이 인증되는지 본다.
# 결과는 auth(ok·다름·못 봄)에, 확인한 것이나 이유는 auth_why에 둔다(값 자체는 넣지 않는다).
# 다름은 토큰·권한이 거부된 것, 못 봄은 서버가 답하지 않거나 오류로 답해 확인하지 못한 것이다.
auth='' auth_why=''
token_auth() {
  local name=$1 value=$2 code perms action
  case $name in
    ota-admin-token)
      code=$(bearer "$value" | http_code "$OTA_URL/api/v1/admin/campaigns" -K -)
      case ${code:-000} in
        2??) auth=ok auth_why="OTA 관리자 API HTTP $code" ;;
        401 | 403) auth=다름 auth_why="OTA 관리자 API가 HTTP ${code}로 거부합니다(토큰·관리자 권한 확인)" ;;
        000) auth='못 봄' auth_why="OTA 관리자 API($OTA_URL)가 답하지 않아 인증을 확인하지 못했습니다" ;;
        *) auth='못 봄' auth_why="OTA 관리자 API가 HTTP ${code}로 답해 인증을 확인하지 못했습니다(OTA 서버 상태 확인)" ;;
      esac
      ;;
    grafana-token)
      code=$(bearer "$value" | http_code "$GRAFANA_URL/api/datasources/proxy/uid/prometheus/api/v1/query?query=1" -K -)
      case ${code:-000} in
        200) ;;
        000)
          auth='못 봄' auth_why="Grafana($GRAFANA_URL)가 답하지 않아 인증을 확인하지 못했습니다"
          return 0
          ;;
        401 | 403)
          auth=다름 auth_why="데이터 소스(uid prometheus) 조회가 HTTP ${code}입니다(401이면 토큰, 403이면 서비스 계정 역할 확인)"
          return 0
          ;;
        *)
          auth='못 봄' auth_why="데이터 소스(uid prometheus) 조회가 HTTP ${code}로 답해 인증을 확인하지 못했습니다(Grafana·데이터 소스 상태 확인)"
          return 0
          ;;
      esac
      perms=$(grafana_get_as "$value" /api/access-control/user/permissions || true)
      case $perms in
        '{'*'}') ;;
        *)
          auth='못 봄' auth_why="Grafana 권한 목록(/api/access-control/user/permissions)을 읽지 못해 annotation 쓰기 권한을 확인하지 못했습니다"
          return 0
          ;;
      esac
      for action in annotations:create annotations:write; do
        case $perms in
          *"\"$action\""*) ;;
          *)
            auth=다름 auth_why="annotation 쓰기 권한(annotations:create·write)이 없습니다(서비스 계정 역할 확인)"
            return 0
            ;;
        esac
      done
      auth=ok auth_why="데이터 소스 조회·annotation 쓰기 권한"
      ;;
    *) die "인증을 확인하는 방법이 없는 값: $name" ;;
  esac
}

# check_auth <이름> <값>: OTA·Grafana 토큰이 인증되지 않으면 reject. 다른 값은 확인하지 않는다
check_auth() {
  case $1 in ota-admin-token | grafana-token) ;; *) return 0 ;; esac
  token_auth "$1" "$2"
  [ "$auth" = ok ] || reject "$1: $auth_why"
  say "  $1 인증 확인 ($auth_why)"
}

# write-secret <이름>: 표준 입력의 값을 정한 소유·권한으로 쓴다. 이미 값이 있으면 덮어쓰지 않는다.
# 형식이 틀리거나 OTA·Grafana 토큰이 인증되지 않으면 쓰지 않고 3으로 끝낸다(reject).
cmd_write_secret() {
  local name=${1:-} value
  value=$(cat)
  [ -n "$value" ] || die "$name: 빈 값은 쓰지 않습니다"
  check_format "$name" "$value"
  case $name in
    agent-env)
      [ -e "$AGENT_ENV" ] && { say "  agent.env: 이미 있어 그대로 둠"; return 0; }
      printf 'OTA_SERVER_URL=%s\nENROLLMENT_KEY=%s\n' "$OTA_URL" "$value" | write_new 0640 root:docker "$AGENT_ENV"
      say "  agent.env 씀 (root:docker 0640)"
      ;;
    ota-admin-token | grafana-token | vault-secret-id | cdn-edge-token | discord-webhook-url)
      filled "$ETC/$name" && { say "  $name: 이미 있어 그대로 둠"; return 0; }
      check_auth "$name" "$value"
      printf '%s' "$value" | write_new 0600 root:root "$ETC/$name"
      touch "$CREDS_CHANGED"
      say "  $name 씀 (root 0600)"
      ;;
    query-grafana-token | query-es-password)
      local key=grafana.token
      [ "$name" = query-grafana-token ] || key=elasticsearch.password
      ensure_query_account
      [ -n "$(query_get "$key")" ] && { say "  $name: 이미 있어 그대로 둠"; return 0; }
      printf '%s' "$value" | query_set "$key"
      say "  $name 씀 ($QUERY_CONFIG, $QUERY_USER 0600)"
      ;;
    claude-token)
      filled "$CLAUDE_TOKEN" && { say "  claude-token: 이미 있어 그대로 둠"; return 0; }
      [ -d "$ANALYSIS_ETC" ] || mkd 0700 root:root "$ANALYSIS_ETC"
      printf '%s' "$value" | write_new 0600 root:root "$CLAUDE_TOKEN"
      say "  claude-token 씀 ($CLAUDE_TOKEN, root 0600)"
      ;;
    watchdog-webhook)
      [ -n "$(env_value "$WD_ENV" DISCORD_WEBHOOK_URL)" ] && { say "  alert-watchdog.env: 이미 있어 그대로 둠"; return 0; }
      {
        [ -r "$WD_ENV" ] && grep -v '^DISCORD_WEBHOOK_URL=' "$WD_ENV" || printf 'ALERTMANAGER_URL=%s\nDOWN_AFTER_SECONDS=180\n' "$ALERTMANAGER_URL"
        printf 'DISCORD_WEBHOOK_URL=%s\n' "$value"
      } | write_new 0600 root:root "$WD_ENV"
      say "  alert-watchdog.env 씀 (root 0600)"
      ;;
    *) die "모르는 값 이름: $name" ;;
  esac
}

# ---------------------------------------------------------------- 2 실행 서버, 3 알림 감시, 4 인프라 장애

# forced_ssh <키> <known_hosts> <계정@호스트> <명령...>: astra 강제 명령 키로 한 번 부른다. 처음 보는 호스트 키는 받아 둔다
forced_ssh() {
  local key=$1 kh=$2 dest=$3
  shift 3
  ssh -n -F none -i "$key" -o BatchMode=yes -o IdentitiesOnly=yes -o ConnectTimeout=10 \
    -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$kh" "$dest" "$@" 2>/dev/null
}

# gen_key <키 경로> <소유자:그룹> <주석>: ed25519 키를 만들어 개인키는 0600, 공개키(.pub)는 0644로 둔다
gen_key() {
  local tmp
  tmp=$(mktemp -d)
  ssh-keygen -q -t ed25519 -N '' -C "$3" -f "$tmp/key"
  put 0600 "$2" "$tmp/key" "$1"
  put 0644 root:root "$tmp/key.pub" "$1.pub"
  rm -rf "$tmp"
}

# fault_list <astra 주소> <known_hosts>: 실행 서버 키로 orbit-fault list. 읽기만 한다.
fault_list() { forced_ssh "$FAULT_KEY" "$2" "orbit-fault@$1" list; }

# setup_fault_key <astra 주소>: 키가 비었으면 만들고, astra에 붙는지 본다. 붙으면 0.
setup_fault_key() {
  local host=$1 kh=$FAULT_KNOWN_HOSTS
  if ! filled "$FAULT_KEY"; then
    if [ "$DRY" = 1 ]; then
      say "  (dry-run) 실행 서버 인프라 장애 키 만들기 ($FAULT_KEY). 공개키를 astra에 등록한 뒤 다시 실행하면 -fault-host를 붙임"
      return 2
    fi
    gen_key "$FAULT_KEY" root:root orbit-fault@io-runserver
    say "  실행 서버 인프라 장애 키 만듦. orbit-infrastructure fault_injection_callers에 name: runserver로 등록할 공개키(docs/io-setup.md \"astra: 계정·스크립트·키 등록\"):"
    say "    $(cat "$FAULT_KEY.pub")"
  fi
  if [ "$DRY" = 1 ]; then
    # dry-run은 호스트 키를 받아 두지 않는다
    kh=$(mktemp)
    [ -r "$FAULT_KNOWN_HOSTS" ] && cat "$FAULT_KNOWN_HOSTS" >"$kh"
  else
    [ -d "$DATA" ] || mkd 0750 orbit-runserver:orbit-runserver "$DATA"
  fi
  local out
  out=$(fault_list "$host" "$kh" || true)
  if [ "$DRY" = 1 ]; then
    rm -f "$kh"
  elif [ -e "$kh" ]; then
    chown orbit-runserver:orbit-runserver "$kh"
  fi
  printf '%s\n' "$out" | grep -q '^target ' || return 1
}

# set_env_line <파일> <모드> <소유자:그룹> <키> <값>: 환경 파일의 <키> 줄을 하나로 바꾼다. 다른 줄은 그대로 둔다.
# grep -v는 남는 줄이 없으면 1로 끝나 set -e가 파일을 빈 채로 덮어쓰고 멈추므로, 늘 0으로 끝나는 sed로 지운다.
set_env_line() {
  {
    [ ! -r "$1" ] || sed "/^$4=/d" "$1"
    printf '%s=%s\n' "$4" "$5"
  } | write_new "$2" "$3" "$1"
}

# watchdog_reasons: 알림 감시를 설치하지 못하는 이유를 부른 쪽의 why에 덧붙인다
watchdog_reasons() {
  am_ok || add_why "io → metric VM 9093 접속 안 됨(orbit-infrastructure 방화벽 대기)"
  discord_ok || add_why "io → discord.com:443 안 됨(orbit-infrastructure)"
  [ -n "$(env_value "$WD_ENV" DISCORD_WEBHOOK_URL)" ] || add_why "장애 채널 웹훅 없음(--ask-optional로 입력)"
}

install_watchdog() {
  local src=$1 changed=0 f
  say "[3 알림 감시]"
  local why=''
  watchdog_reasons
  if [ -n "$why" ]; then
    say "  건너뜀: $why"
    return 0
  fi
  # 주소는 웹훅을 쓸 때 한 번 적히므로, 이 스크립트의 주소가 바뀌면 여기서 맞춘다
  if [ "$(env_value "$WD_ENV" ALERTMANAGER_URL)" != "$ALERTMANAGER_URL" ]; then
    act "alert-watchdog.env 갱신: ALERTMANAGER_URL=$ALERTMANAGER_URL" set_env_line "$WD_ENV" 0600 root:root ALERTMANAGER_URL "$ALERTMANAGER_URL"
  fi
  [ -d "$WD_DIR" ] || act "$WD_DIR 만들기" mkd 0755 root:root "$WD_DIR"
  if ! cmp -s "$src/alert_watchdog.py" "$WD_DIR/alert_watchdog.py"; then
    act "알림 감시 스크립트 설치" put 0755 root:root "$src/alert_watchdog.py" "$WD_DIR/alert_watchdog.py"
  fi
  for f in orbit-alert-watchdog.service orbit-alert-watchdog.timer; do
    if ! cmp -s "$src/$f" "$SYSTEMD/$f"; then
      act "$f 설치" put 0644 root:root "$src/$f" "$SYSTEMD/$f"
      changed=1
    fi
  done
  [ "$changed" = 0 ] || act "systemctl daemon-reload" systemctl daemon-reload
  if ! systemctl is-enabled --quiet orbit-alert-watchdog.timer || ! systemctl is-active --quiet orbit-alert-watchdog.timer; then
    act "알림 감시 타이머 켜기" systemctl enable --now orbit-alert-watchdog.timer
  fi
  say "  설치됨"
}

# ---------------------------------------------------------------- 디스크 TRIM

data_mounted() { mountpoint -q "$DATA_MOUNT"; }

# install_trim <번들>: 차량 볼륨 SSD를 1시간마다 TRIM하는 타이머(deploy/io/systemd). /data가 없는 io는 건너뛴다
install_trim() {
  local src=$1 changed=0 f
  say "[디스크 TRIM]"
  if ! data_mounted; then
    say "  건너뜀: $DATA_MOUNT 마운트 없음(차량 볼륨이 /에 있으면 기본 fstrim.timer가 맡음)"
    return 0
  fi
  for f in "$TRIM_UNIT.service" "$TRIM_UNIT.timer"; do
    if ! cmp -s "$src/$f" "$SYSTEMD/$f"; then
      act "$f 설치" put 0644 root:root "$src/$f" "$SYSTEMD/$f"
      changed=1
    fi
  done
  [ "$changed" = 0 ] || act "systemctl daemon-reload" systemctl daemon-reload
  if ! systemctl is-enabled --quiet "$TRIM_UNIT.timer" || ! systemctl is-active --quiet "$TRIM_UNIT.timer"; then
    act "$DATA_MOUNT TRIM 타이머 켜기 (1시간마다)" systemctl enable --now "$TRIM_UNIT.timer"
  fi
  say "  설치됨"
}

# trim_state: 마지막 TRIM 시각·잘라 낸 양(fstrim --verbose가 journal에 남긴 줄)과 마지막 실행 결과를 한 줄로
trim_state() {
  local last result
  last=$(journalctl -u "$TRIM_UNIT.service" -n 50 -o short-iso -q --no-pager 2>/dev/null | grep ' trimmed' | tail -n 1 |
    sed 's/^\([^ ]*\) .*\]: /\1 /' || true)
  printf '마지막: %s' "${last:-아직 없음}"
  result=$(systemctl show -p Result --value "$TRIM_UNIT.service" 2>/dev/null || true)
  [ -z "$result" ] || [ "$result" = success ] || printf ' — 마지막 실행 실패(Result=%s, journalctl -u %s.service)' "$result" "$TRIM_UNIT"
}

# ---------------------------------------------------------------- 6 분석

analysis_installed() { [ -x "$QUERY_BIN" ]; }

# query_get <절.키>: 조회 래퍼 설정 값. 파일·키가 없으면 빈 줄
query_get() {
  [ -r "$QUERY_CONFIG" ] || return 0
  python3 -c 'import json,sys
c=json.load(open(sys.argv[1]))
a,b=sys.argv[2].split(".")
print(c.get(a,{}).get(b,""))' "$QUERY_CONFIG" "$1" 2>/dev/null || true
}

# query_set <절.키>: 표준 입력 값을 조회 래퍼 설정에 넣는다. 래퍼 계정만 읽는 0600으로 바꿔 넣는다.
# 값은 명령줄에 두지 않는다(비밀값도 이 길로 쓴다). 설정을 읽지 못하면(깨진 JSON 등) 바꿔 넣지 않고 멈춘다.
query_set() {
  local out
  out=$(python3 -c 'import json,sys
p,key=sys.argv[1:3]
try:
    c=json.load(open(p))
except FileNotFoundError:
    c={}
a,b=key.split(".")
c.setdefault(a,{})[b]=sys.stdin.read()
json.dump(c,sys.stdout,indent=2,ensure_ascii=False)
print()' "$QUERY_CONFIG" "$1") || die "$QUERY_CONFIG 읽기 실패: 고친 뒤 다시 실행하세요"
  printf '%s\n' "$out" | write_new 0600 "$QUERY_USER:$QUERY_USER" "$QUERY_CONFIG"
}

# query_put <절.키> <값>: 값이 있고 지금과 다르면 바꾼다. query_default <절.키> <값>: 비었을 때만 채운다
query_put() { [ -z "$2" ] || [ "$(query_get "$1")" = "$2" ] || printf '%s' "$2" | query_set "$1"; }
query_default() { [ -n "$(query_get "$1")" ] || printf '%s' "$2" | query_set "$1"; }

# ensure_query_account: 래퍼 계정과 그 계정만 여는 설정 폴더
ensure_query_account() {
  user_exists "$QUERY_USER" ||
    act "$QUERY_USER 시스템 계정 만들기" useradd --system --no-create-home --shell /usr/sbin/nologin "$QUERY_USER"
  [ -d "$QUERY_DIR" ] || act "$QUERY_DIR 만들기 ($QUERY_USER 0700)" mkd 0700 "$QUERY_USER:$QUERY_USER" "$QUERY_DIR"
}

# query_probe <astra 주소> <known_hosts>: 래퍼 키로 astra 강제 명령에 읽기 하나를 부른다. 붙으면 0
query_probe() {
  forced_ssh "$QUERY_KEY" "$2" "$QUERY_USER@$1" -- kubectl get namespaces -o name | grep -q '^namespace/'
}

# sudoers_line: 분석 계정이 래퍼 하나만 래퍼 계정으로 부르게 한다. env_reset 기본값을 그대로 두려고 SETENV는 주지 않는다
sudoers_line() { printf '%s ALL=(%s) NOPASSWD: /usr/local/bin/orbit-query\n' "$ANALYSIS_USER" "$QUERY_USER"; }

install_sudoers() {
  local tmp
  tmp=$(mktemp)
  sudoers_line >"$tmp"
  visudo -cf "$tmp" >/dev/null || { rm -f "$tmp"; die "sudoers 형식 오류"; }
  mkdir -p "$(dirname "$SUDOERS_QUERY")"
  put 0440 root:root "$tmp" "$SUDOERS_QUERY"
  rm -f "$tmp"
}

# install_analysis <묶음 폴더> <켜기 0|1> <ES 주소> <ES 계정> <astra 주소>
install_analysis() {
  local src=$1 on=$2 es_url=$3 es_user=$4 host=$5 d why=''
  say "[6 분석]"
  if [ "$on" = 0 ] && ! analysis_installed; then
    say "  건너뜀: 켜지 않음(--analysis)"
    return 0
  fi
  command -v python3 >/dev/null 2>&1 || { say "  건너뜀: io에 python3 없음(조회 래퍼 설정을 쓰지 못함)"; return 0; }

  # 분석 계정: 홈 폴더(Claude Code 설정)와 셸을 주고, 실행 서버 그룹으로 보고서만 읽는다. docker 그룹은 root와 같아 주지 않는다
  if ! user_exists "$ANALYSIS_USER"; then
    act "$ANALYSIS_USER 계정 만들기 (홈 폴더, 실행 서버 그룹, 비밀번호 없음)" \
      useradd --create-home --shell /bin/bash --groups orbit-runserver "$ANALYSIS_USER"
  elif ! in_group "$ANALYSIS_USER" orbit-runserver; then
    act "${ANALYSIS_USER}를 orbit-runserver 그룹에 넣기 (보고서 읽기)" usermod -aG orbit-runserver "$ANALYSIS_USER"
  fi
  if in_docker_group "$ANALYSIS_USER"; then
    act "${ANALYSIS_USER}를 docker 그룹에서 빼기 (root와 같은 권한, 실행 서버 API 소켓)" gpasswd -d "$ANALYSIS_USER" docker
  fi
  ensure_query_account

  if [ -e "$src/orbit-query" ] && ! cmp -s "$src/orbit-query" "$QUERY_BIN"; then
    act "조회 래퍼 설치 ($QUERY_BIN)" put 0755 root:root "$src/orbit-query" "$QUERY_BIN"
  fi
  if [ "$(sudoers_line)" != "$(cat "$SUDOERS_QUERY" 2>/dev/null)" ]; then
    act "sudoers ($SUDOERS_QUERY 0440): ${ANALYSIS_USER} → ${QUERY_USER}로 orbit-query만" install_sudoers
  fi

  # 분석 계정이 쓰는 폴더. 실행 서버가 읽고 옮기므로 실행 서버 소유, 그룹 쓰기, 새 파일은 같은 그룹(setgid)
  for d in "$DATA" "$DATA/plans" "$DATA/requests"; do
    [ -d "$d" ] || act "$d 만들기 (0750)" mkd 0750 orbit-runserver:orbit-runserver "$d"
  done
  for d in $ANALYSIS_DIRS; do
    if [ ! -d "$DATA/$d" ]; then
      act "분석 쓰기 폴더 $DATA/$d (2770)" mkd 2770 orbit-runserver:orbit-runserver "$DATA/$d"
    elif [ -z "$(find "$DATA/$d" -maxdepth 0 -perm 2770)" ]; then
      # 손으로 먼저 만든 폴더(예: 계획 폴더 0750)는 분석 계정이 쓰지 못하므로 권한을 맞춘다
      act "분석 쓰기 폴더 $DATA/$d 권한 맞추기 (2770)" sh -c "chown orbit-runserver:orbit-runserver '$DATA/$d' && chmod 2770 '$DATA/$d'"
    fi
  done

  install_analysis_call "$src"

  if [ "$DRY" = 1 ]; then
    say "  (dry-run) 조회 래퍼 설정 주소 채우기, 래퍼 astra 키 확인"
    return 0
  fi
  # 비밀이 아닌 값: 주소·계정·파일 경로. 준 값은 바꾸고, 정해진 값은 비었을 때만 채운다
  query_put elasticsearch.url "$es_url"
  query_put elasticsearch.username "$es_user"
  query_put astra.host "$host"
  query_default grafana.url "$GRAFANA_URL"
  query_default astra.user "$QUERY_USER"
  query_default astra.identityFile /etc/orbit-query/astra_ed25519
  query_default astra.knownHostsFile /etc/orbit-query/known_hosts
  # Elasticsearch CA(efk role 내부 CA): Mac ~/.orbit/efk-ca.crt를 올렸으면 두고(바뀌었으면 바꿈), 설정이 비었을 때만 경로를 채운다
  if [ -e "$src/efk-ca.crt" ] && ! cmp -s "$src/efk-ca.crt" "$QUERY_ES_CA"; then
    act "Elasticsearch CA 설치 ($QUERY_ES_CA, $QUERY_USER 0600)" put 0600 "$QUERY_USER:$QUERY_USER" "$src/efk-ca.crt" "$QUERY_ES_CA"
  fi
  if [ -e "$QUERY_ES_CA" ]; then
    # 지난 실행이 put의 chown에서 멈췄으면 내용은 같아도 root 소유로 남으므로 소유자·권한은 매번 맞춘다
    chown "$QUERY_USER:$QUERY_USER" "$QUERY_ES_CA"
    chmod 0600 "$QUERY_ES_CA"
    query_default elasticsearch.caCert /etc/orbit-query/es-ca.crt
  fi

  # astra 강제 명령 키: 비었으면 만들고 공개키를 보인다
  if ! filled "$QUERY_KEY"; then
    gen_key "$QUERY_KEY" "$QUERY_USER:$QUERY_USER" orbit-query@io
    say "  조회 래퍼 astra 키 만듦. orbit-infrastructure query_access_callers에 name: io로 등록할 공개키(docs/io-setup.md \"astra 조회 강제 명령\"):"
    say "    $(cat "$QUERY_KEY.pub")"
  fi
  analysis_reasons
  # 처음 붙을 때 root로 받아 둔 호스트 키를 래퍼 계정 것으로
  if [ -e "$QUERY_KNOWN_HOSTS" ]; then
    chown "$QUERY_USER:$QUERY_USER" "$QUERY_KNOWN_HOSTS"
    chmod 0600 "$QUERY_KNOWN_HOSTS"
  fi
  if [ -n "$why" ]; then
    say "  설치됨, 조회 일부 못 함: $why"
  else
    say "  설치됨"
  fi
}

# install_analysis_call <묶음 폴더>: 실행 서버가 분석 계정 Claude를 부르는 길(#108). 실행기, 소켓·유닛,
# 무인 실행 토큰 파일(빈 파일), 분석 계정 Claude Code 지침·설정(root 0644, 분석 계정이 바꾸지 못함).
# Claude Code 설치와 인증은 사람이 한다(docs/io-setup.md "Claude Code 설치와 인증").
install_analysis_call() {
  local src=$1 u f changed=0
  if [ -e "$src/orbit-analysis" ] && ! cmp -s "$src/orbit-analysis" "$ANALYSIS_BIN"; then
    act "분석 실행기 설치 ($ANALYSIS_BIN)" put 0755 root:root "$src/orbit-analysis" "$ANALYSIS_BIN"
  fi
  [ -d "$ANALYSIS_ETC" ] || act "$ANALYSIS_ETC 만들기 (root 0700)" mkd 0700 root:root "$ANALYSIS_ETC"
  [ -e "$CLAUDE_TOKEN" ] || act "빈 claude-token 만들기 (root 0600, 분석 유닛이 읽음)" put 0600 root:root /dev/null "$CLAUDE_TOKEN"
  for u in $ANALYSIS_UNITS; do
    if [ -e "$src/$u" ] && ! cmp -s "$src/$u" "$SYSTEMD/$u"; then
      act "unit 설치 ($SYSTEMD/$u)" put 0644 root:root "$src/$u" "$SYSTEMD/$u"
      changed=1
    fi
  done
  [ "$changed" = 0 ] || act "systemctl daemon-reload" systemctl daemon-reload
  if ! systemctl is-enabled --quiet orbit-analysis.socket || ! systemctl is-active --quiet orbit-analysis.socket; then
    act "분석 소켓 켜기 ($ANALYSIS_SOCKET, 실행 서버만 붙음)" systemctl enable --now orbit-analysis.socket
  elif [ "$changed" = 1 ]; then
    act "분석 소켓 다시 시작" systemctl restart orbit-analysis.socket
  fi
  [ -d "$CLAUDE_DIR" ] || act "$CLAUDE_DIR 만들기 ($ANALYSIS_USER 0700)" mkd 0700 "$ANALYSIS_USER:$ANALYSIS_USER" "$CLAUDE_DIR"
  [ -d "$ANALYSIS_SHARE" ] || act "$ANALYSIS_SHARE 만들기 (root 0755, 설치본)" mkd 0755 root:root "$ANALYSIS_SHARE"
  for f in $CLAUDE_FILES; do
    [ -e "$src/claude-$f" ] || continue
    if ! cmp -s "$src/claude-$f" "$ANALYSIS_SHARE/$f"; then
      act "Claude Code $f 설치본 ($ANALYSIS_SHARE/$f, root 0644)" put 0644 root:root "$src/claude-$f" "$ANALYSIS_SHARE/$f"
    fi
    if ! cmp -s "$src/claude-$f" "$CLAUDE_DIR/$f"; then
      act "Claude Code $f 설치 ($CLAUDE_DIR/$f, root 0644)" put 0644 root:root "$src/claude-$f" "$CLAUDE_DIR/$f"
    fi
  done
}

# claude_authed: 분석 계정 Claude Code 인증이 있는지(무인 실행 토큰 또는 구독 로그인). 파일만 본다
claude_authed() { filled "$CLAUDE_TOKEN" || [ -s "$CLAUDE_DIR/.credentials.json" ]; }

# analysis_call_why: 실행 서버가 아직 분석을 부르지 못하는 이유를 why_call에 둔다(비면 부를 수 있음). 읽기만 한다
analysis_call_why() {
  why_call=''
  [ -x "$ANALYSIS_BIN" ] || why_call="${why_call:+$why_call, }분석 실행기 없음(--analysis)"
  systemctl is-active --quiet orbit-analysis.socket || why_call="${why_call:+$why_call, }분석 소켓 꺼짐"
  [ -x "$CLAUDE_BIN" ] || why_call="${why_call:+$why_call, }Claude Code 없음(분석 계정에 사람이 설치)"
  claude_authed || why_call="${why_call:+$why_call, }Claude 인증 없음(claude setup-token 토큰 또는 구독 로그인)"
  return 0
}

# claude_state: 분석 계정 Claude Code 설치(버전)·인증을 읽기만 해서 한 줄로
claude_state() {
  local v auth
  if [ -x "$CLAUDE_BIN" ]; then
    v=$(runuser -u "$ANALYSIS_USER" -- "$CLAUDE_BIN" --version </dev/null 2>/dev/null | head -n 1)
    v="설치됨(${v:-버전 못 읽음})"
  else
    v="없음"
  fi
  if filled "$CLAUDE_TOKEN"; then
    auth="무인 실행 토큰"
  elif [ -s "$CLAUDE_DIR/.credentials.json" ]; then
    auth="구독 로그인(~/.claude)"
  else
    auth="없음"
  fi
  printf 'Claude Code %s, 인증 %s' "$v" "$auth"
}

# analysis_reasons: 조회 래퍼로 아직 못 하는 조회와 이유를 부른 쪽의 why에 덧붙인다(astra는 실제로 붙어 본다)
analysis_reasons() {
  [ -n "$(query_get grafana.token)" ] || add_why "Grafana Viewer 토큰 없음(--analysis로 입력)"
  if [ -z "$(query_get elasticsearch.url)" ] || [ -z "$(query_get elasticsearch.password)" ]; then
    add_why "Elasticsearch 읽기 계정 없음(--es-url·--es-user)"
  fi
  local ca
  ca=$(query_get elasticsearch.caCert)
  if [ -n "$ca" ]; then
    [ -r "$R$ca" ] || add_why "Elasticsearch CA 파일 없음($ca)"
  else
    case $(query_get elasticsearch.url) in
      https://*) add_why "Elasticsearch CA 없음(Mac ~/.orbit/efk-ca.crt)" ;;
    esac
  fi
  local host
  host=$(query_get astra.host)
  if [ -z "$host" ]; then
    add_why "astra 주소 없음(--query-host 또는 --fault-host)"
  elif ! query_probe "$host" "$QUERY_KNOWN_HOSTS"; then
    add_why "astra 조회 강제 명령 안 됨(공개키 등록·orbit-query-astra·읽기 전용 kubeconfig 대기)"
  fi
}

# as_analysis <명령...>: 분석 계정으로 실행한다(권한 점검용, 읽기만)
as_analysis() { runuser -u "$ANALYSIS_USER" -- "$@" </dev/null >/dev/null 2>&1; }

# isolation <항목> <기대> <실제>
isolation() { if [ "$2" = "$3" ]; then say "  [ok] $1 → $3"; else say "  [다름] $1 — 기대: $2 / 실제: $3"; fi; }
# expect_denied <항목> <된 때 실제> <명령...>, expect_allowed <항목> <명령...>: 분석 계정으로 해 보고 맞춰 본다
expect_denied() {
  local what=$1 done=$2
  shift 2
  if as_analysis "$@"; then isolation "$what" 거부 "$done"; else isolation "$what" 거부 거부; fi
}
expect_allowed() {
  local what=$1
  shift
  if as_analysis "$@"; then isolation "$what" 됨 됨; else isolation "$what" 됨 거부; fi
}

# analysis_isolation: 분석 계정이 바꾸는 권한이 없는지 그 계정으로 실제로 해 본다. 읽기·연결만 하고 바꾸지 않는다
analysis_isolation() {
  say "[분석 계정 권한 점검] (${ANALYSIS_USER}로 읽기·연결만 해 봄)"
  local f d
  if in_docker_group "$ANALYSIS_USER"; then isolation "docker 그룹" 아님 "들어 있음"; else isolation "docker 그룹" 아님 아님; fi
  for f in "$ETC/orbit-fault-key" "$ETC/vault-secret-id" "$ETC/ota-admin-token" "$QUERY_CONFIG" "$QUERY_KEY"; do
    expect_denied "${f#"$R"} 읽기" 읽힘 test -r "$f"
  done
  expect_denied "실행 서버 API 소켓(작업 넣기)" 붙음 curl -fsS -m 3 --unix-socket "$API_SOCKET" "$HEALTH_URL"
  expect_allowed "보고서 폴더 ${DATA#"$R"} 읽기" test -r "$DATA"
  for d in $ANALYSIS_DIRS; do
    expect_allowed "${DATA#"$R"}/$d 쓰기" test -w "$DATA/$d"
  done
  expect_denied "orbit-query kubectl delete" 실행됨 sudo -n -u "$QUERY_USER" /usr/local/bin/orbit-query kubectl delete pod x
  expect_denied "${CLAUDE_TOKEN#"$R"} 읽기" 읽힘 test -r "$CLAUDE_TOKEN"
  expect_denied "분석 소켓(분석 호출 시작)" 붙음 test -w "$ANALYSIS_SOCKET"
  expect_denied "Claude Code 설정 파일 쓰기" 됨 test -w "$CLAUDE_DIR/settings.json"
  for f in $CLAUDE_FILES; do
    if cmp -s "$CLAUDE_DIR/$f" "$ANALYSIS_SHARE/$f"; then
      isolation "${CLAUDE_DIR#"$R"}/$f 설치본과 같음" 같음 같음
    else
      isolation "${CLAUDE_DIR#"$R"}/$f 설치본과 같음" 같음 "다름(다르면 분석을 부르지 않음, install.sh로 다시 설치)"
    fi
  done
}

# install [--bundle <폴더>] [--fault-host <주소>] [--vault-role-id <id>]
#         [--analysis] [--es-url <주소>] [--es-user <계정>] [--query-host <astra 주소>]
cmd_install() {
  local bundle='' fault_host='' role_id='' analysis=0 es_url='' es_user='' query_host=''
  while [ $# -gt 0 ]; do
    case $1 in
      --bundle) bundle=$2; shift 2 ;;
      --fault-host) fault_host=$2; shift 2 ;;
      --vault-role-id) role_id=$2; shift 2 ;;
      --analysis) analysis=1; shift ;;
      --es-url) es_url=$2; shift 2 ;;
      --es-user) es_user=$2; shift 2 ;;
      --query-host) query_host=$2; shift 2 ;;
      *) die "모르는 install 인자: $1" ;;
    esac
  done
  [ -n "$bundle" ] || die "--bundle이 필요합니다"

  # 실행 서버 설치가 멈춰도 디스크 TRIM은 걸리도록 먼저 한다
  install_trim "$bundle"

  say "[2 실행 서버]"
  user_exists orbit-runserver ||
    act "orbit-runserver 시스템 계정 만들기" useradd --system --no-create-home --shell /usr/sbin/nologin orbit-runserver
  [ -d "$ETC" ] || act "$ETC 만들기 (root:docker 0750)" mkd 0750 root:docker "$ETC"
  local f missing=
  for f in $CREDS; do
    [ -e "$ETC/$f" ] || act "빈 $f 만들기 (root 0600)" put 0600 root:root /dev/null "$ETC/$f"
  done
  if [ -e "$bundle/vault-ca.crt" ] && [ ! -e "$VAULT_CA" ]; then
    act "Vault CA 설치 ($VAULT_CA, 0644)" put 0644 root:root "$bundle/vault-ca.crt" "$VAULT_CA"
  fi

  # 4 인프라 장애: astra에 붙을 때만 -fault-host를 붙인다. 스크립트는 플래그를 더하기만 하고 바꾸거나 지우지 않는다.
  local args new old role_old
  args=$(run_args)
  new=$args
  old=$(arg_value -fault-host)
  if [ -n "$fault_host" ] && [ -n "$old" ] && [ "$fault_host" != "$old" ]; then
    say "  인프라 장애: 이미 -fault-host $old가 있어 바꾸지 않음. 바꾸려면 $RUN_ENV를 직접 고친 뒤 다시 실행"
  fi
  role_old=$(arg_value -vault-role-id)
  if [ -n "$role_id" ] && [ -n "$role_old" ] && [ "$role_id" != "$role_old" ]; then
    say "  자동 회차: 이미 -vault-role-id가 있어 바꾸지 않음. 바꾸려면 $RUN_ENV를 직접 고친 뒤 다시 실행"
  fi
  if [ -n "$fault_host" ] && [ -z "$old" ]; then
    local rc=0
    setup_fault_key "$fault_host" || rc=$?
    if [ "$rc" = 0 ]; then
      new="$new -fault-host $fault_host"
    elif [ "$rc" = 1 ]; then
      say "  인프라 장애: astra orbit-fault 접속 안 됨, -fault-host를 붙이지 않음(공개키 등록·orbit-infrastructure 준비 대기)"
    fi
  fi
  # 5 자동 회차: role id, secret id, Vault CA가 모두 있을 때만
  if [ -n "$role_id" ] && [ -z "$role_old" ]; then
    if filled "$ETC/vault-secret-id" && [ -e "$VAULT_CA" ]; then
      new="$new -vault-role-id $role_id"
    else
      say "  자동 회차: vault-secret-id 또는 Vault CA가 없어 -vault-role-id를 붙이지 않음"
    fi
  fi
  [ ! -e "$ETC/schedule.json" ] || [ -n "$(arg_value -schedule-file)" ] || new="$new -schedule-file $ETC/schedule.json"
  # 6 분석 호출: 분석 소켓이 켜져 있고 분석 계정 Claude Code가 설치·인증됐을 때만(소켓은 6 분석이 켠다)
  if [ -z "$(arg_value -analysis-socket)" ] && analysis_call_why && [ -z "$why_call" ]; then
    new="$new -analysis-socket $ANALYSIS_SOCKET"
  fi
  [ ! -e "$ETC/criteria.json" ] || [ -n "$(arg_value -criteria-file)" ] || new="$new -criteria-file $ETC/criteria.json"
  new=${new# }
  local restart=0
  if [ "$new" != "$args" ]; then
    act "runserver.env 갱신: ORBIT_RUNSERVER_ARGS=$new" set_env_line "$RUN_ENV" 0644 root:root ORBIT_RUNSERVER_ARGS "$new"
    restart=1
  fi

  if [ -e "$bundle/orbit-runserver" ] && ! cmp -s "$bundle/orbit-runserver" "$BIN"; then
    act "실행 파일 설치 ($BIN)" put 0755 root:root "$bundle/orbit-runserver" "$BIN"
    restart=1
  fi
  for f in $CREDS; do
    [ -e "$ETC/$f" ] || missing="$missing $f"
  done
  if [ -n "$missing" ] && [ "$DRY" = 0 ]; then
    die "자격증명 파일이 없어 unit을 적용하지 않습니다:$missing"
  fi
  if ! cmp -s "$bundle/orbit-runserver.service" "$UNIT"; then
    act "unit 설치 ($UNIT)" put 0644 root:root "$bundle/orbit-runserver.service" "$UNIT"
    act "systemctl daemon-reload" systemctl daemon-reload
    restart=1
  fi
  systemctl is-enabled --quiet orbit-runserver || act "orbit-runserver 켜기 (부팅 때 시작)" systemctl enable orbit-runserver
  systemctl is-active --quiet orbit-runserver || restart=1
  # 새로 쓴 자격증명은 다시 시작해야 서비스가 읽는다
  [ ! -e "$CREDS_CHANGED" ] || restart=1
  if [ "$restart" = 1 ]; then
    act "orbit-runserver 다시 시작" systemctl restart orbit-runserver
    [ "$DRY" = 1 ] || rm -f "$CREDS_CHANGED"
  else
    say "  바뀐 것 없음, 다시 시작하지 않음"
  fi
  if [ "$DRY" = 0 ]; then
    local body='' up=0
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
      health_body && { up=1; break; }
      sleep 1
    done
    [ "$up" = 1 ] || die "/v1/health가 응답하지 않습니다. journalctl -u orbit-runserver -n 30을 확인하세요"
    say "  /v1/health: $body"
  fi

  install_watchdog "$bundle"
  install_analysis "$bundle" "$analysis" "$es_url" "$es_user" "${query_host:-$fault_host}"
}

# ---------------------------------------------------------------- 요약과 다른 저장소 약속 점검

# grafana_get <경로> [curl -G 인자...]: Grafana 토큰으로 GET. 토큰은 표준 입력 설정(-K -)으로 넘겨 명령줄에 남지 않는다.
grafana_get() { grafana_get_as "$(<"$ETC/grafana-token")" "$@"; }
# json_strings <파이썬 식>: 표준 입력 JSON을 j로 읽어 식이 내는 문자열 목록을 줄마다 찍는다
json_strings() {
  python3 -c 'import json,sys
j=json.load(sys.stdin)
for v in sorted(set(eval(sys.argv[1]))): print(v)' "$1" 2>/dev/null
}
# missing_of <원하는 목록> <있는 목록(줄마다)>
missing_of() {
  local want m=
  for want in $1; do
    printf '%s\n' "$2" | grep -qx -- "$want" || m="$m $want"
  done
  printf '%s' "${m# }"
}

# contract <결과> <항목> <약속> <실제> <몫>
contract() { say "  [$1] $2 — 약속: $3 / 실제: $4 — $5"; }
# label_contract <항목> <원하는 값들> <몫> <있는 값(줄마다)>: 원하는 값이 모두 있으면 ok
label_contract() {
  local have miss
  have=$(printf '%s' "$4" | tr '\n' ' ')
  miss=$(missing_of "$2" "$4")
  if [ -z "$miss" ]; then
    contract ok "$1" "$2" "${have:-없음}" "$3"
  else
    contract 다름 "$1" "$2" "빠짐: $miss / 있음: ${have:-없음}" "$3"
  fi
}

cmd_contracts() {
  say "[다른 저장소 약속 점검] (읽기만 함)"
  if am_ok; then
    contract ok "io → metric VM 9093" "Watchdog 알림 조회" "Watchdog 보임" orbit-infrastructure
  else
    contract 다름 "io → metric VM 9093" "Watchdog 알림 조회" "접속 안 됨 또는 Watchdog 없음(metric ORBIT-METRICS·fw nftables에 io 출발지 허용 필요)" orbit-infrastructure
  fi
  if discord_ok; then
    contract ok "io → discord.com:443" "나가기 허용" "접속됨" orbit-infrastructure
  else
    contract 다름 "io → discord.com:443" "나가기 허용" "접속 안 됨" orbit-infrastructure
  fi

  local host out
  host=$(arg_value -fault-host)
  if [ -z "$host" ] || ! filled "$FAULT_KEY"; then
    contract "못 봄" "astra orbit-fault 강제 명령 키" "ssh orbit-fault list" "-fault-host·실행 서버 키 없음" "orbit-infrastructure·이 저장소 astra 등록"
  else
    out=$(fault_list "$host" "$FAULT_KNOWN_HOSTS" || true)
    if printf '%s\n' "$out" | grep -q '^fault infra.vm-poweroff ' && printf '%s\n' "$out" | grep -q '^target ota-main/orbit-server '; then
      contract ok "astra orbit-fault 강제 명령 키" "ssh orbit-fault list" "부품·대상 목록 나옴" "orbit-infrastructure·이 저장소 astra 등록"
    else
      contract 다름 "astra orbit-fault 강제 명령 키" "ssh orbit-fault list" "목록이 안 나옴(키 미등록·from= 주소·스크립트 미설치)" "orbit-infrastructure·이 저장소 astra 등록"
    fi
  fi
  contract "못 봄" "orbit-fault kubeconfig 허용 동작" "파드 삭제·Deployment scale만" "io 키는 강제 명령이라 볼 수 없음. Mac에서 --astra <호스트>로 확인" "orbit-infrastructure·orbit-gitops RBAC"

  local rid code
  rid=$(arg_value -vault-role-id)
  if [ -z "$rid" ] || ! filled "$ETC/vault-secret-id" || [ ! -e "$VAULT_CA" ]; then
    contract "못 봄" "Vault AppRole 로그인" "loadtest-runserver AppRole" "role id·secret id·Vault CA 중 빠짐" orbit-infrastructure
  else
    # 값은 표준 입력 본문으로만 넘긴다. 받은 토큰은 찍지 않고 15분 TTL로 저절로 끝난다.
    code=$(printf '{"role_id":"%s","secret_id":"%s"}' "$rid" "$(<"$ETC/vault-secret-id")" |
      curl -sS -m 10 -o /dev/null -w '%{http_code}' --cacert "$VAULT_CA" -X POST --data-binary @- "$VAULT_ADDR/v1/auth/approle/login" 2>/dev/null || true)
    if [ "$code" = 200 ]; then
      contract ok "Vault AppRole 로그인" "io 출발지에서 로그인" "로그인됨" orbit-infrastructure
    else
      contract 다름 "Vault AppRole 로그인" "io 출발지에서 로그인" "HTTP ${code:-000}(role·secret id·출발 주소 제한 확인)" orbit-infrastructure
    fi
  fi

  if ! filled "$ETC/grafana-token"; then
    contract "못 봄" "Grafana 지표 label" "orbit_vip_owner·kube-state-metrics" "Grafana 토큰 없음" "orbit-infrastructure·orbit-gitops"
    return 0
  fi
  if ! command -v python3 >/dev/null 2>&1; then
    contract "못 봄" "Grafana 지표 label" "orbit_vip_owner·kube-state-metrics" "io에 python3 없음" "orbit-infrastructure·orbit-gitops"
    return 0
  fi
  local p=/api/datasources/proxy/uid/prometheus/api/v1
  label_contract "orbit_vip_owner pair label" "$VIP_PAIRS" "orbit-infrastructure(#228/#233)" \
    "$(grafana_get "$p/label/pair/values" --data-urlencode 'match[]=orbit_vip_owner' | json_strings 'j["data"]' || true)"
  label_contract "kube_deployment_status_replicas_available cluster label" "$CLUSTERS" orbit-gitops \
    "$(grafana_get "$p/label/cluster/values" --data-urlencode 'match[]=kube_deployment_status_replicas_available' | json_strings 'j["data"]' || true)"
  label_contract "kube_pod_container_info image_spec label(namespace)" "ota cdn" orbit-gitops \
    "$(grafana_get "$p/query" --data-urlencode 'query=count by (namespace) (kube_pod_container_info{namespace=~"ota|cdn",image_spec!=""})' |
      json_strings '[r["metric"].get("namespace","") for r in j["data"]["result"]]' || true)"
}

# stored_token_auth: io에 저장된 OTA·Grafana 토큰도 쓸 때와 같은 읽기 요청으로 다시 본다(만료·권한 변경)
stored_token_auth() {
  say "[저장된 토큰 인증 확인] (읽기만 함)"
  local f
  for f in ota-admin-token grafana-token; do
    if filled "$ETC/$f"; then
      token_auth "$f" "$(<"$ETC/$f")"
      say "  [$auth] $f — $auth_why"
    else
      say "  [못 봄] $f — 비어 있음(install.sh로 입력)"
    fi
  done
}

cmd_status() {
  say "[요약]"
  local why='' user
  user=$(app_user)
  { command -v docker >/dev/null 2>&1 && systemctl is-active --quiet docker; } || add_why "Docker 없음"
  if [ -n "$user" ] && [ "$user" != root ] && ! in_docker_group "$user"; then
    add_why "$user docker 그룹 아님"
  fi
  agent_env_ok || add_why "agent.env 등록 키 없음"
  netem_loaded || add_why "sch_netem 없음"
  local s1=0 s2=0 s4=0 s5=0 sch=0
  if [ -z "$why" ]; then say "  1 앱: 설치됨"; s1=1; else say "  1 앱: 빠짐 — $why"; fi

  local body=''
  if systemctl is-active --quiet orbit-runserver && health_body; then
    say "  2 실행 서버: 설치됨 — $body"
    s2=1
  elif [ ! -e "$UNIT" ]; then
    say "  2 실행 서버: 빠짐 — unit 없음"
  else
    say "  2 실행 서버: 빠짐 — 서비스가 돌지 않거나 /v1/health 응답 없음"
  fi
  local f empty=
  for f in ota-admin-token grafana-token; do filled "$ETC/$f" || empty="$empty $f"; done
  [ -z "$empty" ] || say "    필수 값 비어 있음:$empty"

  if systemctl is-active --quiet orbit-alert-watchdog.timer; then
    say "  3 알림 감시: 설치됨"
  else
    why=''
    watchdog_reasons
    say "  3 알림 감시: 건너뜀 — ${why:-설치 안 됨(다시 실행하면 설치)}"
  fi

  if systemctl is-active --quiet "$TRIM_UNIT.timer"; then
    say "  디스크 TRIM($DATA_MOUNT): 켜짐 — $(trim_state)"
  elif data_mounted; then
    say "  디스크 TRIM($DATA_MOUNT): 건너뜀 — 설치 안 됨(다시 실행하면 설치)"
  else
    say "  디스크 TRIM($DATA_MOUNT): 건너뜀 — $DATA_MOUNT 마운트 없음"
  fi

  if [ -n "$(arg_value -fault-host)" ] && filled "$FAULT_KEY"; then
    say "  4 인프라 장애: 켜짐 (-fault-host $(arg_value -fault-host))"
    s4=1
  elif filled "$FAULT_KEY"; then
    say "  4 인프라 장애: 건너뜀 — 키는 있으나 astra 접속 확인 전(--fault-host로 다시 실행)"
  else
    say "  4 인프라 장애: 건너뜀 — astra 주소 없음(--fault-host)"
  fi

  why=
  [ -n "$(arg_value -vault-role-id)" ] || add_why "-vault-role-id 없음(--vault-role-id)"
  filled "$ETC/vault-secret-id" || add_why "vault-secret-id 비어 있음"
  filled "$ETC/cdn-edge-token" || add_why "cdn-edge-token 비어 있음"
  [ -e "$VAULT_CA" ] || add_why "Vault CA 없음(~/.orbit/vault-ca.crt)"
  if [ -z "$why" ]; then say "  5 자동 회차: 켜짐"; s5=1; else say "  5 자동 회차: 건너뜀 — $why"; fi
  if [ -n "$(arg_value -schedule-file)" ] && [ -e "$ETC/schedule.json" ]; then
    say "    일정: 켤 수 있음 (POST /v1/schedule/on)"
    sch=1
  else
    say "    일정: 건너뜀 — $ETC/schedule.json 없음(값은 기준 시험 뒤 정함)"
  fi
  local s6=0
  if analysis_installed && [ -e "$SUDOERS_QUERY" ] && user_exists "$ANALYSIS_USER"; then
    why=''
    analysis_reasons
    if [ -z "$why" ]; then say "  6 분석(orbit-query): 설치됨"; s6=1; else say "  6 분석(orbit-query): 설치됨, 조회 일부 못 함 — $why"; fi
    analysis_call_why
    if [ -n "$(arg_value -analysis-socket)" ] && [ -z "$why_call" ]; then
      say "    Claude 분석 호출: 켜짐 (-analysis-socket) — $(claude_state)"
    elif [ -z "$why_call" ]; then
      say "    Claude 분석 호출: 건너뜀 — -analysis-socket 없음(다시 실행하면 붙음) — $(claude_state)"
    else
      say "    Claude 분석 호출: 건너뜀 — $why_call — $(claude_state)"
    fi
  else
    say "  6 분석(orbit-query): 건너뜀 — 켜지 않음(--analysis)"
  fi

  say "[지금 돌릴 수 있는 시험]"
  if [ "$s1$s2" = 11 ]; then
    say "  - 관리 앱 실행 서버 모드로 시나리오 작업(기준 시험) 넣기, 차량 장애(netem)"
    [ "$s4" = 0 ] || say "  - 인프라 장애 넣기·자동 복구"
    [ "$s5" = 0 ] || say "  - 자동 회차"
    [ "$sch" = 0 ] || say "  - 일정(기준·상시 시험)"
    [ "$s6" = 0 ] || say "  - 분석 계정의 조회 래퍼 조회(Grafana·로그 검색·kubectl get·서비스 로그)"
  else
    say "  - 없음: 1 앱·2 실행 서버가 먼저 필요"
  fi
  stored_token_auth
  cmd_contracts
  ! user_exists "$ANALYSIS_USER" || analysis_isolation
}

cmd_version() {
  [ -x "$BIN" ] && "$BIN" -version 2>/dev/null || true
}

main() {
  if [ "${1:-}" = --dry-run ]; then
    DRY=1
    shift
  fi
  local cmd=${1:-}
  shift || true
  [ "$cmd" = version ] || [ "$(id -u)" = 0 ] || die "root로 불러야 합니다"
  # 비밀값을 받는 write-secret 밖에서는 표준 입력을 쓰지 않는다(ssh·curl이 먹지 않게)
  [ "$cmd" = write-secret ] || exec </dev/null
  case $cmd in
    check) cmd_check ;;
    needs) cmd_needs "$@" ;;
    write-secret) cmd_write_secret "$@" ;;
    install) cmd_install "$@" ;;
    status) cmd_status ;;
    version) cmd_version ;;
    *) die "모르는 단계: $cmd" ;;
  esac
}

main "$@"
