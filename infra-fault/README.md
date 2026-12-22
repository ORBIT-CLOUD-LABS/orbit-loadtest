# 인프라 장애 스크립트

io가 astra에 SSH로 부르는 장애 스크립트(`orbit-fault.sh`)다. fw·rp·클러스터에 장애를 넣으려면 방화벽 안쪽 권한이 필요한데, io는 방화벽 바깥에 있어서 astra가 대신 실행한다.
io의 전용 키는 이 스크립트만 실행할 수 있고(`authorized_keys`의 `command=`) 셸은 받지 않는다.
astra 설치(계정·스크립트·`authorized_keys`·권한)는 orbit-infrastructure `fault_injection` role이 한다([docs/fault-injection.md](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/fault-injection.md)). io 쪽 키와 등록은 [docs/io-setup.md](../docs/io-setup.md#인프라-장애-키-astra).

## astra에 올리기

role은 스크립트를 이 저장소의 고정 커밋에서 받아 sha256으로 검증한다. 그래서 `orbit-fault.sh`를 바꿔 머지해도 astra에는 저절로 반영되지 않는다.
머지한 뒤 orbit-infrastructure `ansible/roles/fault_injection/defaults/main.yml`의 `fault_injection_script_commit`·`fault_injection_script_sha256`을 함께 올리고 astra만 다시 적용한다([스크립트 올리기](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/fault-injection.md#스크립트-올리기)).
VM별 서비스(`vm_services`)나 클러스터 VM의 호스트(`vm_host`)를 바꿨으면 role 변수도 같이 맞춘다.

## 명령

io에서 `ssh orbit-fault <명령>`으로 부른다. 스크립트는 `SSH_ORIGINAL_COMMAND`를 단어로 나눠 읽고, 소문자·숫자·`.:/-` 밖의 글자가 있으면 거부한다.

| 명령 | 하는 일 |
| --- | --- |
| `list` | 받는 동작(`fault <부품> <복구 부품> <대상 갈래>`)과 대상(`target <이름> <갈래> <쌍> <쪽> <장비>`) |
| `status` | 풀리지 않은 장애 모두(장비 이름 순서, 장애마다 `fault` 줄로 시작). 없으면 `none` |
| `<장애 부품> <대상>` | 장애 넣기. 같은 장비나 같은 쌍 반대쪽에 풀리지 않은 장애가 있으면 거부([장비마다 장애 하나](#장비마다-장애-하나)) |
| `<복구 부품> <대상>` | 그 장비의 지금 장애 되돌리기. 지금 장애의 복구 짝·대상이 아니면 거부. 그 장비에 지금 장애가 없으면 [다시 복구](#다시-복구) |

부품 ID와 대상 이름, 대상의 쌍·쪽·장비는 관리 앱의 상시 시험 목록(`app/internal/catalog`)과 같다. `catalog/faultscript_test.go`가 `list` 출력과 함께 넣을 수 없는 장애를 거부하는 규칙(`catalog.Target.Conflict`)을 catalog와 대조하므로 한쪽을 바꾸면 다른 쪽도 고친다.

| 장애 부품 | 복구 부품 | 대상 | 실제 명령 (astra에서) |
| --- | --- | --- | --- |
| `infra.vm-poweroff` | `recovery.vm-start` | VM (`fw-1`) | `virsh destroy` / `virsh start` |
| `infra.vm-nic-down` | `recovery.vm-nic-up` | VM | 안쪽 NIC(`br0`)에 `virsh domif-setlink ... down` / `up` |
| `infra.service-stop` | `recovery.service-start` | `<VM>:<서비스>` (`rp-cdn-2:nginx`) | VM에 SSH로 `sudo -n systemctl stop` / `start` |
| `infra.pod-delete` | `recovery.pod-ready` | `<클러스터>/<워크로드>` (`ota-main/orbit-server`) | 파드 하나 `kubectl delete --force` / 파드 `kubectl wait --for=condition=Ready` 뒤 `kubectl rollout status` |
| `infra.deployment-zero` | `recovery.deployment-restore` | `<클러스터>/<워크로드>` | `kubectl scale --replicas=0` / 적어 둔 개수로 |

- VM은 [orbit-infrastructure docs/vms.md](https://github.com/ORBIT-CLOUD-LABS/orbit-infrastructure/blob/develop/docs/vms.md)의 물리 호스트에 있다. fw·rp는 astra에서 `qemu:///system`으로, 클러스터 VM은 `qemu+ssh://orbit-fault@<sol|mercury|vesper|terra>/system`으로 다룬다.
- 워크로드는 `orbit-server`(namespace `ota`), `edge`(`cdn`, `edge-seoul`·`edge-daejeon`·`edge-busan`), `traefik`(`kube-system`)이다. kubeconfig는 `/etc/orbit-fault/kube/orbit-<클러스터>.yaml`.
- 대상은 목록에 있는 것만 받는다. vault·log·metric·secure·astra·io는 목록에 없다.
- 장애 길이는 스크립트가 재지 않는다. 부른 쪽이 시간이 되면 복구 부품을 부른다. 실행 서버(`app/internal/faultrun`)는 io에서 타이머를 돌려 앱을 닫아도, 서버가 다시 떠도 되돌린다. 관리 앱 직접 실행(실행 서버 사용 꺼짐)은 앱이 기다리므로 그동안 앱을 닫으면 복구가 불리지 않는다.
- 실행 서버는 홈 폴더가 없는 시스템 계정이라 `~/.ssh/config`의 `orbit-fault` 대신 `orbit-fault@<-fault-host>`에 키 파일(`-fault-key-file`)로 붙는다. 실행 서버 키는 `command="/usr/local/sbin/orbit-fault.sh runserver"`로 등록해 기록의 `caller`로 앱 계정과 구분한다.

## 장비마다 장애 하나

장애는 장비마다 하나만 받고, 장비가 다르면 함께 받는다(#196). 최종 발표 시연처럼 방화벽, 리버스 프록시 하나, 클러스터 노드 하나에 함께 넣을 수 있다.

| 규칙 | 예 |
| --- | --- |
| 장비마다 장애는 하나다. VM과 그 VM의 서비스는 같은 장비다. 워크로드는 `<클러스터>/<워크로드>`가 장비 하나다 | `rp-cdn-2:nginx`가 풀리지 않았으면 `rp-cdn-2`, `rp-cdn-2:keepalived`는 거부 |
| 같은 쌍의 반대쪽은 앞 장애가 풀려야 받는다. 쌍은 `fw`, `rp-core`, `rp-ota`, `rp-cdn`, `ota`, `cdn`이고 쪽은 fw·rp의 1번과 클러스터 Main이 `main`, 2번과 Sub가 `sub`다 | `fw-1`이 풀리지 않았으면 `fw-2`·`fw-2:keepalived`, `ota-main-1`이 풀리지 않았으면 `ota-sub-1`·`ota-sub/orbit-server`는 거부 |
| 그 밖에는 함께 받는다. 같은 쌍 같은 쪽의 다른 장비도 받는다 | `fw-1`, `rp-ota-1:nginx`, `ota-main-1`, `ota-main-2`, `ota-main/orbit-server` |

거부하면 `result=rejected detail="같은 장비에 풀리지 않은 장애가 있음: ..."` 또는 `detail="같은 쌍(fw) 반대쪽에 풀리지 않은 장애가 있음: ..."`으로 남는다(종료 코드 2).
복구에 실패한 장애가 있을 때 새 장애를 모두 막는 것은 스크립트가 아니라 실행 서버(`app/internal/faultrun`)가 한다.

상태와 잠금은 `/var/lib/orbit-fault` 아래에 장비별 파일로 둔다. 파일 이름은 장비 이름이고 워크로드의 `/`는 `_`로 바꾼다(`rp-cdn-2`, `ota-main_orbit-server`).

| 경로 | 내용 |
| --- | --- |
| `active.d/<장비>` | 풀리지 않은 장애. 장애·대상·복구 짝·부른 쪽·시각(NIC 끊기는 MAC, Deployment 0개는 원래 개수) |
| `last.d/<장비>` | 그 장비에서 마지막으로 되돌린 장애([다시 복구](#다시-복구)) |
| `lock.d/<장비>` | 장비 잠금. 넣기·되돌리기가 끝날 때까지 잡는다. 같은 장비를 둘이 함께 부르면 하나는 거부한다 |
| `lock` | 상태를 보고 적는 동안만 잡는 잠금(최대 30초 기다림). 둘이 함께 불러도 쌍의 양쪽에 들어가지 않게 한다. 복구가 오래 걸려도 다른 장비를 막지 않는다 |

장애를 하나만 받던 때의 `active`·`last` 파일이 남아 있으면 스크립트를 바꾼 뒤 처음 부를 때(`status` 포함) 그 대상의 장비 파일로 옮긴다. 대상을 읽지 못하는 파일은 옮기지 않고 모든 호출을 받지 않으므로, 확인한 뒤 손으로 지운다. 이때 장애 넣기와 `status`는 거부(종료 코드 2)이고 복구 호출은 실패(종료 코드 1)다. 복구 호출을 거부하면 실행 서버가 이미 되돌린 것으로 보기 때문이다. 상태 잠금(`lock`)을 30초 안에 얻지 못했을 때도 같다.

한 번 부를 때 대상은 하나만 받는다. 그래서 상시 시험 목록의 인프라 장애 항목은 `maxTargets`가 1이어야 하고(`catalog.MaxInfraFaultTargets`), 목록 검사와 계획 검사가 이를 넘는 항목·계획을 거부한다. `catalog/faultscript_test.go`가 이 규칙과 스크립트를 대조한다. 시나리오와 회차의 인프라 장애도 그대로 한 번에 하나다.
장애 명령이 실패해도 반쯤 들어갔을 수 있어 파일을 남긴다. 복구 부품은 여러 번 불러도 같은 결과가 되므로 그대로 복구를 부르면 풀린다.

## 다시 복구

복구가 끝나면 `active.d/<장비>`를 지우지 않고 `last.d/<장비>`로 옮겨 그 장비의 마지막 장애로 남긴다(복구 짝·대상·NIC MAC·Deployment 원래 개수에 되돌린 시각 `recovered <epoch 초>`를 더함).
복구 명령은 성공했지만 서비스가 돌아오지 않을 때, 실행 서버의 "다시 복구"(#98)나 Claude 복구(#110)가 같은 복구를 다시 부를 수 있게 하려는 것이다.

- 그 장비에 지금 장애가 없고, 마지막 장애의 복구 짝·대상과 같은 요청이면 되돌린 지 `rerun_minutes`분 안에서 다시 실행한다. 기록에는 `result=ok detail="다시 복구: ..."`로 남는다.
- 다른 복구·대상, 시간이 지난 요청은 지금처럼 `되돌릴 장애가 없음`으로 거부한다(종료 코드 2). 실행 서버는 이 거부를 "이미 되돌린 것"으로 보고 신호가 돌아오기를 기다린다. 그래서 시간이 지난 뒤 사람이 누른 "다시 복구"는 복구를 다시 실행하지 않고(기록의 복구 출력에 거부가 남음) 신호만 다시 기다린다. 그때는 대상을 손으로 되돌리고 "손으로 되돌렸음"으로 푼다.
- 같은 장비에 새 장애를 넣으면 그 장비의 `last.d` 파일을 지운다. 그 장비의 이전 장애는 다시 복구를 받지 않는다. 다른 장비의 새 장애는 지우지 않는다.
- 다시 복구가 실패하면 `result=failed`(종료 코드 1)이고 `last.d` 파일은 그대로 남아 다시 부를 수 있다.

시간은 `/etc/orbit-fault/orbit-fault.conf`에 `<키> <값>` 한 줄로 정한다. 파일이 없으면 기본값을 쓴다.

```text
rerun_minutes 60   # 기본 60. 0이면 다시 복구를 받지 않음
```

자동 복구 뒤 실행 서버가 신호를 기다리는 10분과, 회차가 끝난 뒤 복구 흐름이 잔잔해지기를 기다리는 10분이 지나야 Claude 복구가 불리므로 그보다 넉넉하게 둔다.

## 기록

부를 때마다 `/var/log/orbit-fault/fault.log`와 journal(`journalctl -t orbit-fault`)에 한 줄씩 남긴다. 거부한 호출도 남긴다.

```text
2026-12-16T15:00:00+0900 caller=io from=<io 주소> command="infra.service-stop rp-cdn-2:nginx" result=ok
```

`result`는 `ok`(다시 복구는 `detail="다시 복구: ..."`), `rejected`(목록 밖·형식·같은 장비나 같은 쌍 반대쪽에 장애 중·되돌릴 장애 없음), `failed`(실행 실패)다. 종료 코드는 0, 2, 1이다.

## 시험

실제 명령(virsh·ssh·kubectl·logger·flock)을 가짜로 바꿔 돌린다.

```bash
bash infra-fault/test.sh
shellcheck infra-fault/*.sh
cd app && go test ./internal/catalog/   # catalog와 대조
```
