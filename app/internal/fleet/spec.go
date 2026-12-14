// Package fleet은 io에서 차량 에이전트 컨테이너 묶음을 띄우고, 멈추고, 지우고,
// 현황을 읽는다. 차량 한 대는 컨테이너 하나이고, 상태는 차량마다 따로 둔
// Docker 볼륨에 남는다.
package fleet

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 차량 ID는 mmdd-차수-제목-번호다(예: 1207-1-LoadTest-0001). 에이전트는
// VEHICLE_ID로 ^[A-Za-z0-9-]{1,64}$만 받으므로 제목은 영문과 숫자만 쓴다.
var (
	titlePattern     = regexp.MustCompile(`^[A-Za-z0-9]{1,24}$`)
	versionPattern   = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,63}$`)
	agentTagPattern  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,127}$`)
	maxVehicleIDSize = 64
)

// 위치 모드는 에이전트 LOCATION_MODE 값이다.
const (
	LocationFixed  = "fixed"
	LocationWander = "wander"
	LocationRoute  = "route"
	LocationRoam   = "roam"
)

// MixEntry는 차량 속성 조합 하나와 그 비율이다. 캠페인 대상 조건(차종·HW·
// 지역·공장)에 맞는 차량 수를 비율로 정한다.
type MixEntry struct {
	Model     string `json:"model"`
	HWVersion string `json:"hwVersion"`
	Region    string `json:"region"`
	Factory   string `json:"factory"`
	Percent   int    `json:"percent"`
}

// MaxPhases는 띄우기를 나눌 수 있는 최대 단계 수다.
const MaxPhases = 20

// Spec은 묶음 하나를 띄우는 부하 값이다.
// MaxInstallDelaySeconds는 설치 시간 상한이다. 시험 한 번이 끝나지 않을 만큼 길게 잡지 않게 막는다.
const MaxInstallDelaySeconds = 3600

type Spec struct {
	Title           string     `json:"title"`
	Count           int        `json:"count"`
	AgentVersion    string     `json:"agentVersion"`
	Mix             []MixEntry `json:"mix"`
	InitialVersion  string     `json:"initialVersion"`
	CheckInInterval int        `json:"checkInInterval"`
	LocationMode    string     `json:"locationMode"`
	Latitude        string     `json:"latitude"`
	Longitude       string     `json:"longitude"`
	WanderRadiusKM  string     `json:"wanderRadiusKm"`
	RouteSpeedKMH   string     `json:"routeSpeedKmh"`
	RoamSpeedKMH    string     `json:"roamSpeedKmh"`
	RatePerSecond   int        `json:"ratePerSecond"`
	// Phases는 띄우기를 나눌 단계 수다. 0과 1은 나누지 않는다.
	Phases int `json:"phases"`
	// PhaseLoadPercent는 다음 단계를 시작하는 io CPU 부하(1분, 코어당 %)다.
	// 0이면 기다리지 않고 바로 다음 단계를 띄운다.
	PhaseLoadPercent int     `json:"phaseLoadPercent"`
	DurationMinutes  int     `json:"durationMinutes"`
	MemoryMB         int     `json:"memoryMb"`
	CPUs             float64 `json:"cpus"`
	// InstallDelaySeconds는 에이전트 INSTALL_DELAY_SECONDS(설치에 걸리는 시간)다. 0이면 넘기지 않는다.
	// 에이전트 1.4.0부터 읽고, 그보다 낮은 버전은 무시한다.
	InstallDelaySeconds int `json:"installDelaySeconds,omitempty"`
}

// Validate는 Spec이 에이전트와 Docker에 넘길 수 있는 값인지 확인한다.
func (s Spec) Validate() error {
	if !titlePattern.MatchString(s.Title) {
		return fmt.Errorf("제목은 영문과 숫자만, 1~24자로 쓴다: %q", s.Title)
	}
	if s.Count <= 0 {
		return fmt.Errorf("대수는 1 이상이어야 한다")
	}
	if !agentTagPattern.MatchString(s.AgentVersion) {
		return fmt.Errorf("agent 버전 태그가 올바르지 않다: %q", s.AgentVersion)
	}
	if !versionPattern.MatchString(s.InitialVersion) {
		return fmt.Errorf("시작 버전이 올바르지 않다: %q", s.InitialVersion)
	}
	if s.CheckInInterval <= 0 {
		return fmt.Errorf("체크인 주기는 1초 이상이어야 한다")
	}
	if s.RatePerSecond <= 0 {
		return fmt.Errorf("띄우는 속도는 초당 1대 이상이어야 한다")
	}
	if s.Phases < 0 || s.Phases > MaxPhases {
		return fmt.Errorf("단계는 1~%d이어야 한다", MaxPhases)
	}
	if s.PhaseLoadPercent < 0 || s.PhaseLoadPercent > 100 {
		return fmt.Errorf("다음 단계 CPU 부하 기준은 0~100%%이어야 한다")
	}
	if s.DurationMinutes < 0 {
		return fmt.Errorf("유지 시간은 0(끝없음) 이상이어야 한다")
	}
	if s.MemoryMB < 16 {
		return fmt.Errorf("메모리 상한은 16MB 이상이어야 한다")
	}
	if s.InstallDelaySeconds < 0 || s.InstallDelaySeconds > MaxInstallDelaySeconds {
		return fmt.Errorf("설치 시간은 0~%d초이어야 한다", MaxInstallDelaySeconds)
	}
	if s.CPUs <= 0 {
		return fmt.Errorf("CPU 상한은 0보다 커야 한다")
	}
	if err := validateMix(s.Mix); err != nil {
		return err
	}
	return s.validateLocation()
}

func validateMix(mix []MixEntry) error {
	if len(mix) == 0 {
		return fmt.Errorf("차량 분포를 하나 이상 넣는다")
	}
	total := 0
	for i, m := range mix {
		for name, v := range map[string]string{"차종": m.Model, "HW": m.HWVersion, "지역": m.Region, "공장": m.Factory} {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("분포 %d번의 %s가 비어 있다", i+1, name)
			}
		}
		if m.Percent <= 0 {
			return fmt.Errorf("분포 %d번의 비율은 1 이상이어야 한다", i+1)
		}
		total += m.Percent
	}
	if total != 100 {
		return fmt.Errorf("분포 비율의 합이 100이어야 한다(지금 %d)", total)
	}
	return nil
}

func (s Spec) validateLocation() error {
	switch s.LocationMode {
	case "", LocationFixed:
		if (s.Latitude == "") != (s.Longitude == "") {
			return fmt.Errorf("위도와 경도는 함께 넣는다")
		}
	case LocationWander:
		if (s.Latitude == "") != (s.Longitude == "") {
			return fmt.Errorf("위도와 경도는 함께 넣는다")
		}
	case LocationRoute, LocationRoam:
	default:
		return fmt.Errorf("위치 모드는 fixed, wander, route, roam 중 하나다: %q", s.LocationMode)
	}
	for name, v := range map[string]string{"위도": s.Latitude, "경도": s.Longitude, "wander 반경": s.WanderRadiusKM, "route 속도": s.RouteSpeedKMH, "roam 속도": s.RoamSpeedKMH} {
		if v == "" {
			continue
		}
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return fmt.Errorf("%s가 숫자가 아니다: %q", name, v)
		}
	}
	return nil
}

// BatchName은 묶음 이름 mmdd-차수-제목을 만든다. 날짜는 KST 기준이다.
func BatchName(now time.Time, seq int, title string) string {
	return fmt.Sprintf("%s-%d-%s", DatePrefix(now), seq, title)
}

// DatePrefix는 KST 기준 mmdd를 반환한다.
func DatePrefix(now time.Time) string {
	return now.In(kst).Format("0102")
}

var kst = time.FixedZone("KST", 9*60*60)

// NextSeq는 이미 있는 묶음 이름들을 보고 오늘 날짜의 다음 차수를 반환한다.
func NextSeq(existing []string, datePrefix string) int {
	max := 0
	for _, b := range existing {
		parts := strings.SplitN(b, "-", 3)
		if len(parts) < 3 || parts[0] != datePrefix {
			continue
		}
		if n, err := strconv.Atoi(parts[1]); err == nil && n > max {
			max = n
		}
	}
	return max + 1
}

// VehicleIDs는 묶음 안 차량 ID를 만든다. 번호는 4자리이고, 대수가 9999를
// 넘으면 자리 수를 늘린다.
func VehicleIDs(batch string, count int) ([]string, error) {
	width := len(strconv.Itoa(count))
	if width < 4 {
		width = 4
	}
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("%s-%0*d", batch, width, i+1)
	}
	if len(ids[len(ids)-1]) > maxVehicleIDSize {
		return nil, fmt.Errorf("차량 ID가 %d자를 넘는다: %s (제목을 줄인다)", maxVehicleIDSize, ids[len(ids)-1])
	}
	return ids, nil
}

// AssignMix는 count대를 mix 비율대로 나눈다. 반올림으로 생긴 나머지는 소수점
// 이하가 큰 항목부터 한 대씩 더한다(최대 나머지 방식). 반환값의 i번째는 i번째
// 차량이 쓸 분포 항목의 인덱스다.
func AssignMix(mix []MixEntry, count int) []int {
	counts := make([]int, len(mix))
	type rem struct {
		idx  int
		frac int
	}
	rems := make([]rem, len(mix))
	assigned := 0
	for i, m := range mix {
		exact := count * m.Percent
		counts[i] = exact / 100
		rems[i] = rem{idx: i, frac: exact % 100}
		assigned += counts[i]
	}
	for left := count - assigned; left > 0; left-- {
		best := 0
		for j := range rems {
			if rems[j].frac > rems[best].frac {
				best = j
			}
		}
		counts[rems[best].idx]++
		rems[best].frac = -1
	}
	// 띄우는 속도 때문에 앞 차량부터 켜지므로, 한 조합이 몰리지 않게 각 항목을
	// 자기 몫 안에서 고르게 펼쳐 섞는다.
	type slot struct {
		idx int
		pos float64
	}
	slots := make([]slot, 0, count)
	for i, c := range counts {
		for k := range c {
			slots = append(slots, slot{idx: i, pos: (float64(k) + 0.5) / float64(c)})
		}
	}
	sort.SliceStable(slots, func(a, b int) bool { return slots[a].pos < slots[b].pos })
	out := make([]int, len(slots))
	for i, sl := range slots {
		out[i] = sl.idx
	}
	return out
}
