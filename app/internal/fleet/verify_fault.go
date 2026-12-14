package fleet

import (
	"context"
	"fmt"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// 설치 검증 실패 유도. 서버는 펌웨어를 등록할 때 서명을 검증하므로, 틀린 서명을 서버로
// 내려보낼 길이 없다. 그래서 차량이 "펌웨어를 다 받고 설치하던 중 꺼졌다"는 상태를 볼륨에
// 직접 만든다. 에이전트는 켤 때 INSTALLING 상태를 읽으면 받은 파일의 크기·해시·서명을 다시
// 확인하고(resumeInstall), 맞지 않으면 그 캠페인의 실패로 서버에 보고한다.
//
//	서명 불일치  해시는 맞고 서명이 다른 값 → SIGNATURE_INVALID, 그 캠페인은 다시 받지 않음
//	모르는 키    키 ID가 에이전트에 없는 값 → SIGNATURE_INVALID, 그 키가 생기기 전까지 다시 받지 않음
//	해시 불일치  파일 해시와 기록한 해시가 다름 → HASH_MISMATCH
//
// 대기(IDLE) 차량만 바꾼다. 업데이트 중인 차량은 건너뛴다. 마지막 업데이트 기록과
// 서명 거부 기록은 지운다.

// 검증 실패 종류.
const (
	VerifySignature  = "signature"
	VerifyUnknownKey = "unknown_key"
	VerifyHash       = "hash"
)

// VerifyFault는 검증 실패를 일으킬 값이다.
type VerifyFault struct {
	Kind          string `json:"kind"`
	CampaignID    int64  `json:"campaignId"`
	TargetVersion string `json:"targetVersion"`
	// KeyID는 서명 불일치·해시 불일치 때 쓰는 실제 키 버전(v1 등)이다.
	KeyID string `json:"keyId"`
}

// unknownKeyID는 에이전트에 없는 키 버전이다.
const unknownKeyID = "v999"

// verifyFaultSize는 만들어 두는 가짜 펌웨어 크기(바이트)다. 검증만 하므로 작게 둔다.
const verifyFaultSize = 1 << 20

// Validate는 값을 확인한다.
func (f VerifyFault) Validate() error {
	switch f.Kind {
	case VerifySignature, VerifyUnknownKey, VerifyHash:
	default:
		return fmt.Errorf("모르는 검증 실패 종류: %q", f.Kind)
	}
	if f.CampaignID <= 0 {
		return fmt.Errorf("캠페인을 골라 주십시오")
	}
	if !versionLike(f.TargetVersion) {
		return fmt.Errorf("목표 버전 형식이 아닙니다: %q", f.TargetVersion)
	}
	if f.Kind != VerifyUnknownKey && !keyIDLike(f.KeyID) {
		return fmt.Errorf("키 버전은 v1 같은 형식입니다: %q", f.KeyID)
	}
	return nil
}

func versionLike(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}

func keyIDLike(s string) bool {
	return len(s) >= 2 && s[0] == 'v' && s[1] != '0' && strings.Trim(s[1:], "0123456789") == ""
}

// verifyFaultCmd는 보조 컨테이너 안에서 차량 볼륨마다 가짜 설치 상태를 쓴다. 차량마다
// "ok <ID>", "busy <ID>"(대기 아님), "none <ID>"(볼륨·상태 없음)를 찍는다.
func verifyFaultCmd(base string, ids []string, f VerifyFault) string {
	key := f.KeyID
	if f.Kind == VerifyUnknownKey {
		key = unknownKeyID
	}
	// 서명 불일치·모르는 키는 아무 서명이나 넣는다(형식은 맞춤). 해시 불일치는 서명을 검사하기
	// 전에 걸리므로 서명은 무엇이든 된다.
	sha := `$(sha256sum "$f" | cut -d' ' -f1)`
	if f.Kind == VerifyHash {
		sha = `$(head -c 32 /dev/urandom | sha256sum | cut -d' ' -f1)`
	}
	var b strings.Builder
	b.WriteString("for n in")
	for _, id := range ids {
		b.WriteString(" " + remote.Quote(id))
	}
	fmt.Fprintf(&b, `; do d=%s/%s$n/_data; s="$d/state.json"; `+
		`[ -f "$s" ] || { echo "none $n"; continue; }; `+
		`grep -Eq '"status"[[:space:]]*:[[:space:]]*"IDLE"' "$s" || { echo "busy $n"; continue; }; `+
		`vid=$(sed -nE 's/.*"vehicle_id"[[:space:]]*:[[:space:]]*"([^"]*)".*/\1/p' "$s" | head -1); `+
		`cur=$(sed -nE 's/.*"current_version"[[:space:]]*:[[:space:]]*"([^"]*)".*/\1/p' "$s" | head -1); `+
		`own=$(stat -c %%u:%%g "$d"); mkdir -p "$d/downloads"; f="$d/downloads/%d.bin"; `+
		`head -c %d /dev/urandom > "$f"; sha=%s; sig=$(head -c 64 /dev/urandom | base64 | tr -d '\n'); `+
		`printf '{"vehicle_id":"%%s","status":"INSTALLING","current_version":"%%s","pending_update":{"campaign_id":%d,"target_version":"%%s","verification":{"size":%d,"sha256":"%%s","signature":"%%s","key_id":"%%s"}}}\n' `+
		`"$vid" "$cur" %s "$sha" "$sig" %s > "$s.tmp" && mv "$s.tmp" "$s" && chown -R "$own" "$d/downloads" "$s" && echo "ok $n"; done`,
		base, VolumePrefix, f.CampaignID, verifyFaultSize, sha, f.CampaignID, verifyFaultSize, remote.Quote(f.TargetVersion), remote.Quote(key))
	return b.String()
}

// VerifyFaultScript는 고른 차량 가운데 켜진 것을 멈추고, 볼륨에 가짜 설치 상태를 쓴 뒤,
// 멈췄던 차량만 다시 켠다. 꺼져 있던 차량은 다음에 켤 때 검증에 실패한다.
func VerifyFaultScript(dockerCLI string, ids []string, f VerifyFault) string {
	want := strings.Join(ids, " ")
	return strings.Join([]string{
		`root=$(docker info -f '{{.DockerRootDir}}')`,
		fmt.Sprintf(`run=$(docker ps --filter %s --filter status=running --format '{{.Names}}' | awk -v want=%s 'BEGIN { n = split(want, a, " "); for (i = 1; i <= n; i++) w[a[i]] = 1 } w[$0]')`,
			remote.Quote("label="+LabelApp+"=1"), remote.Quote(want)),
		`[ -z "$run" ] || docker stop -t 5 $run >/dev/null`,
		fmt.Sprintf(`docker run --rm -v "$root/volumes:/v" --entrypoint sh %s -c %s`, remote.Quote(dockerCLI), remote.Quote(verifyFaultCmd("/v", ids, f))),
		`[ -z "$run" ] || docker start $run >/dev/null`,
		`echo "restarted $(echo $run | wc -w)"`,
		"",
	}, "\n")
}

// VerifyFaultResult는 검증 실패 유도 결과다.
type VerifyFaultResult struct {
	Applied   int `json:"applied"`
	Busy      int `json:"busy"`
	Missing   int `json:"missing"`
	Restarted int `json:"restarted"`
}

// ParseVerifyFault는 VerifyFaultScript 출력을 모은다.
func ParseVerifyFault(out string) VerifyFaultResult {
	var r VerifyFaultResult
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "ok":
			r.Applied++
		case "busy":
			r.Busy++
		case "none":
			r.Missing++
		case "restarted":
			fmt.Sscan(f[1], &r.Restarted)
		}
	}
	return r
}

// InjectVerifyFault는 차량에 검증 실패를 일으킨다. resetStateChunk대씩 나눠 멈췄다 켠다.
func (m *Manager) InjectVerifyFault(ctx context.Context, ids []string, f VerifyFault) (VerifyFaultResult, error) {
	var total VerifyFaultResult
	if err := f.Validate(); err != nil {
		return total, err
	}
	for start := 0; start < len(ids); start += resetStateChunk {
		end := min(start+resetStateChunk, len(ids))
		out, err := m.Runner.Run(ctx, VerifyFaultScript(m.Images.DockerCLI, ids[start:end], f))
		if err != nil {
			return total, fmt.Errorf("검증 실패 유도(%d/%d대째): %w", start, len(ids), err)
		}
		r := ParseVerifyFault(out)
		total.Applied += r.Applied
		total.Busy += r.Busy
		total.Missing += r.Missing
		total.Restarted += r.Restarted
	}
	return total, nil
}
