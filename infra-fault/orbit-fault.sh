#!/usr/bin/env bash
# io가 astra에서 인프라 장애를 넣고 되돌리는 스크립트.
# astra의 orbit-fault 계정 authorized_keys에 강제 명령(command=)으로만 걸어 둔다. 셸은 주지 않는다.
#
# 받는 명령(SSH_ORIGINAL_COMMAND, 공백으로 나눈 단어):
#   list                 받는 동작과 대상
#   status               풀리지 않은 장애
#   <장애 부품> <대상>   장애 넣기. 풀리지 않은 장애가 있으면 거부
#   <복구 부품> <대상>   지금 장애 되돌리기. 지금 장애의 복구 짝·대상과 같아야 함
# 부품 ID와 대상 이름은 app/internal/catalog와 같다(catalog/faultscript_test.go가 대조).
#
# 인자: $1 = 부른 쪽 이름(authorized_keys의 command="... io"). 기록에 남긴다.
# shellcheck disable=SC2086 # 목록 변수($VMS 등)는 공백으로 나눠 넘긴다
set -euo pipefail
umask 027

CALLER=${1:-unknown}
STATE_DIR=${ORBIT_FAULT_STATE_DIR:-/var/lib/orbit-fault}
LOG_FILE=${ORBIT_FAULT_LOG:-/var/log/orbit-fault/fault.log}
CONF_DIR=${ORBIT_FAULT_CONF_DIR:-/etc/orbit-fault}
STATE_FILE=$STATE_DIR/active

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
FAULTS="infra.vm-poweroff infra.vm-nic-down infra.service-stop infra.pod-delete infra.deployment-zero"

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
  elif in_list "$1" $(services); then echo service
  elif in_list "$1" $WORKLOADS; then echo workload
  else return 1
  fi
}

recovery_of() {
  case $1 in
    infra.vm-poweroff) echo recovery.vm-start ;;
    infra.vm-nic-down) echo recovery.vm-nic-up ;;
    infra.service-stop) echo recovery.service-start ;;
    infra.pod-delete) echo recovery.pod-ready ;;
    infra.deployment-zero) echo recovery.deployment-restore ;;
    *) return 1 ;;
  esac
}

fault_of() {
  local f
  for f in $FAULTS; do
    [ "$(recovery_of "$f")" = "$1" ] && { echo "$f"; return 0; }
  done
  return 1
}

class_of() {
  case $1 in
    infra.vm-poweroff | infra.vm-nic-down) echo vm ;;
    infra.service-stop) echo service ;;
    infra.pod-delete | infra.deployment-zero) echo workload ;;
  esac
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

state_get() {
  awk -v k="$1" '$1 == k { sub(/^[^ ]+ /, ""); print; exit }' "$STATE_FILE"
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
      state_add pod "$pod"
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

# 복구는 여러 번 불러도 같은 결과가 되게 한다(장애가 반쯤 들어갔을 때도 부를 수 있게)
run_recovery() {
  local part=$1 t=$2 mac d n
  case $part in
    recovery.vm-start)
      if virsh_for "$t" domstate "$t" | grep -qx running; then return 0; fi
      virsh_for "$t" start "$t" ;;
    recovery.vm-nic-up)
      mac=$(state_get mac)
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
      done < <(awk '$1 == "replicas" { print $2, $3 }' "$STATE_FILE") ;;
  esac
}

start_fault() {
  local part=$1 t=$2 class=$3 recovery
  [ "$class" = "$(class_of "$part")" ] || reject "${part}는 ${class} 대상을 받지 않음: $t"
  [ ! -e "$STATE_FILE" ] || reject "풀리지 않은 장애가 있음: $(state_get fault) $(state_get target)"
  recovery=$(recovery_of "$part")
  {
    echo "fault $part"
    echo "target $t"
    echo "recovery $recovery"
    echo "caller $CALLER"
    echo "started $(date +%Y-%m-%dT%H:%M:%S%z)"
  } >"$STATE_FILE"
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
  [ -e "$STATE_FILE" ] || reject "되돌릴 장애가 없음"
  if [ "$(state_get recovery)" != "$part" ] || [ "$(state_get target)" != "$t" ]; then
    reject "지금 장애의 복구가 아님. 지금: $(state_get recovery) $(state_get target)"
  fi
  if run_recovery "$part" "$t"; then
    rm -f "$STATE_FILE"
    record ok
    echo "ok $part $t"
  else
    record failed "복구 실패, 장애 상태는 남김"
    echo "실패: 복구하지 못함. 상태를 확인하고 다시 부른다" >&2
    exit 1
  fi
}

do_part() {
  local part=$1 t=$2 class
  if in_list "$part" $FAULTS || fault_of "$part" >/dev/null; then :; else
    reject "목록에 없는 동작: $part"
  fi
  class=$(target_class "$t") || reject "목록에 없는 대상: $t"
  # 동시에 둘이 부르면 하나만 상태를 본다
  exec 9>"$STATE_DIR/lock"
  flock -n 9 || reject "다른 호출이 실행 중"
  if in_list "$part" $FAULTS; then
    start_fault "$part" "$t" "$class"
  else
    end_fault "$part" "$t"
  fi
}

do_list() {
  local f t
  for f in $FAULTS; do echo "fault $f $(recovery_of "$f") $(class_of "$f")"; done
  for t in $VMS; do echo "target $t vm"; done
  for t in $(services); do echo "target $t service"; done
  for t in $WORKLOADS; do echo "target $t workload"; done
}

do_status() {
  if [ -e "$STATE_FILE" ]; then cat "$STATE_FILE"; else echo none; fi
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
