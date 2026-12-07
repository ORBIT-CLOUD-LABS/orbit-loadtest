package fleet

import (
	"context"
	"encoding/json"
	"fmt"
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
}

// Progress는 띄우기 진행 상황이다.
type Progress struct {
	Batch   string   `json:"batch"`
	Total   int      `json:"total"`
	Started int      `json:"started"`
	Failed  int      `json:"failed"`
	Errors  []string `json:"errors"`
	Done    bool     `json:"done"`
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
	prog := Progress{Batch: p.Batch, Total: len(p.Vehicles)}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for start := 0; start < len(p.Vehicles); start += spec.RatePerSecond {
		end := min(start+spec.RatePerSecond, len(p.Vehicles))
		var script strings.Builder
		for _, v := range p.Vehicles[start:end] {
			// 한 초 몫은 io에서 동시에 만든다.
			script.WriteString("( " + strings.TrimSuffix(RunScript(v, opts), "\n") + " ) &\n")
		}
		script.WriteString("wait\n")
		out, err := m.Runner.Run(ctx, script.String())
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
		if end < len(p.Vehicles) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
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
