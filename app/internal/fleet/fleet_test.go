package fleet

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validSpec() Spec {
	return Spec{
		Title:           "LoadTest",
		Count:           10,
		AgentVersion:    "1.0.0",
		Mix:             []MixEntry{{Model: "M1", HWVersion: "hw1", Region: "kr", Factory: "ulsan", Percent: 100}},
		InitialVersion:  "1.0.0",
		CheckInInterval: 30,
		LocationMode:    "fixed",
		RatePerSecond:   5,
		MemoryMB:        64,
		CPUs:            0.2,
	}
}

func TestSpecValidate(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*Spec)
		wantErr string
	}{
		{name: "ok", change: func(*Spec) {}},
		{name: "title with hyphen", change: func(s *Spec) { s.Title = "Load-Test" }, wantErr: "제목"},
		{name: "title korean", change: func(s *Spec) { s.Title = "부하" }, wantErr: "제목"},
		{name: "zero count", change: func(s *Spec) { s.Count = 0 }, wantErr: "대수"},
		{name: "mix sum", change: func(s *Spec) { s.Mix[0].Percent = 90 }, wantErr: "합이 100"},
		{name: "mix empty field", change: func(s *Spec) { s.Mix[0].Factory = "" }, wantErr: "공장"},
		{name: "wander needs both coords", change: func(s *Spec) { s.LocationMode = "wander"; s.Latitude = "37.5"; s.Longitude = "" }, wantErr: "함께"},
		{name: "bad mode", change: func(s *Spec) { s.LocationMode = "fly" }, wantErr: "위치 모드"},
		{name: "lat only", change: func(s *Spec) { s.Latitude = "37.5" }, wantErr: "함께"},
		{name: "bad number", change: func(s *Spec) { s.Latitude, s.Longitude = "x", "127" }, wantErr: "숫자"},
		{name: "small memory", change: func(s *Spec) { s.MemoryMB = 8 }, wantErr: "메모리"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := validSpec()
			tt.change(&s)
			err := s.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestBatchNameUsesKST(t *testing.T) {
	// 12/6 23:30 UTC는 KST로 12/7이다.
	now := time.Date(2026, 12, 6, 23, 30, 0, 0, time.UTC)
	assert.Equal(t, "1207-2-LoadTest", BatchName(now, 2, "LoadTest"))
}

func TestNextSeq(t *testing.T) {
	existing := []string{"1207-1-LoadTest", "1207-3-Other", "1206-9-Old", "bad"}
	assert.Equal(t, 4, NextSeq(existing, "1207"))
	assert.Equal(t, 1, NextSeq(existing, "1208"))
}

func TestVehicleIDs(t *testing.T) {
	ids, err := VehicleIDs("1207-1-LoadTest", 3)
	require.NoError(t, err)
	assert.Equal(t, []string{"1207-1-LoadTest-0001", "1207-1-LoadTest-0002", "1207-1-LoadTest-0003"}, ids)

	ids, err = VehicleIDs("1207-1-Big", 12000)
	require.NoError(t, err)
	assert.Equal(t, "1207-1-Big-00001", ids[0])
	assert.Equal(t, "1207-1-Big-12000", ids[len(ids)-1])

	_, err = VehicleIDs("1207-1-"+strings.Repeat("A", 60), 1)
	assert.Error(t, err)
}

func TestAssignMix(t *testing.T) {
	mix := []MixEntry{{Percent: 70}, {Percent: 30}}
	got := AssignMix(mix, 10)
	require.Len(t, got, 10)
	counts := map[int]int{}
	for _, i := range got {
		counts[i]++
	}
	assert.Equal(t, 7, counts[0])
	assert.Equal(t, 3, counts[1])
	// 앞 절반에도 두 번째 조합이 섞여 있어야 한다.
	assert.Contains(t, got[:5], 1)

	got = AssignMix([]MixEntry{{Percent: 33}, {Percent: 33}, {Percent: 34}}, 10)
	counts = map[int]int{}
	for _, i := range got {
		counts[i]++
	}
	assert.Equal(t, 10, counts[0]+counts[1]+counts[2])
	assert.Equal(t, 4, counts[2])
}

func TestPlanNetworks(t *testing.T) {
	assign, create, err := PlanNetworks(map[int]int{0: 998}, 5)
	require.NoError(t, err)
	assert.Equal(t, []int{0, 0, 1, 1, 1}, assign)
	assert.Equal(t, []int{1}, create)

	assign, create, err = PlanNetworks(map[int]int{}, 3)
	require.NoError(t, err)
	assert.Equal(t, []int{0, 0, 0}, assign)
	assert.Equal(t, []int{0}, create)

	_, _, err = PlanNetworks(map[int]int{}, VehiclesPerNetwork*maxNetworks+1)
	assert.Error(t, err)
}

func TestNetworkSubnet(t *testing.T) {
	assert.Equal(t, "172.30.0.0/22", NetworkSubnet(0))
	assert.Equal(t, "172.30.4.0/22", NetworkSubnet(1))
	assert.Equal(t, "172.30.252.0/22", NetworkSubnet(63))
}

func TestRunScript(t *testing.T) {
	spec := validSpec()
	spec.LocationMode = "route"
	spec.RouteSpeedKMH = "60"
	v := Vehicle{ID: "1207-1-LoadTest-0001", Network: "fleet-0", Mix: spec.Mix[0]}
	s := RunScript(v, RunOptions{Batch: "1207-1-LoadTest", Spec: spec, SpecJSON: `{"title":"it's"}`, AnnotationID: "42", Image: "ghcr.io/x/agent:1.0.0", EnvFile: "/etc/orbit-loadtest/agent.env"})
	for _, want := range []string{
		"docker volume create --label 'orbit.loadtest=1' --label 'orbit.loadtest.batch=1207-1-LoadTest' 'orbit-lt-1207-1-LoadTest-0001'",
		"--name '1207-1-LoadTest-0001'",
		"--network 'fleet-0'",
		"--env-file '/etc/orbit-loadtest/agent.env'",
		"-e 'VEHICLE_ID=1207-1-LoadTest-0001'",
		"-e 'FACTORY=ulsan'",
		"-e 'LOCATION_MODE=route'",
		"-e 'ROUTE_SPEED_KMH=60'",
		"--mount 'type=volume,src=orbit-lt-1207-1-LoadTest-0001,dst=/data'",
		"--memory '64m'",
		"--cpus '0.2'",
		"--restart on-failure",
		"--log-opt max-size=10m --log-opt max-file=3",
		`'orbit.loadtest.spec={"title":"it'"'"'s"}'`,
		"'orbit.loadtest.network=fleet-0'",
		"'orbit.loadtest.factory=ulsan'",
		"'ghcr.io/x/agent:1.0.0'",
	} {
		assert.Contains(t, s, want)
	}
	assert.NotContains(t, s, "LATITUDE")
	shellSyntaxOK(t, s)
}

func TestRunScriptRoam(t *testing.T) {
	spec := validSpec()
	spec.LocationMode = "roam"
	spec.RoamSpeedKMH = "40"
	v := Vehicle{ID: "1207-1-LoadTest-0001", Network: "fleet-0", Mix: spec.Mix[0]}
	s := RunScript(v, RunOptions{Batch: "1207-1-LoadTest", Spec: spec, SpecJSON: `{}`, Image: "ghcr.io/x/agent:1.1.0", EnvFile: "/etc/orbit-loadtest/agent.env"})
	assert.Contains(t, s, "-e 'LOCATION_MODE=roam'")
	assert.Contains(t, s, "-e 'ROAM_SPEED_KMH=40'")
	assert.NotContains(t, s, "LATITUDE")
	assert.NoError(t, spec.Validate())
	shellSyntaxOK(t, s)
}

func TestRunScriptInstallDelay(t *testing.T) {
	spec := validSpec()
	v := Vehicle{ID: "1207-1-LoadTest-0001", Network: "fleet-0", Mix: spec.Mix[0]}
	opts := RunOptions{Batch: "1207-1-LoadTest", Spec: spec, SpecJSON: `{}`, Image: "ghcr.io/x/agent:1.4.0", EnvFile: "/etc/orbit-loadtest/agent.env"}
	assert.NotContains(t, RunScript(v, opts), "INSTALL_DELAY_SECONDS", "0이면 넘기지 않는다")
	opts.Spec.InstallDelaySeconds = 30
	s := RunScript(v, opts)
	assert.Contains(t, s, "-e 'INSTALL_DELAY_SECONDS=30'")
	assert.Equal(t, agentEnv(v, opts.Spec), agentEnv(v, opts.Spec), "같은 값이면 같은 명령")
	assert.NoError(t, opts.Spec.Validate())
	opts.Spec.InstallDelaySeconds = -1
	assert.Error(t, opts.Spec.Validate())
	opts.Spec.InstallDelaySeconds = MaxInstallDelaySeconds + 1
	assert.Error(t, opts.Spec.Validate())
	shellSyntaxOK(t, s)
}

func TestScriptsAreValidShell(t *testing.T) {
	for name, s := range map[string]string{
		"status":   StatusPartsScript("docker:29-cli", AllParts, "r1"),
		"readerrm": removeStatusReaderScript("r1"),
		"timer":    TimerScript("1207-1-LoadTest", 600, "docker:29-cli"),
		"stop":     StopBatchScript("1207-1-LoadTest"),
		"start":    StartBatchScript("1207-1-LoadTest"),
		"delete":   DeleteBatchScript("1207-1-LoadTest"),
		"timerrm":  DeleteTimerScript("1207-1-LoadTest"),
		"vstop":    VehiclesScript("stop", []string{"a", "b"}),
		"vdelete":  VehiclesScript("delete", []string{"a"}),
		"logs":     LogsFollowScript("a", 200),
		"blog":     BatchLogScript("1207-1-LoadTest", `"level":"(warn|error)"`, "30m"),
		"network":  CreateNetworkScript(3),
	} {
		t.Run(name, func(t *testing.T) { shellSyntaxOK(t, s) })
	}
	assert.Empty(t, VehiclesScript("explode", []string{"a"}))
	// sh에서 따옴표 없는 #은 주석이라 구획 표시가 사라진다.
	assert.Contains(t, StatusPartsScript("x", AllParts, "r1"), "echo '#containers'")
}

func shellSyntaxOK(t *testing.T, script string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh 없음")
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "sh -n: %s\n%s", out, script)
}

const statusOutput = `#containers
1207-1-LoadTest-0001	running	1207-1-LoadTest	fleet-0	42	SONATA	CCNC	KR	ULSAN
1207-1-LoadTest-0002	exited	1207-1-LoadTest	fleet-0	42
1207-2-Other-0001	running	1207-2-Other	fleet-1
orbit-lt-timer-1207-1-LoadTest	running
#restarts
/1207-1-LoadTest-0001 0 2026-12-07T06:00:00.123456789Z
/1207-1-LoadTest-0002 3
/1207-2-Other-0001 0 0001-01-01T00:00:00Z
#states
1207-1-LoadTest-0001	{"vehicle_id":"1207-1-LoadTest-0001","status":"IDLE","current_version":"1.1.0","last_update":{"campaign_id":7,"result":"SUCCEEDED","edge_id":"edge-seoul","finished_at":"2026-12-07T01:00:00Z"}}
1207-1-LoadTest-0002	{"vehicle_id":"1207-1-LoadTest-0002","status":"IDLE","current_version":"1.0.0","last_update":{"campaign_id":7,"result":"FAILED","failure_reason":"DOWNLOAD_FAILED","finished_at":"2026-12-07T01:00:00Z"}}
1207-2-Other-0001	1796605100	{"vehicle_id":"1207-2-Other-0001","status":"DOWNLOADING","current_version":"1.0.0","pending_update":{"campaign_id":8,"target_version":"2.0.0","edge_id":"edge-busan"}}
#targets
1207-1-LoadTest	{"title":"LoadTest","count":5}
1207-2-Other	{broken
#networks
fleet-0
fleet-1
fleet-2
#host
0.52 0.40 0.30 1/300 12345
12
MemTotal:       32768000 kB
MemAvailable:   30000000 kB
/dev/nvme0n1p2 500000000000 120000000000 380000000000 24% /
nic enp0s31f6 1000 2000 1000
nic eno2 10 20 -1
temp 61000 100000
1796605200
`

func TestParseStatus(t *testing.T) {
	s := ParseStatus(statusOutput)
	require.Len(t, s.Vehicles, 3)

	v := s.Vehicles[1]
	assert.Equal(t, "1207-1-LoadTest-0002", v.ID)
	assert.Equal(t, "exited", v.Container)
	assert.Equal(t, 3, v.Restarts)
	assert.Equal(t, "FAILED", v.LastResult)
	assert.Equal(t, "DOWNLOAD_FAILED", v.FailureReason)

	first := s.Vehicles[0]
	assert.Equal(t, "SONATA", first.Model)
	assert.Equal(t, "CCNC", first.HWVersion)
	assert.Equal(t, "KR", first.Region)
	assert.Equal(t, "ULSAN", first.Factory)
	assert.Equal(t, int64(1796623200), first.StartedAt)
	assert.NotZero(t, first.UpdateFinishedAt)
	assert.Empty(t, v.Model, "라벨 없는 옛 차량")

	o := s.Vehicles[2]
	assert.Equal(t, int64(1796605100), o.StateSince)
	assert.Zero(t, o.StartedAt)
	assert.Equal(t, "DOWNLOADING", o.Status)
	assert.Equal(t, "2.0.0", o.TargetVersion)
	assert.Equal(t, "edge-busan", o.EdgeID)
	assert.Equal(t, int64(8), o.CampaignID)

	require.Len(t, s.Batches, 2)
	b := s.Batches[0]
	assert.Equal(t, "1207-1-LoadTest", b.Name)
	assert.Equal(t, "42", b.AnnotationID)
	assert.Equal(t, 2, b.Total)
	assert.Equal(t, 5, b.Target, "띄우기 값의 count")
	assert.Equal(t, 1, s.Batches[1].Target, "띄우기 값을 못 읽으면 Total")
	assert.Equal(t, 1, b.Running)
	assert.Equal(t, 3, b.Restarts)
	assert.Equal(t, 1, b.Succeeded)
	assert.Equal(t, 1, b.Failed)
	assert.Equal(t, map[string]int{"DOWNLOAD_FAILED": 1}, b.ByFailure)
	assert.Equal(t, map[string]int{"1.1.0": 1, "1.0.0": 1}, b.ByVersion)
	assert.Equal(t, map[string]int{"IDLE": 2}, b.ByStatus)

	h := s.Host
	assert.InDelta(t, 0.52, h.Load1, 0.001)
	assert.Equal(t, 12, h.CPUs)
	assert.Equal(t, int64(32768000*1024), h.MemTotalBytes)
	assert.Equal(t, int64(500000000000), h.DiskTotalBytes)
	assert.Equal(t, int64(120000000000), h.DiskUsedBytes)
	assert.Equal(t, int64(1010), h.NetRxBytes)
	assert.Equal(t, int64(2020), h.NetTxBytes)
	assert.Equal(t, 1000, h.NetSpeedMbps, "속도 -1(모름)은 더하지 않는다")
	assert.Equal(t, []string{"enp0s31f6", "eno2"}, h.NICs)
	assert.InDelta(t, 61.0, h.TempC, 0.001)
	assert.InDelta(t, 100.0, h.TempCritC, 0.001)
	assert.Equal(t, int64(1796605200), h.Time)

	assert.Equal(t, map[int]int{0: 2, 1: 1, 2: 0}, NetworkUsage(s))
	assert.Equal(t, []string{"1207-1-LoadTest", "1207-2-Other"}, BatchNames(s))
}

// fakeRunner는 실행한 스크립트를 모으고, 차례대로 출력을 돌려준다.
type fakeRunner struct {
	scripts []string
	outputs func(script string) string
}

func (f *fakeRunner) Run(_ context.Context, script string) (string, error) {
	f.scripts = append(f.scripts, script)
	if f.outputs != nil {
		return f.outputs(script), nil
	}
	return "", nil
}

func (f *fakeRunner) Stream(context.Context, string, func(string)) error { return nil }

func TestManagerPrepareAndLaunch(t *testing.T) {
	r := &fakeRunner{outputs: func(script string) string {
		switch {
		case strings.Contains(script, sectionContainers):
			return statusOutput
		case strings.Contains(script, "docker run -d --pull never --name"):
			var out []string
			for _, l := range strings.Split(script, "\n") {
				if i := strings.Index(l, "--name '"); i >= 0 {
					id := l[i+8:]
					out = append(out, "ok "+id[:strings.Index(id, "'")])
				}
			}
			return strings.Join(out, "\n")
		}
		return ""
	}}
	m := &Manager{
		Runner:  r,
		Images:  Images{Agent: "ghcr.io/x/agent", DockerCLI: "docker:29-cli"},
		EnvFile: "/etc/orbit-loadtest/agent.env",
		Now:     func() time.Time { return time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC) },
	}
	spec := validSpec()
	spec.Count = 3
	spec.RatePerSecond = 2
	spec.DurationMinutes = 10

	p, err := m.Prepare(context.Background(), spec)
	require.NoError(t, err)
	assert.Equal(t, "1207-3-LoadTest", p.Batch)
	require.Len(t, p.Vehicles, 3)
	assert.Equal(t, "1207-3-LoadTest-0001", p.Vehicles[0].ID)
	assert.Equal(t, "fleet-0", p.Vehicles[0].Network)
	assert.Empty(t, p.networks, "fleet-0은 이미 있다")

	var last Progress
	require.NoError(t, m.Launch(context.Background(), p, spec, "", func(pr Progress) { last = pr }))
	assert.True(t, last.Done)
	assert.Equal(t, 3, last.Started)
	assert.Equal(t, 0, last.Failed)

	// 준비(pull), 2대, 1대, 타이머
	require.Len(t, r.scripts, 5)
	assert.Contains(t, r.scripts[1], "docker pull -q 'ghcr.io/x/agent:1.0.0'")
	assert.Contains(t, r.scripts[2], "docker run -d --pull never", "차량은 받아 둔 이미지만 쓴다")
	assert.Equal(t, 2, strings.Count(r.scripts[2], "docker run -d --pull never --name"))
	assert.Equal(t, 1, strings.Count(r.scripts[3], "docker run -d --pull never --name"))
	assert.Contains(t, r.scripts[4], "sleep 600")
}

func TestSpreadLocation(t *testing.T) {
	cities := map[string]int{}
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("1207-1-LoadTest-%04d", i)
		lat, lon := SpreadLocation(id)
		la, _ := strconv.ParseFloat(lat, 64)
		lo, _ := strconv.ParseFloat(lon, 64)
		c := spreadCities[(i-1)%3]
		assert.InDelta(t, c.Lat, la, 0.051, id)
		assert.InDelta(t, c.Lon, lo, 0.061, id)
		cities[c.Name]++
		la2, lo2 := SpreadLocation(id)
		assert.Equal(t, lat, la2)
		assert.Equal(t, lon, lo2)
	}
	assert.Equal(t, map[string]int{"seoul": 2, "daejeon": 2, "busan": 2}, cities)
}

func TestRunScriptSpreadsLocationWhenEmpty(t *testing.T) {
	spec := validSpec()
	spec.Latitude, spec.Longitude = "", ""
	v := Vehicle{ID: "1207-1-LoadTest-0002", Network: "fleet-0", Mix: spec.Mix[0]}
	lat, lon := SpreadLocation(v.ID)
	s := RunScript(v, RunOptions{Batch: "1207-1-LoadTest", Spec: spec, Image: "x", EnvFile: "/e"})
	assert.Contains(t, s, "-e 'LATITUDE="+lat+"'")
	assert.Contains(t, s, "-e 'LONGITUDE="+lon+"'")

	spec.Latitude, spec.Longitude = "37.1", "127.1"
	s = RunScript(v, RunOptions{Batch: "1207-1-LoadTest", Spec: spec, Image: "x", EnvFile: "/e"})
	assert.Contains(t, s, "-e 'LATITUDE=37.1'")
}

func TestBatchVehicleIDs(t *testing.T) {
	r := &fakeRunner{outputs: func(string) string { return "1207-1-LoadTest-0002\n1207-1-LoadTest-0001\n\n" }}
	ids, err := (&Manager{Runner: r}).BatchVehicleIDs(context.Background(), "1207-1-LoadTest")
	require.NoError(t, err)
	assert.Equal(t, []string{"1207-1-LoadTest-0002", "1207-1-LoadTest-0001"}, ids)
	assert.Contains(t, r.scripts[0], "--filter 'label=orbit.loadtest.batch=1207-1-LoadTest'")
}

func TestPhaseBounds(t *testing.T) {
	assert.Equal(t, [][2]int{{0, 10}}, PhaseBounds(10, 0))
	assert.Equal(t, [][2]int{{0, 4}, {4, 7}, {7, 10}}, PhaseBounds(10, 3))
	assert.Equal(t, [][2]int{{0, 1}, {1, 2}}, PhaseBounds(2, 5), "단계가 대수보다 많으면 대수만큼")
}

func TestLaunchPhasesWaitForLoad(t *testing.T) {
	loads := []string{"20.0 12 0", "9.0 12 3", "9.0 12 0"} // 167% → 75%지만 재시작 3 → 75%·재시작 0
	r := &fakeRunner{outputs: func(script string) string {
		switch {
		case script == PhaseCheckScript("b"):
			out := loads[0]
			if len(loads) > 1 {
				loads = loads[1:]
			}
			return out
		case strings.Contains(script, "docker run -d --pull never --name"):
			return "ok x"
		}
		return ""
	}}
	m := &Manager{Runner: r, Images: Images{Agent: "a", DockerCLI: "d"}, SettleDelay: time.Millisecond, LoadPoll: time.Millisecond}
	spec := validSpec()
	spec.Count = 4
	spec.RatePerSecond = 2
	spec.Phases = 2
	spec.PhaseLoadPercent = 80
	p := Prepared{Batch: "b", Vehicles: make([]Vehicle, 4)}
	for i := range p.Vehicles {
		p.Vehicles[i] = Vehicle{ID: fmt.Sprintf("b-%04d", i+1), Network: "fleet-0", Mix: spec.Mix[0]}
	}

	var seen []Progress
	require.NoError(t, m.Launch(context.Background(), p, spec, "", func(pr Progress) { seen = append(seen, pr) }))

	var kinds []string
	for _, s := range r.scripts {
		switch {
		case s == PhaseCheckScript("b"):
			kinds = append(kinds, "load")
		case strings.Contains(s, "docker run -d --pull never --name"):
			kinds = append(kinds, fmt.Sprintf("run%d", strings.Count(s, "docker run -d --pull never --name")))
		}
	}
	assert.Equal(t, []string{"run2", "load", "load", "load", "run2"}, kinds, "1단계 → 부하 80% 이하이고 재시작 0일 때까지 → 2단계")
	last := seen[len(seen)-1]
	assert.True(t, last.Done)
	assert.Equal(t, 2, last.Phase)
	assert.Equal(t, 2, last.Phases)
	assert.InDelta(t, 75.0, last.LoadPercent, 0.01)
	assert.Equal(t, 0, last.Restarting)
	assert.Empty(t, last.Errors)
	waited := false
	for _, s := range seen {
		waited = waited || (s.Waiting && s.Phase == 1)
	}
	assert.True(t, waited)
}

func TestLaunchCanceledWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &fakeRunner{outputs: func(script string) string {
		if script == PhaseCheckScript("b") {
			cancel()
			return "99 1 0"
		}
		return ""
	}}
	m := &Manager{Runner: r, Images: Images{Agent: "a", DockerCLI: "d"}, SettleDelay: time.Millisecond, LoadPoll: time.Millisecond}
	spec := validSpec()
	spec.Count = 2
	spec.Phases = 2
	spec.PhaseLoadPercent = 50
	p := Prepared{Batch: "b", Vehicles: []Vehicle{{ID: "b-0001", Mix: spec.Mix[0]}, {ID: "b-0002", Mix: spec.Mix[0]}}}

	var last Progress
	err := m.Launch(ctx, p, spec, "", func(pr Progress) { last = pr })
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, last.Canceled)
	assert.True(t, last.Done)
	for _, s := range r.scripts {
		assert.NotContains(t, s, "b-0002", "중단 뒤 2단계를 띄우지 않는다")
	}
}

func TestLaunchPhaseMaxWait(t *testing.T) {
	r := &fakeRunner{outputs: func(script string) string {
		switch {
		case script == PhaseCheckScript("b"):
			return "1 12 2"
		case strings.Contains(script, "docker run -d --pull never --name"):
			return "ok x"
		}
		return ""
	}}
	m := &Manager{Runner: r, Images: Images{Agent: "a", DockerCLI: "d"}, SettleDelay: time.Millisecond, LoadPoll: time.Millisecond, PhaseMaxWait: 20 * time.Millisecond}
	spec := validSpec()
	spec.Count = 2
	spec.RatePerSecond = 2
	spec.Phases = 2
	spec.PhaseLoadPercent = 80
	p := Prepared{Batch: "b", Vehicles: []Vehicle{{ID: "b-0001", Network: "fleet-0", Mix: spec.Mix[0]}, {ID: "b-0002", Network: "fleet-0", Mix: spec.Mix[0]}}}

	var last Progress
	require.NoError(t, m.Launch(context.Background(), p, spec, "", func(pr Progress) { last = pr }))
	assert.True(t, last.Done)
	assert.Equal(t, 2, last.Started, "재시작이 안 끝나도 최대 대기 뒤 2단계를 띄운다")
	require.Len(t, last.Errors, 1)
	assert.Contains(t, last.Errors[0], "재시작 중 2")
}

func TestPhaseCheckScript(t *testing.T) {
	s := PhaseCheckScript("1207-1-LT")
	assert.Contains(t, s, "--filter 'label=orbit.loadtest.batch=1207-1-LT' --filter status=restarting | wc -l")
}

func TestLaunchPinsOTAHost(t *testing.T) {
	r := &fakeRunner{outputs: func(script string) string {
		switch {
		case strings.Contains(script, "OTA_SERVER_URL"):
			return "ota.orbit-labs.space 10.10.20.100\ncdn.orbit-labs.space 10.10.20.100\n"
		case strings.Contains(script, "docker run -d --pull never --name"):
			return "ok x"
		}
		return ""
	}}
	m := &Manager{Runner: r, Images: Images{Agent: "a", DockerCLI: "d"}, EnvFile: "/etc/orbit-loadtest/agent.env"}
	spec := validSpec()
	spec.Count = 1
	p := Prepared{Batch: "b", Vehicles: []Vehicle{{ID: "b-0001", Network: "fleet-0", Mix: spec.Mix[0]}}}

	var last Progress
	require.NoError(t, m.Launch(context.Background(), p, spec, "", func(pr Progress) { last = pr }))
	assert.Equal(t, "ota.orbit-labs.space:10.10.20.100, cdn.orbit-labs.space:10.10.20.100", last.PinnedHost)
	run := ""
	for _, s := range r.scripts {
		if strings.Contains(s, "docker run -d --pull never --name") {
			run = s
		}
	}
	assert.Contains(t, run, "--add-host 'ota.orbit-labs.space:10.10.20.100'")
	assert.Contains(t, run, "--add-host 'cdn.orbit-labs.space:10.10.20.100'")
}

// OTAHostScript는 OTA 이름과 CDN 이름을 한 줄씩 찍고, 못 풀어도 실패하지 않아야 한다.
func TestOTAHostScriptPrintsBothNames(t *testing.T) {
	env := filepath.Join(t.TempDir(), "agent.env")
	require.NoError(t, os.WriteFile(env, []byte("OTA_SERVER_URL=https://localhost:8443/api\n"), 0o644))
	out, err := exec.Command("sh", "-c", OTAHostScript(env, "")).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "localhost 127.0.0.1")
}

// 접속 주소 고정이 있으면 이름을 풀지 않고 두 이름 모두 그 주소로 찍어야 한다.
func TestOTAHostScriptUsesPinnedAddress(t *testing.T) {
	env := filepath.Join(t.TempDir(), "agent.env")
	require.NoError(t, os.WriteFile(env, []byte("OTA_SERVER_URL=https://ota.orbit-labs.space\n"), 0o644))
	out, err := exec.Command("sh", "-c", OTAHostScript(env, "203.0.113.10")).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "ota.orbit-labs.space 203.0.113.10\ncdn.orbit-labs.space 203.0.113.10\n", string(out))
}

func TestValidatePinnedAddress(t *testing.T) {
	assert.NoError(t, ValidatePinnedAddress(""))
	assert.NoError(t, ValidatePinnedAddress("203.0.113.10"))
	for _, bad := range []string{"ota.orbit-labs.space", "2001:db8::1", "203.0.113", "203.0.113.10; rm -rf /"} {
		assert.Error(t, ValidatePinnedAddress(bad), bad)
	}
}

func TestLaunchWithPinnedAddress(t *testing.T) {
	r := &fakeRunner{outputs: func(script string) string {
		switch {
		case strings.Contains(script, "OTA_SERVER_URL"):
			return "ota.orbit-labs.space 203.0.113.10\ncdn.orbit-labs.space 203.0.113.10\n"
		case strings.Contains(script, "docker run -d --pull never --name"):
			return "ok x"
		}
		return ""
	}}
	m := &Manager{Runner: r, Images: Images{Agent: "a", DockerCLI: "d"}, EnvFile: "/etc/orbit-loadtest/agent.env", PinnedAddress: "203.0.113.10"}
	spec := validSpec()
	spec.Count = 1
	p := Prepared{Batch: "b", Vehicles: []Vehicle{{ID: "b-0001", Network: "fleet-0", Mix: spec.Mix[0]}}}

	var last Progress
	require.NoError(t, m.Launch(context.Background(), p, spec, "", func(pr Progress) { last = pr }))
	assert.True(t, last.PinnedFixed)
	assert.Equal(t, "ota.orbit-labs.space:203.0.113.10, cdn.orbit-labs.space:203.0.113.10", last.PinnedHost)
	assert.Contains(t, r.scripts[0], "ip='203.0.113.10'")
	assert.NotContains(t, r.scripts[0], "getent")
}

func TestLaunchRejectsBadPinnedAddress(t *testing.T) {
	r := &fakeRunner{}
	m := &Manager{Runner: r, Images: Images{Agent: "a"}, PinnedAddress: "not-an-ip"}
	spec := validSpec()
	p := Prepared{Batch: "b", Vehicles: []Vehicle{{ID: "b-0001", Network: "fleet-0", Mix: spec.Mix[0]}}}
	require.Error(t, m.Launch(context.Background(), p, spec, "", func(Progress) {}))
	assert.Empty(t, r.scripts)
}

func TestLaunchWithoutOTAHost(t *testing.T) {
	r := &fakeRunner{outputs: func(script string) string {
		if strings.Contains(script, "docker run -d --pull never --name") {
			return "ok x"
		}
		return ""
	}}
	m := &Manager{Runner: r, Images: Images{Agent: "a", DockerCLI: "d"}}
	spec := validSpec()
	spec.Count = 1
	p := Prepared{Batch: "b", Vehicles: []Vehicle{{ID: "b-0001", Network: "fleet-0", Mix: spec.Mix[0]}}}

	var last Progress
	require.NoError(t, m.Launch(context.Background(), p, spec, "", func(pr Progress) { last = pr }))
	assert.Empty(t, last.PinnedHost)
	for _, s := range r.scripts {
		assert.NotContains(t, s, "--add-host")
	}
}

func TestDeleteBatchInChunks(t *testing.T) {
	r := &fakeRunner{}
	m := &Manager{Runner: r}
	ids := make([]string, DeleteChunk*2+3)
	for i := range ids {
		ids[i] = fmt.Sprintf("1208-1-LT-%04d", i+1)
	}
	var seen []DeleteProgress
	require.NoError(t, m.DeleteBatch(context.Background(), "1208-1-LT", ids, func(p DeleteProgress) { seen = append(seen, p) }))

	// 타이머 지우기, 차량 3번(50·50·3대), 남은 것 치우기 순서다.
	require.Len(t, r.scripts, 5)
	assert.Contains(t, r.scripts[0], TimerPrefix+"1208-1-LT")
	assert.Contains(t, r.scripts[1], "'1208-1-LT-0001'")
	assert.Contains(t, r.scripts[1], "'1208-1-LT-0050'")
	assert.NotContains(t, r.scripts[1], "'1208-1-LT-0051'")
	assert.Contains(t, r.scripts[3], "'1208-1-LT-0103'")
	assert.Equal(t, DeleteBatchScript("1208-1-LT"), r.scripts[4])
	assert.Equal(t, []DeleteProgress{{50, 103}, {100, 103}, {103, 103}}, seen)
}
