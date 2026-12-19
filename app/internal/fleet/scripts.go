package fleet

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// io에 만드는 Docker 객체의 이름과 라벨이다. 앱이 만든 것만 라벨로 골라 다룬다.
const (
	LabelApp        = "orbit.loadtest"
	LabelBatch      = "orbit.loadtest.batch"
	LabelSpec       = "orbit.loadtest.spec"
	LabelAnnotation = "orbit.loadtest.annotation"
	LabelTimer      = "orbit.loadtest.timer"
	LabelNetwork    = "orbit.loadtest.network"
	LabelModel      = "orbit.loadtest.model"
	LabelHWVersion  = "orbit.loadtest.hw"
	LabelRegion     = "orbit.loadtest.region"
	LabelFactory    = "orbit.loadtest.factory"
	// LabelStatusRead는 현황 읽기가 띄우는 상태 파일 보조 컨테이너에 붙는다. 값은 읽기마다 다른 ID라,
	// 끊긴 읽기의 컨테이너만 골라 지운다(ReadStatus). 차량 라벨(LabelApp)이 아니라 차량으로 세지 않는다.
	LabelStatusRead = "orbit.loadtest.status-read"
	VolumePrefix    = "orbit-lt-"
	TimerPrefix     = "orbit-lt-timer-"
	NetworkPrefix   = "fleet-"
)

// 브리지 하나에는 포트를 1,024개까지만 붙일 수 있어, 네트워크 하나에 차량을
// 1,000대까지 두고 /22(주소 1,022개)를 준다.
const (
	VehiclesPerNetwork = 1000
	maxNetworks        = 64
)

// Images는 io에서 쓰는 보조 이미지다.
type Images struct {
	// Agent는 태그 없는 에이전트 이미지 이름이다(예: ghcr.io/orbit-cloud-labs/orbit-vehicle-agent).
	Agent string
	// DockerCLI는 볼륨 상태 파일 읽기와 유지 시간 타이머에 쓴다.
	DockerCLI string
	// Netshoot는 장애 주입(tc)에 쓴다.
	Netshoot string
}

// NetworkName은 i번째 차량 네트워크 이름이다.
func NetworkName(i int) string { return NetworkPrefix + strconv.Itoa(i) }

// NetworkSubnet은 i번째 차량 네트워크 대역이다(172.30.0.0/16 안의 /22).
func NetworkSubnet(i int) string { return fmt.Sprintf("172.30.%d.0/22", i*4) }

// Vehicle은 띄울 차량 하나다.
type Vehicle struct {
	ID      string
	Network string
	Mix     MixEntry
}

// PlanNetworks는 네트워크별 지금 차량 수(used)를 보고 새 차량 ids를 빈자리부터
// 채운다. 만들어야 할 네트워크 번호도 함께 반환한다.
func PlanNetworks(used map[int]int, count int) (assign []int, create []int, err error) {
	assign = make([]int, 0, count)
	for n := 0; n < maxNetworks && len(assign) < count; n++ {
		free := VehiclesPerNetwork - used[n]
		if free <= 0 {
			continue
		}
		if _, exists := used[n]; !exists {
			create = append(create, n)
		}
		for ; free > 0 && len(assign) < count; free-- {
			assign = append(assign, n)
		}
	}
	if len(assign) < count {
		return nil, nil, fmt.Errorf("차량 네트워크 %d개가 모두 찼다", maxNetworks)
	}
	return assign, create, nil
}

// CreateNetworkScript는 차량 네트워크를 만든다. 이미 있으면 그대로 둔다.
func CreateNetworkScript(i int) string {
	return fmt.Sprintf("docker network inspect %s >/dev/null 2>&1 || docker network create --driver bridge --subnet %s --label %s=1 %s >/dev/null\n",
		NetworkName(i), NetworkSubnet(i), LabelApp, NetworkName(i))
}

// RunOptions는 컨테이너를 만들 때 묶음 전체가 같이 쓰는 값이다.
type RunOptions struct {
	Batch        string
	Spec         Spec
	SpecJSON     string
	AnnotationID string
	Image        string
	EnvFile      string
	// AddHosts는 컨테이너 /etc/hosts에 넣을 "이름:IP"다. OTA 서버 이름을 넣어 두면
	// 체크인마다 Docker 내장 DNS(127.0.0.11)를 거치지 않는다.
	AddHosts []string
}

// CDNHost는 서버가 매니페스트로 주는 Edge 주소(https://cdn.orbit-labs.space/<지역>)의
// 이름이다. 다운로드마다 Docker 내장 DNS와 io 상위 DNS를 거치지 않게 OTA 이름과 함께 고정한다.
const CDNHost = "cdn.orbit-labs.space"

// OTAHostScript는 io env 파일의 OTA_SERVER_URL 호스트와 CDNHost를 io에서 한 번씩 풀어
// 이름마다 "<이름> <IPv4>" 한 줄을 찍는다. 못 푼 이름은 찍지 않는다. 수천 대가 체크인마다
// Docker 내장 DNS로 같은 이름을 물으면 dockerd가 바빠질 때 조회가 timeout 나고,
// agent는 등록 실패로 종료해 재시작을 반복한다(12/7 1,500대에서 231대).
// pinned(접속 주소 고정)가 있으면 이름을 풀지 않고 두 이름 모두 그 주소로 찍는다.
// 실제 차량처럼 fw 바깥 VIP로 들어가 fw의 주소 변환을 거치게 할 때 쓴다.
func OTAHostScript(envFile, pinned string) string {
	lookup := `ip=$(getent ahostsv4 "$n" | awk '{print $1; exit}')`
	if pinned != "" {
		lookup = "ip=" + remote.Quote(pinned)
	}
	return fmt.Sprintf(`u=$(sed -n 's/^OTA_SERVER_URL=//p' %s | tail -1); h=${u#*://}; h=${h%%%%/*}; h=${h%%%%:*}; `+
		`for n in $h %s; do %s; [ -n "$ip" ] && echo "$n $ip"; done; true`+"\n", remote.Quote(envFile), remote.Quote(CDNHost), lookup)
}

// ValidatePinnedAddress는 접속 주소 고정 값을 확인한다. 비어 있으면 고정하지 않는다는 뜻이라 통과한다.
func ValidatePinnedAddress(addr string) error {
	if addr == "" {
		return nil
	}
	if ip := net.ParseIP(addr); ip == nil || ip.To4() == nil {
		return fmt.Errorf("접속 주소 고정은 IPv4 주소여야 한다: %q", addr)
	}
	return nil
}

// RunScript는 차량 한 대의 볼륨과 컨테이너를 만드는 명령이다. 결과는
// "ok <ID>" 또는 "fail <ID> <이유>" 한 줄로 찍는다.
// pullTries는 이미지 받기를 다시 해 보는 횟수다. io의 DNS가 가끔 ghcr.io 조회에 실패한다
// (lookup ghcr.io on 127.0.0.53:53: server misbehaving).
const pullTries = 5

// PullScript는 띄우기 전에 이미지를 한 번 받는다. 실패하면 몇 번 다시 해 보고, 끝내 못 받으면
// 스크립트를 실패로 끝내 띄우기를 멈춘다. 차량마다 따로 받으면 동시에 수백 번 조회해 일부만
// 실패하므로, 차량 실행은 받아 둔 이미지만 쓴다(--pull never).
func PullScript(image string) string {
	return fmt.Sprintf(`i=0; until docker pull -q %[1]s >/dev/null 2>/tmp/orbit-lt-pull.err; do i=$((i+1)); if [ $i -ge %[2]d ]; then echo "이미지 %[1]s 받기 실패(%[2]d번): $(tail -1 /tmp/orbit-lt-pull.err)" >&2; exit 1; fi; sleep 3; done`+"\n",
		remote.Quote(image), pullTries)
}

func RunScript(v Vehicle, o RunOptions) string {
	q := remote.Quote
	vol := VolumePrefix + v.ID
	labels := []string{
		"--label", q(LabelApp + "=1"),
		"--label", q(LabelBatch + "=" + o.Batch),
	}
	var b strings.Builder
	fmt.Fprintf(&b, "docker volume create %s %s >/dev/null", strings.Join(labels, " "), q(vol))
	args := []string{
		"docker", "run", "-d", "--pull", "never", "--name", q(v.ID),
		strings.Join(labels, " "),
		"--label", q(LabelSpec + "=" + o.SpecJSON),
		"--label", q(LabelAnnotation + "=" + o.AnnotationID),
		"--label", q(LabelNetwork + "=" + v.Network),
		"--label", q(LabelModel + "=" + v.Mix.Model),
		"--label", q(LabelHWVersion + "=" + v.Mix.HWVersion),
		"--label", q(LabelRegion + "=" + v.Mix.Region),
		"--label", q(LabelFactory + "=" + v.Mix.Factory),
		"--network", q(v.Network),
		"--env-file", q(o.EnvFile),
	}
	for _, h := range o.AddHosts {
		args = append(args, "--add-host", q(h))
	}
	for _, kv := range agentEnv(v, o.Spec) {
		args = append(args, "-e", q(kv))
	}
	args = append(args,
		"--mount", q("type=volume,src="+vol+",dst=/data"),
		"--memory", q(strconv.Itoa(o.Spec.MemoryMB)+"m"),
		"--cpus", q(strconv.FormatFloat(o.Spec.CPUs, 'f', -1, 64)),
		"--restart", "on-failure",
		"--log-driver", "json-file", "--log-opt", "max-size=10m", "--log-opt", "max-file=3",
		q(o.Image),
	)
	fmt.Fprintf(&b, " && %s >/dev/null 2>/tmp/orbit-lt-err.$$ && echo ok %s || { echo fail %s $(tr '\\n' ' ' </tmp/orbit-lt-err.$$ 2>/dev/null); }; rm -f /tmp/orbit-lt-err.$$\n",
		strings.Join(args, " "), q(v.ID), q(v.ID))
	return b.String()
}

func agentEnv(v Vehicle, s Spec) []string {
	env := []string{
		"VEHICLE_ID=" + v.ID,
		"VEHICLE_MODEL=" + v.Mix.Model,
		"HW_VERSION=" + v.Mix.HWVersion,
		"REGION=" + v.Mix.Region,
		"FACTORY=" + v.Mix.Factory,
		"INITIAL_VERSION=" + s.InitialVersion,
		"CHECKIN_INTERVAL=" + strconv.Itoa(s.CheckInInterval),
		"DATA_DIR=/data",
	}
	if s.InstallDelaySeconds > 0 {
		env = append(env, "INSTALL_DELAY_SECONDS="+strconv.Itoa(s.InstallDelaySeconds))
	}
	mode := s.LocationMode
	fixed := len(env) + 1 // 고정 순서 값 + LOCATION_MODE
	if mode == "" {
		mode = LocationFixed
	}
	env = append(env, "LOCATION_MODE="+mode)
	lat, lon := s.Latitude, s.Longitude
	if lat == "" && lon == "" && mode != LocationRoute && mode != LocationRoam {
		// 위치를 비우면 차량마다 서울·대전·부산 근처로 나눠 지도와 Edge 선택에 보이게 한다.
		// route는 정해진 경로, roam은 차량 ID로 남한 안 무작위 지점에서 출발해 위치를 쓰지 않는다.
		lat, lon = SpreadLocation(v.ID)
	}
	for k, val := range map[string]string{
		"LATITUDE":         lat,
		"LONGITUDE":        lon,
		"WANDER_RADIUS_KM": s.WanderRadiusKM,
		"ROUTE_SPEED_KMH":  s.RouteSpeedKMH,
		"ROAM_SPEED_KMH":   s.RoamSpeedKMH,
	} {
		if val != "" {
			env = append(env, k+"="+val)
		}
	}
	// map 순회 순서와 상관없이 같은 명령이 나오게 위치 값만 정렬한다.
	sortTail(env, fixed)
	return env
}

func sortTail(s []string, from int) {
	tail := s[from:]
	for i := 1; i < len(tail); i++ {
		for j := i; j > 0 && tail[j] < tail[j-1]; j-- {
			tail[j], tail[j-1] = tail[j-1], tail[j]
		}
	}
}

// TimerScript는 유지 시간이 지나면 묶음을 멈추는 타이머 컨테이너를 띄운다.
// Mac 앱이 꺼져 있어도 io에서 멈추도록 타이머도 io에 둔다.
func TimerScript(batch string, seconds int, dockerCLI string) string {
	q := remote.Quote
	inner := fmt.Sprintf("sleep %d; docker ps -q --filter label=%s | xargs -r docker stop -t 10", seconds, LabelBatch+"="+batch)
	return fmt.Sprintf("docker run -d --rm --name %s --label %s --label %s -v /var/run/docker.sock:/var/run/docker.sock --entrypoint sh %s -c %s >/dev/null\n",
		q(TimerPrefix+batch), q(LabelApp+"=1"), q(LabelTimer+"="+batch), q(dockerCLI), q(inner))
}

func batchFilter(batch string) string {
	return remote.Quote("label=" + LabelBatch + "=" + batch)
}

// StopBatchScript는 묶음의 컨테이너를 멈추고 타이머를 지운다. 볼륨은 남긴다.
func StopBatchScript(batch string) string {
	return fmt.Sprintf("docker ps -q --filter %s | xargs -r docker stop -t 10 >/dev/null\ndocker rm -f %s >/dev/null 2>&1 || true\n",
		batchFilter(batch), remote.Quote(TimerPrefix+batch))
}

// StartBatchScript는 멈춘 묶음 컨테이너를 다시 켠다. 상태는 볼륨에서 이어진다.
func StartBatchScript(batch string) string {
	return fmt.Sprintf("docker ps -aq --filter %s --filter status=exited | xargs -r docker start >/dev/null\n", batchFilter(batch))
}

// DeleteTimerScript는 묶음의 자동 멈춤 타이머를 지운다. 없으면 그대로 둔다.
func DeleteTimerScript(batch string) string {
	return fmt.Sprintf("docker rm -f %s >/dev/null 2>&1 || true\n", remote.Quote(TimerPrefix+batch))
}

// DeleteBatchScript는 묶음의 타이머, 컨테이너, 볼륨을 지운다. 차량을 나눠 지운
// 뒤 남은 것(지우는 사이 생긴 컨테이너, 컨테이너 없는 볼륨)을 치우는 데 쓴다.
func DeleteBatchScript(batch string) string {
	return fmt.Sprintf("docker rm -f %s >/dev/null 2>&1 || true\ndocker ps -aq --filter %s | xargs -r docker rm -f >/dev/null\ndocker volume ls -q --filter %s | xargs -r docker volume rm >/dev/null\n",
		remote.Quote(TimerPrefix+batch), batchFilter(batch), batchFilter(batch))
}

// BatchVehiclesScript는 묶음 차량 ID(컨테이너 이름)를 한 줄에 하나씩 쓴다.
// 타이머 컨테이너는 묶음 라벨이 없어 빠진다.
func BatchVehiclesScript(batch string) string {
	return fmt.Sprintf("docker ps -a --filter %s --format '{{.Names}}'\n", batchFilter(batch))
}

// VehiclesScript는 고른 차량에 같은 명령(stop, start, rm -f)을 건다. 지우기면
// 볼륨도 지운다.
func VehiclesScript(action string, ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	quoted := quoteAll(ids)
	switch action {
	case "stop":
		return "docker stop -t 10 " + quoted + " >/dev/null\n"
	case "start":
		return "docker start " + quoted + " >/dev/null\n"
	case "delete":
		vols := make([]string, len(ids))
		for i, id := range ids {
			vols[i] = VolumePrefix + id
		}
		return "docker rm -f " + quoted + " >/dev/null\ndocker volume rm " + quoteAll(vols) + " >/dev/null\n"
	}
	return ""
}

func quoteAll(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = remote.Quote(s)
	}
	return strings.Join(q, " ")
}

// 현황 스크립트 출력은 #로 시작하는 구획으로 나뉜다.
const (
	sectionContainers = "#containers"
	sectionRestarts   = "#restarts"
	sectionStates     = "#states"
	sectionNetworks   = "#networks"
	sectionTargets    = "#targets"
	sectionHost       = "#host"
	sectionScenario   = "#scenario"
	sectionClients    = "#clients"
	sectionRefresh    = "#refresh"
)

// PhaseCheckScript는 1분 부하, 코어 수, 묶음의 재시작 중 컨테이너 수를
// "<부하> <코어> <재시작>"으로 찍는다. 단계 사이에 쓰며, 현황(StatusScript)보다 훨씬 가볍다.
func PhaseCheckScript(batch string) string {
	return fmt.Sprintf("echo $(cut -d' ' -f1 /proc/loadavg) $(nproc) $(docker ps -q --filter %s --filter status=restarting | wc -l)\n", batchFilter(batch))
}

// readTemp는 CPU 패키지 온도를 "temp <밀리도> <위험 밀리도>"로 찍는다. Intel
// coretemp의 "Package id 0"을 먼저 보고, 없으면 x86_pkg_temp 열 영역을 본다
// (위험 온도 0 = 모름). 둘 다 없으면 아무것도 찍지 않는다.
const readTemp = `t=$(for h in /sys/class/hwmon/hwmon*; do [ "$(cat "$h/name" 2>/dev/null)" = coretemp ] || continue; for l in "$h"/temp*_label; do [ "$(cat "$l" 2>/dev/null)" = "Package id 0" ] || continue; b=${l%_label}; echo "temp $(cat "${b}_input") $(cat "${b}_crit" 2>/dev/null || echo 0)"; done; done | head -1); ` +
	`[ -n "$t" ] || t=$(for z in /sys/class/thermal/thermal_zone*; do [ "$(cat "$z/type" 2>/dev/null)" = x86_pkg_temp ] && echo "temp $(cat "$z/temp") 0"; done | head -1); ` +
	`[ -z "$t" ] || echo "$t"`

// readWiredNICs는 켜진 유선 NIC마다 "nic <이름> <받은 바이트> <보낸 바이트> <속도 Mbps>"를
// 찍는다. 실제 장치(device 링크)가 있고 무선(wireless, phy80211)이 아닌 것만 센다.
// 그래서 USB 무선, tailscale0, docker0·br-·veth 같은 가상 장치는 빠진다. 가상
// 장치까지 더하면 같은 바이트를 두 번 세고, 무선을 더하면 유선 1Gbps 기준이 틀린다.
// 속도를 못 읽으면(링크 끊김 등) 0이다.
const readWiredNICs = `for d in /sys/class/net/*; do n=${d##*/}; [ -e "$d/device" ] || continue; { [ -d "$d/wireless" ] || [ -e "$d/phy80211" ]; } && continue; [ "$(cat "$d/operstate" 2>/dev/null)" = up ] || continue; ` +
	`echo "nic $n $(cat "$d/statistics/rx_bytes") $(cat "$d/statistics/tx_bytes") $(cat "$d/speed" 2>/dev/null || echo 0)"; done`

// 현황은 조각(part)으로 나눠 읽는다. 화면마다 필요한 조각만 읽고, 나머지는 앱이
// 마지막으로 읽은 내용을 그대로 쓴다(App.StatusFor). 가장 무거운 것은 상태 파일을
// 모으는 보조 컨테이너(PartStates)라, 그게 필요 없는 화면에서는 io 부담이 크게 준다.
const (
	// PartVehicles는 컨테이너 목록(차량 ID·묶음·라벨·실행 여부)이다.
	PartVehicles = "vehicles"
	// PartStates는 재시작 수, 차량 상태 파일, 묶음 목표 대수다.
	PartStates = "states"
	// PartOnlineStates는 PartStates와 같은 구역이지만 재시작 수·상태 파일은 켜진 차량(running·restarting)
	// 것만 읽는다. 멈춘 묶음의 볼륨까지 읽지 않아 io 디스크 읽기가 준다. 꺼진 차량은 상태가 비어 보이므로,
	// 켜진 차량만 보는 시나리오 실행기가 쓴다. PartStates와 함께 넘기면 PartStates만 읽는다. AllParts에는 들지 않는다.
	PartOnlineStates = "onlineStates"
	// PartNetworks는 차량 네트워크 목록이다.
	PartNetworks = "networks"
	// PartScenario는 io에 올라온 시나리오 진행 상태다.
	PartScenario = "scenario"
	// PartIO는 io 자원, 접속한 앱, 새로고침 주기 지정이다. 파일 몇 개라 늘 읽는다.
	PartIO = "io"
)

// AllParts는 현황 전체다.
var AllParts = []string{PartVehicles, PartStates, PartNetworks, PartScenario, PartIO}

// partOrder는 스크립트에 조각을 찍는 차례다.
var partOrder = []string{PartVehicles, PartStates, PartOnlineStates, PartNetworks, PartScenario, PartIO}

// PartSections는 조각마다 찍는 구역 머리다. 캐시를 조각 단위로 바꿀 때 쓴다.
var PartSections = map[string][]string{
	PartVehicles:     {sectionContainers},
	PartStates:       {sectionRestarts, sectionStates, sectionTargets},
	PartOnlineStates: {sectionRestarts, sectionStates, sectionTargets},
	PartNetworks:     {sectionNetworks},
	PartScenario:     {sectionScenario},
	PartIO:           {sectionClients, sectionRefresh, sectionHost},
}

// StatusPartsScript는 parts에 든 조각만 읽는다. 상태 파일은 볼륨 폴더를 읽기 전용으로
// 붙인 보조 컨테이너 하나로 모아 읽는다. 차량마다 docker cp를 부르면 1,000대에 수십 초가 걸린다.
// 보조 컨테이너에는 LabelStatusRead=readID를 붙인다. 보통 ReadStatus로 부른다.
func StatusPartsScript(dockerCLI string, parts []string, readID string) string {
	want := map[string]bool{}
	for _, p := range parts {
		want[p] = true
	}
	if want[PartStates] {
		delete(want, PartOnlineStates) // 같은 구역을 두 번 찍지 않는다
	}
	lines := []string{`root=$(docker info -f '{{.DockerRootDir}}')`}
	for _, p := range partOrder {
		if want[p] {
			lines = append(lines, partLines(p, dockerCLI, readID)...)
		}
	}
	return strings.Join(append(lines, ""), "\n")
}

// usesStatusReader는 parts를 읽을 때 상태 파일 보조 컨테이너를 띄우는지다.
func usesStatusReader(parts []string) bool {
	return slices.Contains(parts, PartStates) || slices.Contains(parts, PartOnlineStates)
}

// readerSweepGap은 끊긴 읽기의 보조 컨테이너를 두 번째로 지우기 전에 기다리는 초다.
const readerSweepGap = 10

// removeStatusReaderScript는 readID 읽기가 띄운 상태 파일 보조 컨테이너를 지운다. docker run을 죽였을 때
// dockerd가 아직 처리하던 만들기 요청은 첫 번째 지우기 뒤에 끝나 컨테이너가 생길 수 있어, 조금 뒤 한 번 더 지운다.
// 두 번째는 io에서 따로 돌려 부르는 쪽(틱, 앱 현황 잠금)이 기다리지 않게 한다.
func removeStatusReaderScript(readID string) string {
	sweep := fmt.Sprintf("docker ps -aq --filter %s | xargs -r docker rm -f >/dev/null", remote.Quote("label="+LabelStatusRead+"="+readID))
	later := fmt.Sprintf("sleep %d; %s", readerSweepGap, sweep)
	return fmt.Sprintf("%s\nnohup sh -c %s >/dev/null 2>&1 &\n", sweep, remote.Quote(later))
}

func partLines(part, dockerCLI, readID string) []string {
	q := remote.Quote
	switch part {
	case PartVehicles:
		return []string{
			"echo '" + sectionContainers + "'",
			fmt.Sprintf(`docker ps -a --filter %s --format '{{.Names}}\t{{.State}}\t{{.Label "%s"}}\t{{.Label "%s"}}\t{{.Label "%s"}}\t{{.Label "%s"}}\t{{.Label "%s"}}\t{{.Label "%s"}}\t{{.Label "%s"}}'`,
				q("label="+LabelApp+"=1"), LabelBatch, LabelNetwork, LabelAnnotation, LabelModel, LabelHWVersion, LabelRegion, LabelFactory),
		}
	case PartStates, PartOnlineStates:
		// 상태 파일마다 "<ID>\t<수정 시각(유닉스 초)>\t<JSON>" 한 줄을 찍는다. 수정 시각은 상태가 바뀐 때다.
		// 전체는 볼륨 폴더를 모두 돈다. 켜진 차량만이면 그 ID를 보조 컨테이너 표준 입력으로 넘겨 그 볼륨만 읽는다
		// (볼륨 이름은 VolumePrefix+ID). docker ps는 같은 status 필터를 여럿 주면 그중 하나에 맞는 것을 고른다.
		status, feed, stdin := "", "", ""
		loop := `for d in /v/` + VolumePrefix + `*/_data; do n=${d#/v/` + VolumePrefix + `}; n=${n%/_data}; `
		if part == PartOnlineStates {
			status = " --filter status=running --filter status=restarting"
			feed = fmt.Sprintf(`docker ps --filter %s%s --format '{{.Names}}' | `, q("label="+LabelApp+"=1"), status)
			stdin = " -i"
			loop = `while read -r n; do d=/v/` + VolumePrefix + `$n/_data; `
		}
		printState := `[ -f "$d/state.json" ] || continue; printf '%s\t%s\t' "$n" "$(stat -c %Y "$d/state.json")"; tr -d '\n' < "$d/state.json"; echo; done`
		return []string{
			"echo '" + sectionRestarts + "'",
			fmt.Sprintf(`docker ps -aq --filter %s --filter %s%s | xargs -r docker inspect --format '{{.Name}} {{.RestartCount}} {{.State.StartedAt}}'`,
				q("label="+LabelApp+"=1"), q("label="+LabelBatch), status),
			"echo '" + sectionStates + "'",
			fmt.Sprintf(`%sdocker run --rm --label %s -v "$root/volumes:/v:ro"%s --entrypoint sh %s -c %s`,
				feed, q(LabelStatusRead+"="+readID), stdin, q(dockerCLI), q(loop+printState)),
			"echo '" + sectionTargets + "'",
			// 묶음마다 띄우기 값(spec 라벨) 하나만 찍는다. 목표 대수(count)를 읽어 히트맵 칸 수로 쓴다.
			fmt.Sprintf(`docker ps -a --filter %s --format '{{.Label "%s"}}\t{{.Label "%s"}}' | awk -F '\t' '$1 != "" && !seen[$1]++'`,
				q("label="+LabelApp+"=1"), LabelBatch, LabelSpec),
		}
	case PartNetworks:
		return []string{
			"echo '" + sectionNetworks + "'",
			fmt.Sprintf(`docker network ls --filter %s --format '{{.Name}}'`, q("label="+LabelApp+"=1")),
		}
	case PartScenario:
		return []string{
			"echo '" + sectionScenario + "'",
			// 시나리오를 실행 중인 앱이 올린 진행 상태. "<수정 시각(유닉스 초)>\t<JSON 한 줄>"이다.
			`f="$HOME/` + SharedScenarioFile + `"; [ -f "$f" ] && printf '%s\t' "$(stat -c %Y "$f")" && tr -d '\n' < "$f" && echo`,
		}
	case PartIO:
		return []string{
			"echo '" + sectionClients + "'",
			// io에 붙어 있는 앱마다 하나. 줄 형식은 #scenario와 같다.
			`for f in "$HOME/` + ClientsDir + `"/*.json; do [ -f "$f" ] && printf '%s\t' "$(stat -c %Y "$f")" && tr -d '\n' < "$f" && echo; done`,
			"echo '" + sectionRefresh + "'",
			`f="$HOME/` + RefreshRuleFile + `"; [ -f "$f" ] && tr -d '\n' < "$f" && echo`,
			"echo '" + sectionHost + "'",
			"cat /proc/loadavg",
			"nproc",
			"grep -E '^(MemTotal|MemAvailable):' /proc/meminfo",
			`df -P -B1 "$root" | tail -1`,
			readWiredNICs,
			readTemp,
			"date +%s",
		}
	}
	return nil
}

// LogsFollowScript는 차량 한 대의 로그를 따라 읽는다. 시각은 에이전트가 로그에 적는다.
func LogsFollowScript(id string, tail int) string {
	return fmt.Sprintf("docker logs -f --tail %d %s 2>&1\n", tail, remote.Quote(id))
}

// logExportMark는 로그 뽑기 출력에서 차량이 바뀌는 줄의 머리다. 로그 본문에 나올 수 없게 제어 문자로 시작한다.
const logExportMark = "\x1eORBIT-LOG "

// ExportLogsScript는 차량들의 로그 전체를 찍는다. 차량마다
// logExportMark+ID 한 줄 뒤에 그 차량 로그가 온다. since가 비어 있으면 처음부터다.
func ExportLogsScript(ids []string, since string) string {
	sinceArg := ""
	if since != "" {
		sinceArg = "--since " + remote.Quote(since) + " "
	}
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "printf '%%s%%s\\n' %s %s; docker logs %s%s 2>&1\n",
			remote.Quote(logExportMark), remote.Quote(id), sinceArg, remote.Quote(id))
	}
	return b.String()
}

// SplitExportedLogs는 ExportLogsScript 출력을 차량별 줄 목록으로 나눈다. 순서는 ids를 따른다.
func SplitExportedLogs(out string) (order []string, logs map[string][]string) {
	logs = map[string][]string{}
	cur := ""
	for _, line := range strings.Split(out, "\n") {
		if id, ok := strings.CutPrefix(line, logExportMark); ok {
			cur = id
			if _, seen := logs[cur]; !seen {
				order = append(order, cur)
				logs[cur] = []string{}
			}
			continue
		}
		if cur != "" && line != "" {
			logs[cur] = append(logs[cur], line)
		}
	}
	return order, logs
}

// BatchLogScript는 묶음 차량들의 로그에서 pattern에 맞는 줄을 "<ID>\t<줄>"로
// 모은다. since가 비어 있으면 전체를, batch가 비면 모든 묶음을 읽는다.
func BatchLogScript(batch, pattern, since string) string {
	sinceArg := ""
	if since != "" {
		sinceArg = "--since " + remote.Quote(since) + " "
	}
	filter := batchFilter(batch)
	if batch == "" { // 묶음을 안 고르면 앱이 띄운 차량 전부다
		filter = remote.Quote("label=" + LabelApp + "=1")
	}
	return fmt.Sprintf(`docker ps -a --filter %s --format '{{.Names}}' | while read -r n; do docker logs %s"$n" 2>&1 | grep -E %s | sed "s|^|$n\t|"; done`+"\n",
		filter, sinceArg, remote.Quote(pattern))
}

// SharedScenarioFile은 io 계정 홈 아래에서 시나리오 진행 상태를 나누는 파일이다.
// 시나리오를 실행 중인 앱이 진행이 바뀔 때마다 쓰고, 다른 앱은 현황과 함께 읽는다.
const SharedScenarioFile = ".orbit-loadtest/scenario.json"

// ShareScenarioScript는 진행 상태 JSON(한 줄)을 io에 쓴다. 임시 파일에 쓰고 바꿔
// 읽는 쪽이 반쯤 쓴 파일을 보지 않게 한다.
func ShareScenarioScript(doc []byte) string {
	const eof = "ORBIT_SCENARIO_EOF"
	return fmt.Sprintf("f=\"$HOME/%s\"\nmkdir -p \"$(dirname \"$f\")\"\ncat > \"$f.tmp\" <<'%s'\n%s\n%s\nmv \"$f.tmp\" \"$f\"\n",
		SharedScenarioFile, eof, strings.ReplaceAll(string(doc), "\n", " "), eof)
}

// ReadSharedScenarioScript는 io의 시나리오 진행 상태를 sectionScenario 형식으로 찍는다.
func ReadSharedScenarioScript() string {
	return "echo '" + sectionScenario + "'\n" +
		`f="$HOME/` + SharedScenarioFile + `"; [ -f "$f" ] && printf '%s\t' "$(stat -c %Y "$f")" && tr -d '\n' < "$f" && echo` + "\n"
}

// ClientsDir는 io 계정 홈 아래에서 앱마다 살아 있음을 알리는 파일을 두는 폴더다.
// 앱이 30초마다 자기 파일을 쓰고, 현황을 읽을 때 모두 읽어 지금 붙어 있는 앱을 보인다.
const ClientsDir = ".orbit-loadtest/clients"

// clientFileName은 앱 이름(계정@컴퓨터)을 파일 이름에 쓸 수 있는 글자만 남긴다.
func clientFileName(owner string) string {
	b := []byte(owner)
	for i, c := range b {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' || c == '@'
		if !ok {
			b[i] = '_'
		}
	}
	return string(b) + ".json"
}

// HeartbeatScript는 이 앱의 상태 JSON(한 줄)을 io에 쓴다. 하루 넘게 안 바뀐 다른 앱
// 파일은 지운다(꺼진 앱).
func HeartbeatScript(owner string, doc []byte) string {
	const eof = "ORBIT_CLIENT_EOF"
	return fmt.Sprintf("d=\"$HOME/%s\"\nmkdir -p \"$d\"\nf=\"$d/%s\"\ncat > \"$f.tmp\" <<'%s'\n%s\n%s\nmv \"$f.tmp\" \"$f\"\nfind \"$d\" -name '*.json' -mmin +1440 -delete 2>/dev/null || true\n",
		ClientsDir, clientFileName(owner), eof, strings.ReplaceAll(string(doc), "\n", " "), eof)
}

// LeaveScript는 앱을 끌 때 자기 파일을 지운다.
func LeaveScript(owner string) string {
	return fmt.Sprintf("rm -f \"$HOME/%s/%s\"\n", ClientsDir, clientFileName(owner))
}
