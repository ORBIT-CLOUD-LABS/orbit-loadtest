package runapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// fakeInfra는 넣은 장애를 남기고, err가 있으면 그것으로 답한다.
type fakeInfra struct {
	injected []string
	err      error
	resolve  error
	// resolved는 다시 복구·확인을 부른 순서다("retry 3", "dismiss 0").
	resolved []string
}

func (f *fakeInfra) Inject(_ context.Context, fault faults.InfraFault, owner string) (faultrun.Record, error) {
	if f.err != nil {
		return faultrun.Record{}, f.err
	}
	f.injected = append(f.injected, owner+" "+fault.Label())
	return faultrun.Record{ID: 1, Label: fault.Label(), State: faultrun.StateInjected}, nil
}

func (f *fakeInfra) Status() faultrun.Status {
	return faultrun.Status{Blocked: &faultrun.Record{ID: 1, State: faultrun.StateFailed, Error: "VM 켜기 실패"}, Recent: []faultrun.Record{}}
}

func (f *fakeInfra) Retry(id int64) (faultrun.Record, error) {
	f.resolved = append(f.resolved, fmt.Sprint("retry ", id))
	return faultrun.Record{ID: 1, State: faultrun.StateRecovering}, f.resolve
}

func (f *fakeInfra) Dismiss(id int64) (faultrun.Record, error) {
	f.resolved = append(f.resolved, fmt.Sprint("dismiss ", id))
	return faultrun.Record{ID: 1, State: faultrun.StateFailed, Dismissed: true}, f.resolve
}

func (f *fakeInfra) Sheet(time.Time, time.Time) []runreport.FaultRecord {
	return []runreport.FaultRecord{{RunID: 3, Kind: "VM 강제 종료", Target: "rp-cdn-1", Injected: time.Unix(0, 0)}}
}

func TestInfraFaultsNeedKey(t *testing.T) {
	f := newFixture(t)
	res, b := f.do(t, "GET", "/v1/infra-faults", nil)
	assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
	assert.Contains(t, string(b), "-fault-key-file")
}

func TestInjectInfraFault(t *testing.T) {
	f := newFixture(t)
	infra := &fakeInfra{}
	f.server.Infra = infra

	res, b := f.do(t, "POST", "/v1/infra-faults", InfraFaultRequest{Owner: "me@mac", Part: "infra.vm-poweroff", Target: "rp-cdn-1", DurationSec: 60})
	require.Equal(t, http.StatusAccepted, res.StatusCode, string(b))
	var rec faultrun.Record
	require.NoError(t, json.Unmarshal(b, &rec))
	assert.Equal(t, faultrun.StateInjected, rec.State)
	assert.Equal(t, []string{"me@mac VM 강제 종료 rp-cdn-1 60초"}, infra.injected)

	for _, bad := range []InfraFaultRequest{
		{Part: "infra.vm-poweroff", Target: "rp-cdn-1", DurationSec: 60},             // owner 없음
		{Owner: "me", Part: "infra.vm-poweroff", Target: "vault-1", DurationSec: 60}, // 목록 밖
		{Owner: "me", Part: "infra.vm-poweroff", Target: "rp-cdn-1"},                 // 길이 없음
	} {
		res, _ = f.do(t, "POST", "/v1/infra-faults", bad)
		assert.Equal(t, http.StatusBadRequest, res.StatusCode, "%+v", bad)
	}

	infra.err = faultrun.ErrBlocked
	res, _ = f.do(t, "POST", "/v1/infra-faults", InfraFaultRequest{Owner: "me", Part: "infra.vm-poweroff", Target: "rp-cdn-1", DurationSec: 60})
	assert.Equal(t, http.StatusConflict, res.StatusCode, "복구 실패한 장애가 있으면 막는다")
	assert.Len(t, infra.injected, 1)
}

func TestInfraFaultStatusAndResolve(t *testing.T) {
	f := newFixture(t)
	infra := &fakeInfra{}
	f.server.Infra = infra

	res, b := f.do(t, "GET", "/v1/infra-faults", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	var st faultrun.Status
	require.NoError(t, json.Unmarshal(b, &st))
	require.NotNil(t, st.Blocked)
	assert.Equal(t, "VM 켜기 실패", st.Blocked.Error)

	res, _ = f.do(t, "POST", "/v1/infra-faults/retry", nil)
	assert.Equal(t, http.StatusAccepted, res.StatusCode)
	res, _ = f.do(t, "POST", "/v1/infra-faults/dismiss", nil)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	// 복구에 실패한 장애가 여럿이면 기록 번호로 고른다
	res, _ = f.do(t, "POST", "/v1/infra-faults/retry?id=3", nil)
	assert.Equal(t, http.StatusAccepted, res.StatusCode)
	res, _ = f.do(t, "POST", "/v1/infra-faults/dismiss?id=4", nil)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, []string{"retry 0", "dismiss 0", "retry 3", "dismiss 4"}, infra.resolved)
	for _, bad := range []string{"abc", "0", "-1", "1.5"} {
		res, _ = f.do(t, "POST", "/v1/infra-faults/retry?id="+bad, nil)
		assert.Equal(t, http.StatusBadRequest, res.StatusCode, bad)
	}
	assert.Len(t, infra.resolved, 4, "id가 틀리면 부르지 않는다")
	infra.resolve = faultrun.ErrNothingToResolve
	res, _ = f.do(t, "POST", "/v1/infra-faults/retry", nil)
	assert.Equal(t, http.StatusConflict, res.StatusCode)

	res, b = f.do(t, "GET", "/v1/infra-faults/sheet.csv", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Contains(t, string(b), "RUN_ID,유형,대상")
	assert.Contains(t, string(b), "3,VM 강제 종료,rp-cdn-1,")
	res, b = f.do(t, "GET", "/v1/infra-faults/sheet.md", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Contains(t, string(b), "| 3 | VM 강제 종료 | rp-cdn-1 |")
}
