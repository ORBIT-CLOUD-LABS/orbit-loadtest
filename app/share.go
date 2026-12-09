package main

import (
	"context"
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// shareStale는 실행 중이라고 올라온 진행이 이보다 오래 안 바뀌면 그 앱이 꺼진 것으로 보는
// 시간(초)이다. 실행기는 scenarioTick(15초)마다 쓰므로 여러 번 놓쳐야 넘는다.
const shareStale = 120

// SharedRun은 io에 올라온 시나리오 진행이다. 실행한 앱(Owner)만 고치고, 다른 앱은 읽기만 한다.
type SharedRun struct {
	Owner     string         `json:"owner"`
	UpdatedAt time.Time      `json:"updatedAt"`
	State     scenario.State `json:"state"`
	// AgeSeconds는 io 시계로 마지막으로 쓴 뒤 지난 시간이다. 읽을 때 채운다.
	AgeSeconds int64 `json:"ageSeconds"`
}

// Title은 시나리오 이름이다. 이름이 없으면 파일 이름이다.
func (r SharedRun) Title() string {
	if r.State.Scenario.Title != "" {
		return r.State.Scenario.Title
	}
	return r.State.File
}

// scenarioShare는 진행을 io에 쓰는 일을 하나씩 돌린다. 쓰는 중에 새 진행이 오면
// 마지막 것만 남겨 끝난 뒤 쓴다.
type scenarioShare struct {
	mu      sync.Mutex
	pending []byte
	busy    bool
}

// scenarioOwner는 이 앱을 가리키는 이름(계정@컴퓨터)이다.
func scenarioOwner() string {
	name := "unknown"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
		if i := strings.LastIndex(name, `\`); i >= 0 { // Windows는 DOMAIN\name이다.
			name = name[i+1:]
		}
	}
	host, _ := os.Hostname()
	host = strings.TrimSuffix(host, ".local")
	if host == "" {
		return name
	}
	return name + "@" + host
}

// ScenarioOwner는 화면이 남의 진행인지 가리려고 쓰는 이 앱의 이름이다.
func (a *App) ScenarioOwner() string { return scenarioOwner() }

// shareScenario는 진행을 io에 올린다. 파일 경로는 이 컴퓨터 것이라 이름만 올린다.
func (a *App) shareScenario(s scenario.State) {
	s.File = filepath.Base(s.File)
	doc, err := json.Marshal(SharedRun{Owner: scenarioOwner(), UpdatedAt: time.Now(), State: s})
	if err != nil {
		runtime.LogErrorf(a.ctx, "share scenario: %v", err)
		return
	}
	a.share.mu.Lock()
	a.share.pending = doc
	if a.share.busy {
		a.share.mu.Unlock()
		return
	}
	a.share.busy = true
	a.share.mu.Unlock()
	go func() {
		for {
			a.share.mu.Lock()
			doc := a.share.pending
			a.share.pending = nil
			if doc == nil {
				a.share.busy = false
				a.share.mu.Unlock()
				return
			}
			a.share.mu.Unlock()
			ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
			if _, err := a.runner().Run(ctx, fleet.ShareScenarioScript(doc)); err != nil {
				runtime.LogErrorf(a.ctx, "share scenario: %v", err)
			}
			cancel()
		}
	}()
}

// sharedRun은 현황에 실린 진행을 읽는다. 없거나 읽을 수 없으면 false다.
func sharedRun(snap fleet.Snapshot) (SharedRun, bool) {
	if snap.SharedScenario == nil {
		return SharedRun{}, false
	}
	var r SharedRun
	if err := json.Unmarshal(snap.SharedScenario.Doc, &r); err != nil || r.Owner == "" {
		return SharedRun{}, false
	}
	if snap.Host.Time > 0 {
		r.AgeSeconds = max(0, snap.Host.Time-snap.SharedScenario.ModTime)
	}
	return r, true
}

// othersRun은 다른 앱이 지금 시나리오를 돌리고 있는지 본다. 오래 안 바뀐 진행은
// 그 앱이 꺼진 것으로 보고 막지 않는다.
func othersRun(snap fleet.Snapshot, owner string) (SharedRun, bool) {
	r, ok := sharedRun(snap)
	if !ok || r.Owner == owner || !r.State.Running || r.State.Finished {
		return r, false
	}
	return r, r.AgeSeconds < shareStale
}

// heartbeatEvery는 앱이 io에 살아 있음을 알리는 주기다. 화면은 이 두 배가 넘게
// 소식이 없으면 끊긴 앱으로 본다.
const heartbeatEvery = 30 * time.Second

// clientDoc은 다른 팀원 앱에 보이는 이 앱의 상태다.
type clientDoc struct {
	Owner     string    `json:"owner"`
	OS        string    `json:"os"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"startedAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// Scenario는 이 앱이 실행 중인 시나리오 이름이다. 없으면 빈 값이다.
	Scenario string `json:"scenario,omitempty"`
}

// startHeartbeat는 앱이 켜져 있는 동안 heartbeatEvery마다 io에 상태를 쓴다.
func (a *App) startHeartbeat() {
	started := time.Now()
	beat := func() {
		if a.config().SSHHost == "" {
			return
		}
		d := clientDoc{Owner: scenarioOwner(), OS: goruntime.GOOS, Version: version, StartedAt: started, UpdatedAt: time.Now()}
		if a.scenario != nil {
			if st := a.scenario.State(); st.Running && !st.Finished {
				d.Scenario = st.Scenario.Title
				if d.Scenario == "" {
					d.Scenario = filepath.Base(st.File)
				}
			}
		}
		doc, err := json.Marshal(d)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		if _, err := a.runner().Run(ctx, fleet.HeartbeatScript(d.Owner, doc)); err != nil {
			runtime.LogDebugf(a.ctx, "heartbeat: %v", err)
		}
	}
	go func() {
		beat()
		t := time.NewTicker(heartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-t.C:
				beat()
			}
		}
	}()
}

// leaveClients는 앱을 끌 때 io의 자기 파일을 지워 다른 앱 목록에서 바로 빠진다.
func (a *App) leaveClients() {
	if a.config().SSHHost == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = a.runner().Run(ctx, fleet.LeaveScript(scenarioOwner()))
}
