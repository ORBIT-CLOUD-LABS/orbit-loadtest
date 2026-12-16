package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Request는 Claude가 요청 폴더에 쓰는 목록 추가 요청이다. 상태·작성자·시각은 실행 서버가 채우므로
// 요청에 적으면 형식 오류다. 복구 목록도 이 요청으로 바꿀 수 없다.
type Request struct {
	ID string `json:"id"`
	Definition
	Reason string `json:"reason"`
}

// ParseRequest는 요청 파일 내용을 읽는다. 모르는 필드가 있으면 거부한다.
func ParseRequest(r io.Reader) (Request, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var req Request
	if err := dec.Decode(&req); err != nil {
		return Request{}, fmt.Errorf("요청 파일 형식이 아닙니다: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Request{}, errors.New("요청 파일 형식이 아닙니다: JSON 값 뒤에 내용이 더 있습니다")
	}
	return req, nil
}

// LoadRequest는 요청 파일을 읽는다.
func LoadRequest(path string) (Request, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Request{}, err
	}
	req, err := ParseRequest(bytes.NewReader(b))
	if err != nil {
		return Request{}, fmt.Errorf("%s: %w", path, err)
	}
	return req, nil
}

// Config는 추가 검사 설정이다. 값은 기준 시험을 돌려 본 뒤 정하므로(#105) 코드에 두지 않는다.
type Config struct {
	// MaxAddsPerDay는 Claude가 하루에 더할 수 있는 항목 수다. 0이면 받지 않는다.
	MaxAddsPerDay int
	// Limits는 값 이름(Param.Name)별 안전 한도(최댓값)다. 차량 묶음의 차량 수는 ParamVehicles로 본다.
	// 요청이 쓰는 값에 한도가 없으면 거부한다.
	Limits map[string]float64
	// Location은 "하루"를 나누는 시간대다. nil이면 time.Local이다.
	Location *time.Location
}

// Check는 요청이 목록에 들어갈 수 있는지 보고, 문제를 모두 모아 돌려준다.
func (c *Catalog) Check(req Request, cfg Config, now time.Time) []string {
	var p []string
	if strings.TrimSpace(req.Reason) == "" {
		p = append(p, "추가하는 이유가 없습니다")
	}
	if _, ok := c.Find(req.ID); ok {
		p = append(p, fmt.Sprintf("항목 ID %s가 이미 있습니다", req.ID))
	}
	def := c.checkDefinition(req.ID, req.Definition)
	p = append(p, def...)
	if len(def) == 0 {
		p = append(p, checkLimits(req.Definition, cfg.Limits)...)
		if same, ok := c.sameAs(req.Definition); ok {
			p = append(p, fmt.Sprintf("이미 있는 항목 %s와 같습니다", same))
		}
	}
	if n := c.addedOn(now, cfg.Location); n >= cfg.MaxAddsPerDay {
		p = append(p, fmt.Sprintf("오늘 추가 상한(%d개)에 닿았습니다", cfg.MaxAddsPerDay))
	}
	return p
}

// Add는 요청을 검사해 통과하면 `신규`로 목록에 넣는다. 결과를 알림에 쓸 Event로 돌려준다.
// 거부하면 목록은 그대로다. 파일로 쓰는 것은 부른 쪽(Save)이 한다.
func (c *Catalog) Add(req Request, cfg Config, now time.Time) Event {
	if p := c.Check(req, cfg, now); len(p) > 0 {
		return Event{Kind: EventRejected, ItemID: req.ID, Reason: req.Reason, Problems: p, At: now}
	}
	c.Items = append(c.Items, Item{
		ID: req.ID, Definition: req.Definition,
		Status: StatusNew, Author: AuthorClaude, Reason: req.Reason, AddedAt: now,
	})
	return Event{Kind: EventAdded, ItemID: req.ID, Reason: req.Reason, At: now}
}

func checkLimits(d Definition, limits map[string]float64) []string {
	var p []string
	check := func(where, name string, hi float64) {
		lim, ok := limits[name]
		switch {
		case !ok:
			p = append(p, fmt.Sprintf("%s: 값 %s의 안전 한도가 정해지지 않았습니다", where, name))
		case hi > lim:
			p = append(p, fmt.Sprintf("%s: 값 %s 최대 %g가 안전 한도 %g를 넘습니다", where, name, hi, lim))
		}
	}
	steps := func(where string, st Step) {
		for _, name := range slices.Sorted(maps.Keys(st.Values)) {
			check(where, name, st.Values[name].Max)
		}
	}
	switch {
	case d.Fleet != nil:
		check("차량 묶음", ParamVehicles, float64(d.Fleet.Total()))
	case d.Scenario != nil:
		for i, st := range d.Scenario.Steps {
			steps(fmt.Sprintf("단계 %d", i+1), st)
		}
	case d.Fault != nil:
		steps("장애", *d.Fault)
		if d.Fault.MaxTargets > 0 {
			check("장애", ParamMaxTargets, float64(d.Fault.MaxTargets))
		}
	}
	return p
}

// sameAs는 내용이 같은 항목 ID를 찾는다. 대상 순서는 따지지 않는다.
func (c *Catalog) sameAs(d Definition) (string, bool) {
	want := normalize(d)
	for _, it := range c.Items {
		if reflect.DeepEqual(normalize(it.Definition), want) {
			return it.ID, true
		}
	}
	return "", false
}

func normalize(d Definition) Definition {
	step := func(st Step) Step {
		if len(st.Targets) == 0 {
			st.Targets = nil
		} else {
			st.Targets = slices.Sorted(slices.Values(st.Targets))
		}
		if len(st.Values) == 0 {
			st.Values = nil
		}
		return st
	}
	if d.Scenario != nil {
		s := *d.Scenario
		s.Steps = nil
		for _, st := range d.Scenario.Steps {
			s.Steps = append(s.Steps, step(st))
		}
		d.Scenario = &s
	}
	if d.Fleet != nil {
		f := *d.Fleet
		f.Models = slices.Clone(f.Models)
		slices.SortFunc(f.Models, func(a, b FleetModel) int { return strings.Compare(a.Model, b.Model) })
		d.Fleet = &f
	}
	if d.Fault != nil {
		st := step(*d.Fault)
		d.Fault = &st
	}
	return d
}

// addedOn은 now와 같은 날 Claude가 더한 항목 수다.
func (c *Catalog) addedOn(now time.Time, loc *time.Location) int {
	if loc == nil {
		loc = time.Local
	}
	y, m, d := now.In(loc).Date()
	n := 0
	for _, it := range c.Items {
		if it.Author != AuthorClaude {
			continue
		}
		if yy, mm, dd := it.AddedAt.In(loc).Date(); yy == y && mm == m && dd == d {
			n++
		}
	}
	return n
}
