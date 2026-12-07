package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// Manager는 io에서 차량 묶음을 다룬다.
type Manager struct {
	Runner  remote.Runner
	Images  Images
	EnvFile string
	Now     func() time.Time
	// SettleDelay는 단계를 띄운 뒤 부하를 처음 보기까지 기다리는 시간이다.
	// 방금 뜬 차량의 등록·첫 체크인이 부하에 잡히도록 둔다. 0이면 기본값이다.
	SettleDelay time.Duration
	// LoadPoll은 다음 단계를 기다리며 부하를 다시 보는 간격이다. 0이면 기본값이다.
	LoadPoll time.Duration
}

const (
	defaultSettleDelay = 30 * time.Second
	defaultLoadPoll    = 10 * time.Second
)

// Progress는 띄우기 진행 상황이다.
type Progress struct {
	Batch   string   `json:"batch"`
	Total   int      `json:"total"`
	Started int      `json:"started"`
	Failed  int      `json:"failed"`
	Errors  []string `json:"errors"`
	Done    bool     `json:"done"`
	// Phase는 지금 띄우거나 기다리는 단계(1부터)다. Phases는 전체 단계 수다.
	Phase  int `json:"phase"`
	Phases int `json:"phases"`
	// Waiting이면 다음 단계를 띄우기 전에 io 부하가 내려가기를 기다리는 중이다.
	Waiting bool `json:"waiting"`
	// LoadPercent는 마지막으로 읽은 io CPU 부하(1분, 코어당 %)다. 못 읽었으면 -1이다.
	LoadPercent float64 `json:"loadPercent"`
	// Canceled면 띄우기를 중단해 남은 차량을 띄우지 않았다.
	Canceled bool `json:"canceled"`
}

// Prepared는 띄우기 전에 정한 묶음 이름과 차량 목록이다.
type Prepared struct {
	Batch    string
	Vehicles []Vehicle
	networks []int
}

// Prepare는 현황을 읽어 차수, 차량 ID, 네트워크를 정한다.
func (m *Manager) Prepare(ctx context.Context, spec Spec) (Prepared, error) {
	if err := spec.Validate(); err != nil {
		return Prepared{}, err
	}
	snap, err := m.Status(ctx)
	if err != nil {
		return Prepared{}, err
	}
	now := m.now()
	batch := BatchName(now, NextSeq(BatchNames(snap), DatePrefix(now)), spec.Title)
	ids, err := VehicleIDs(batch, spec.Count)
	if err != nil {
		return Prepared{}, err
	}
	assign, create, err := PlanNetworks(NetworkUsage(snap), spec.Count)
	if err != nil {
		return Prepared{}, err
	}
	mixIdx := AssignMix(spec.Mix, spec.Count)
	vs := make([]Vehicle, spec.Count)
	for i := range vs {
		vs[i] = Vehicle{ID: ids[i], Network: NetworkName(assign[i]), Mix: spec.Mix[mixIdx[i]]}
	}
	return Prepared{Batch: batch, Vehicles: vs, networks: create}, nil
}

// Launch는 이미지를 받고 네트워크를 만든 뒤, 초마다 RatePerSecond대씩
// 컨테이너를 만든다. 유지 시간이 있으면 io에 타이머를 띄운다. onProgress는
// 초마다 불린다.
func (m *Manager) Launch(ctx context.Context, p Prepared, spec Spec, annotationID string, onProgress func(Progress)) error {
	image := m.Images.Agent + ":" + spec.AgentVersion
	var setup strings.Builder
	fmt.Fprintf(&setup, "docker pull -q %s >/dev/null\n", remote.Quote(image))
	for _, n := range p.networks {
		setup.WriteString(CreateNetworkScript(n))
	}
	if _, err := m.Runner.Run(ctx, setup.String()); err != nil {
		return fmt.Errorf("이미지·네트워크 준비: %w", err)
	}

	specJSON, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("encode spec: %w", err)
	}
	opts := RunOptions{
		Batch:        p.Batch,
		Spec:         spec,
		SpecJSON:     string(specJSON),
		AnnotationID: annotationID,
		Image:        image,
		EnvFile:      m.EnvFile,
	}
	phases := PhaseBounds(len(p.Vehicles), spec.Phases)
	prog := Progress{Batch: p.Batch, Total: len(p.Vehicles), Phases: len(phases), LoadPercent: -1}
	canceled := func() error {
		prog.Canceled = true
		prog.Waiting = false
		prog.Done = true
		onProgress(prog)
		return ctx.Err()
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for pi, ph := range phases {
		prog.Phase = pi + 1
		for start := ph[0]; start < ph[1]; start += spec.RatePerSecond {
			end := min(start+spec.RatePerSecond, ph[1])
			var script strings.Builder
			for _, v := range p.Vehicles[start:end] {
				// 한 초 몫은 io에서 동시에 만든다.
				script.WriteString("( " + strings.TrimSuffix(RunScript(v, opts), "\n") + " ) &\n")
			}
			script.WriteString("wait\n")
			out, err := m.Runner.Run(ctx, script.String())
			if ctx.Err() != nil {
				return canceled()
			}
			if err != nil {
				prog.Errors = append(prog.Errors, err.Error())
			}
			for _, line := range strings.Split(out, "\n") {
				switch {
				case strings.HasPrefix(line, "ok "):
					prog.Started++
				case strings.HasPrefix(line, "fail "):
					prog.Failed++
					if len(prog.Errors) < 20 {
						prog.Errors = append(prog.Errors, strings.TrimPrefix(line, "fail "))
					}
				}
			}
			onProgress(prog)
			if end < ph[1] {
				select {
				case <-ctx.Done():
					return canceled()
				case <-ticker.C:
				}
			}
		}
		if pi < len(phases)-1 && spec.PhaseLoadPercent > 0 {
			if err := m.waitForLoad(ctx, float64(spec.PhaseLoadPercent), &prog, onProgress); err != nil {
				return canceled()
			}
		}
	}
	if spec.DurationMinutes > 0 {
		if _, err := m.Runner.Run(ctx, TimerScript(p.Batch, spec.DurationMinutes*60, m.Images.DockerCLI)); err != nil {
			prog.Errors = append(prog.Errors, "유지 시간 타이머: "+err.Error())
		}
	}
	prog.Done = true
	onProgress(prog)
	return nil
}

// PhaseBounds는 count대를 phases개 단계로 고르게 나눈 [시작, 끝) 구간이다.
// 앞 단계가 한 대씩 더 많다. phases가 1 이하이거나 count보다 크면 맞춘다.
func PhaseBounds(count, phases int) [][2]int {
	phases = max(1, min(phases, count))
	out := make([][2]int, 0, phases)
	start := 0
	for i := range phases {
		size := count / phases
		if i < count%phases {
			size++
		}
		out = append(out, [2]int{start, start + size})
		start += size
	}
	return out
}

// waitForLoad는 io CPU 부하(1분, 코어당 %)가 limit 이하가 될 때까지 기다린다.
// 방금 띄운 차량이 부하에 잡히도록 SettleDelay를 먼저 쉰다. 부하를 못 읽으면
// (io가 바빠 SSH가 늦는 때) 내려가지 않은 것으로 보고 계속 기다린다.
func (m *Manager) waitForLoad(ctx context.Context, limit float64, prog *Progress, onProgress func(Progress)) error {
	settle, poll := m.SettleDelay, m.LoadPoll
	if settle == 0 {
		settle = defaultSettleDelay
	}
	if poll == 0 {
		poll = defaultLoadPoll
	}
	prog.Waiting = true
	onProgress(*prog)
	wait := settle
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = poll
		pct, err := m.loadPercent(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		prog.LoadPercent = -1
		if err == nil {
			prog.LoadPercent = pct
		}
		if err == nil && pct <= limit {
			prog.Waiting = false
			onProgress(*prog)
			return nil
		}
		onProgress(*prog)
	}
}

// loadPercent는 io의 1분 부하를 코어 수로 나눈 백분율이다.
func (m *Manager) loadPercent(ctx context.Context) (float64, error) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := m.Runner.Run(rctx, LoadScript)
	if err != nil {
		return 0, err
	}
	f := strings.Fields(out)
	if len(f) < 2 {
		return 0, fmt.Errorf("부하를 읽지 못했다: %q", out)
	}
	load, err1 := strconv.ParseFloat(f[0], 64)
	cpus, err2 := strconv.Atoi(f[len(f)-1])
	if err1 != nil || err2 != nil || cpus <= 0 {
		return 0, fmt.Errorf("부하를 읽지 못했다: %q", out)
	}
	return load * 100 / float64(cpus), nil
}

// Status는 현황을 읽는다.
func (m *Manager) Status(ctx context.Context) (Snapshot, error) {
	out, err := m.Runner.Run(ctx, StatusScript(m.Images.DockerCLI))
	if err != nil {
		return Snapshot{}, fmt.Errorf("현황 읽기: %w", err)
	}
	return ParseStatus(out), nil
}

// StopBatch는 묶음을 멈춘다.
func (m *Manager) StopBatch(ctx context.Context, batch string) error {
	_, err := m.Runner.Run(ctx, StopBatchScript(batch))
	return err
}

// StartBatch는 멈춘 묶음을 다시 켠다.
func (m *Manager) StartBatch(ctx context.Context, batch string) error {
	_, err := m.Runner.Run(ctx, StartBatchScript(batch))
	return err
}

// DeleteBatch는 묶음을 지운다.
func (m *Manager) DeleteBatch(ctx context.Context, batch string) error {
	_, err := m.Runner.Run(ctx, DeleteBatchScript(batch))
	return err
}

// BatchVehicleIDs는 묶음의 차량 ID를 반환한다.
func (m *Manager) BatchVehicleIDs(ctx context.Context, batch string) ([]string, error) {
	out, err := m.Runner.Run(ctx, BatchVehiclesScript(batch))
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			ids = append(ids, l)
		}
	}
	return ids, nil
}

// Vehicles는 고른 차량을 멈추거나(stop), 켜거나(start), 지운다(delete).
func (m *Manager) Vehicles(ctx context.Context, action string, ids []string) error {
	script := VehiclesScript(action, ids)
	if script == "" {
		return fmt.Errorf("알 수 없는 동작 %q 또는 빈 차량 목록", action)
	}
	_, err := m.Runner.Run(ctx, script)
	return err
}

// FollowLogs는 차량 한 대의 로그를 ctx가 끝날 때까지 onLine으로 넘긴다.
func (m *Manager) FollowLogs(ctx context.Context, id string, onLine func(string)) error {
	return m.Runner.Stream(ctx, LogsFollowScript(id, 200), onLine)
}

// LogLine은 묶음 로그 한 줄이다.
type LogLine struct {
	Vehicle string `json:"vehicle"`
	Line    string `json:"line"`
}

// BatchErrors는 묶음 차량들의 최근 경고·오류 로그를 모은다.
func (m *Manager) BatchErrors(ctx context.Context, batch string, sinceMinutes int) ([]LogLine, error) {
	since := ""
	if sinceMinutes > 0 {
		since = fmt.Sprintf("%dm", sinceMinutes)
	}
	out, err := m.Runner.Run(ctx, BatchLogScript(batch, `"level":"(warn|error|fatal|panic|dpanic)"`, since))
	if err != nil {
		return nil, err
	}
	return parseLogLines(out), nil
}

// BatchFlowLogs는 결과 요약에 쓰는 상태 전이·결과 로그를 모은다.
func (m *Manager) BatchFlowLogs(ctx context.Context, batch string) ([]LogLine, error) {
	out, err := m.Runner.Run(ctx, BatchLogScript(batch, `"msg":"(state changed|update finished)"`, ""))
	if err != nil {
		return nil, err
	}
	return parseLogLines(out), nil
}

func parseLogLines(out string) []LogLine {
	var lines []LogLine
	for _, l := range strings.Split(out, "\n") {
		id, rest, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		lines = append(lines, LogLine{Vehicle: id, Line: rest})
	}
	return lines
}

// BatchSpec은 묶음 컨테이너 라벨에 남긴 부하 값을 읽는다.
func (m *Manager) BatchSpec(ctx context.Context, batch string) (Spec, error) {
	script := fmt.Sprintf(`docker ps -aq --filter %s | head -1 | xargs -r docker inspect --format '{{index .Config.Labels "%s"}}'`+"\n", batchFilter(batch), LabelSpec)
	out, err := m.Runner.Run(ctx, script)
	if err != nil {
		return Spec{}, err
	}
	var s Spec
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &s); err != nil {
		return Spec{}, fmt.Errorf("묶음 %s의 부하 값을 읽지 못했다: %w", batch, err)
	}
	return s, nil
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}
