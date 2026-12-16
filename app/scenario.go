package main

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/keychain"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// scenarioTick은 시나리오 실행기가 진행을 읽는 주기다.
const scenarioTick = 15 * time.Second

// snapshotFresh는 화면 갱신으로 읽어 둔 현황을 실행기가 그대로 쓰는 기간이다.
// 더 오래되면 실행기가 직접 io를 읽는다.
const snapshotFresh = 45 * time.Second

// scenarioExt는 시나리오 파일 확장자다. 캠페인 파일과 헷갈려 .campaign에서 바꿨고,
// 그 전에 만든 .campaign 파일도 그대로 불러온다.
const scenarioExt = ".scenario"

var scenarioFilter = []runtime.FileFilter{{DisplayName: "시나리오 (*.scenario, *.campaign)", Pattern: "*.scenario;*.campaign"}}

// otaAdmin은 설정의 OTA 주소와 키체인의 관리자 토큰으로 만든 클라이언트다.
func (a *App) otaAdmin() (ota.Client, error) {
	token, err := keychain.OTAAdmin.Get()
	if err != nil {
		return ota.Client{}, fmt.Errorf("키체인 읽기 실패: %w", err)
	}
	if token == "" {
		return ota.Client{}, fmt.Errorf("설정에 OTA 관리자 토큰이 없습니다")
	}
	return ota.Client{BaseURL: a.config().OTAURL, Token: token}, nil
}

// startScenarioRunner는 저장해 둔 실행 상태를 읽어 실행기를 만들고 주기적으로 돌린다.
func (a *App) startScenarioRunner() {
	var saved scenario.State
	if _, err := a.store.LoadScenarioRun(&saved); err != nil {
		runtime.LogErrorf(a.ctx, "load scenario run: %v", err)
	}
	a.scenario = scenario.NewRunner(scenario.Deps{
		OTA: func() (scenario.OTA, error) {
			c, err := a.otaAdmin()
			return c, err
		},
		Snapshot: a.freshSnapshot,
		Now:      time.Now,
		Emit:     func(ev string, data any) { runtime.EventsEmit(a.ctx, ev, data) },
		Pin: func(_ context.Context, category, text string, at time.Time) error {
			_, err := a.AddPin(category, text, at.UnixMilli())
			return err
		},
		Save: func(s scenario.State) error {
			a.shareScenario(s)
			return a.store.SaveScenarioRun(s)
		},
	}, saved)
	go func() {
		t := time.NewTicker(scenarioTick)
		defer t.Stop()
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-t.C:
				ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
				a.scenario.Tick(ctx)
				cancel()
			}
		}
	}()
}

// freshSnapshot은 최근 현황을 쓰고, 오래됐으면 io에서 다시 읽는다.
func (a *App) freshSnapshot(ctx context.Context) (fleet.Snapshot, error) {
	a.mu.Lock()
	s, at := a.lastStatus, a.lastStatusAt
	a.mu.Unlock()
	if !at.IsZero() && time.Since(at) < snapshotFresh {
		return s, nil
	}
	return a.Status()
}

// NewScenario는 기본값을 채운 새 시나리오다. 차종은 설정의 기본 차종으로 시작한다.
func (a *App) NewScenario() scenario.Scenario {
	s := scenario.New()
	for _, m := range a.config().DefaultMix {
		if m.Model != "" {
			s.Models = append(s.Models, scenario.ModelTarget{Model: m.Model})
		}
	}
	return s
}

// OpenedScenario는 연 파일 하나다.
type OpenedScenario struct {
	Path     string            `json:"path"`
	Name     string            `json:"name"`
	Scenario scenario.Scenario `json:"scenario"`
	Error    string            `json:"error,omitempty"`
}

// OpenScenarios는 Finder에서 시나리오 파일을 여러 개 골라 읽는다. 취소하면 빈 목록이다.
func (a *App) OpenScenarios() ([]OpenedScenario, error) {
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "시나리오 불러오기", Filters: scenarioFilter, DefaultDirectory: dirOf(a.config().ScenarioDir),
	})
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	a.rememberScenarioDir(paths[0])
	out := make([]OpenedScenario, 0, len(paths))
	for _, p := range paths {
		s, err := scenario.Load(p)
		o := OpenedScenario{Path: p, Name: filepath.Base(p), Scenario: s}
		if err != nil {
			o.Error = err.Error()
		}
		out = append(out, o)
	}
	return out, nil
}

// SaveScenario는 path에 저장한다. path가 비면 Finder에서 저장 위치를 고른다.
// 저장한 경로를 돌려주고, 취소하면 빈 문자열이다.
func (a *App) SaveScenario(path string, s scenario.Scenario) (string, error) {
	if path == "" {
		name := strings.TrimSpace(s.Title)
		if name == "" {
			name = "시나리오"
		}
		p, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
			Title: "캠페인 시나리오 저장", DefaultDirectory: dirOf(a.config().ScenarioDir),
			DefaultFilename: name + scenarioExt, Filters: scenarioFilter,
		})
		if err != nil || p == "" {
			return "", err
		}
		if !strings.HasSuffix(p, scenarioExt) && !strings.HasSuffix(p, ".campaign") {
			p += scenarioExt
		}
		path = p
	}
	if err := scenario.Save(path, s); err != nil {
		return "", err
	}
	a.rememberScenarioDir(path)
	return path, nil
}

func (a *App) rememberScenarioDir(path string) {
	a.mu.Lock()
	dir := filepath.Dir(path)
	changed := a.cfg.ScenarioDir != dir
	a.cfg.ScenarioDir = dir
	c := a.cfg
	a.mu.Unlock()
	if changed {
		_ = a.store.SaveConfig(c)
	}
}

// CheckItem은 실행 전 확인 한 줄이다. Missing이면 펌웨어 만들기로 넘어갈 차종·버전이다.
type CheckItem struct {
	Label   string `json:"label"`
	OK      bool   `json:"ok"`
	Model   string `json:"model,omitempty"`
	Version string `json:"version,omitempty"`
}

// ScenarioCheck는 만들기 화면 오른쪽 요약과 확인 목록이다.
type ScenarioCheck struct {
	Problems    []string       `json:"problems"`
	Items       []CheckItem    `json:"items"`
	Campaigns   int            `json:"campaigns"`
	Vehicles    int            `json:"vehicles"`
	ByModel     map[string]int `json:"byModel"`
	AtBase      int            `json:"atBase"`
	PhaseBytes  int64          `json:"phaseBytes"`
	DiskFree    int64          `json:"diskFree"`
	CanRun      bool           `json:"canRun"`
	ServerError string         `json:"serverError,omitempty"`
	// VersionsNeeded는 일정 부하에서 차종마다 필요한 버전 수다. 단계별 배포면 0이다.
	VersionsNeeded int `json:"versionsNeeded"`
}

// CheckScenario는 실행 전에 펌웨어·서명·겹치는 캠페인·io 차량을 확인한다.
// 서버를 못 읽어도 파일 검사 결과는 돌려준다.
func (a *App) CheckScenario(s scenario.Scenario) (ScenarioCheck, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	out := ScenarioCheck{Problems: s.Validate(), ByModel: map[string]int{}, Campaigns: s.PlannedCampaigns()}
	if s.Kind == scenario.KindSteady {
		out.VersionsNeeded = s.Steady.VersionsNeeded(len(s.Models))
	}
	if out.Problems == nil {
		out.Problems = []string{}
	}
	snap, snapErr := a.freshSnapshot(ctx)
	models := map[string]bool{}
	for _, m := range s.Models {
		models[m.Model] = true
		out.ByModel[m.Model] = 0
	}
	for _, v := range snap.Vehicles {
		if !models[v.Model] {
			continue
		}
		out.ByModel[v.Model]++
		out.Vehicles++
		if v.CurrentVersion == s.BaseVersion {
			out.AtBase++
		}
	}
	out.DiskFree = snap.Host.DiskTotalBytes - snap.Host.DiskUsedBytes

	client, err := a.otaAdmin()
	if err == nil {
		err = a.checkServer(ctx, client, s, &out)
	}
	if err != nil {
		out.ServerError = err.Error()
		out.Items = append(out.Items, CheckItem{Label: "OTA 서버 확인 실패: " + err.Error()})
	}
	if snapErr != nil {
		out.Items = append(out.Items, CheckItem{Label: "io 현황 읽기 실패"})
	} else {
		out.Items = append(out.Items, CheckItem{Label: fmt.Sprintf("차량 %s대 실행 중", comma(out.Vehicles)), OK: out.Vehicles > 0})
	}
	out.CanRun = len(out.Problems) == 0
	for _, it := range out.Items {
		out.CanRun = out.CanRun && it.OK
	}
	return out, nil
}

func (a *App) checkServer(ctx context.Context, c ota.Client, s scenario.Scenario, out *ScenarioCheck) error {
	versions := s.TargetVersions()
	sizes := map[string]int64{}
	unsigned := 0
	var missing []CheckItem
	for _, m := range s.Models {
		arts, err := c.Artifacts(ctx, m.Model)
		if err != nil {
			return err
		}
		have := map[string]ota.Artifact{}
		for _, x := range arts {
			if x.Status != "REVOKED" {
				have[x.Version] = x
			}
		}
		for _, v := range versions {
			x, ok := have[v]
			if !ok {
				missing = append(missing, CheckItem{Label: fmt.Sprintf("%s %s 서버에 등록 안 됨", m.Model, v), Model: m.Model, Version: v})
				continue
			}
			if x.KeyID == "" {
				unsigned++
			}
			sizes[v] += x.FileSize * int64(out.ByModel[m.Model])
		}
	}
	out.Items = append(out.Items, missing...)
	if len(missing) == 0 {
		out.Items = append(out.Items, CheckItem{Label: "펌웨어 모두 등록됨", OK: true})
	}
	// 등록된 펌웨어가 하나도 없으면 서명 줄은 보이지 않는다. 볼 대상이 없는데 "확인됨"으로 보이지 않게 한다.
	if len(missing) < len(s.Models)*len(versions) {
		out.Items = append(out.Items, CheckItem{Label: map[bool]string{true: "등록된 펌웨어 서명 있음", false: fmt.Sprintf("서명 없는 펌웨어 %d개", unsigned)}[unsigned == 0], OK: unsigned == 0})
	}
	for _, b := range sizes {
		out.PhaseBytes = max(out.PhaseBytes, b)
	}

	active, err := c.Campaigns(ctx, "")
	if err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, m := range s.Models {
		for _, v := range versions {
			wanted[m.Model+" "+v] = true
		}
	}
	var clash []string
	for _, x := range active {
		if (x.Status == ota.StatusActive || x.Status == ota.StatusPaused) && wanted[x.Model+" "+x.TargetVersion] {
			clash = append(clash, x.Name)
		}
	}
	sort.Strings(clash)
	if len(clash) == 0 {
		out.Items = append(out.Items, CheckItem{Label: "겹치는 캠페인 없음", OK: true})
	} else {
		out.Items = append(out.Items, CheckItem{Label: fmt.Sprintf("겹치는 캠페인 %d개 · %s", len(clash), clash[0])})
	}
	return nil
}

func comma(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// StartScenario는 시나리오를 실행한다. 1단계(일정 부하면 첫 묶음) 캠페인을 바로 등록한다.
func (a *App) StartScenario(path string, s scenario.Scenario) error {
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
	defer cancel()
	snap, err := a.Status()
	if err != nil {
		return fmt.Errorf("io 현황 읽기 실패: %w", err)
	}
	if run, busy := othersRun(snap, scenarioOwner()); busy {
		return fmt.Errorf("%s 앱에서 시나리오 '%s'를 실행 중입니다. 끝나거나 중지된 뒤 실행합니다", run.Owner, run.Title())
	}
	return a.scenario.Start(ctx, path, s)
}

// ScenarioState는 실행 상태다.
func (a *App) ScenarioState() scenario.State { return a.scenario.State() }

// ScenarioStartNext는 다음 단계를 지금 시작한다. force면 조건이 덜 맞아도 시작한다.
func (a *App) ScenarioStartNext(force bool) error {
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
	defer cancel()
	return a.scenario.StartNext(ctx, force)
}

// PauseScenario는 진행 중 단계 캠페인을 일시 중지한다.
func (a *App) PauseScenario() error {
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	return a.scenario.Pause(ctx)
}

// ResumeScenario는 일시 중지한 캠페인을 다시 진행한다.
func (a *App) ResumeScenario() error {
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	return a.scenario.Resume(ctx)
}

// StopScenario는 시나리오를 끝내고 진행 중 캠페인을 INACTIVE로 바꾼다.
func (a *App) StopScenario() error {
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	return a.scenario.Stop(ctx)
}
