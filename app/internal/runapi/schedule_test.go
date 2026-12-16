package runapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/schedule"
)

type fakeSchedule struct {
	st  schedule.Status
	err error
}

func (f *fakeSchedule) Status() schedule.Status { return f.st }

func (f *fakeSchedule) Enable(baseline, standing bool) error {
	if f.err != nil {
		return f.err
	}
	f.st.Baseline = f.st.Baseline || baseline
	f.st.Standing = f.st.Standing || standing
	f.st.NextRun = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	return nil
}

func (f *fakeSchedule) Disable() { f.st.Baseline, f.st.Standing = false, false }

func call(t *testing.T, s *Server, method, path, body string) (*httptest.ResponseRecorder, schedule.Status) {
	t.Helper()
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	var st schedule.Status
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &st))
	}
	return w, st
}

func TestScheduleOnOffAndStatus(t *testing.T) {
	sch := &fakeSchedule{}
	s := &Server{Schedule: sch}

	w, st := call(t, s, http.MethodPost, "/v1/schedule/on", `{"standing": true}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, st.Standing)
	assert.False(t, st.Baseline)
	assert.Equal(t, "2026-12-16T09:00:00Z", st.NextRun.Format(time.RFC3339), "다음 실행 시각을 돌려준다")

	_, st = call(t, s, http.MethodGet, "/v1/schedule", "")
	assert.True(t, st.Standing)

	_, st = call(t, s, http.MethodPost, "/v1/schedule/off", "")
	assert.False(t, st.Enabled())

	w, _ = call(t, s, http.MethodPost, "/v1/schedule/on", `{"standing": true, "extra": 1}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestScheduleErrors(t *testing.T) {
	w, _ := call(t, &Server{Schedule: &fakeSchedule{err: schedule.ErrNoConfig}}, http.MethodPost, "/v1/schedule/on", `{"baseline": true}`)
	assert.Equal(t, http.StatusConflict, w.Code)

	w, _ = call(t, &Server{Schedule: &fakeSchedule{err: errors.New("고르십시오")}}, http.MethodPost, "/v1/schedule/on", `{}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w, _ = call(t, &Server{}, http.MethodGet, "/v1/schedule", "")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}
