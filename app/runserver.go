package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runclient"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// 실행 서버 요청에 쓰는 시간이다. 일시 중지·다음 단계는 서버가 OTA 서버·io를 부르므로
// 서버 쪽 제한(2분)보다 조금 길게 둔다.
const (
	runServerReadTimeout    = 30 * time.Second
	runServerControlTimeout = 3 * time.Minute
)

// finishedJobsShown은 실행 화면 큐에 함께 보이는 끝난 작업 수다.
const finishedJobsShown = 10

// runServerConn은 io 실행 서버로 가는 SSH 터널 하나와 그 위의 클라이언트다. 처음 쓸 때 열고,
// 끊겼거나 io SSH 호스트가 바뀌었으면 다시 연다.
type runServerConn struct {
	mu     sync.Mutex
	host   string
	tunnel *remote.Tunnel
	client *runclient.Client
}

// open은 host의 실행 서버에 붙은 클라이언트다. 새로 열 때 API 판이 앱과 같은지 본다.
func (c *runServerConn) open(ctx context.Context, host string) (*runclient.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tunnel != nil && c.tunnel.Alive() && c.host == host {
		return c.client, nil
	}
	c.closeLocked()
	t, err := remote.SSH{Host: host}.Forward(ctx, runclient.RemoteSocket)
	if err != nil {
		return nil, err
	}
	cl := &runclient.Client{BaseURL: "http://" + t.LocalAddr}
	if _, err := cl.Check(ctx); err != nil {
		t.Close()
		return nil, checkHint(err)
	}
	c.host, c.tunnel, c.client = host, t, cl
	return cl, nil
}

// checkHint는 터널은 열렸는데 실행 서버가 답하지 않을 때 흔한 이유를 붙인다. ssh는 io 쪽 소켓에
// 붙지 못해도 로컬 포트를 열어 두므로, 소켓이 없거나 권한이 없으면 첫 요청에서야 끊긴다.
func checkHint(err error) error {
	var apiErr *runclient.APIError
	if errors.Is(err, runclient.ErrVersion) || errors.As(err, &apiErr) {
		return err
	}
	return fmt.Errorf("%w (io의 %s에 붙지 못함: 실행 서버가 꺼졌거나, API 판 2 전 서버(deploy/io/install.sh로 갱신)이거나, 접속 계정이 docker 그룹이 아님)", err, runclient.RemoteSocket)
}

func (c *runServerConn) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
}

func (c *runServerConn) closeLocked() {
	if c.tunnel != nil {
		c.tunnel.Close()
	}
	c.tunnel, c.client = nil, nil
}

// runServer는 설정의 io SSH 호스트로 터널을 열어 실행 서버에 붙는다.
func (a *App) runServer(ctx context.Context) (*runclient.Client, error) {
	cl, err := a.rs.open(ctx, a.config().SSHHost)
	if err != nil {
		return nil, fmt.Errorf("실행 서버에 붙지 못했습니다: %w. 설정에서 '실행 서버 사용'을 끄면 앱 안에서 실행합니다", err)
	}
	return cl, nil
}

// withRunServer는 실행 서버 클라이언트로 do를 timeout 안에 부른다.
func (a *App) withRunServer(timeout time.Duration, do func(ctx context.Context, cl *runclient.Client) error) error {
	ctx, cancel := context.WithTimeout(a.ctx, timeout)
	defer cancel()
	cl, err := a.runServer(ctx)
	if err != nil {
		return err
	}
	return do(ctx, cl)
}

// ServerRun은 실행 서버 작업 하나와 그 실행 상태다. 시작 전이거나 상태를 남기기 전이면 State가 없다.
type ServerRun struct {
	Job   runqueue.Job    `json:"job"`
	State *scenario.State `json:"state,omitempty"`
}

// RunServerView는 실행 서버 모드의 실행 화면이다.
type RunServerView struct {
	// Enabled는 설정의 '실행 서버 사용'이다. 꺼져 있으면 나머지는 비어 있다.
	Enabled bool `json:"enabled"`
	// Version은 실행 서버 빌드 버전이다.
	Version string `json:"version,omitempty"`
	// Error는 붙지 못했거나 판이 맞지 않는 이유다.
	Error string `json:"error,omitempty"`
	// Jobs는 기다리는·돌고 있는 작업과 최근에 끝난 작업이다. 넣은 순서다.
	Jobs []runqueue.Job `json:"jobs"`
	// Current는 돌고 있는 작업이다. 없으면 마지막으로 끝난 작업이다.
	Current *ServerRun `json:"current,omitempty"`
}

// RunServerView는 실행 서버의 큐와 지금 실행 상태를 읽는다. 여러 앱이 같은 서버를 읽으므로 누가
// 시작했든 같은 진행이 보인다. 붙지 못하면 Error에 이유를 담아 돌려준다.
func (a *App) RunServerView() RunServerView {
	v := RunServerView{Enabled: a.config().UseRunServer, Jobs: []runqueue.Job{}}
	if !v.Enabled {
		return v
	}
	err := a.withRunServer(runServerReadTimeout, func(ctx context.Context, cl *runclient.Client) error {
		h, err := cl.Check(ctx)
		v.Version = h.Version
		if err != nil {
			return err
		}
		jobs, err := cl.Jobs(ctx)
		if err != nil {
			return err
		}
		var cur *runqueue.Job
		v.Jobs, cur = visibleJobs(jobs)
		if cur == nil {
			return nil
		}
		d, err := cl.Job(ctx, cur.ID)
		if err != nil {
			return err
		}
		v.Current, err = serverRun(d)
		return err
	})
	if err != nil {
		v.Error = err.Error()
	}
	return v
}

// visibleJobs는 화면에 보일 작업(끝나지 않은 작업 모두와 최근에 끝난 finishedJobsShown개)과
// 진행 화면에 그릴 작업(돌고 있는 작업, 없으면 시작했다가 마지막으로 끝난 작업)을 고른다.
// 작업은 넣은 순서로 하나씩 돌므로 ID가 큰 끝난 작업이 마지막으로 끝난 작업이다.
func visibleJobs(jobs []runqueue.Job) ([]runqueue.Job, *runqueue.Job) {
	out := make([]runqueue.Job, 0, len(jobs))
	var running, lastEnded *runqueue.Job
	finished := 0
	for i := len(jobs) - 1; i >= 0; i-- {
		j := &jobs[i]
		switch {
		case j.Status == runqueue.StatusRunning:
			running = j
		case j.Finished():
			if lastEnded == nil && !j.StartedAt.IsZero() {
				lastEnded = j
			}
			if finished++; finished > finishedJobsShown {
				continue
			}
		}
		out = append(out, *j)
	}
	slices.Reverse(out)
	if running != nil {
		return out, running
	}
	return out, lastEnded
}

func serverRun(d runapi.JobDetail) (*ServerRun, error) {
	r := &ServerRun{Job: d.Job}
	if len(d.State) == 0 {
		return r, nil
	}
	r.State = &scenario.State{}
	if err := json.Unmarshal(d.State, r.State); err != nil {
		return nil, fmt.Errorf("작업 %d 실행 상태 읽기 실패: %w", d.Job.ID, err)
	}
	return r, nil
}

// SubmitServerScenario는 시나리오를 실행 서버 큐에 넣는다. 돌고 있는 작업이 있으면 그 뒤에 돈다.
// 시작한 사람은 이 앱 이름(계정@컴퓨터)으로 남는다.
func (a *App) SubmitServerScenario(path string, s scenario.Scenario) (runqueue.Job, error) {
	if st := a.scenario.State(); st.Running && !st.Finished {
		return runqueue.Job{}, errors.New("이 앱 안에서 돌고 있는 시나리오가 있습니다. 끝나거나 중지된 뒤 실행 서버에 넣습니다")
	}
	// 실행 서버를 쓰지 않는 다른 앱이 앱 안에서 돌리는 시나리오와 겹치지 않게 StartScenario와 같이 막는다.
	// 다른 앱이 올린 진행만 보면 되므로 시나리오 조각만 읽는다.
	snap, err := a.StatusFor([]string{fleet.PartScenario})
	if err != nil {
		return runqueue.Job{}, fmt.Errorf("io 현황 읽기 실패: %w", err)
	}
	if run, busy := othersRun(snap, scenarioOwner()); busy {
		return runqueue.Job{}, fmt.Errorf("%s 앱에서 시나리오 '%s'를 실행 중입니다. 끝나거나 중지된 뒤 실행 서버에 넣습니다", run.Owner, run.Title())
	}
	var j runqueue.Job
	err = a.withRunServer(runServerReadTimeout, func(ctx context.Context, cl *runclient.Client) error {
		var err error
		// 파일 경로는 이 컴퓨터 것이라 이름만 보낸다.
		job := runserver.ScenarioJob{File: filepath.Base(path), Scenario: s}
		j, err = cl.Submit(ctx, runapi.SubmitRequest{Owner: scenarioOwner(), ScenarioJob: job})
		return err
	})
	return j, err
}

// PauseServerJob은 실행 서버에서 돌고 있는 작업 id를 일시 중지한다.
func (a *App) PauseServerJob(id int64) error {
	return a.withRunServer(runServerControlTimeout, func(ctx context.Context, cl *runclient.Client) error { return cl.Pause(ctx, id) })
}

// ResumeServerJob은 일시 중지한 작업 id를 다시 진행한다.
func (a *App) ResumeServerJob(id int64) error {
	return a.withRunServer(runServerControlTimeout, func(ctx context.Context, cl *runclient.Client) error { return cl.Resume(ctx, id) })
}

// ServerJobStartNext는 작업 id의 다음 단계를 지금 시작한다. force면 조건이 덜 맞아도 시작한다.
func (a *App) ServerJobStartNext(id int64, force bool) error {
	return a.withRunServer(runServerControlTimeout, func(ctx context.Context, cl *runclient.Client) error { return cl.StartNext(ctx, id, force) })
}

// CancelServerJob은 기다리는 작업 id를 빼거나, 돌고 있으면 중지한다(캠페인 INACTIVE, 보고서 남김).
func (a *App) CancelServerJob(id int64) error {
	return a.withRunServer(runServerReadTimeout, func(ctx context.Context, cl *runclient.Client) error {
		_, err := cl.Cancel(ctx, id)
		return err
	})
}

// serverFault는 지연·손실 장애를 실행 서버에 맡긴다. 서버 쪽 제한(runapi.FaultTimeout)보다 조금 길게 기다린다.
func (a *App) serverFault(req runapi.FaultRequest) (FaultResult, error) {
	var r runapi.FaultResult
	err := a.withRunServer(runapi.FaultTimeout+time.Minute, func(ctx context.Context, cl *runclient.Client) error {
		var err error
		r, err = cl.Fault(ctx, req)
		return err
	})
	return FaultResult{OK: r.OK, Failed: r.Failed}, err
}
