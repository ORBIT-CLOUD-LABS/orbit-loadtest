package panelshot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

var kst = grafana.KST

func at(hms string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", "2026-12-18 "+hms, kst)
	if err != nil {
		panic(err)
	}
	return t
}

type planned struct {
	Role     Role
	Panel    int
	From, To string
	File     string
}

func summarize(shots []Shot) []planned {
	out := make([]planned, len(shots))
	for i, s := range shots {
		out[i] = planned{s.Role, s.Panel.ID, s.From.In(kst).Format("15:04:05"), s.To.In(kst).Format("15:04:05"), s.File}
	}
	return out
}

func TestPlanVIPFault(t *testing.T) {
	faults := []runreport.FaultRecord{{Target: "rp-cdn-1:nginx", Injected: at("10:20:00"), Recovered: at("10:23:10")}}
	got := summarize(Plan(42, at("10:00:00"), at("10:40:00"), faults))
	assert.Equal(t, []planned{
		{RoleBase, 23, "10:00:00", "10:20:00", "첨부/20261218-100000-r42-ota-server-23.png"},
		{RoleBase, 34, "10:00:00", "10:20:00", "첨부/20261218-100000-r42-network-34.png"},
		{RoleFault, 35, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-network-35.png"},
		{RoleFailover, 28, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-network-28.png"},
		{RoleFaultErr, 23, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-ota-server-23.png"},
		{RoleFaultErr, 34, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-network-34.png"},
		{RoleCause, 12, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-ota-server-12.png"},
		{RoleCause, 17, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-ota-server-17.png"},
		{RoleCause, 13, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-ota-server-13.png"},
		{RoleCause, 24, "10:15:00", "10:28:10", "첨부/20261218-101500-r42-cluster-pods-24.png"},
	}, got)
}

func TestPlanClusterFaultWithoutRecovery(t *testing.T) {
	faults := []runreport.FaultRecord{{Target: "ota-main/orbit-server", Injected: at("10:20:00")}}
	got := summarize(Plan(7, at("10:00:00"), at("10:40:00"), faults))
	require.Len(t, got, 10)
	assert.Equal(t, planned{RoleFault, 26, "10:15:00", "10:45:00", "첨부/20261218-101500-r7-cluster-pods-26.png"}, got[2])
	assert.Equal(t, 27, got[3].Panel)
	assert.Equal(t, RoleFaultErr, got[4].Role)
}

func TestPlanUnknownPairShowsBothClusters(t *testing.T) {
	faults := []runreport.FaultRecord{{Target: "fw-1", Injected: at("10:00:00"), Recovered: at("10:01:00")}}
	shots := Plan(1, at("10:00:00"), at("10:30:00"), faults)
	// 회차 시작에 넣었으면 기준 구간이 없다.
	assert.Equal(t, RoleFault, shots[0].Role)
	assert.Equal(t, 35, shots[0].Panel.ID)
	assert.Equal(t, []int{27, 28}, []int{shots[1].Panel.ID, shots[2].Panel.ID})
}

func TestPlanKeepsDifferentRangesApart(t *testing.T) {
	// 회차 시작 5분 뒤에 넣으면 기준 구간과 장애 구간이 같은 시각에서 시작한다.
	faults := []runreport.FaultRecord{{Target: "rp-cdn-1", Injected: at("10:05:00"), Recovered: at("10:06:00")}}
	got := summarize(Plan(5, at("10:00:00"), at("10:30:00"), faults))
	assert.Equal(t, planned{RoleBase, 23, "10:00:00", "10:05:00", "첨부/20261218-100000-r5-ota-server-23.png"}, got[0])
	assert.Equal(t, planned{RoleFaultErr, 23, "10:00:00", "10:11:00", "첨부/20261218-100000-r5-ota-server-23-2.png"}, got[4])
}

func TestPlanNoFault(t *testing.T) {
	got := summarize(Plan(3, at("10:00:00"), at("10:30:00"), nil))
	require.Len(t, got, 6)
	assert.Equal(t, planned{RoleBase, 23, "10:00:00", "10:30:00", "첨부/20261218-100000-r3-ota-server-23.png"}, got[0])
	assert.Equal(t, RoleCause, got[5].Role)
}

type fakeRenderer struct {
	calls []int
	fail  map[int]error
}

func (f *fakeRenderer) RenderPanel(_ context.Context, _ string, id int, _, _ time.Time) ([]byte, error) {
	f.calls = append(f.calls, id)
	if err := f.fail[id]; err != nil {
		return nil, err
	}
	return []byte("png"), nil
}

func TestTakeWritesAndRecordsFailures(t *testing.T) {
	shots := []Shot{
		{Panel: server5xx, File: "첨부/a.png"},
		{Panel: dbPending, File: "첨부/b.png"},
		{Panel: server5xx, File: "첨부/a.png"},
		{Panel: vipOwner, File: "첨부/c.png"},
	}
	r := &fakeRenderer{fail: map[int]error{12: errors.New("500 Rendering failed")}}
	written := map[string]string{}
	got := Take(context.Background(), r, shots, func(name string, data []byte) error {
		written[name] = string(data)
		return nil
	})

	assert.Equal(t, []int{23, 12, 35}, r.calls, "같은 파일은 한 번만 받는다")
	assert.Equal(t, map[string]string{"첨부/a.png": "png", "첨부/c.png": "png"}, written)
	assert.Equal(t, []string{"", "500 Rendering failed", "", ""}, []string{got[0].Err, got[1].Err, got[2].Err, got[3].Err})
	assert.Empty(t, shots[1].Err, "넘긴 목록은 바꾸지 않는다")
}

func TestTakeStopsAfterRepeatedFailures(t *testing.T) {
	shots := []Shot{{Panel: server5xx, File: "첨부/a.png"}, {Panel: checkinP99, File: "첨부/b.png"}, {Panel: vipOwner, File: "첨부/c.png"}}
	denied := errors.New("403 Forbidden")
	r := &fakeRenderer{fail: map[int]error{23: denied, 34: denied}}
	got := Take(context.Background(), r, shots, func(string, []byte) error { return nil })

	assert.Equal(t, []int{23, 34}, r.calls)
	assert.Equal(t, "앞 사진을 연달아 받지 못해 받지 않음: 403 Forbidden", got[2].Err)
}

func TestMarkdown(t *testing.T) {
	shots := []Shot{
		{Role: RoleBase, Panel: server5xx, From: at("10:00:00"), To: at("10:20:00"), File: "첨부/a.png"},
		{Role: RoleCause, Panel: dbPending, From: at("10:15:00"), To: at("10:28:10"), File: "첨부/b.png", Err: "500 | x\ny"},
	}
	md := Markdown(42, shots, "http://grafana:3000/")
	assert.Contains(t, md, "# 회차 42 패널 사진")
	assert.Contains(t, md, "| 사진 1 기준 구간 | `첨부/a.png` | OTA 서버 현황 · 5xx 응답 (API·상태 코드별) (패널 23) | 2026-12-18 10:00:00 ~ 2026-12-18 10:20:00 | [열기](http://grafana:3000/d/orbit-server?from="+
		"1797555600000&to=1797556800000&viewPanel=23) | 받음 |")
	assert.Contains(t, md, "| 사진 없음: 500 / x y |")
	assert.Contains(t, Markdown(1, shots, ""), "| - | 받음 |")
}
