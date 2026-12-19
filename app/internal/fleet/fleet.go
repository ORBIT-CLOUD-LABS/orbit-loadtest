package fleet

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	// PinnedAddress는 OTA 서버·CDN 이름에 넣을 주소(접속 주소 고정)다. 비어 있으면
	// io에서 이름을 풀어 나온 주소를 넣는다.
	PinnedAddress string
	Now           func() time.Time
	// SettleDelay는 단계를 띄운 뒤 부하를 처음 보기까지 기다리는 시간이다.
	// 방금 뜬 차량의 등록·첫 체크인이 부하에 잡히도록 둔다. 0이면 기본값이다.
	SettleDelay time.Duration
	// LoadPoll은 다음 단계를 기다리며 부하를 다시 보는 간격이다. 0이면 기본값이다.
	LoadPoll time.Duration
	// PhaseMaxWait는 단계 사이에 기다리는 최대 시간이다. 계속 죽는 차량이 있어도
	// 다음 단계로 넘어가도록 둔다. 0이면 기본값이다.
	PhaseMaxWait time.Duration
}

const (
	defaultSettleDelay  = 30 * time.Second
	defaultLoadPoll     = 10 * time.Second
	defaultPhaseMaxWait = 5 * time.Minute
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
	// Restarting은 단계 사이에 마지막으로 센 이 묶음의 재시작 중 컨테이너 수다. 못 셌으면 -1이다.
	Restarting int `json:"restarting"`
	// PinnedHost는 컨테이너 /etc/hosts에 고정한 OTA 서버·CDN "이름:IP"를 ", "로 이은 것이다.
	// 비었으면 io에서 이름을 못 풀어 차량이 Docker 내장 DNS로 조회한다.
	PinnedHost string `json:"pinnedHost"`
	// PinnedFixed면 PinnedHost의 주소가 이름 풀이 결과가 아니라 설정의 접속 주소 고정 값이다.
	PinnedFixed bool `json:"pinnedFixed"`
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
	if err := ValidatePinnedAddress(m.PinnedAddress); err != nil {
		return err
	}
	image := m.Images.Agent + ":" + spec.AgentVersion
	var setup strings.Builder
	setup.WriteString(PullScript(image))
	for _, n := range p.networks {
		setup.WriteString(CreateNetworkScript(n))
	}
	setup.WriteString(OTAHostScript(m.EnvFile, m.PinnedAddress))
	setupOut, err := m.Runner.Run(ctx, setup.String())
	if err != nil {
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
	prog := Progress{Batch: p.Batch, Total: len(p.Vehicles), Phases: len(phases), LoadPercent: -1, Restarting: -1}
	if hosts := parsePinnedHosts(setupOut); len(hosts) > 0 {
		opts.AddHosts = hosts
		prog.PinnedHost = strings.Join(hosts, ", ")
		prog.PinnedFixed = m.PinnedAddress != ""
	}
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
			if err := m.waitForPhase(ctx, p.Batch, float64(spec.PhaseLoadPercent), &prog, onProgress); err != nil {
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

// parsePinnedHosts는 OTAHostScript가 찍은 "<이름> <IP>" 줄을 모두 "이름:IP"로 바꾼다.
// 같은 이름은 한 번만 넣는다(OTA_SERVER_URL이 CDN 이름이어도 겹치지 않게).
func parsePinnedHosts(out string) []string {
	var hosts []string
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && net.ParseIP(f[1]) != nil && !seen[f[0]] {
			seen[f[0]] = true
			hosts = append(hosts, f[0]+":"+f[1])
		}
	}
	return hosts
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

// waitForPhase는 io CPU 부하(1분, 코어당 %)가 limit 이하이고 이 묶음에 재시작 중인
// 컨테이너가 없을 때까지 기다린다. 재시작 대기 중인 컨테이너는 CPU를 거의 쓰지 않아
// 부하만 보면 다시 뜰 차량을 남긴 채 다음 단계를 띄운다. 방금 띄운 차량이 잡히도록
// SettleDelay를 먼저 쉰다. 읽지 못하면 조건을 못 채운 것으로 보고, PhaseMaxWait를
// 넘기면 오류에 남기고 다음 단계로 간다.
func (m *Manager) waitForPhase(ctx context.Context, batch string, limit float64, prog *Progress, onProgress func(Progress)) error {
	settle, poll, maxWait := m.SettleDelay, m.LoadPoll, m.PhaseMaxWait
	if settle == 0 {
		settle = defaultSettleDelay
	}
	if poll == 0 {
		poll = defaultLoadPoll
	}
	if maxWait == 0 {
		maxWait = defaultPhaseMaxWait
	}
	deadline := time.Now().Add(maxWait)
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
		pct, restarting, err := m.phaseCheck(ctx, batch)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		prog.LoadPercent, prog.Restarting = -1, -1
		if err == nil {
			prog.LoadPercent, prog.Restarting = pct, restarting
		}
		ready := err == nil && pct <= limit && restarting == 0
		if !ready && !time.Now().Before(deadline) {
			prog.Errors = append(prog.Errors, fmt.Sprintf("%d단계 뒤 %s 기다려도 조건을 못 채워 다음 단계로 넘어감 (부하 %s, 재시작 중 %s)",
				prog.Phase, maxWait, fmtOrUnknown(prog.LoadPercent >= 0, fmt.Sprintf("%.0f%%", prog.LoadPercent)),
				fmtOrUnknown(prog.Restarting >= 0, strconv.Itoa(prog.Restarting))))
			ready = true
		}
		if ready {
			prog.Waiting = false
			onProgress(*prog)
			return nil
		}
		onProgress(*prog)
	}
}

func fmtOrUnknown(ok bool, s string) string {
	if ok {
		return s
	}
	return "모름"
}

// phaseCheck는 io의 1분 부하를 코어 수로 나눈 백분율과 묶음의 재시작 중 컨테이너 수다.
func (m *Manager) phaseCheck(ctx context.Context, batch string) (float64, int, error) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := m.Runner.Run(rctx, PhaseCheckScript(batch))
	if err != nil {
		return 0, 0, err
	}
	bad := fmt.Errorf("부하를 읽지 못했다: %q", out)
	f := strings.Fields(out)
	if len(f) != 3 {
		return 0, 0, bad
	}
	load, err1 := strconv.ParseFloat(f[0], 64)
	cpus, err2 := strconv.Atoi(f[1])
	restarting, err3 := strconv.Atoi(f[2])
	if err1 != nil || err2 != nil || err3 != nil || cpus <= 0 {
		return 0, 0, bad
	}
	return load * 100 / float64(cpus), restarting, nil
}

// Status는 현황을 읽는다.
func (m *Manager) Status(ctx context.Context) (Snapshot, error) {
	return m.StatusParts(ctx, AllParts)
}

// StatusParts는 parts에 든 조각(PartVehicles 등)만 읽은 현황이다. 차량 목록만 필요할 때
// 볼륨 상태 파일을 모두 읽지 않아도 된다.
func (m *Manager) StatusParts(ctx context.Context, parts []string) (Snapshot, error) {
	out, err := ReadStatus(ctx, m.Runner, m.Images.DockerCLI, parts)
	if err != nil {
		return Snapshot{}, fmt.Errorf("현황 읽기: %w", err)
	}
	return ParseStatus(out), nil
}

// statusReaderCleanup은 끊긴 현황 읽기의 보조 컨테이너를 지우는 데 쓰는 시간이다.
const statusReaderCleanup = 30 * time.Second

// ReadStatus는 parts에 든 조각을 읽은 현황 출력(StatusPartsScript)이다. 읽기가 실패하면(틱 제한 시간에
// 끊기는 등) 이 읽기가 띄운 상태 파일 보조 컨테이너를 지운다. 부르던 docker 명령이 죽어도 컨테이너는
// dockerd 아래에서 볼륨을 끝까지 읽으므로, 남겨 두면 다음 읽기와 디스크를 겹쳐 쓴다(#186).
// 읽기마다 ID를 새로 만들어, 동시에 도는 다른 읽기(앱, GET /v1/fleet)의 컨테이너는 건드리지 않는다.
func ReadStatus(ctx context.Context, r remote.Runner, dockerCLI string, parts []string) (string, error) {
	id := rand.Text()
	out, err := r.Run(ctx, StatusPartsScript(dockerCLI, parts, id))
	// ctx가 끝나지 않은 실패(스크립트가 0이 아닌 값으로 끝남, 접속 실패)는 docker run이 끝까지 돌았거나 시작하지 않아 남은 컨테이너가 없다.
	if err != nil && ctx.Err() != nil && usesStatusReader(parts) {
		// 끊긴 ctx로는 지우지 못하므로 따로 짧은 제한 시간을 둔다.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusReaderCleanup)
		defer cancel()
		if _, rmErr := r.Run(cctx, removeStatusReaderScript(id)); rmErr != nil {
			err = errors.Join(err, fmt.Errorf("남은 상태 파일 읽기 컨테이너 지우기: %w", rmErr))
		}
	}
	return out, err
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

// DeleteChunk는 지우기를 한 번에 몇 대씩 나눠 하는지다. 수천 대를 docker rm -f
// 한 번에 넘기면 dockerd가 한꺼번에 지우느라 오래 멈춘 것처럼 보이고 io가 바빠진다.
const DeleteChunk = 50

// DeleteProgress는 지우기 진행이다.
type DeleteProgress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// DeleteBatch는 묶음을 지운다. 타이머를 먼저 지우고, 차량은 DeleteChunk대씩
// 나눠 지운 뒤, 컨테이너 없이 남은 볼륨을 지운다. ids는 묶음 차량 ID다.
func (m *Manager) DeleteBatch(ctx context.Context, batch string, ids []string, onProgress func(DeleteProgress)) error {
	if _, err := m.Runner.Run(ctx, DeleteTimerScript(batch)); err != nil {
		return err
	}
	if err := m.DeleteVehicles(ctx, ids, onProgress); err != nil {
		return err
	}
	_, err := m.Runner.Run(ctx, DeleteBatchScript(batch))
	return err
}

// DeleteVehicles는 차량 컨테이너와 볼륨을 DeleteChunk대씩 나눠 지우고, 한 묶음이
// 끝날 때마다 onProgress로 알린다. 중간에 실패하면 그때까지 지운 수와 함께 멈춘다.
func (m *Manager) DeleteVehicles(ctx context.Context, ids []string, onProgress func(DeleteProgress)) error {
	for from := 0; from < len(ids); from += DeleteChunk {
		to := min(from+DeleteChunk, len(ids))
		if _, err := m.Runner.Run(ctx, VehiclesScript("delete", ids[from:to])); err != nil {
			return fmt.Errorf("%d/%d대 지운 뒤 실패: %w", from, len(ids), err)
		}
		if onProgress != nil {
			onProgress(DeleteProgress{Done: to, Total: len(ids)})
		}
	}
	return nil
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
	if action == "delete" {
		return m.DeleteVehicles(ctx, ids, nil)
	}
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
