#!/usr/bin/env bash
# io 조회 래퍼(orbit-query, app/internal/query)가 astra에서 읽기 명령을 부르는 스크립트.
# astra의 orbit-query 계정 authorized_keys에 강제 명령(command=)으로만 걸어 둔다. 셸은 주지 않는다.
#
# 받는 명령(SSH_ORIGINAL_COMMAND, 공백으로 나눈 단어). 래퍼가 보내는 모양 그대로만 받는다:
#   kubectl get|logs <인자...>
#       읽기 전용 kubeconfig(KUBECONFIG)로 실행. 받는 플래그는 래퍼(query.kubectlFlags)와 같다.
#       secret 조회, 대상·자격증명을 바꾸는 플래그(--kubeconfig, --as, --token, --server, -f 등)는 거부
#   journalctl -u <유닛> --no-pager -o short-iso -n <줄 수> --since @<유닉스 초> [--until @<유닉스 초>]
#
# 인자: $1 = 부른 쪽 이름(authorized_keys의 command="... io"). 기록에 남긴다.
# shellcheck disable=SC2086 # 목록 변수($CLUSTERS 등)는 공백으로 나눠 넘긴다
set -euo pipefail
umask 027

CALLER=${1:-unknown}
CONF_DIR=${ORBIT_QUERY_CONF_DIR:-/etc/orbit-query}
LOG_FILE=${ORBIT_QUERY_LOG:-/var/log/orbit-query/query.log}
# 클러스터마다 context가 하나씩 있는 읽기 전용 kubeconfig (orbit-gitops RBAC, orbit-infrastructure가 둔다)
KUBECONFIG_FILE=$CONF_DIR/kubeconfig
# 명령 하나가 도는 최대 시간(초). 래퍼는 출력을 끝까지 읽으므로 끝나지 않는 명령을 막는다
RUN_SECONDS=120

# kubeconfig의 context 이름(--context로 고름). 래퍼(query.kubectlContexts)와 같다
CLUSTERS="ota-main ota-sub cdn-main cdn-sub"
# 받는 kubectl 플래그. 값을 받는 것과 받지 않는 것 (래퍼 query.kubectlFlags와 같다)
KUBECTL_VALUE_FLAGS="-n --namespace -l --selector --field-selector -o --output --sort-by
-c --container --tail --since --since-time --limit-bytes --context"
KUBECTL_BOOL_FLAGS="-A --all-namespaces --show-labels --no-headers --all-containers --prefix --timestamps -p --previous"
KUBECTL_OUTPUTS="wide yaml json name"
MAX_JOURNAL_LINES=5000

in_list() {
  local x=$1 y
  shift
  for y in "$@"; do [ "$x" = "$y" ] && return 0; done
  return 1
}

record() {
  local line
  line="caller=$CALLER from=${SSH_CONNECTION%% *} command=\"$CMD_SAFE\" result=$1"
  [ -n "${2:-}" ] && line="$line detail=\"$2\""
  echo "$(date +%Y-%m-%dT%H:%M:%S%z) $line" >>"$LOG_FILE"
  logger -t orbit-query -- "$line"
}

reject() {
  record rejected "$1"
  echo "거부: $1" >&2
  exit 2
}

# names_secret <get 대상>: secrets, pods,secret, secret/x, secrets.v1 같이 secret이 들어 있으면 참
names_secret() {
  local kinds k
  kinds=$(printf '%s' "${1%%/*}" | tr '[:upper:]' '[:lower:]')
  for k in ${kinds//,/ }; do
    case $k in secret | secrets | secret.* | secrets.*) return 0 ;; esac
  done
  return 1
}

# check_kubectl <get|logs> <인자...>: 받는 모양이 아니면 거부한다
check_kubectl() {
  local verb=${1:-} a name value
  [ $# -ge 2 ] || reject "kubectl get|logs <인자>"
  case $verb in get | logs) ;; *) reject "kubectl은 get·logs만 받음: $verb" ;; esac
  shift
  while [ $# -gt 0 ]; do
    a=$1
    shift
    case $a in
      -*)
        name=${a%%=*}
        if in_list "$name" $KUBECTL_VALUE_FLAGS; then
          if [[ $a == *=* ]]; then
            value=${a#*=}
          else
            [ $# -ge 1 ] || reject "kubectl $name 값이 없음"
            value=$1
            shift
          fi
          # 값 자리에 플래그를 넣어 다음 플래그로 읽히게 하는 것을 막는다
          [ -n "$value" ] && [[ $value != -* ]] || reject "kubectl $name 값이 플래그 모양: $value"
          case $name in
            -o | --output) in_list "$value" $KUBECTL_OUTPUTS || reject "kubectl -o는 wide·yaml·json·name만 받음" ;;
            --context) in_list "$value" $CLUSTERS || reject "목록에 없는 클러스터: $value" ;;
          esac
        elif in_list "$name" $KUBECTL_BOOL_FLAGS; then
          [[ $a != *=* ]] || reject "kubectl 플래그 ${name}은 값을 받지 않음"
        else
          reject "kubectl 플래그 $name"
        fi
        ;;
      *)
        if [ "$verb" = get ] && names_secret "$a"; then reject "secret은 조회하지 않음"; fi
        ;;
    esac
  done
}

# check_journal <인자...>: journalctl -u <유닛> --no-pager -o short-iso -n <N> --since @<초> [--until @<초>]
check_journal() {
  [ $# = 9 ] || [ $# = 11 ] || reject "journalctl 형식이 아님"
  [ "$1" = -u ] && [ "$3 $4 $5" = "--no-pager -o short-iso" ] && [ "$6" = -n ] && [ "$8" = --since ] ||
    reject "journalctl 형식이 아님"
  [[ $2 =~ ^[A-Za-z0-9@._:-]{1,128}$ ]] || reject "유닛 이름이 아님: $2"
  [[ $7 =~ ^[0-9]{1,4}$ ]] && [ "$7" -ge 1 ] && [ "$7" -le "$MAX_JOURNAL_LINES" ] || reject "-n은 1~${MAX_JOURNAL_LINES}"
  [[ $9 =~ ^@[0-9]{1,12}$ ]] || reject "--since는 @<유닉스 초>"
  if [ $# = 11 ]; then
    [ "${10}" = --until ] && [[ ${11} =~ ^@[0-9]{1,12}$ ]] || reject "--until은 @<유닉스 초>"
  fi
}

# run <명령...>: 정한 시간 안에 실행하고 결과를 기록한다. 출력은 그대로 래퍼로 간다
run() {
  local rc=0
  timeout "$RUN_SECONDS" "$@" || rc=$?
  if [ "$rc" = 0 ]; then
    record ok
  else
    record failed "종료 코드 $rc"
  fi
  exit "$rc"
}

# --- 시작 ---

SSH_CONNECTION=${SSH_CONNECTION:-local}
CMD=${SSH_ORIGINAL_COMMAND:-}
CMD_SAFE=$(printf '%s' "$CMD" | tr -c 'A-Za-z0-9 ._:/=,@%+-' '?' | cut -c 1-300)

# 래퍼가 보내는 인자 글자(query.safeArg)와 공백만 받는다. 따옴표·셸 특수 문자는 없다
allowed='^[A-Za-z0-9._:/=,@%+ -]*$'
[[ $CMD =~ $allowed ]] || reject "허용하지 않는 문자"
set -f
# 단어로 나눈다. 글자는 위에서 제한했고 glob은 껐다
set -- $CMD
set +f

case ${1:-} in
  kubectl)
    shift
    check_kubectl "$@"
    export KUBECONFIG=$KUBECONFIG_FILE
    run kubectl "$@"
    ;;
  journalctl)
    shift
    check_journal "$@"
    run journalctl "$@"
    ;;
  *) reject "형식: kubectl get|logs <인자> | journalctl -u <유닛> ..." ;;
esac
