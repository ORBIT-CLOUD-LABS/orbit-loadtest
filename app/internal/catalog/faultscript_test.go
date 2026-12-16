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
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(bin, 0o755))
	// 시험 중 시스템 journal에 쓰지 않게 logger를 가짜로 바꾼다
	require.NoError(t, os.WriteFile(filepath.Join(bin, "logger"), []byte("#!/bin/sh\nexit 0\n"), 0o755))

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

// scriptList는 스크립트의 `list` 출력이다(fault <부품> <복구> <대상 갈래>, target <이름> <갈래>).
func scriptList(t *testing.T) (faults map[string][2]string, targets map[string]string) {
	t.Helper()
	out, err := runScript(t, "list")
	require.NoError(t, err, out)

	faults, targets = map[string][2]string{}, map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 4 && f[0] == "fault":
			faults[f[1]] = [2]string{f[2], f[3]}
		case len(f) == 3 && f[0] == "target":
			targets[f[1]] = f[2]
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
	want := map[string]string{}
	for _, tg := range Targets() {
		want[tg.Name] = string(tg.Class)
	}
	assert.Equal(t, want, targets)
}

// 스크립트는 장애 한 번에 대상 하나만 받는다. 계획이 MaxInfraFaultTargets보다 많은 대상을 한 장애로
// 고르면 스크립트가 받지 못하므로, 이 시험이 깨지면 MaxInfraFaultTargets도 함께 고친다.
func TestFaultScriptTakesOneTargetPerFault(t *testing.T) {
	require.Equal(t, 1, MaxInfraFaultTargets)
	out, err := runScript(t, "infra.service-stop rp-cdn-1:nginx rp-ota-1:nginx")
	require.Error(t, err, out)
	assert.Contains(t, out, "형식: list | status | <부품> <대상>")
}
