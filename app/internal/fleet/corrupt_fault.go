package fleet

import (
	"context"
	"fmt"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// 펌웨어 파일 손상. 설치 중(INSTALLING)인 차량을 멈추고, 다 받아 둔 펌웨어 파일
// (downloads/<캠페인>.bin) 가운데 16바이트를 무작위 값으로 바꾼 뒤 다시 켠다. 에이전트는 켤 때
// 받은 파일의 해시를 다시 확인하므로 HASH_MISMATCH로 그 캠페인의 실패를 보고한다.
// 받는 중(DOWNLOADING)인 파일은 에이전트가 받으면서 해시를 세고, 다시 켜면 처음부터 다시
// 받으므로 손상이 결과에 닿지 않는다. 그래서 설치 중인 차량만 바꾼다.

// corruptBytes는 바꾸는 바이트 수다.
const corruptBytes = 16

// corruptCmd는 보조 컨테이너 안에서 차량마다 "ok <ID>"(바꿈), "skip <ID>"(설치 중 아님),
// "none <ID>"(볼륨·상태·파일 없음)를 찍는다.
func corruptCmd(base string, ids []string) string {
	var b strings.Builder
	b.WriteString("for n in")
	for _, id := range ids {
		b.WriteString(" " + remote.Quote(id))
	}
	fmt.Fprintf(&b, `; do d=%s/%s$n/_data; s="$d/state.json"; `+
		`[ -f "$s" ] || { echo "none $n"; continue; }; `+
		`grep -Eq '"status"[[:space:]]*:[[:space:]]*"INSTALLING"' "$s" || { echo "skip $n"; continue; }; `+
		`cid=$(sed -nE 's/.*"campaign_id"[[:space:]]*:[[:space:]]*([0-9]+).*/\1/p' "$s" | head -1); f="$d/downloads/$cid.bin"; `+
		`[ -n "$cid" ] && [ -s "$f" ] || { echo "none $n"; continue; }; `+
		`size=$(stat -c %%s "$f"); `+
		`head -c %d /dev/urandom | dd of="$f" bs=1 seek=$((size / 2)) conv=notrunc 2>/dev/null && echo "ok $n"; done`,
		base, VolumePrefix, corruptBytes)
	return b.String()
}

// CorruptFirmwareScript는 고른 차량 가운데 켜진 것을 멈추고, 설치 중인 차량의 펌웨어 파일을
// 손상시킨 뒤, 멈췄던 차량만 다시 켠다.
func CorruptFirmwareScript(dockerCLI string, ids []string) string {
	want := strings.Join(ids, " ")
	return strings.Join([]string{
		`root=$(docker info -f '{{.DockerRootDir}}')`,
		fmt.Sprintf(`run=$(docker ps --filter %s --filter status=running --format '{{.Names}}' | awk -v want=%s 'BEGIN { n = split(want, a, " "); for (i = 1; i <= n; i++) w[a[i]] = 1 } w[$0]')`,
			remote.Quote("label="+LabelApp+"=1"), remote.Quote(want)),
		`[ -z "$run" ] || docker kill $run >/dev/null`,
		fmt.Sprintf(`docker run --rm -v "$root/volumes:/v" --entrypoint sh %s -c %s`, remote.Quote(dockerCLI), remote.Quote(corruptCmd("/v", ids))),
		`[ -z "$run" ] || docker start $run >/dev/null`,
		`echo "restarted $(echo $run | wc -w)"`,
		"",
	}, "\n")
}

// CorruptResult는 펌웨어 파일 손상 결과다.
type CorruptResult struct {
	Corrupted int `json:"corrupted"`
	Skipped   int `json:"skipped"`
	Missing   int `json:"missing"`
	Restarted int `json:"restarted"`
}

// ParseCorrupt는 CorruptFirmwareScript 출력을 모은다.
func ParseCorrupt(out string) CorruptResult {
	var r CorruptResult
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "ok":
			r.Corrupted++
		case "skip":
			r.Skipped++
		case "none":
			r.Missing++
		case "restarted":
			fmt.Sscan(f[1], &r.Restarted)
		}
	}
	return r
}

// CorruptFirmware는 설치 중인 차량의 펌웨어 파일을 손상시키고 다시 켠다. resetStateChunk대씩 나눈다.
func (m *Manager) CorruptFirmware(ctx context.Context, ids []string) (CorruptResult, error) {
	var total CorruptResult
	for start := 0; start < len(ids); start += resetStateChunk {
		end := min(start+resetStateChunk, len(ids))
		out, err := m.Runner.Run(ctx, CorruptFirmwareScript(m.Images.DockerCLI, ids[start:end]))
		if err != nil {
			return total, fmt.Errorf("펌웨어 파일 손상(%d/%d대째): %w", start, len(ids), err)
		}
		r := ParseCorrupt(out)
		total.Corrupted += r.Corrupted
		total.Skipped += r.Skipped
		total.Missing += r.Missing
		total.Restarted += r.Restarted
	}
	return total, nil
}

// 설치 중 전원 차단. 고른 차량 가운데 그 순간 설치 중(INSTALLING)인 차량만 강제로 끄고,
// afterSec초 뒤 다시 켠다(음수면 켜지 않음). 다시 켜기는 io에서 따로 돌아 앱을 닫아도 된다.
// 현황은 갱신 주기만큼 늦으므로, 상태는 누르는 순간 볼륨의 상태 파일로 다시 확인한다.

// installingCmd는 보조 컨테이너 안에서 설치 중인 차량 ID만 한 줄에 하나씩 찍는다.
func installingCmd(base string, ids []string) string {
	var b strings.Builder
	b.WriteString("for n in")
	for _, id := range ids {
		b.WriteString(" " + remote.Quote(id))
	}
	fmt.Fprintf(&b, `; do s=%s/%s$n/_data/state.json; `+
		`[ -f "$s" ] && grep -Eq '"status"[[:space:]]*:[[:space:]]*"INSTALLING"' "$s" && echo "$n"; done; true`, base, VolumePrefix)
	return b.String()
}

// PowerCutScript는 설치 중인 차량을 끄고 "cut <ID>"를 찍는다. 끝에 "checked N"을 찍는다.
func PowerCutScript(dockerCLI string, ids []string, afterSec int) string {
	later := ""
	if afterSec >= 0 {
		later = fmt.Sprintf(`nohup sh -c "sleep %d; docker start $cut >/dev/null" >/dev/null 2>&1 &`, afterSec)
	}
	return strings.Join([]string{
		`root=$(docker info -f '{{.DockerRootDir}}')`,
		fmt.Sprintf(`cut=$(docker run --rm -v "$root/volumes:/v" --entrypoint sh %s -c %s | tr '\n' ' ')`, remote.Quote(dockerCLI), remote.Quote(installingCmd("/v", ids))),
		`if [ -n "$cut" ]; then docker kill $cut >/dev/null; ` + later + ` fi`,
		`for n in $cut; do echo "cut $n"; done`,
		fmt.Sprintf(`echo "checked %d"`, len(ids)),
		"",
	}, "\n")
}

// PowerCutResult는 설치 중 전원 차단 결과다.
type PowerCutResult struct {
	Checked int      `json:"checked"`
	Cut     []string `json:"cut"`
}

// ParsePowerCut은 PowerCutScript 출력을 모은다.
func ParsePowerCut(out string) PowerCutResult {
	r := PowerCutResult{Cut: []string{}}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "cut":
			r.Cut = append(r.Cut, f[1])
		case "checked":
			fmt.Sscan(f[1], &r.Checked)
		}
	}
	return r
}

// PowerCut은 고른 차량 가운데 설치 중인 차량의 전원을 끊는다.
func (m *Manager) PowerCut(ctx context.Context, ids []string, afterSec int) (PowerCutResult, error) {
	total := PowerCutResult{Cut: []string{}}
	for start := 0; start < len(ids); start += resetStateChunk {
		end := min(start+resetStateChunk, len(ids))
		out, err := m.Runner.Run(ctx, PowerCutScript(m.Images.DockerCLI, ids[start:end], afterSec))
		if err != nil {
			return total, fmt.Errorf("설치 중 전원 차단(%d/%d대째): %w", start, len(ids), err)
		}
		r := ParsePowerCut(out)
		total.Checked += r.Checked
		total.Cut = append(total.Cut, r.Cut...)
	}
	return total, nil
}
