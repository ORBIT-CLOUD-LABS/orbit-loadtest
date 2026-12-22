package catalog

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// faultScript는 astra에 설치하는 인프라 장애 스크립트다(#96). 계획이 고른 부품·대상을
// 그대로 넘기므로 스크립트가 받는 동작·대상이 이 패키지의 목록과 같아야 한다.
const faultScript = "../../../infra-fault/orbit-fault.sh"

// runScript는 SSH 강제 명령으로 들어온 것처럼 스크립트에 command를 넘겨 실행한다.
func runScript(t *testing.T, command string) (string, error) {
	t.Helper()
	return runScriptIn(t, t.TempDir(), command)
}

// runScriptIn은 상태 폴더 dir로 스크립트를 실행한다. 풀리지 않은 장애를 미리 적어 두고 부를 때 쓴다.
func runScriptIn(t *testing.T, dir, command string) (string, error) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.Mkdir(bin, 0o755))
	// 시험 중 시스템 journal에 쓰지 않고 실제 장비를 건드리지 않게 바깥 명령을 가짜로 바꾼다
	for _, name := range []string{"logger", "flock", "virsh", "ssh", "kubectl"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755))
	}

	cmd := exec.Command("bash", faultScript, "test")
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"SSH_ORIGINAL_COMMAND="+command,
		"ORBIT_FAULT_STATE_DIR="+dir,
		"ORBIT_FAULT_LOG="+filepath.Join(dir, "fault.log"),
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// scriptList는 스크립트의 `list` 출력이다(fault <부품> <복구> <대상 갈래>, target <이름> <갈래> <쌍> <쪽>).
func scriptList(t *testing.T) (faults map[string][2]string, targets map[string][3]string) {
	t.Helper()
	out, err := runScript(t, "list")
	require.NoError(t, err, out)

	faults, targets = map[string][2]string{}, map[string][3]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 4 && f[0] == "fault":
			faults[f[1]] = [2]string{f[2], f[3]}
		case len(f) == 5 && f[0] == "target":
			targets[f[1]] = [3]string{f[2], f[3], f[4]}
		default:
			t.Fatalf("모르는 줄: %q", line)
		}
	}
	return faults, targets
}

func TestFaultScriptTakesCatalogInfraParts(t *testing.T) {
	faults, _ := scriptList(t)
	want := map[string][2]string{}
	for _, p := range Parts() {
		if p.Kind == PartInfraFault {
			want[p.ID] = [2]string{p.Recovery, string(p.Targets)}
		}
	}
	assert.Equal(t, want, faults)
}

func TestFaultScriptTakesCatalogTargets(t *testing.T) {
	_, targets := scriptList(t)
	want := map[string][3]string{}
	for _, tg := range Targets() {
		want[tg.Name] = [3]string{string(tg.Class), tg.Pair, string(tg.Side)}
	}
	assert.Equal(t, want, targets)
}

// 실행 서버는 Target.Conflict로, 스크립트는 conflict로 함께 넣을 수 없는 장애를 막는다. 둘이 다르면 실행 서버가
// 받은 장애를 스크립트가 거부하거나, 스크립트만 부르는 쪽이 쌍의 양쪽을 내릴 수 있다.
func TestFaultScriptRejectsWhatCatalogConflicts(t *testing.T) {
	// 갈래마다 그 대상을 받는 장애 부품이다
	part := map[TargetClass]string{}
	for _, p := range Parts() {
		if p.Kind == PartInfraFault && part[p.Targets] == "" {
			part[p.Targets] = p.ID
		}
	}
	// 갈래(VM·서비스·워크로드)와 쌍·쪽이 섞이게 고른 대상이다. 모든 짝을 스크립트로 불러 보므로 적게 둔다
	names := []string{
		"fw-1", "fw-1:keepalived", "fw-2", "rp-ota-1:nginx", "rp-ota-2",
		"ota-main-1", "ota-main/orbit-server", "ota-sub/traefik",
	}
	for _, an := range names {
		a, ok := FindTarget(an)
		require.True(t, ok, an)
		for _, bn := range names {
			b, ok := FindTarget(bn)
			require.True(t, ok, bn)
			t.Run(an+" 뒤 "+bn, func(t *testing.T) {
				t.Parallel()
				// a에 풀리지 않은 장애를 적어 두고 b에 넣어 본다
				dir := t.TempDir()
				active := filepath.Join(dir, "active.d")
				require.NoError(t, os.Mkdir(active, 0o755))
				state := "fault " + part[a.Class] + "\ntarget " + a.Name + "\n"
				require.NoError(t, os.WriteFile(filepath.Join(active, strings.ReplaceAll(a.Slot(), "/", "_")), []byte(state), 0o644))
				out, err := runScriptIn(t, dir, part[b.Class]+" "+b.Name)

				rejected := err != nil && strings.Contains(out, "거부:")
				assert.Equal(t, b.Conflict(a) != "", rejected, out)
			})
		}
	}
}

// 스크립트는 장애 한 번에 대상 하나만 받는다. 계획이 MaxInfraFaultTargets보다 많은 대상을 한 장애로
// 고르면 스크립트가 받지 못하므로, 이 시험이 깨지면 MaxInfraFaultTargets도 함께 고친다.
func TestFaultScriptTakesOneTargetPerFault(t *testing.T) {
	require.Equal(t, 1, MaxInfraFaultTargets)
	out, err := runScript(t, "infra.service-stop rp-cdn-1:nginx rp-ota-1:nginx")
	require.Error(t, err, out)
	assert.Contains(t, out, "형식: list | status | <부품> <대상>")
}
