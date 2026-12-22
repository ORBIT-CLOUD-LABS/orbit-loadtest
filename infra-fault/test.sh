#!/usr/bin/env bash
# orbit-fault.sh 동작 시험. virsh·ssh·kubectl·logger·flock을 가짜로 바꿔 실제로는 아무것도 건드리지 않는다.
# 실행: bash infra-fault/test.sh
set -uo pipefail

SCRIPT=$(cd "$(dirname "$0")" && pwd)/orbit-fault.sh
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
FAILS=0

# 가짜 명령: 부른 인자를 calls에 적고, 몇 가지 조회에는 정해 둔 답을 준다
mkdir -p "$WORK/bin"
for name in virsh ssh kubectl logger flock; do
  cat >"$WORK/bin/$name" <<EOF
#!/usr/bin/env bash
echo "$name \$*" >>"\$FAKE_CALLS"
[ -e "\$FAKE_FAIL" ] && [ "\$(cat "\$FAKE_FAIL")" = "$name" ] && exit 1
case "$name \$*" in
  *" domiflist "*) printf ' Interface  Type     Source   Model    MAC\n-----\n vnet0  bridge  br0  virtio  52:54:00:aa:bb:01\n vnet1  bridge  br-out  virtio  52:54:00:aa:bb:02\n' ;;
  *" domstate "*) echo "shut off" ;;
  *" get pods "*) printf 'pod/orbit-server-abc\npod/orbit-server-def\n' ;;
  *" get deployment/"*) echo 3 ;;
esac
exit 0
EOF
  chmod +x "$WORK/bin/$name"
done

reset() {
  rm -rf "$WORK/state" "$WORK/log"
  mkdir -p "$WORK/state" "$WORK/log"
  rm -f "$WORK/fail" "$WORK/conf"
}

# call <명령>: SSH 강제 명령처럼 부른다. 출력은 out, 종료 코드는 rc
call() {
  : >"$WORK/calls"
  out=$(PATH="$WORK/bin:$PATH" FAKE_CALLS="$WORK/calls" FAKE_FAIL="$WORK/fail" \
    ORBIT_FAULT_STATE_DIR="$WORK/state" ORBIT_FAULT_LOG="$WORK/log/fault.log" ORBIT_FAULT_CONF_DIR=/etc/orbit-fault ORBIT_FAULT_CONF="$WORK/conf" \
    SSH_ORIGINAL_COMMAND="$1" SSH_CONNECTION="10.0.0.9 50000 10.0.0.1 22" \
    bash "$SCRIPT" io 2>&1)
  rc=$?
}

fail() { echo "FAIL [$CASE] $*"; FAILS=$((FAILS + 1)); }
expect_rc() { [ "$rc" = "$1" ] || fail "종료 코드 $rc, 기대 $1. 출력: $out"; }
expect_called() { grep -qF -- "$1" "$WORK/calls" || fail "부르지 않음: $1. 부른 것: $(cat "$WORK/calls")"; }
expect_no_action() {
  if grep -qvE '^(logger|flock) ' "$WORK/calls"; then fail "거부했는데 실행함: $(cat "$WORK/calls")"; fi
}
# expect_state <장비 파일 이름> <줄>: 그 장비의 지금 장애에 줄이 있다
expect_state() { grep -qF -- "$2" "$WORK/state/active.d/$1" 2>/dev/null || fail "$1 상태에 없음: $2"; }
# expect_no_state: 풀리지 않은 장애가 하나도 없다
expect_no_state() { [ -z "$(ls "$WORK/state/active.d" 2>/dev/null)" ] || fail "상태가 남음: $(ls "$WORK/state/active.d")"; }
last_file() { echo "$WORK/state/last.d/$1"; }
expect_log() { grep -qF -- "$1" "$WORK/log/fault.log" || fail "기록에 없음: $1. 기록: $(cat "$WORK/log/fault.log")"; }

CASE="서비스 멈춤과 복구"
reset
call "infra.service-stop rp-cdn-2:nginx"
expect_rc 0
expect_called "ssh -i /etc/orbit-fault/id_ed25519 -o BatchMode=yes -o IdentitiesOnly=yes -o ConnectTimeout=10 orbit-fault@rp-cdn-2 sudo -n systemctl stop nginx"
expect_called "logger -t orbit-fault -- caller=io from=10.0.0.9"
expect_state rp-cdn-2 "recovery recovery.service-start"
expect_log 'caller=io from=10.0.0.9 command="infra.service-stop rp-cdn-2:nginx" result=ok'
call "status"
expect_rc 0
[[ $out == *"target rp-cdn-2:nginx"* ]] || fail "status에 대상이 없음: $out"
call "infra.vm-poweroff rp-cdn-2"
expect_rc 2
expect_no_action
expect_log 'result=rejected detail="같은 장비에 풀리지 않은 장애가 있음: infra.service-stop rp-cdn-2:nginx"'
call "infra.service-stop rp-cdn-2:keepalived"
expect_rc 2
expect_no_action
call "infra.service-stop rp-cdn-1:nginx"
expect_rc 2
expect_no_action
expect_log 'result=rejected detail="같은 쌍(rp-cdn) 반대쪽에 풀리지 않은 장애가 있음: infra.service-stop rp-cdn-2:nginx"'
call "recovery.vm-start rp-cdn-2"
expect_rc 2
expect_no_action
call "recovery.service-start rp-cdn-1:nginx"
expect_rc 2
expect_no_action
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 0
expect_called "orbit-fault@rp-cdn-2 sudo -n systemctl start nginx"
expect_no_state
call "status"
[ "$out" = none ] || fail "status가 none이 아님: $out"

# shellcheck disable=SC2016 # $(id)는 펼치지 않고 그대로 보낸다
for cmd in "" "bash" "sh -c id" "infra.service-stop rp-cdn-2:nginx; id" 'infra.vm-poweroff $(id)' \
  "infra.vm-poweroff vault" "infra.vm-poweroff log" "infra.vm-poweroff metric" "infra.vm-poweroff secure" \
  "infra.vm-poweroff astra" "infra.service-stop astra:nginx" "infra.service-stop rp-cdn-2:ssh" \
  "infra.vm-poweroff rp-cdn-2:nginx" "infra.service-stop rp-cdn-2" "infra.pod-delete ota-main/postgres" \
  "infra.vm-reboot fw-1" "recovery.vm-start fw-1" "infra.vm-poweroff fw-1 fw-2" "INFRA.VM-POWEROFF FW-1" \
  "scp -t /tmp" "infra.vm-poweroff ../fw-1"; do
  reset
  call "$cmd"
  CASE="거부: '$cmd'"
  expect_rc 2
  expect_no_action
  expect_no_state
  expect_log "result=rejected"
done

CASE="VM 강제 종료와 켜기 (astra)"
reset
call "infra.vm-poweroff fw-1"
expect_rc 0
expect_called "virsh -c qemu:///system destroy fw-1"
call "recovery.vm-start fw-1"
expect_rc 0
expect_called "virsh -c qemu:///system start fw-1"
expect_no_state

CASE="NIC 끊기와 잇기 (다른 물리 호스트)"
reset
call "infra.vm-nic-down ota-main-1"
expect_rc 0
expect_called "virsh -c qemu+ssh://orbit-fault@sol/system?keyfile=/etc/orbit-fault/id_ed25519 domif-setlink ota-main-1 52:54:00:aa:bb:01 down"
expect_state ota-main-1 "mac 52:54:00:aa:bb:01"
call "recovery.vm-nic-up ota-main-1"
expect_rc 0
expect_called "domif-setlink ota-main-1 52:54:00:aa:bb:01 up"
expect_no_state

CASE="파드 삭제와 준비 기다리기"
reset
call "infra.pod-delete ota-sub/orbit-server"
expect_rc 0
expect_called "kubectl --kubeconfig /etc/orbit-fault/kube/orbit-ota-sub.yaml -n ota get pods -l app=orbit-server -o name"
expect_called "kubectl --kubeconfig /etc/orbit-fault/kube/orbit-ota-sub.yaml -n ota delete pod/orbit-server-abc --grace-period=0 --force --wait=false"
call "recovery.pod-ready ota-sub/orbit-server"
expect_rc 0
expect_called "-n ota wait pod -l app=orbit-server --for=condition=Ready --timeout=300s"
expect_called "-n ota rollout status deployment/orbit-server --timeout=300s"
expect_no_state

CASE="Deployment 0개와 되돌리기"
reset
call "infra.deployment-zero cdn-main/edge"
expect_rc 0
for d in edge-seoul edge-daejeon edge-busan; do
  expect_called "kubectl --kubeconfig /etc/orbit-fault/kube/orbit-cdn-main.yaml -n cdn scale deployment/$d --replicas=0"
  expect_state cdn-main_edge "replicas $d 3"
done
call "recovery.deployment-restore cdn-main/edge"
expect_rc 0
for d in edge-seoul edge-daejeon edge-busan; do
  expect_called "-n cdn scale deployment/$d --replicas=3"
done
expect_no_state

CASE="실행 실패하면 상태를 남기고 복구로 푼다"
reset
echo ssh >"$WORK/fail"
call "infra.service-stop fw-2:keepalived"
expect_rc 1
expect_state fw-2 "fault infra.service-stop"
expect_log 'result=failed'
call "infra.vm-poweroff fw-1"
expect_rc 2
expect_log '같은 쌍(fw) 반대쪽에 풀리지 않은 장애가 있음: infra.service-stop fw-2:keepalived'
rm -f "$WORK/fail"
call "recovery.service-start fw-2:keepalived"
expect_rc 0
expect_no_state

CASE="복구 뒤 마지막 장애의 복구를 다시 실행"
reset
call "infra.service-stop rp-cdn-2:nginx"
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 0
expect_no_state
grep -qE '^recovered [0-9]+$' "$(last_file rp-cdn-2)" || fail "마지막 장애에 되돌린 시각이 없음: $(cat "$(last_file rp-cdn-2)")"
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 0
expect_called "orbit-fault@rp-cdn-2 sudo -n systemctl start nginx"
expect_no_state
[[ $out == *"다시 복구"* ]] || fail "출력에 다시 복구가 없음: $out"
expect_log 'command="recovery.service-start rp-cdn-2:nginx" result=ok detail="다시 복구: 마지막 장애 infra.service-stop rp-cdn-2:nginx'
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 0
call "status"
[ "$out" = none ] || fail "다시 복구 뒤 status가 none이 아님: $out"

CASE="마지막 장애와 다른 복구·대상은 거부"
for cmd in "recovery.service-start rp-cdn-1:nginx" "recovery.service-start rp-cdn-2:keepalived" "recovery.vm-start rp-cdn-2"; do
  call "$cmd"
  expect_rc 2
  expect_no_action
done
expect_log 'result=rejected detail="되돌릴 장애가 없음. 마지막 장애의 복구가 아님. 마지막: recovery.service-start rp-cdn-2:nginx"'

CASE="다시 복구는 Deployment 원래 개수로 되돌린다"
reset
call "infra.deployment-zero ota-main/orbit-server"
call "recovery.deployment-restore ota-main/orbit-server"
expect_rc 0
call "recovery.deployment-restore ota-main/orbit-server"
expect_rc 0
expect_called "-n ota scale deployment/orbit-server --replicas=3"

CASE="다시 복구가 실패하면 실패로 남기고 다시 부를 수 있다"
reset
call "infra.vm-nic-down rp-core-1"
call "recovery.vm-nic-up rp-core-1"
echo virsh >"$WORK/fail"
call "recovery.vm-nic-up rp-core-1"
expect_rc 1
expect_log 'result=failed detail="다시 복구 실패"'
rm -f "$WORK/fail"
call "recovery.vm-nic-up rp-core-1"
expect_rc 0
expect_called "domif-setlink rp-core-1 52:54:00:aa:bb:01 up"

CASE="정한 시간이 지나면 다시 복구를 거부"
reset
call "infra.service-stop rp-cdn-2:nginx"
call "recovery.service-start rp-cdn-2:nginx"
sed -i.bak "s/^recovered .*/recovered $(($(date +%s) - 61 * 60))/" "$(last_file rp-cdn-2)"
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 2
expect_no_action
expect_log "다시 복구를 받지 않음(rerun_minutes 60)"
echo "rerun_minutes 90" >"$WORK/conf"
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 0
expect_called "orbit-fault@rp-cdn-2 sudo -n systemctl start nginx"
echo "rerun_minutes 0" >"$WORK/conf"
sed -i.bak "s/^recovered .*/recovered $(date +%s)/" "$(last_file rp-cdn-2)"
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 2
expect_no_action
expect_log "다시 복구를 받지 않게 설정됨(rerun_minutes 0)"
echo "rerun_minutes 1h" >"$WORK/conf"
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 2
expect_no_action
expect_log 'detail="설정 rerun_minutes가 숫자가 아님: 1h"'

CASE="새 장애를 넣으면 이전 장애는 다시 복구하지 않는다"
reset
call "infra.service-stop rp-cdn-2:nginx"
call "recovery.service-start rp-cdn-2:nginx"
call "infra.vm-poweroff rp-cdn-2"
expect_rc 0
call "recovery.vm-start rp-cdn-2"
expect_rc 0
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 2
expect_no_action
expect_log 'detail="되돌릴 장애가 없음. 마지막 장애의 복구가 아님. 마지막: recovery.vm-start rp-cdn-2"'
reset
call "infra.service-stop rp-cdn-2:nginx"
call "recovery.service-start rp-cdn-2:nginx"
echo ssh >"$WORK/fail"
call "infra.service-stop rp-cdn-2:keepalived"
expect_rc 1
rm -f "$WORK/fail"
[ ! -e "$(last_file rp-cdn-2)" ] || fail "새 장애가 실패해도 이 장비의 마지막 장애를 지워야 함"

CASE="다른 장비의 새 장애는 마지막 장애를 지우지 않는다"
reset
call "infra.service-stop rp-cdn-2:nginx"
call "recovery.service-start rp-cdn-2:nginx"
call "infra.vm-poweroff fw-1"
expect_rc 0
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 0
[[ $out == *"다시 복구"* ]] || fail "출력에 다시 복구가 없음: $out"
call "recovery.vm-start fw-1"
expect_rc 0
expect_no_state

CASE="장비가 다르면 함께 넣고 따로 되돌린다"
reset
call "infra.vm-poweroff fw-1"
expect_rc 0
call "infra.service-stop rp-ota-1:nginx"
expect_rc 0
call "infra.vm-nic-down ota-main-1"
expect_rc 0
expect_state fw-1 "fault infra.vm-poweroff"
expect_state rp-ota-1 "target rp-ota-1:nginx"
expect_state ota-main-1 "mac 52:54:00:aa:bb:01"
call "status"
expect_rc 0
[ "$(grep -c '^fault ' <<<"$out")" = 3 ] || fail "status에 장애 셋이 없음: $out"
for t in fw-1 rp-ota-1:nginx ota-main-1; do
  [[ $out == *"target $t"* ]] || fail "status에 $t 없음: $out"
done
# 같은 쌍 같은 쪽의 다른 장비는 받는다
call "infra.vm-poweroff ota-main-2"
expect_rc 0
call "infra.pod-delete ota-main/orbit-server"
expect_rc 0
expect_state ota-main_orbit-server "pod pod/orbit-server-abc"
for cmd in "infra.vm-poweroff fw-2" "infra.service-stop fw-2:keepalived" "infra.vm-poweroff rp-ota-2" \
  "infra.service-stop ota-sub-3:k3s" "infra.deployment-zero ota-sub/traefik"; do
  call "$cmd"
  expect_rc 2
  expect_no_action
  expect_log "반대쪽에 풀리지 않은 장애가 있음"
done
for cmd in "infra.vm-nic-down fw-1" "infra.service-stop ota-main-1:k3s" "infra.deployment-zero ota-main/orbit-server"; do
  call "$cmd"
  expect_rc 2
  expect_no_action
  expect_log "같은 장비에 풀리지 않은 장애가 있음"
done
call "recovery.service-start rp-ota-1:nginx"
expect_rc 0
expect_state fw-1 "fault infra.vm-poweroff"
call "infra.vm-poweroff rp-ota-2"
expect_rc 0
call "recovery.vm-start rp-ota-2"
expect_rc 0
call "recovery.vm-start fw-1"
expect_rc 0
call "recovery.vm-nic-up ota-main-1"
expect_rc 0
call "recovery.vm-start ota-main-2"
expect_rc 0
call "recovery.pod-ready ota-main/orbit-server"
expect_rc 0
expect_no_state
call "status"
[ "$out" = none ] || fail "모두 되돌린 뒤 status가 none이 아님: $out"

CASE="예전 상태 파일(active)을 장비별 파일로 옮긴다"
reset
printf 'fault infra.service-stop\ntarget rp-cdn-2:nginx\nrecovery recovery.service-start\ncaller io\nstarted 2026-12-16T15:00:00+0900\n' >"$WORK/state/active"
call "status"
expect_rc 0
[[ $out == *"target rp-cdn-2:nginx"* ]] || fail "옮긴 장애가 status에 없음: $out"
[ ! -e "$WORK/state/active" ] || fail "예전 active가 남음"
expect_state rp-cdn-2 "recovery recovery.service-start"
call "infra.vm-poweroff rp-cdn-1"
expect_rc 2
expect_no_action
expect_log "같은 쌍(rp-cdn) 반대쪽에 풀리지 않은 장애가 있음"
call "infra.vm-poweroff fw-1"
expect_rc 0
call "recovery.service-start rp-cdn-2:nginx"
expect_rc 0
expect_called "orbit-fault@rp-cdn-2 sudo -n systemctl start nginx"
call "recovery.vm-start fw-1"
expect_rc 0
expect_no_state

CASE="예전 마지막 장애(last)를 옮겨 다시 복구를 받는다"
reset
printf 'fault infra.deployment-zero\ntarget cdn-main/edge\nrecovery recovery.deployment-restore\nreplicas edge-seoul 2\nrecovered %s\n' "$(date +%s)" >"$WORK/state/last"
call "recovery.deployment-restore cdn-main/edge"
expect_rc 0
expect_called "-n cdn scale deployment/edge-seoul --replicas=2"
[[ $out == *"다시 복구"* ]] || fail "출력에 다시 복구가 없음: $out"
[ ! -e "$WORK/state/last" ] || fail "예전 last가 남음"
[ -e "$(last_file cdn-main_edge)" ] || fail "장비별 마지막 장애가 없음"

CASE="예전 상태 파일의 대상을 읽지 못하면 거부하고 그대로 둔다"
reset
echo "fault infra.vm-poweroff" >"$WORK/state/active"
call "infra.vm-poweroff fw-1"
expect_rc 2
expect_no_action
expect_log "예전 상태 파일 active의 대상을 읽지 못해"
[ -e "$WORK/state/active" ] || fail "읽지 못한 예전 active를 지움"
# 복구 호출은 거부(2)가 아니라 실패(1)다. 거부면 실행 서버가 이미 되돌린 것으로 본다
call "recovery.vm-start fw-1"
expect_rc 1
expect_no_action
expect_log 'command="recovery.vm-start fw-1" result=failed detail="예전 상태 파일 active의 대상을 읽지 못해'
call "status"
expect_rc 2

CASE="list"
reset
call "list"
expect_rc 0
[[ $out == *"fault infra.service-stop recovery.service-start service"* ]] || fail "list에 장애가 없음: $out"
for line in "target fw-2 vm fw sub fw-2" "target rp-core-1:keepalived service rp-core main rp-core-1" \
  "target ota-main-3:k3s service ota main ota-main-3" "target cdn-sub-1 vm cdn sub cdn-sub-1" \
  "target cdn-sub/edge workload cdn sub cdn-sub/edge"; do
  grep -qxF -- "$line" <<<"$out" || fail "list에 대상 줄이 없음: $line"
done
[[ $out != *vault* ]] || fail "list에 vault가 있음"

if [ "$FAILS" -eq 0 ]; then echo "ok"; else echo "${FAILS}개 실패"; exit 1; fi
