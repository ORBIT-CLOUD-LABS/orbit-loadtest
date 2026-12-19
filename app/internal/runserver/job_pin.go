package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
)

// 작업(회차) 하나가 Grafana에서 어디서 어디까지였는지 구간 핀 하나로 남긴다. 작업이 running이 되면 시작 시각으로
// 열린 핀을 만들고(Execute), 큐가 끝 상태를 남기면(정리까지 마친 뒤) 끝 시각과 결과를 채운다(Ended). 펌웨어
// 만들기·서명부터 보고서·정리까지 덮으므로 회차가 다음 회차·휴지와 어떻게 이어졌는지 대시보드에서 바로 보인다.

// jobPinFile은 회차 핀 id를 남기는 작업 폴더 파일이다. 서버가 다시 떠 작업을 이어 가거나 끝낼 때 이 id로 같은 핀을 쓴다.
const jobPinFile = "grafana-pin.json"

// jobPinTimeout은 회차 핀을 만들거나 끝내는 데 쓰는 시간이다.
const jobPinTimeout = 30 * time.Second

// jobPinTags는 회차 핀 태그다. loadtest-pin은 다른 핀과 같아 대시보드 핀 목록에 함께 보이고,
// pin:round로 회차 구간만 고른다.
var jobPinTags = []string{pinTag, "pin:round"}

type savedJobPin struct {
	ID string `json:"id"`
}

// jobPinText는 회차 핀 글이다: [POINT] 회차 · 작업 <ID> · <제목> · <RUN_ID(자동 회차)> · <넣은 쪽>. 빈 칸은 건너뛴다.
func jobPinText(j runqueue.Job, auto bool) string {
	fields := []string{fmt.Sprintf("작업 %d", j.ID), j.Title}
	if auto {
		fields = append(fields, RunID(j))
	}
	fields = append(fields, j.Owner)
	parts := []string{"[POINT] 회차"}
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			parts = append(parts, f)
		}
	}
	return strings.Join(parts, " · ")
}

// loadJobPinID는 작업 폴더에 남긴 회차 핀 id다. 남긴 것이 없으면 빈 값이다.
func loadJobPinID(run *runqueue.Run) (string, error) {
	b, err := run.ReadFile(jobPinFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var s savedJobPin
	if err := json.Unmarshal(b, &s); err != nil {
		return "", err
	}
	return s.ID, nil
}

// openJobPin은 작업 시작 시각으로 열린 회차 핀을 만들고 id를 작업 폴더에 남긴다. 서버가 다시 떠 이어 가는
// 작업이 이미 핀을 남겼으면 그대로 둔다. 핀을 못 만들어도 작업은 이어 가고 실행 기록에 남긴다(Ended가
// 시작~끝 구간으로 다시 만든다). Grafana가 없으면 아무것도 하지 않는다.
func (e *ScenarioExecutor) openJobPin(ctx context.Context, run *runqueue.Run, auto bool) {
	if e.Deps.Grafana == nil {
		return
	}
	id, err := loadJobPinID(run)
	if err != nil {
		run.Logf("회차 핀 id 읽기 실패 · %v", err)
	}
	if id != "" {
		return
	}
	text := jobPinText(run.Job, auto)
	// 작업 취소와 떼어, 시작하자마자 취소돼도 핀은 만든다.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobPinTimeout)
	defer cancel()
	id, err = e.Deps.Grafana.Create(pctx, text, jobPinTags, run.Job.StartedAt, time.Time{})
	if err != nil {
		run.Logf("회차 핀 실패 · %v", err)
		return
	}
	data, _ := json.Marshal(savedJobPin{ID: id})
	if err := run.WriteFile(jobPinFile, data); err != nil {
		run.Logf("회차 핀 id 저장 실패 · %v", err)
	}
	run.Logf("회차 핀 · %s", text)
}

// Ended는 runqueue.Ender를 구현한다. 큐가 남긴 끝 상태로 회차 핀의 끝 시각을 채우고 글에 결과
// (done·failed·canceled)를 덧붙인다. 열린 핀이 없으면(시작 때 못 만듦) 시작~끝 구간으로 한 번에 만든다.
// 서버 종료로 끊긴 작업에는 큐가 부르지 않으므로 핀은 열린 채 남았다가 이어 간 뒤에 끝난다.
func (e *ScenarioExecutor) Ended(run *runqueue.Run) {
	if e.Deps.Grafana == nil {
		return
	}
	var job ScenarioJob
	_ = json.Unmarshal(run.Job.Payload, &job) // 읽지 못한 작업도 핀은 남긴다(RUN_ID만 빠짐).
	text := jobPinText(run.Job, job.Auto != nil) + " · 끝 " + string(run.Job.Status)
	id, err := loadJobPinID(run)
	if err != nil {
		run.Logf("회차 핀 id 읽기 실패 · %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), jobPinTimeout)
	defer cancel()
	end := run.Job.EndedAt
	if id != "" {
		err = e.Deps.Grafana.Update(ctx, id, text, end)
	} else {
		_, err = e.Deps.Grafana.Create(ctx, text, jobPinTags, run.Job.StartedAt, end)
	}
	if err != nil {
		run.Logf("회차 핀 끝내기 실패 · %v", err)
		return
	}
	run.Logf("회차 핀 끝 · %s", run.Job.Status)
}
