# 조회 강제 명령 스크립트

io의 조회 래퍼 `orbit-query`(`app/cmd/orbit-query`, #115)가 astra에 SSH로 부르는 읽기 전용 스크립트(`orbit-query-astra.sh`)다(#107). 클러스터·VM의 로그는 방화벽 안쪽에서만 읽히므로 astra가 대신 읽는다.
래퍼의 전용 키는 이 스크립트만 실행할 수 있고(`authorized_keys`의 `command=`) 셸·포트 전달은 받지 않는다.
astra 설치(계정·스크립트·`authorized_keys`·kubeconfig 자리)는 orbit-infrastructure `query_access` role이 한다([docs/query-access.md](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/query-access.md)). io 쪽 키와 등록은 [docs/io-setup.md](../docs/io-setup.md#astra-조회-강제-명령).

## astra에 올리기

role은 스크립트를 이 저장소의 고정 커밋에서 받아 sha256으로 검증한다. 그래서 `orbit-query-astra.sh`를 바꿔 머지해도 astra에는 저절로 반영되지 않는다.
머지한 뒤 orbit-infrastructure `ansible/roles/query_access/defaults/main.yml`의 `query_access_script_commit`·`query_access_script_sha256`을 함께 올리고 `query-access.yml`을 다시 적용한다([스크립트 올리기](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/query-access.md#스크립트-올리기)).

## 명령

래퍼가 보내는 모양 그대로만 받는다. 스크립트는 `SSH_ORIGINAL_COMMAND`를 단어로 나눠 읽고, 래퍼가 인자에 쓰는 글자(영문·숫자·`._:/=,@%+-`)와 공백 밖의 글자가 있으면 거부한다.

| 명령 | 실제 실행 (astra에서) |
| --- | --- |
| `kubectl get <인자...>`, `kubectl logs <인자...>` | `KUBECONFIG=/etc/orbit-query/kubeconfig kubectl ...` |
| `journalctl -u <유닛> --no-pager -o short-iso -n <줄 수> --since @<유닉스 초> [--until @<유닉스 초>]` | 같은 명령 |

- kubectl 플래그는 래퍼(`app/internal/query` `kubectlFlags`)와 같은 목록만 받는다: `-n`, `-A`, `-l`, `--field-selector`, `-o wide|yaml|json|name`, `--show-labels`, `--no-headers`, `--sort-by`, `-c`, `--all-containers`, `--prefix`, `--tail`, `--since`, `--since-time`, `--timestamps`, `-p`, `--limit-bytes`, `--context <클러스터>`. 대상·자격증명을 바꾸는 플래그(`--kubeconfig`, `--as`, `--token`, `--server` 등)와 끝나지 않는 플래그(`-f`, `-w`)는 목록에 없어 거부된다. 값 자리에 `-`로 시작하는 값도 거부한다(다음 플래그로 읽히지 않게).
- `get` 대상에 secret(`secrets`, `pods,secret`, `secret/x`, `secrets.v1`)이 있으면 거부한다. 실제로 막는 것은 읽기 전용 kubeconfig의 RBAC(secret 권한 없음)이고, 이 검사는 한 번 더 막는 것이다.
- 클러스터는 `--context`로 고른다(`ota-main`·`ota-sub`·`cdn-main`·`cdn-sub`). 없으면 kubeconfig의 `current-context`다. 이 목록은 래퍼(`query.kubectlContexts`)와 같고 `app/internal/query/astra_script_test.go`가 대조한다.
- 명령 하나는 120초 안에 끝나야 한다(`timeout`).

## 기록

받은 명령마다 `/var/log/orbit-query/query.log`와 journal(`-t orbit-query`)에 부른 쪽·출발 주소·명령·결과(`ok`·`failed`·`rejected`)를 한 줄씩 남긴다.

```text
2026-12-17T10:00:00+0900 caller=io from=10.0.0.9 command="kubectl get pods -A" result=ok
2026-12-17T10:00:05+0900 caller=io from=10.0.0.9 command="kubectl delete pod x" result=rejected detail="kubectl은 get·logs만 받음: delete"
```

## 시험

```bash
shellcheck infra-query/*.sh
bash infra-query/test.sh
```

`test.sh`는 kubectl·journalctl·logger·timeout을 가짜로 바꿔 실제로는 아무것도 읽지 않는다. CI(`.github/workflows/infra-query.yml`)가 같은 것을 돌린다.
