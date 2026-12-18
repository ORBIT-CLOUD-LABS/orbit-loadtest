// Package fleetlayout은 상시 시험 차량 묶음(목록의 fleet 항목)을 io에 어떻게 띄울지 정한다.
//
// 목록(catalog)은 묶음의 차종과 차종별 대수만 담는다. 이 패키지는 차종 안에서 HW 버전·공장·
// 시작 버전을 어떻게 섞을지와 띄우기 설정(에이전트 버전, 체크인 주기 등)을 구성 파일로 받아,
// 차량 묶음 하나를 io 묶음(fleet.Spec) 여러 개로 바꾼다. 계획 검사(#109)는 같은 구성으로
// 대상 조건에 맞는 차량 수를 센다. 묶음을 켜고 끄는 일은 실행 서버(#105)가 한다.
package fleetlayout

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// FileVersion은 구성 파일 형식 버전이다.
const FileVersion = 1

// Layout은 구성 파일 하나다. HW 버전·공장·시작 버전 값은 아직 정하지 않았으므로(#109)
// 코드에 두지 않고 실행 서버가 파일로 받는다.
type Layout struct {
	Version int     `json:"version"`
	Fleets  []Fleet `json:"fleets"`
}

// Fleet은 목록의 차량 묶음 항목 하나를 띄우는 방법이다.
type Fleet struct {
	// ID는 목록의 차량 묶음 항목 ID다.
	ID string `json:"id"`
	// Title은 io 묶음 이름의 제목 앞부분이다. 시작 버전마다 io 묶음을 하나씩 만들고
	// 뒤에 번호를 붙인다(Title1, Title2 …).
	Title string `json:"title"`
	// Region은 모든 차량의 지역이다(12/16 결정: KR).
	Region string  `json:"region"`
	Models []Model `json:"models"`
	Launch Launch  `json:"launch"`
}

// Model은 차종 하나 안에서 섞을 값이다. 차종의 대수는 목록에서 가져오고,
// HW 버전 × 공장 × 시작 버전 조합마다 같은 수로 나눈다.
type Model struct {
	Model           string   `json:"model"`
	HWVersions      []string `json:"hwVersions"`
	Factories       []string `json:"factories"`
	InitialVersions []string `json:"initialVersions"`
}

// Launch는 io 묶음을 띄우는 설정이다. 뜻은 fleet.Spec의 같은 이름 필드와 같다.
// 위치는 위도·경도 없이 띄운다. 위치 모드는 fixed(비우면 이것, 도시마다 퍼뜨림)와
// roam(남한 안 무작위 지점에서 출발해 돌아다님)만 받는다. 어느 묶음을 roam으로 띄울지는 실험 조건으로 정한다.
type Launch struct {
	AgentVersion        string  `json:"agentVersion"`
	CheckInInterval     int     `json:"checkInInterval"`
	LocationMode        string  `json:"locationMode,omitempty"`
	RoamSpeedKMH        string  `json:"roamSpeedKmh,omitempty"`
	RatePerSecond       int     `json:"ratePerSecond"`
	Phases              int     `json:"phases,omitempty"`
	PhaseLoadPercent    int     `json:"phaseLoadPercent,omitempty"`
	MemoryMB            int     `json:"memoryMb"`
	CPUs                float64 `json:"cpus"`
	InstallDelaySeconds int     `json:"installDelaySeconds,omitempty"`
}

// validate는 띄우기 설정 중 목록과 상관없이 볼 수 있는 값을 검사한다.
func (l Launch) validate() error {
	switch l.LocationMode {
	case "", fleet.LocationFixed:
		if l.RoamSpeedKMH != "" {
			return errors.New("roam 속도는 위치 모드가 roam일 때만 넣습니다")
		}
	case fleet.LocationRoam:
	default:
		return fmt.Errorf("위치 모드는 fixed, roam 중 하나입니다: %q", l.LocationMode)
	}
	if l.RoamSpeedKMH == "" {
		return nil
	}
	// 실행 중 묶음을 띄울 때가 아니라 구성 파일을 읽을 때 거부한다.
	if v, err := strconv.ParseFloat(l.RoamSpeedKMH, 64); err != nil || !(v > 0) || math.IsInf(v, 0) {
		return fmt.Errorf("roam 속도는 0보다 큰 숫자입니다: %q", l.RoamSpeedKMH)
	}
	return nil
}

// Group은 같은 속성을 가진 차량 묶음이다.
type Group struct {
	Model          string
	HWVersion      string
	Factory        string
	Region         string
	InitialVersion string
	Count          int
}

// Parse는 구성 파일 내용을 읽는다. 모르는 필드가 있으면 거부한다.
func Parse(r io.Reader) (*Layout, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var l Layout
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("차량 묶음 구성 파일 형식이 아닙니다: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("차량 묶음 구성 파일 형식이 아닙니다: JSON 값 뒤에 내용이 더 있습니다")
	}
	if l.Version > FileVersion {
		return nil, fmt.Errorf("더 새 형식입니다(형식 %d)", l.Version)
	}
	for _, f := range l.Fleets {
		if err := f.Launch.validate(); err != nil {
			return nil, fmt.Errorf("차량 묶음 %s: %w", f.ID, err)
		}
	}
	return &l, nil
}

// Load는 구성 파일을 읽는다.
func Load(path string) (*Layout, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	l, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

// Find는 차량 묶음 항목 ID로 구성을 찾는다.
func (l *Layout) Find(id string) (Fleet, bool) {
	for _, f := range l.Fleets {
		if f.ID == id {
			return f, true
		}
	}
	return Fleet{}, false
}

// Validate는 구성이 목록의 차량 묶음 항목과 맞는지 본다. 목록에 있는 차량 묶음은 모두 구성이
// 있어야 하고, 차종이 같아야 하며, 차종 대수가 조합 수로 나누어떨어져야 한다.
func (l *Layout) Validate(c *catalog.Catalog) []string {
	var p []string
	seen := map[string]bool{}
	for _, f := range l.Fleets {
		if seen[f.ID] {
			p = append(p, fmt.Sprintf("차량 묶음 %s의 구성이 두 번 있습니다", f.ID))
		}
		seen[f.ID] = true
		it, ok := c.Find(f.ID)
		if !ok || it.Kind != catalog.KindFleet || it.Fleet == nil {
			p = append(p, fmt.Sprintf("목록에 없는 차량 묶음 %s", f.ID))
			continue
		}
		for _, q := range f.Validate(*it.Fleet) {
			p = append(p, f.ID+": "+q)
		}
	}
	for _, it := range c.Items {
		if it.Kind == catalog.KindFleet && !seen[it.ID] {
			p = append(p, fmt.Sprintf("차량 묶음 %s의 구성이 없습니다", it.ID))
		}
	}
	return p
}

// Validate는 묶음 구성 하나가 목록 항목 cf와 맞는지 본다.
func (f Fleet) Validate(cf catalog.Fleet) []string {
	var p []string
	if strings.TrimSpace(f.Region) == "" {
		p = append(p, "지역이 없습니다")
	}
	counts := map[string]int{}
	for _, m := range cf.Models {
		counts[m.Model] = m.Count
	}
	seen := map[string]bool{}
	for _, m := range f.Models {
		if seen[m.Model] {
			p = append(p, fmt.Sprintf("차종 %s가 두 번 있습니다", m.Model))
		}
		seen[m.Model] = true
		n, ok := counts[m.Model]
		if !ok {
			p = append(p, fmt.Sprintf("목록의 묶음에 없는 차종 %s", m.Model))
			continue
		}
		for name, vs := range map[string][]string{"HW 버전": m.HWVersions, "공장": m.Factories, "시작 버전": m.InitialVersions} {
			if len(vs) == 0 || slices.Contains(vs, "") {
				p = append(p, fmt.Sprintf("차종 %s의 %s 값이 비어 있습니다", m.Model, name))
			}
		}
		if k := m.combos(); k > 0 && n%k != 0 {
			p = append(p, fmt.Sprintf("차종 %s의 %d대가 조합 %d개로 나누어떨어지지 않습니다", m.Model, n, k))
		}
	}
	for _, m := range cf.Models {
		if !seen[m.Model] {
			p = append(p, fmt.Sprintf("차종 %s의 구성이 없습니다", m.Model))
		}
	}
	slices.Sort(p) // map 순회 순서와 상관없이 같은 결과
	return p
}

func (m Model) combos() int { return len(m.HWVersions) * len(m.Factories) * len(m.InitialVersions) }

// Groups는 묶음의 차량을 속성 조합별로 나눈다. 차종 대수는 목록 항목 cf에서 가져온다.
// 구성이 목록과 어긋나면(차종 빠짐, 나누어떨어지지 않음) 차량을 덜 세게 되므로 오류다.
func (f Fleet) Groups(cf catalog.Fleet) ([]Group, error) {
	if q := f.Validate(cf); len(q) > 0 {
		return nil, fmt.Errorf("차량 묶음 %s의 구성이 목록과 맞지 않습니다: %s", f.ID, strings.Join(q, "; "))
	}
	var out []Group
	for _, cm := range cf.Models {
		i := slices.IndexFunc(f.Models, func(m Model) bool { return m.Model == cm.Model })
		if i < 0 {
			continue
		}
		m := f.Models[i]
		each := cm.Count / m.combos()
		for _, v := range m.InitialVersions {
			for _, hw := range m.HWVersions {
				for _, fac := range m.Factories {
					out = append(out, Group{Model: m.Model, HWVersion: hw, Factory: fac, Region: f.Region, InitialVersion: v, Count: each})
				}
			}
		}
	}
	return out, nil
}
