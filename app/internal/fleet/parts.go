package fleet

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// RefreshRuleFile은 io 계정 홈 아래에서 앱별 새로고침 주기 지정을 두는 파일이다.
// 관리자(hyn128)가 설정 화면에서 쓰고, 각 앱은 현황과 함께 읽어 자기 몫을 따른다.
const RefreshRuleFile = ".orbit-loadtest/refresh.json"

// RefreshRule은 앱별 새로고침 주기 지정이다. Clients의 키는 앱 주인(계정@컴퓨터),
// 값은 초다. 목록에 없는 앱은 자기 설정을 쓴다.
type RefreshRule struct {
	By      string         `json:"by"`
	At      int64          `json:"at"`
	Clients map[string]int `json:"clients"`
}

// SetRefreshRuleScript는 지정 JSON(한 줄)을 io에 쓴다. 임시 파일에 쓰고 바꿔
// 읽는 쪽이 반쯤 쓴 파일을 보지 않게 한다.
func SetRefreshRuleScript(r RefreshRule) (string, error) {
	doc, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	const eof = "ORBIT_REFRESH_EOF"
	return fmt.Sprintf("f=\"$HOME/%s\"\nmkdir -p \"$(dirname \"$f\")\"\ncat > \"$f.tmp\" <<'%s'\n%s\n%s\nmv \"$f.tmp\" \"$f\"\n",
		RefreshRuleFile, eof, doc, eof), nil
}

// SplitSections는 현황 출력을 구역 머리별 본문으로 나눈다. 본문이 빈 구역도
// 빈 문자열로 남겨, 읽었는데 비어 있는 것(예: 시나리오 없음)과 안 읽은 것을 가른다.
func SplitSections(out string) map[string]string {
	m := map[string]string{}
	section := ""
	var b strings.Builder
	flush := func() {
		if section != "" {
			m[section] = b.String()
		}
		b.Reset()
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "#") {
			flush()
			section = strings.TrimSpace(line)
			continue
		}
		if section != "" && strings.TrimSpace(line) != "" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	flush()
	return m
}

// JoinSections는 SplitSections의 반대다. ParseStatus가 읽는 형식으로 다시 잇는다.
func JoinSections(m map[string]string) string {
	var b strings.Builder
	for _, p := range AllParts {
		for _, sec := range PartSections[p] {
			body, ok := m[sec]
			if !ok {
				continue
			}
			b.WriteString(sec)
			b.WriteByte('\n')
			b.WriteString(body)
		}
	}
	return b.String()
}

// LocalLogTime은 docker logs --timestamps가 앞에 붙인 UTC 시각(RFC3339Nano)을
// 이 컴퓨터 시간대의 "01-02 15:04:05.000"으로 바꾼다. 시각이 없는 줄은 그대로 둔다.
func LocalLogTime(line string, loc *time.Location) string {
	ts, rest, ok := strings.Cut(line, " ")
	if !ok || len(ts) < 20 || ts[4] != '-' {
		return line
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return line
	}
	return t.In(loc).Format("01-02 15:04:05.000") + "  " + rest
}
