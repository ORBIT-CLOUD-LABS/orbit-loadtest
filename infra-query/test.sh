#!/usr/bin/env bash
# orbit-query-astra.sh 동작 시험. kubectl·journalctl·logger·timeout을 가짜로 바꿔 실제로는 아무것도 읽지 않는다.
# 실행: bash infra-query/test.sh
set -uo pipefail

SCRIPT=$(cd "$(dirname "$0")" && pwd)/orbit-query-astra.sh
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
FAILS=0

# 가짜 명령: 부른 인자(kubectl은 KUBECONFIG도)를 calls에 적는다. timeout은 시간 인자를 빼고 그대로 실행한다
mkdir -p "$WORK/bin"
for name in kubectl journalctl logger; do
  cat >"$WORK/bin/$name" <<EOF
#!/usr/bin/env bash
echo "$name \$*" >>"\$FAKE_CALLS"
[ "$name" = kubectl ] && echo "KUBECONFIG=\${KUBECONFIG:-}" >>"\$FAKE_CALLS"
[ -e "\$FAKE_FAIL" ] && [ "\$(cat "\$FAKE_FAIL")" = "$name" ] && exit 1
[ "$name" = logger ] || echo "$name 결과"
exit 0
EOF
  chmod +x "$WORK/bin/$name"
done
cat >"$WORK/bin/timeout" <<'EOF'
#!/usr/bin/env bash
echo "timeout $1" >>"$FAKE_CALLS"
shift
exec "$@"
EOF
chmod +x "$WORK/bin/timeout"

# call <명령>: SSH 강제 명령처럼 부른다. 출력은 out, 종료 코드는 rc
call() {
  : >"$WORK/calls"
  rm -f "$WORK/fail"
  [ -z "${FAIL_CMD:-}" ] || echo "$FAIL_CMD" >"$WORK/fail"
  out=$(PATH="$WORK/bin:$PATH" FAKE_CALLS="$WORK/calls" FAKE_FAIL="$WORK/fail" \
    ORBIT_QUERY_CONF_DIR=/etc/orbit-query ORBIT_QUERY_LOG="$WORK/query.log" \
    SSH_ORIGINAL_COMMAND="$1" SSH_CONNECTION="10.0.0.9 50000 10.0.0.1 22" \
    bash "$SCRIPT" io 2>&1)
  rc=$?
}

fail() { echo "FAIL [$CASE] $*"; FAILS=$((FAILS + 1)); }
expect_rc() { [ "$rc" = "$1" ] || fail "종료 코드 $rc, 기대 $1. 출력: $out"; }
expect_called() { grep -qxF -- "$1" "$WORK/calls" || fail "부르지 않음: $1. 부른 것: $(cat "$WORK/calls")"; }
expect_no_action() {
  if grep -qvE '^logger ' "$WORK/calls"; then fail "거부했는데 실행함: $(cat "$WORK/calls")"; fi
}
expect_log() { tail -n 1 "$WORK/query.log" | grep -qF -- "$1" || fail "기록 마지막 줄에 없음: $1. 기록: $(tail -n 1 "$WORK/query.log")"; }

# 래퍼(app/internal/query)가 실제로 보내는 모양
for cmd in "kubectl get pods -A" \
  "kubectl get pods -n ota -o wide -l app=orbit-server" \
  "kubectl get deployments --context cdn-sub -n cdn -o json" \
  "kubectl get pods --context=ota-main --namespace=ota --sort-by=.metadata.creationTimestamp --no-headers" \
  "kubectl logs deploy/orbit-server --namespace=ota --tail=200 --since=1h --previous" \
  "kubectl logs orbit-server-abc -c orbit-server --timestamps --limit-bytes 1048576 --since-time 2026-12-16T10:00:00Z"; do
  CASE="받음: $cmd"
  call "$cmd"
  expect_rc 0
  expect_called "timeout 120"
  expect_called "$cmd"
  expect_called "KUBECONFIG=/etc/orbit-query/kubeconfig"
  [[ $out == *"kubectl 결과"* ]] || fail "출력이 그대로 오지 않음: $out"
  expect_log "caller=io from=10.0.0.9 command=\"$cmd\" result=ok"
done

for cmd in "journalctl -u k3s.service --no-pager -o short-iso -n 100 --since @1797415200" \
  "journalctl -u nginx --no-pager -o short-iso -n 5000 --since @1797415200 --until @1797418800"; do
  CASE="받음: $cmd"
  call "$cmd"
  expect_rc 0
  expect_called "$cmd"
  expect_log "result=ok"
done

# shellcheck disable=SC2016 # $(id)는 펼치지 않고 그대로 보낸다
for cmd in "" "bash" "sh -c id" "id" "cat /etc/orbit-query/kubeconfig" "virsh list" "virsh destroy fw-1" \
  "kubectl" "kubectl get" "kubectl delete pod x" "kubectl scale deployment/orbit-server --replicas=0" \
  "kubectl exec -it x -- sh" "kubectl apply -f x.yaml" "kubectl edit deploy/x" "kubectl auth can-i delete pods" \
  "kubectl get secrets -A" "kubectl get secret/x -n ota" "kubectl get pods,Secrets" "kubectl get secrets.v1 -A" \
  "kubectl get pods --kubeconfig /root/.kube/config" "kubectl get pods --kubeconfig=/x" "kubectl get pods --as admin" \
  "kubectl get pods --token abc" "kubectl get pods --server https://x" "kubectl get pods --context prod" \
  "kubectl get pods --context=astra" "kubectl get pods -o jsonpath={.items}" "kubectl get pods -o go-template=x" \
  "kubectl get pods -w" "kubectl logs x -f" "kubectl get pods -n" "kubectl get pods -A=true" \
  "kubectl get pods -l --kubeconfig=/x" "kubectl get pods -n -A" "kubectl get pods --raw /api" \
  "kubectl get pods; id" 'kubectl get pods $(id)' "kubectl get pods | sh" "kubectl get 'pods'" \
  "journalctl" "journalctl -u k3s" "journalctl -u k3s --no-pager -o short-iso -n 100 --since @1 -f" \
  "journalctl -u k3s --no-pager -o json -n 100 --since @1" "journalctl -u k3s --no-pager -o short-iso -n 0 --since @1" \
  "journalctl -u k3s --no-pager -o short-iso -n 5001 --since @1" "journalctl -u k3s --no-pager -o short-iso -n 100 --since 1h" \
  "journalctl -u k3s --no-pager -o short-iso -n 100 --since @1 --until now" \
  "journalctl -u k3s --no-pager -o short-iso -n 100 --since @1 --file /x" \
  "journalctl -u ../x --no-pager -o short-iso -n 100 --since @1" "journalctl --vacuum-time=1s"; do
  CASE="거부: '$cmd'"
  call "$cmd"
  expect_rc 2
  expect_no_action
  expect_log "result=rejected"
done

CASE="실행 실패는 종료 코드를 남김"
FAIL_CMD=kubectl
call "kubectl get pods -A"
FAIL_CMD=
expect_rc 1
expect_log 'command="kubectl get pods -A" result=failed detail="종료 코드 1"'

CASE="기록에 셸 특수 문자를 그대로 남기지 않음"
# shellcheck disable=SC2016 # $(id)는 펼치지 않고 그대로 보낸다
call 'kubectl get pods "$(id)"'
expect_rc 2
expect_log 'command="kubectl get pods ???id??"'

if [ "$FAILS" -eq 0 ]; then echo "ok"; else echo "${FAILS}개 실패"; exit 1; fi
