package fleet

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// 차량 에이전트는 받은 펌웨어를 DATA_DIR/downloads/<캠페인>.bin, 설치한 것을
// DATA_DIR/firmware/current.bin에 두고 지우지 않는다. 시나리오를 여러 번 돌리면
// 차량마다 쌓여 io 디스크를 채우므로 두 폴더를 통째로 지운다. 에이전트는 다음
// 다운로드·설치 때 폴더를 다시 만든다. 업데이트 중(state.json에 pending_update)인
// 차량은 설치 재개 때 받은 파일을 다시 검증하므로 건너뛴다.

// clearFirmwareCmd는 base 아래 차량 볼륨 폴더에서 펌웨어 파일을 지우고 차량마다
// "ok <ID> <지운 KB>", "busy <ID>", "none <ID>" 한 줄을 찍는다.
func clearFirmwareCmd(base string, ids []string) string {
	var b strings.Builder
	b.WriteString("for n in")
	for _, id := range ids {
		b.WriteString(" " + remote.Quote(id))
	}
	fmt.Fprintf(&b, `; do d=%s/%s$n/_data; [ -d "$d" ] || { echo "none $n"; continue; }; `+
		`if grep -q '"pending_update"' "$d/state.json" 2>/dev/null; then echo "busy $n"; continue; fi; `+
		`k=$(du -sk "$d/downloads" "$d/firmware" 2>/dev/null | awk '{s+=$1} END {print s+0}'); `+
		`rm -rf "$d/downloads" "$d/firmware" && echo "ok $n $k"; done`, base, VolumePrefix)
	return b.String()
}

// ClearFirmwareScript는 io 볼륨 폴더를 쓰기 가능으로 붙인 보조 컨테이너 하나에서 지운다.
// 차량마다 docker exec를 부르면 꺼진 컨테이너는 못 지우고, 수천 대에 오래 걸린다.
func ClearFirmwareScript(dockerCLI string, ids []string) string {
	return fmt.Sprintf("root=$(docker info -f '{{.DockerRootDir}}')\ndocker run --rm -v \"$root/volumes:/v\" --entrypoint sh %s -c %s\n",
		remote.Quote(dockerCLI), remote.Quote(clearFirmwareCmd("/v", ids)))
}

// FirmwareClearResult는 펌웨어 파일 지우기 결과다.
type FirmwareClearResult struct {
	Cleared int      `json:"cleared"`
	FreedKB int64    `json:"freedKB"`
	Busy    []string `json:"busy"`
	Missing int      `json:"missing"`
}

// ParseFirmwareClear는 clearFirmwareCmd 출력을 모은다.
func ParseFirmwareClear(out string) FirmwareClearResult {
	var r FirmwareClearResult
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "ok":
			r.Cleared++
			if len(f) > 2 {
				kb, _ := strconv.ParseInt(f[2], 10, 64)
				r.FreedKB += kb
			}
		case "busy":
			r.Busy = append(r.Busy, f[1])
		case "none":
			r.Missing++
		}
	}
	return r
}

// clearFirmwareChunk는 한 번에 넘기는 차량 수다. 명령 줄 길이를 넉넉히 한도 안에 둔다.
const clearFirmwareChunk = 1000

// ClearFirmware는 차량 컨테이너 안에 받은 펌웨어 파일을 지운다. 컨테이너는 그대로 둔다.
func (m *Manager) ClearFirmware(ctx context.Context, ids []string) (FirmwareClearResult, error) {
	var total FirmwareClearResult
	for start := 0; start < len(ids); start += clearFirmwareChunk {
		end := min(start+clearFirmwareChunk, len(ids))
		out, err := m.Runner.Run(ctx, ClearFirmwareScript(m.Images.DockerCLI, ids[start:end]))
		if err != nil {
			return total, fmt.Errorf("펌웨어 파일 지우기: %w", err)
		}
		r := ParseFirmwareClear(out)
		total.Cleared += r.Cleared
		total.FreedKB += r.FreedKB
		total.Busy = append(total.Busy, r.Busy...)
		total.Missing += r.Missing
	}
	return total, nil
}
