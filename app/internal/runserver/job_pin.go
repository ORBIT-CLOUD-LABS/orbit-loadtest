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
// 열린 핀을 만들고, 작업이 끝나면(정리까지 마친 뒤) 끝 시각과 결과를 채운다. 펌웨어 만들기·서명부터 보고서·정리까지
// 덮으므로 회차가 다음 회차·휴지와 어떻게 이어졌는지 대시보드에서 바로 보인다.

// jobPinFile은 회차 핀 id를 남기는 작업 폴더 파일이다. 서버가 다시 떠 작업을 이어 가면 이 id로 같은 핀을 이어 쓴다.
const jobPinFile = "grafana-pin.json"

// jobPinTimeout은 회차 핀을 만들거나 끝내는 데 쓰는 시간이다.
const jobPinTimeout = 30 * time.Second

// jobPinTags는 회차 핀 태그다. loadtest-pin은 다른 핀과 같아 대시보드 핀 목록에 함께 보이고,
// pin:round로 회차 구간만 고른다.
var jobPinTags = []string{pinTag, "pin:round"}

// jobPin은 작업 하나의 회차 핀이다. id가 비면 아직 만들지 못한 것이다.
type jobPin struct {
	g    Annotator
	run  *runqueue.Run
	text string
	id   string
	now  func() time.Time
}

type savedJobPin struct {
	ID string `json:"id"`
}

// jobPinText는 회차 핀 글이다: [POINT] 회차 · 작업 <ID> · <제목> · <RUN_ID(자동 회차)> · <넣은 쪽>.
func jobPinText(j runqueue.Job, auto bool) string {
	parts := []string{"[POINT] 회차", fmt.Sprintf("작업 %d", j.ID), j.Title}
	if auto {
		parts = append(parts, RunID(j))
	}
	parts = append(parts, j.Owner)
	var b strings.Builder
	for _, p := range parts {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString(" · ")
		}
		b.WriteString(p)
	}
	return b.String()
}

// openJobPin은 작업 시작 시각으로 열린 회차 핀을 만들고 id를 작업 폴더에 남긴다. 서버가 다시 떠 이어 가는
// 작업이면 남긴 id를 읽어 같은 핀을 이어 쓴다. Grafana가 없으면 nil이다. 핀을 못 만들어도 작업은 이어 가고
// 실행 기록에 남긴다(끝날 때 시작~끝 구간으로 다시 만든다).
func (e *ScenarioExecutor) openJobPin(ctx context.Context, run *runqueue.Run, job ScenarioJob) *jobPin {
	if e.Deps.Grafana == nil {
		return nil
	}
	p := &jobPin{g: e.Deps.Grafana, run: run, text: jobPinText(run.Job, job.Auto != nil), now: e.now}
	b, err := run.ReadFile(jobPinFile)
	if err == nil {
		var s savedJobPin
		if err = json.Unmarshal(b, &s); err == nil && s.ID != "" {
			p.id = s.ID
			return p
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		run.Logf("회차 핀 id 읽기 실패 · %v", err)
	}
	// 작업 취소와 떼어, 시작하자마자 취소돼도 핀은 만든다.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobPinTimeout)
	defer cancel()
	id, err := p.g.Create(pctx, p.text, jobPinTags, run.Job.StartedAt, time.Time{})
	if err != nil {
		run.Logf("회차 핀 실패 · %v", err)
		return p
	}
	p.id = id
	data, _ := json.Marshal(savedJobPin{ID: id})
	if err := run.WriteFile(jobPinFile, data); err != nil {
		run.Logf("회차 핀 id 저장 실패 · %v", err)
	}
	run.Logf("회차 핀 · %s", p.text)
	return p
}

// close는 작업이 끝났으면 회차 핀의 끝 시각을 채우고 글에 결과(done·failed·canceled)를 덧붙인다. ctx와 err는
// Execute가 받은 것과 돌려줄 것이고, 큐가 상태를 정하는 규칙(runqueue.Outcome)으로 결과를 본다. 서버 종료로
// 끊긴 작업은 다시 뜨면 이어 가므로 열어 둔다. 열린 핀을 못 만들었으면 시작~끝 구간으로 한 번에 만든다.
func (p *jobPin) close(ctx context.Context, err error) {
	if p == nil {
		return
	}
	status, ended := runqueue.Outcome(ctx, err)
	if !ended {
		return
	}
	text := p.text + " · 끝 " + string(status)
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobPinTimeout)
	defer cancel()
	end := p.now()
	if p.id != "" {
		err = p.g.Update(pctx, p.id, text, end)
	} else {
		_, err = p.g.Create(pctx, text, jobPinTags, p.run.Job.StartedAt, end)
	}
	if err != nil {
		p.run.Logf("회차 핀 끝내기 실패 · %v", err)
		return
	}
	p.run.Logf("회차 핀 끝 · %s", status)
}
