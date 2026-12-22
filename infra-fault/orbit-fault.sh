#!/usr/bin/env bash
# io가 astra에서 인프라 장애를 넣고 되돌리는 스크립트.
# astra의 orbit-fault 계정 authorized_keys에 강제 명령(command=)으로만 걸어 둔다. 셸은 주지 않는다.
#
# 받는 명령(SSH_ORIGINAL_COMMAND, 공백으로 나눈 단어):
#   list                 받는 동작과 대상
#   status               풀리지 않은 장애 모두
#   <장애 부품> <대상>   장애 넣기. 같은 장비나 같은 쌍 반대쪽에 풀리지 않은 장애가 있으면 거부
#   <복구 부품> <대상>   그 장비의 지금 장애 되돌리기. 지금 장애의 복구 짝·대상과 같아야 함.
#                        지금 장애가 없으면 그 장비에서 마지막으로 되돌린 장애의 복구 짝·대상과 같을 때만
#                        정한 시간(설정 rerun_minutes) 안에서 다시 복구한다
# 장애는 장비마다 하나다. VM과 그 VM의 서비스는 같은 장비로 본다. 장비가 다르면 함께 넣을 수 있다.
# 부품 ID와 대상 이름, 대상의 쌍·쪽·장비는 app/internal/catalog와 같다(catalog/faultscript_test.go가 대조).
#
# 인자: $1 = 부른 쪽 이름(authorized_keys의 command="... io"). 기록에 남긴다.
# shellcheck disable=SC2086 # 목록 변수($VMS 등)는 공백으로 나눠 넘긴다
set -euo pipefail
umask 027

CALLER=${1:-unknown}
STATE_DIR=${ORBIT_FAULT_STATE_DIR:-/var/lib/orbit-fault}
LOG_FILE=${ORBIT_FAULT_LOG:-/var/log/orbit-fault/fault.log}
CONF_DIR=${ORBIT_FAULT_CONF_DIR:-/etc/orbit-fault}
# 장비마다 파일 하나(이름은 slot_key). 풀리지 않은 장애는 active.d에 둔다
ACTIVE_DIR=$STATE_DIR/active.d
# 장비마다 마지막으로 되돌린 장애. 복구가 끝나면 active.d의 파일을 여기로 옮기고, 그 장비에 새 장애를 넣으면 지운다
LAST_DIR=$STATE_DIR/last.d
# 장비마다 잠금. 장애를 넣거나 되돌리는 동안 잡는다
LOCK_DIR=$STATE_DIR/lock.d
# 상태를 보고 고치는 동안만 잠깐 잡는 잠금과 기다리는 시간(초). 복구가 오래 걸려도 다른 장비를 막지 않는다
STATE_LOCK=$STATE_DIR/lock
STATE_LOCK_WAIT=30
# 이번 호출이 다루는 장비의 파일. do_part가 정한다
STATE_FILE=
LAST_FILE=
# 설정 파일(한 줄에 "<키> <값>"). 없으면 기본값을 쓴다
CONF_FILE=${ORBIT_FAULT_CONF:-$CONF_DIR/orbit-fault.conf}
# 마지막 장애를 되돌린 뒤 같은 복구를 다시 받는 시간(분). 0이면 받지 않는다
DEFAULT_RERUN_MINUTES=60

# VM·물리 호스트에 들어갈 때 쓰는 계정과 키 (orbit-infrastructure가 만든다)
REMOTE_USER=orbit-fault
SSH_KEY=$CONF_DIR/id_ed25519
# 이 스크립트가 도는 물리 호스트. 여기의 VM은 원격 연결 없이 virsh로 다룬다
LOCAL_HOST=astra
# NIC 끊기는 VM 안쪽 NIC(관리·구역 망 브리지)를 끊는다
LAN_BRIDGE=br0
ROLLOUT_TIMEOUT=300s

# 대상 목록. vault·log·metric·secure·astra·io는 넣지 않는다
VMS="fw-1 fw-2 rp-core-1 rp-core-2 rp-ota-1 rp-ota-2 rp-cdn-1 rp-cdn-2
ota-main-1 ota-main-2 ota-main-3 ota-sub-1 ota-sub-2 ota-sub-3
cdn-main-1 cdn-main-2 cdn-main-3 cdn-sub-1 cdn-sub-2 cdn-sub-3"
WORKLOADS="ota-main/orbit-server ota-main/traefik ota-sub/orbit-server ota-sub/traefik
cdn-main/edge cdn-main/traefik cdn-sub/edge cdn-sub/traefik"
# 장애 부품, 복구 짝, 받는 대상 갈래 (catalog의 인프라 장애 부품과 같다)
PARTS="infra.vm-poweroff recovery.vm-start vm
infra.vm-nic-down recovery.vm-nic-up vm
infra.service-stop recovery.service-start service
infra.pod-delete recovery.pod-ready workload
infra.deployment-zero recovery.deployment-restore workload"

# --- 목록 ---

vm_services() {
  case $1 in
    fw-*) echo keepalived ;;
    rp-*) echo nginx keepalived ;;
    *) echo k3s ;;
  esac
}

services() {
  local vm s
  for vm in $VMS; do
    for s in $(vm_services "$vm"); do echo "$vm:$s"; done
  done
}

in_list() {
  local x=$1 y
  shift
  for y in "$@"; do [ "$x" = "$y" ] && return 0; done
  return 1
}

# shellcheck disable=SC2046 # 목록은 공백으로 나눠 넘긴다
target_class() {
  if in_list "$1" $VMS; then echo vm
  elif [[ $1 == *:* ]] && in_list "${1%%:*}" $VMS && in_list "${1#*:}" $(vm_services "${1%%:*}"); then echo service
  elif in_list "$1" $WORKLOADS; then echo workload
  else return 1
  fi
}

# target_host <대상>: 대상의 VM·클러스터 부분(rp-cdn-2:nginx → rp-cdn-2, ota-main/edge → ota-main)
target_host() {
  echo "${1%%[:/]*}"
}

# target_pair <대상>: 한쪽이 내려가면 다른 쪽이 받는 쌍(catalog Target.Pair)
target_pair() {
  case $(target_host "$1") in
    fw-*) echo fw ;;
    rp-core-*) echo rp-core ;;
    rp-ota-*) echo rp-ota ;;
    rp-cdn-*) echo rp-cdn ;;
    ota-*) echo ota ;;
    cdn-*) echo cdn ;;
  esac
}

# target_side <대상>: 쌍 안의 자리(catalog Target.Side). fw·rp는 1이 main, 클러스터는 이름의 main·sub
target_side() {
  case $(target_host "$1") in
    fw-1 | rp-*-1 | *-main | *-main-*) echo main ;;
    *) echo sub ;;
  esac
}

# target_slot <대상>: 장애를 하나만 받는 장비(catalog Target.Slot). VM의 서비스는 그 VM이고, 나머지는 대상 그대로다
target_slot() {
  echo "${1%%:*}"
}

# slot_key <대상>: 장비별 상태·잠금 파일 이름. 워크로드의 '/'는 파일 이름에 못 써서 '_'로 바꾼다
slot_key() {
  local slot
  slot=$(target_slot "$1")
  echo "${slot//\//_}"
}

# part_row <부품>: 장애·복구 어느 쪽 ID든 그 부품의 줄("장애 복구 갈래")
part_row() {
  echo "$PARTS" | awk -v p="$1" '$1 == p || $2 == p { print; exit }'
}

# --- 실행 수단 ---

vm_host() {
  case $1 in
    ota-main-*) echo sol ;;
    ota-sub-*) echo mercury ;;
    cdn-main-*) echo vesper ;;
    cdn-sub-*) echo terra ;;
    *) echo "$LOCAL_HOST" ;;
  esac
}

virsh_for() {
  local vm=$1 host
  shift
  host=$(vm_host "$vm")
  if [ "$host" = "$LOCAL_HOST" ]; then
    virsh -c qemu:///system "$@"
  else
    virsh -c "qemu+ssh://$REMOTE_USER@$host/system?keyfile=$SSH_KEY" "$@"
  fi
}

vm_ssh() {
  local vm=$1
  shift
  ssh -i "$SSH_KEY" -o BatchMode=yes -o IdentitiesOnly=yes -o ConnectTimeout=10 "$REMOTE_USER@$vm" "$@"
}

workload_ns() {
  case ${1#*/} in
    orbit-server) echo ota ;;
    edge) echo cdn ;;
    traefik) echo kube-system ;;
  esac
}

workload_selector() {
  case ${1#*/} in
    orbit-server) echo app=orbit-server ;;
    edge) echo app=cdn-edge ;;
    traefik) echo app.kubernetes.io/name=traefik ;;
  esac
}

workload_deployments() {
  case ${1#*/} in
    orbit-server) echo orbit-server ;;
    edge) echo edge-seoul edge-daejeon edge-busan ;;
    traefik) echo traefik ;;
  esac
}

# kube <워크로드> <kubectl 인자...>: 그 클러스터·namespace로 kubectl
kube() {
  local wl=$1
  shift
  kubectl --kubeconfig "$CONF_DIR/kube/orbit-${wl%%/*}.yaml" -n "$(workload_ns "$wl")" "$@"
}

# --- 상태와 기록 ---

# state_get <키> [파일]: 상태 파일(기본은 이번 장비의 지금 장애)에서 그 키의 값
state_get() {
  awk -v k="$1" '$1 == k { sub(/^[^ ]+ /, ""); print; exit }' "${2:-$STATE_FILE}"
}

# rerun_minutes: 설정의 rerun_minutes. 없으면 기본값, 숫자가 아니면 거부
rerun_minutes() {
  local v=
  [ -r "$CONF_FILE" ] && v=$(awk '$1 == "rerun_minutes" { print $2; exit }' "$CONF_FILE")
  v=${v:-$DEFAULT_RERUN_MINUTES}
  [[ $v =~ ^[0-9]+$ ]] || reject "설정 rerun_minutes가 숫자가 아님: $v"
  echo "$v"
}

state_add() {
  echo "$1 $2" >>"$STATE_FILE"
}

record() {
  local line
  line="caller=$CALLER from=${SSH_CONNECTION%% *} command=\"$CMD_SAFE\" result=$1"
  [ -n "${2:-}" ] && line="$line detail=\"$2\""
  echo "$(date +%Y-%m-%dT%H:%M:%S%z) $line" >>"$LOG_FILE"
  logger -t orbit-fault -- "$line"
}

reject() {
  record rejected "$1"
  echo "거부: $1" >&2
  exit 2
}

# state_error <이유>: 상태를 보거나 옮기지 못했을 때 끝낸다. 복구 호출(STATE_ERROR=fail)은 실패(종료 코드 1)로,
# 나머지는 거부(2)로 끝낸다. 복구 호출을 거부하면 부른 쪽(실행 서버)이 이미 되돌린 것으로 보기 때문이다
STATE_ERROR=reject
state_error() {
  [ "$STATE_ERROR" = fail ] || reject "$1"
  record failed "$1"
  echo "실패: $1" >&2
  exit 1
}

# open_state: 장비별 상태·잠금 폴더를 만들고, 장애를 하나만 받던 때의 상태 파일(active, last)이 남아 있으면
# 장비별 파일로 옮긴다. 스크립트를 바꾼 뒤 처음 부를 때 한 번 일어난다
open_state() {
  mkdir -p "$ACTIVE_DIR" "$LAST_DIR" "$LOCK_DIR"
  [ -f "$STATE_DIR/active" ] || [ -f "$STATE_DIR/last" ] || return 0
  lock_state
  migrate_old active "$ACTIVE_DIR"
  migrate_old last "$LAST_DIR"
  unlock_state
}

# migrate_old <예전 파일 이름> <장비별 폴더>: 예전 상태 파일을 그 대상의 장비 파일로 옮긴다. 상태 잠금을 잡고 부른다.
# 대상을 읽지 못하면 어느 장비의 장애인지 몰라 거부한다(사람이 확인한 뒤 지운다)
migrate_old() {
  local file=$STATE_DIR/$1 t
  [ -f "$file" ] || return 0   # 잠금을 기다리는 동안 다른 호출이 옮겼다
  t=$(state_get target "$file")
  target_class "$t" >/dev/null || state_error "예전 상태 파일 ${1}의 대상을 읽지 못해 장비별 파일로 옮기지 못함. 확인한 뒤 지운다"
  mv -f "$file" "$2/$(slot_key "$t")"
}

# lock_state: 상태 잠금을 잡는다. unlock_state로 놓는다(끝나면 저절로 놓인다)
lock_state() {
  exec 8>"$STATE_LOCK"
  flock -w "$STATE_LOCK_WAIT" 8 || state_error "다른 호출이 상태를 보는 중이라 ${STATE_LOCK_WAIT}초를 기다리다 그만둠"
}

unlock_state() {
  exec 8>&-
}

# conflict <대상>: 그 대상에 장애를 넣지 못하는 이유. 같은 장비나 같은 쌍 반대쪽에 풀리지 않은 장애가 있을 때다.
# 넣을 수 있으면 아무것도 적지 않는다. 상태 잠금을 잡고 부른다
conflict() {
  local t=$1 f other
  for f in "$ACTIVE_DIR"/*; do
    [ -e "$f" ] || continue
    other=$(state_get target "$f")
    if [ "$(target_slot "$other")" = "$(target_slot "$t")" ]; then
      echo "같은 장비에 풀리지 않은 장애가 있음: $(state_get fault "$f") $other"
      return
    fi
    if [ "$(target_pair "$other")" = "$(target_pair "$t")" ] && [ "$(target_side "$other")" != "$(target_side "$t")" ]; then
      echo "같은 쌍($(target_pair "$t")) 반대쪽에 풀리지 않은 장애가 있음: $(state_get fault "$f") $other"
      return
    fi
  done
}

# --- 장애와 복구 ---

run_fault() {
  local part=$1 t=$2 mac pod d n
  case $part in
    infra.vm-poweroff)
      virsh_for "$t" destroy "$t" ;;
    infra.vm-nic-down)
      mac=$(virsh_for "$t" domiflist "$t" | awk -v br="$LAN_BRIDGE" '$3 == br { print $5; exit }') || return 1
      [ -n "$mac" ] || { echo "${t}에 ${LAN_BRIDGE} NIC가 없음" >&2; return 1; }
      state_add mac "$mac"
      virsh_for "$t" domif-setlink "$t" "$mac" down ;;
    infra.service-stop)
      vm_ssh "${t%%:*}" sudo -n systemctl stop "${t#*:}" ;;
    infra.pod-delete)
      pod=$(kube "$t" get pods -l "$(workload_selector "$t")" -o name | head -n 1) || return 1
      [ -n "$pod" ] || { echo "${t}에 파드가 없음" >&2; return 1; }
      state_add pod "$pod"   # 기록용. 복구는 selector로 새 파드를 기다린다
      kube "$t" delete "$pod" --grace-period=0 --force --wait=false ;;
    infra.deployment-zero)
      # 되돌릴 개수를 모두 적은 뒤에 줄인다
      for d in $(workload_deployments "$t"); do
        n=$(kube "$t" get "deployment/$d" -o 'jsonpath={.spec.replicas}') || return 1
        [ -n "$n" ] || { echo "deployment/${d}의 개수를 읽지 못함" >&2; return 1; }
        state_add replicas "$d $n"
      done
      for d in $(workload_deployments "$t"); do
        kube "$t" scale "deployment/$d" --replicas=0 || return 1
      done ;;
  esac
}

# run_recovery <복구 부품> <대상> <상태 파일>: 상태 파일(지금 장애 또는 마지막 장애)에 적은 값으로 되돌린다.
# 복구는 여러 번 불러도 같은 결과가 되게 한다(장애가 반쯤 들어갔을 때도, 되돌린 뒤 다시 불러도 되게)
run_recovery() {
  local part=$1 t=$2 file=$3 mac d n
  case $part in
    recovery.vm-start)
      if virsh_for "$t" domstate "$t" | grep -qx running; then return 0; fi
      virsh_for "$t" start "$t" ;;
    recovery.vm-nic-up)
      mac=$(state_get mac "$file")
      [ -n "$mac" ] || return 0   # 끊기 전에 실패함
      virsh_for "$t" domif-setlink "$t" "$mac" up ;;
    recovery.service-start)
      vm_ssh "${t%%:*}" sudo -n systemctl start "${t#*:}" ;;
    recovery.pod-ready)
      # 강제 삭제 직후에는 Deployment 상태가 아직 줄지 않아 rollout status가 바로 끝날 수 있다.
      # 새 파드까지 포함해 지금 있는 파드가 모두 Ready가 될 때까지 먼저 기다린다
      kube "$t" wait pod -l "$(workload_selector "$t")" --for=condition=Ready "--timeout=$ROLLOUT_TIMEOUT" || return 1
      for d in $(workload_deployments "$t"); do
        kube "$t" rollout status "deployment/$d" "--timeout=$ROLLOUT_TIMEOUT" || return 1
      done ;;
    recovery.deployment-restore)
      while read -r d n; do
        kube "$t" scale "deployment/$d" "--replicas=$n" || return 1
      done < <(awk '$1 == "replicas" { print $2, $3 }' "$file") ;;
  esac
}

start_fault() {
  local part=$1 recovery=$2 t=$3 why
  # 둘이 함께 불러도 쌍의 양쪽에 들어가지 않게, 확인하고 상태를 적을 때까지 상태 잠금을 잡는다
  lock_state
  why=$(conflict "$t")
  [ -z "$why" ] || reject "$why"
  rm -f "$LAST_FILE"   # 새 장애를 넣으면 이 장비의 이전 장애는 다시 복구하지 않는다
  {
    echo "fault $part"
    echo "target $t"
    echo "recovery $recovery"
    echo "caller $CALLER"
    echo "started $(date +%Y-%m-%dT%H:%M:%S%z)"
  } >"$STATE_FILE"
  unlock_state
  if run_fault "$part" "$t"; then
    record ok
    echo "ok $part $t (복구: $recovery $t)"
  else
    record failed "장애 상태는 남김"
    echo "실패: 장애가 반쯤 들어갔을 수 있어 상태를 남김. '$recovery $t'로 되돌린다" >&2
    exit 1
  fi
}

end_fault() {
  local part=$1 t=$2
  [ -e "$STATE_FILE" ] || { rerun_last "$part" "$t"; return; }
  if [ "$(state_get recovery)" != "$part" ] || [ "$(state_get target)" != "$t" ]; then
    reject "지금 장애의 복구가 아님. 지금: $(state_get recovery) $(state_get target)"
  fi
  if run_recovery "$part" "$t" "$STATE_FILE"; then
    # 서비스가 돌아오지 않으면 같은 복구를 다시 부를 수 있게 마지막 장애로 남긴다
    echo "recovered $(date +%s)" >>"$STATE_FILE"
    mv -f "$STATE_FILE" "$LAST_FILE"
    record ok
    echo "ok $part $t"
  else
    record failed "복구 실패, 장애 상태는 남김"
    echo "실패: 복구하지 못함. 상태를 확인하고 다시 부른다" >&2
    exit 1
  fi
}

# rerun_last <복구 부품> <대상>: 지금 장애가 없을 때 마지막으로 되돌린 장애의 복구를 다시 실행한다.
# 복구 짝·대상이 같고 되돌린 지 rerun_minutes 안일 때만 받는다. 마지막 장애 파일은 그대로 둔다
rerun_last() {
  local part=$1 t=$2 mins at elapsed
  [ -e "$LAST_FILE" ] || reject "되돌릴 장애가 없음"
  if [ "$(state_get recovery "$LAST_FILE")" != "$part" ] || [ "$(state_get target "$LAST_FILE")" != "$t" ]; then
    reject "되돌릴 장애가 없음. 마지막 장애의 복구가 아님. 마지막: $(state_get recovery "$LAST_FILE") $(state_get target "$LAST_FILE")"
  fi
  mins=$(rerun_minutes) || exit 2
  at=$(state_get recovered "$LAST_FILE")
  [[ $at =~ ^[0-9]+$ ]] || reject "되돌릴 장애가 없음. 마지막 장애를 되돌린 시각을 읽지 못함"
  elapsed=$(($(date +%s) - at))
  [ "$mins" -ne 0 ] || reject "되돌릴 장애가 없음. 다시 복구를 받지 않게 설정됨(rerun_minutes 0)"
  if [ "$elapsed" -gt $((mins * 60)) ]; then
    reject "되돌릴 장애가 없음. 마지막 장애를 되돌린 지 $((elapsed / 60))분이 지나 다시 복구를 받지 않음(rerun_minutes $mins)"
  fi
  if run_recovery "$part" "$t" "$LAST_FILE"; then
    record ok "다시 복구: 마지막 장애 $(state_get fault "$LAST_FILE") $t, $((elapsed / 60))분 전 되돌림"
    echo "ok $part $t (다시 복구)"
  else
    record failed "다시 복구 실패"
    echo "실패: 다시 복구하지 못함. 상태를 확인하고 다시 부른다" >&2
    exit 1
  fi
}

do_part() {
  local part=$1 t=$2 row fault recovery want class key
  row=$(part_row "$part")
  [ -n "$row" ] || reject "목록에 없는 동작: $part"
  read -r fault recovery want <<<"$row"
  class=$(target_class "$t") || reject "목록에 없는 대상: $t"
  [ "$class" = "$want" ] || reject "${part}는 ${class} 대상을 받지 않음: $t"
  key=$(slot_key "$t")
  STATE_FILE=$ACTIVE_DIR/$key
  LAST_FILE=$LAST_DIR/$key
  [ "$part" = "$fault" ] || STATE_ERROR=fail
  open_state
  # 같은 장비를 둘이 함께 부르면 하나만 받는다. 넣기·되돌리기가 끝날 때까지 잡는다
  exec 9>"$LOCK_DIR/$key"
  flock -n 9 || reject "같은 장비에 다른 호출이 실행 중: $(target_slot "$t")"
  if [ "$part" = "$fault" ]; then
    start_fault "$fault" "$recovery" "$t"
  else
    end_fault "$part" "$t"
  fi
}

do_list() {
  local t row
  while read -r row; do echo "fault $row"; done <<<"$PARTS"
  for t in $VMS; do list_target "$t" vm; done
  for t in $(services); do list_target "$t" service; done
  for t in $WORKLOADS; do list_target "$t" workload; done
}

# list_target <대상> <갈래>: list의 대상 줄("target 이름 갈래 쌍 쪽 장비")
list_target() {
  echo "target $1 $2 $(target_pair "$1") $(target_side "$1") $(target_slot "$1")"
}

# 풀리지 않은 장애를 장비 이름 순서로 모두 적는다. 장애마다 "fault ..." 줄로 시작한다
do_status() {
  local f found=
  open_state
  for f in "$ACTIVE_DIR"/*; do
    [ -e "$f" ] || continue
    cat "$f"
    found=1
  done
  [ -n "$found" ] || echo none
}

# --- 시작 ---

SSH_CONNECTION=${SSH_CONNECTION:-local}
CMD=${SSH_ORIGINAL_COMMAND:-}
CMD_SAFE=$(printf '%s' "$CMD" | tr -c 'a-z0-9 ._:/-' '?' | cut -c 1-200)

allowed='^[a-z0-9.:/ -]*$'
[[ $CMD =~ $allowed ]] || reject "허용하지 않는 문자"
set -f
# 단어로 나눈다. 글자는 위에서 제한했고 glob은 껐다
set -- $CMD
set +f

case $# in
  1)
    case $1 in
      list) do_list; record ok ;;
      status) do_status; record ok ;;
      *) reject "목록에 없는 명령: $1" ;;
    esac ;;
  2) do_part "$1" "$2" ;;
  *) reject "형식: list | status | <부품> <대상>" ;;
esac
