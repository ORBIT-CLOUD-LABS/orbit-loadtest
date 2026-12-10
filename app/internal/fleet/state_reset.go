package fleet

import (
	"context"
	"fmt"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// 차량 상태 지우기는 시나리오를 처음부터 다시 돌리려고 차량을 띄운 직후로 되돌린다.
// 에이전트는 켤 때만 DATA_DIR/state.json을 읽고 그 뒤로는 메모리 상태를 저장하므로,
// 켜진 차량은 멈춘 뒤 지우고 다시 켠다. state.json이 없으면 에이전트는 INITIAL_VERSION
// (띄울 때의 시작 버전)·IDLE로 새로 시작한다. 받은 펌웨어(downloads·firmware)도 같이 지운다.
// 꺼져 있던 차량은 지우기만 하고 꺼진 채로 둔다. OTA 서버 기록은 건드리지 않는다.

// resetStateCmd는 base 아래 차량 볼륨 폴더에서 상태와 펌웨어를 지우고 차량마다
// "ok <ID>" 또는 "none <ID>"를 찍는다.
func resetStateCmd(base string, ids []string) string {
	var b strings.Builder
	b.WriteString("for n in")
	for _, id := range ids {
		b.WriteString(" " + remote.Quote(id))
	}
	fmt.Fprintf(&b, `; do d=%s/%s$n/_data; [ -d "$d" ] || { echo "none $n"; continue; }; `+
		`rm -rf "$d/state.json" "$d/state.json.tmp" "$d/downloads" "$d/firmware" && echo "ok $n"; done`, base, VolumePrefix)
	return b.String()
}

// ResetStateScript는 고른 차량 가운데 켜진 것을 멈추고, 볼륨을 쓰기 가능으로 붙인 보조
// 컨테이너 하나로 상태를 지운 뒤, 멈췄던 차량만 다시 켠다. 다시 켠 대수를 "restarted N"으로 찍는다.
func ResetStateScript(dockerCLI string, ids []string) string {
	want := strings.Join(ids, " ")
	return strings.Join([]string{
		`root=$(docker info -f '{{.DockerRootDir}}')`,
		fmt.Sprintf(`run=$(docker ps --filter %s --filter status=running --format '{{.Names}}' | awk -v want=%s 'BEGIN { n = split(want, a, " "); for (i = 1; i <= n; i++) w[a[i]] = 1 } w[$0]')`,
			remote.Quote("label="+LabelApp+"=1"), remote.Quote(want)),
		`[ -z "$run" ] || docker stop -t 5 $run >/dev/null`,
		fmt.Sprintf(`docker run --rm -v "$root/volumes:/v" --entrypoint sh %s -c %s`, remote.Quote(dockerCLI), remote.Quote(resetStateCmd("/v", ids))),
		`[ -z "$run" ] || docker start $run >/dev/null`,
		`echo "restarted $(echo $run | wc -w)"`,
		"",
	}, "\n")
}

// StateResetResult는 차량 상태 지우기 결과다.
type StateResetResult struct {
	Reset     int `json:"reset"`
	Restarted int `json:"restarted"`
	Missing   int `json:"missing"`
}

// ParseStateReset는 ResetStateScript 출력을 모은다.
func ParseStateReset(out string) StateResetResult {
	var r StateResetResult
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "ok":
			r.Reset++
		case "none":
			r.Missing++
		case "restarted":
			fmt.Sscan(f[1], &r.Restarted)
		}
	}
	return r
}

// resetStateChunk는 한 번에 멈췄다 켜는 차량 수다. 수천 대를 한 번에 멈추면 dockerd가
// 오래 바쁘고 io가 멈춘 것처럼 보여, 지우기(DeleteChunk)보다 조금 크게 나눈다.
const resetStateChunk = 200

// ResetState는 차량 상태(state.json)와 받은 펌웨어를 지워 시작 버전·대기로 되돌린다.
// onChunk가 있으면 한 묶음이 끝날 때마다 (끝난 수, 전체)를 알린다.
func (m *Manager) ResetState(ctx context.Context, ids []string, onChunk func(done, total int)) (StateResetResult, error) {
	var total StateResetResult
	for start := 0; start < len(ids); start += resetStateChunk {
		end := min(start+resetStateChunk, len(ids))
		out, err := m.Runner.Run(ctx, ResetStateScript(m.Images.DockerCLI, ids[start:end]))
		if err != nil {
			return total, fmt.Errorf("차량 상태 지우기(%d/%d대째): %w", start, len(ids), err)
		}
		r := ParseStateReset(out)
		total.Reset += r.Reset
		total.Restarted += r.Restarted
		total.Missing += r.Missing
		if onChunk != nil {
			onChunk(end, len(ids))
		}
	}
	return total, nil
}
