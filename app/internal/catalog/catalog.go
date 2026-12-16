package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FileVersion은 목록 파일 형식 버전이다.
const FileVersion = 1

// ItemKind는 항목 갈래다.
type ItemKind string

const (
	KindScenario ItemKind = "scenario"
	KindFleet    ItemKind = "fleet"
	KindFault    ItemKind = "fault"
)

// Status는 항목 상태다.
type Status string

const (
	// StatusNew는 추가 직후다. 계획은 차량 수와 장애 길이를 줄여 한 번 실행한다.
	StatusNew Status = "new"
	// StatusVerified는 신규 실행이 사람 호출 없이 끝난 항목이다.
	StatusVerified Status = "verified"
	// StatusDisabled는 사람이 껐거나 신규 실행에서 사람을 부른 항목이다. 계획에 쓸 수 없다.
	StatusDisabled Status = "disabled"
)

// Label은 알림·화면에 쓰는 이름이다.
func (s Status) Label() string {
	switch s {
	case StatusNew:
		return "신규"
	case StatusVerified:
		return "검증됨"
	case StatusDisabled:
		return "사용 안 함"
	}
	return string(s)
}

// Author는 항목을 만든 쪽이다.
type Author string

const (
	AuthorHuman  Author = "human"
	AuthorClaude Author = "claude"
)

// Range는 값 범위다. 계획은 이 안에서 값을 고른다.
type Range struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// 시점 기준이다.
const (
	// AtStart는 시나리오(장애면 회차) 시작 뒤 N분이다.
	AtStart = "start"
	// AtProgress는 단계 진행 N%다.
	AtProgress = "progress"
)

// Timing은 동작을 넣는 시점이다. From이 AtStart면 분, AtProgress면 %다.
type Timing struct {
	From string `json:"from"`
	Range
}

// Step은 부품 하나를 쓰는 동작이다. 시나리오 장애 항목(#101)도 이 형식을 쓴다.
type Step struct {
	Part string `json:"part"`
	// Targets는 인프라 장애가 고를 수 있는 대상이다. 계획은 이 가운데 MaxTargets개까지 함께 내린다.
	Targets    []string `json:"targets,omitempty"`
	MaxTargets int      `json:"maxTargets,omitempty"`
	// Values는 부품 값의 범위다(값 이름은 Part.Params).
	Values map[string]Range `json:"values,omitempty"`
	At     *Timing          `json:"at,omitempty"`
	// Recovery는 장애의 복구 짝이다. 코드의 짝(Part.Recovery)과 같아야 한다.
	Recovery string `json:"recovery,omitempty"`
}

// FleetModel은 차량 묶음 안의 차종 하나다.
type FleetModel struct {
	Model string `json:"model"`
	Count int    `json:"count"`
}

// Fleet은 차량 묶음이다.
type Fleet struct {
	Models []FleetModel `json:"models"`
}

// Total은 묶음의 차량 수다.
func (f Fleet) Total() int {
	n := 0
	for _, m := range f.Models {
		n += m.Count
	}
	return n
}

// ModelNames는 묶음의 차종 이름이다.
func (f Fleet) ModelNames() []string {
	names := make([]string, 0, len(f.Models))
	for _, m := range f.Models {
		names = append(names, m.Model)
	}
	return names
}

// Scenario는 시나리오 항목이다. 쓰는 차량 묶음을 항목 ID로 가리킨다.
type Scenario struct {
	Type  string `json:"type"`
	Fleet string `json:"fleet"`
	Steps []Step `json:"steps,omitempty"`
}

// Definition은 항목의 내용이다. 같은 내용이면 같은 항목으로 본다.
type Definition struct {
	Kind     ItemKind  `json:"kind"`
	Scenario *Scenario `json:"scenario,omitempty"`
	Fleet    *Fleet    `json:"fleet,omitempty"`
	// Fault는 장애 하나다. 한 회차의 장애는 하나라서 항목도 장애를 하나만 담는다.
	Fault *Step `json:"fault,omitempty"`
}

// Item은 목록 항목 하나다.
type Item struct {
	ID string `json:"id"`
	Definition
	Status  Status    `json:"status"`
	Author  Author    `json:"author"`
	Reason  string    `json:"reason"`
	AddedAt time.Time `json:"addedAt"`
	// StatusNote는 마지막 상태 변경 이유다.
	StatusNote      string    `json:"statusNote,omitempty"`
	StatusChangedAt time.Time `json:"statusChangedAt,omitzero"`
}

// Catalog는 목록 파일 하나다.
type Catalog struct {
	Version int    `json:"version"`
	Items   []Item `json:"items"`
}

//go:embed seed.json
var seed []byte

// Seed는 첫 항목(사람이 만든 시나리오 5종, 차량 묶음 2개, 인프라 장애 종류)이다.
// 실행 서버는 목록 파일이 없을 때 이것으로 시작한다.
func Seed() (*Catalog, error) {
	return decode(seed, "seed.json")
}

// Load는 목록 파일을 읽는다.
func Load(path string) (*Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return decode(b, path)
}

func decode(b []byte, name string) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: 목록 파일 형식이 아닙니다: %w", name, err)
	}
	if c.Version > FileVersion {
		return nil, fmt.Errorf("%s: 더 새 형식입니다(형식 %d)", name, c.Version)
	}
	c.Version = FileVersion
	// 읽은 목록은 늘 올바르다고 보고 쓰게, 손으로 고친 파일의 잘못은 여기서 막는다.
	if p := c.Validate(); len(p) > 0 {
		return nil, fmt.Errorf("%s: 목록이 올바르지 않습니다: %s", name, strings.Join(p, "; "))
	}
	return &c, nil
}

// Save는 목록 파일로 쓴다. 같은 폴더의 임시 파일에 쓴 뒤 바꿔 넣어, 쓰다 멈춰도 앞 내용이 남는다.
func (c *Catalog) Save(path string) error {
	c.Version = FileVersion
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Find는 ID로 항목을 찾는다.
func (c *Catalog) Find(id string) (*Item, bool) {
	for i := range c.Items {
		if c.Items[i].ID == id {
			return &c.Items[i], true
		}
	}
	return nil, false
}

func (c *Catalog) lookup(id string) (*Item, error) {
	if it, ok := c.Find(id); ok {
		return it, nil
	}
	return nil, fmt.Errorf("목록에 없는 항목 %s", id)
}

// Usable은 계획이 쓸 수 있는 항목을 돌려준다. 없거나 `사용 안 함`이면 오류다.
// 시나리오는 쓰는 차량 묶음도 볼 수 있어야 한다.
func (c *Catalog) Usable(id string) (Item, error) {
	it, err := c.lookup(id)
	if err != nil {
		return Item{}, err
	}
	if it.Status == StatusDisabled {
		return Item{}, fmt.Errorf("항목 %s는 %s입니다", id, it.Status.Label())
	}
	if it.Kind == KindScenario && it.Scenario != nil {
		// 차량 묶음은 다른 항목을 가리키지 않으므로 다시 부르지 않고 한 단계만 본다.
		// 읽은 뒤 메모리에서 바뀐 목록도 끝없이 돌지 않게 종류까지 본다.
		f, ok := c.Find(it.Scenario.Fleet)
		switch {
		case !ok || f.Kind != KindFleet:
			return Item{}, fmt.Errorf("항목 %s의 차량 묶음: 목록에 없는 차량 묶음 %s", id, it.Scenario.Fleet)
		case f.Status == StatusDisabled:
			return Item{}, fmt.Errorf("항목 %s의 차량 묶음: 항목 %s는 %s입니다", id, f.ID, f.Status.Label())
		}
	}
	return *it, nil
}

// Validate는 목록 전체를 검사한다. 문제를 모두 모아 돌려준다. 안전 한도는 보지 않는다
// (사람이 쓴 항목은 사람이 정한 값이라서다). 추가 요청은 Check가 한도까지 본다.
func (c *Catalog) Validate() []string {
	var p []string
	seen := map[string]bool{}
	for _, it := range c.Items {
		if seen[it.ID] {
			p = append(p, fmt.Sprintf("항목 ID %s가 두 번 있습니다", it.ID))
		}
		seen[it.ID] = true
		switch it.Status {
		case StatusNew, StatusVerified, StatusDisabled:
		default:
			p = append(p, fmt.Sprintf("%s: 모르는 상태 %q", it.ID, it.Status))
		}
		switch it.Author {
		case AuthorHuman, AuthorClaude:
		default:
			p = append(p, fmt.Sprintf("%s: 모르는 작성자 %q", it.ID, it.Author))
		}
		for _, q := range c.checkDefinition(it.ID, it.Definition) {
			p = append(p, it.ID+": "+q)
		}
	}
	return p
}
