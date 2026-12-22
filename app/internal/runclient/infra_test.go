package runclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

// 앱이 장애를 넣고 아무것도 하지 않아도 실행 서버가 길이 뒤 되돌리고 기록지에 남긴다.
func TestInjectInfraRecoversOnServer(t *testing.T) {
	q, err := runqueue.Open(t.TempDir(), &holdExec{started: make(chan int64, 1)})
	require.NoError(t, err)
	fr := &faultrun.Manager{Injector: faults.Injector{Runner: fakeRunner{}}, Dir: t.TempDir(), Poll: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, fr.Open(ctx))
	api := &runapi.Server{Queue: q, Infra: fr, Version: "v1"}
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}

	rec, err := c.InjectInfra(ctx, runapi.InfraFaultRequest{Owner: "kim@mac", Part: "infra.service-stop", Target: "rp-cdn-2:nginx", DurationSec: 1})
	require.NoError(t, err)
	assert.Equal(t, faultrun.StateInjected, rec.State)

	wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
	defer wcancel()
	done, err := fr.Wait(wctx, rec.ID)
	require.NoError(t, err)
	assert.Equal(t, faultrun.StateDone, done.State, done.Error)

	st, err := c.InfraStatus(ctx)
	require.NoError(t, err)
	assert.Nil(t, st.Active)
	require.Len(t, st.Recent, 1)

	sheet, err := c.InfraSheet(ctx)
	require.NoError(t, err)
	require.Len(t, sheet, 1)
	assert.Equal(t, "rp-cdn-2:nginx", sheet[0].Target)
	assert.False(t, sheet[0].Recovered.IsZero())

	assert.Empty(t, st.Actives)
	assert.Empty(t, st.BlockedAll)

	var apiErr *APIError
	_, err = c.RetryInfra(ctx, 0)
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusConflict, apiErr.Status, "실패한 장애가 없으면 다시 복구할 것이 없다")
	_, err = c.DismissInfra(ctx, rec.ID)
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusConflict, apiErr.Status, "기록 번호로 골라도 실패한 장애가 아니면 풀 것이 없다")
	assert.Contains(t, apiErr.Error(), fmt.Sprintf("기록 %d", rec.ID))
}
