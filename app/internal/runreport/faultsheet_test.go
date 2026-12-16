package runreport

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFaultSheetCSV(t *testing.T) {
	loc := time.FixedZone("KST", 9*3600)
	at := time.Date(2026, 12, 16, 15, 0, 0, 0, loc)
	records := []FaultRecord{
		{RunID: 7, Name: "서비스 멈춤 rp-cdn-2:nginx 60초", Kind: "서비스 멈춤", Target: "rp-cdn-2:nginx",
			Injected: at, Detected: at.Add(3 * time.Second), RecoveryStarted: at.Add(time.Minute), Recovered: at.Add(70 * time.Second)},
		{Name: "파드 강제 삭제 ota-main/orbit-server", Kind: "파드 강제 삭제", Target: "ota-main/orbit-server", Injected: at.Add(time.Hour), Note: "지표 없음, \"감지\" 못 함"},
	}
	got, err := FaultSheetCSV(records, loc)
	require.NoError(t, err)
	assert.Equal(t, "RUN_ID,유형,대상,주입,감지,복구 시작,복구 끝,감지까지(초),복구까지(초),비고\n"+
		"7,서비스 멈춤,rp-cdn-2:nginx,2026-12-16 15:00:00,2026-12-16 15:00:03,2026-12-16 15:01:00,2026-12-16 15:01:10,3,10,-\n"+
		"-,파드 강제 삭제,ota-main/orbit-server,2026-12-16 16:00:00,-,-,-,-,-,\"지표 없음, \"\"감지\"\" 못 함\"\n", got)
	assert.Empty(t, FaultSheetMarkdown(nil, loc))
}

func TestRecoverSecondsWithoutRecoveryStart(t *testing.T) {
	at := time.Unix(0, 0)
	s, ok := FaultRecord{Injected: at, Recovered: at.Add(90 * time.Second)}.RecoverSeconds()
	assert.True(t, ok)
	assert.Equal(t, 90.0, s, "복구 시작 기록이 없으면 주입부터 잰다")
}
