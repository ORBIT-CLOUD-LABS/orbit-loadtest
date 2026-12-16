package scenario

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
)

// lateLimit은 묶음 시작이 정한 때보다 이만큼 넘게 늦으면 정한 때 대신 지금을 시작 시각으로 삼는 기준이다.
// 틱 주기(15초)만큼 늦는 것은 정한 때로 맞춰 간격이 밀리지 않게 하고, 앱을 닫았다 연 것처럼 많이 늦으면
// 지나간 묶음을 한꺼번에 시작하지 않고 지금부터 다시 간격을 센다.
const lateLimit = time.Minute

// SteadyState는 일정 부하 실행 상태다.
type SteadyState struct {
	// Section은 지금 구간이다(SectionRampUp, SectionHold, SectionRampDown, SectionDone).
	Section string `json:"section"`
	// Sections는 구간마다 시작·끝 시각이다. 첫 캠페인 시작(시작 지연 뒤)부터 센다.
	Sections []SectionSpan `json:"sections"`
	// NextAt은 다음 묶음 캠페인이 시작할 시각이다. 등록은 시작 지연만큼 앞서 한다.
	// 새 캠페인을 더 시작하지 않으면 비어 있다.
	NextAt   time.Time `json:"nextAt,omitzero"`
	Launches int       `json:"launches"`
	Planned  int       `json:"planned"`
	// Campaigns는 시작한 캠페인이다. 시작 순서대로다.
	Campaigns []SteadyCampaign `json:"campaigns"`
	PinsSent  []bool           `json:"pinsSent"`
	// 켜진 대상 차량 수, 꺼진 대상 차량 수, 받는 중(다운로드·설치) 차량 수다.
	Total    int `json:"total"`
	Off      int `json:"off"`
	Updating int `json:"updating"`
	// ByModel은 묶음(차종)마다 마지막으로 시작한 버전에 도달한 켜진 차량 수다.
	ByModel []ModelCount `json:"byModel"`
}

// SectionSpan은 구간 하나의 시각이다.
type SectionSpan struct {
	Name  string    `json:"name"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// SteadyCampaign은 일정 부하로 시작한 캠페인이다.
type SteadyCampaign struct {
	CampaignRef
	Version string    `json:"version"`
	StartAt time.Time `json:"startAt"`
}

func (st *SteadyState) clone() *SteadyState {
	c := *st
	c.Sections = slices.Clone(st.Sections)
	c.Campaigns = slices.Clone(st.Campaigns)
	c.PinsSent = slices.Clone(st.PinsSent)
	c.ByModel = slices.Clone(st.ByModel)
	return &c
}

// sectionPin은 구간 핀 하나다. 구간마다 시작·끝 두 개로 모두 여섯 개다.
type sectionPin struct {
	at   time.Time
	text string
}

func (st *SteadyState) pins() []sectionPin {
	var out []sectionPin
	for _, sp := range st.Sections {
		label := SectionLabels[sp.Name]
		out = append(out, sectionPin{sp.Start, "일정 부하 · " + label + " 시작"}, sectionPin{sp.End, "일정 부하 · " + label + " 끝"})
	}
	return out
}

// startSteady는 일정 부하를 시작한다. 첫 묶음 캠페인을 바로 등록한다. r.mu를 잡고 부른다.
func (r *Runner) startSteady(ctx context.Context, now time.Time) error {
	cfg := r.st.Scenario.Steady
	t0 := now.Add(time.Duration(r.st.Scenario.StartDelayMinutes) * time.Minute)
	up, hold := t0.Add(cfg.rampUp()), t0.Add(cfg.launchEnd())
	st := &SteadyState{
		Section: SectionRampUp, NextAt: t0, Planned: len(cfg.Plan()),
		Sections: []SectionSpan{
			{Name: SectionRampUp, Start: t0, End: up},
			{Name: SectionHold, Start: up, End: hold},
			{Name: SectionRampDown, Start: hold, End: hold.Add(cfg.rampDown())},
		},
	}
	st.PinsSent = make([]bool, len(st.pins()))
	r.st.Steady = st
	r.logf("일정 부하 · 간격 %d초 · 올리기 %d분 · 유지 %d분 · 내리기 %d분 · 캠페인 %d개 예정", cfg.IntervalSeconds, cfg.RampUpMinutes, cfg.HoldMinutes, cfg.RampDownMinutes, st.Planned)
	return r.launchSteady(ctx, now)
}

// launchSteady는 다음 묶음의 캠페인을 등록하고 다음 시작 시각을 정한다. 실패하면 다음 틱에 다시 한다.
func (r *Runner) launchSteady(ctx context.Context, now time.Time) error {
	s, st := r.st.Scenario, r.st.Steady
	cfg := s.Steady
	group, seq := st.Launches%len(s.Models), st.Launches/len(s.Models)
	if seq >= len(cfg.Versions) {
		st.NextAt = time.Time{}
		return fmt.Errorf("일정 부하 버전이 모자라 새 캠페인을 멈춤 · %d번째 버전 필요", seq+1)
	}
	startAt := st.NextAt
	if lead := time.Duration(s.StartDelayMinutes) * time.Minute; now.Add(lead).Sub(startAt) > lateLimit {
		startAt = now.Add(lead)
		r.logf("묶음 시작이 %s 늦어 지금부터 다시 셈", dur(startAt.Sub(st.NextAt)))
	}
	if !startAt.Before(st.Sections[1].End) {
		st.NextAt = time.Time{}
		return nil
	}
	client, err := r.deps.OTA()
	if err != nil {
		return err
	}
	m, version := s.Models[group], cfg.Versions[seq]
	art, err := findArtifact(ctx, client, m.Model, version)
	if err != nil {
		return err
	}
	name := s.CampaignName(seq+1, m.Model, version)
	id, err := client.RegisterCampaign(ctx, ota.NewCampaign{
		Name: name, ArtifactID: art.ArtifactID, TargetVersion: version,
		Target:  ota.Target{Model: m.Model, HWVersions: m.HWVersions, Regions: m.Regions, Factories: m.Factories},
		StartAt: startAt.UTC(), EndAt: startAt.Add(time.Duration(s.DurationMinutes) * time.Minute).UTC(),
	})
	if err != nil {
		return fmt.Errorf("%s 등록 실패: %w", name, err)
	}
	st.Campaigns = append(st.Campaigns, SteadyCampaign{CampaignRef: CampaignRef{ID: id, Model: m.Model, Name: name}, Version: version, StartAt: startAt})
	st.Launches++
	st.NextAt = startAt.Add(cfg.gap(startAt.Sub(st.Sections[0].Start)))
	if !st.NextAt.Before(st.Sections[1].End) {
		st.NextAt = time.Time{}
	}
	r.logf("묶음 %d(%s) %s 캠페인 등록 · %s 시작 · %d / %d", group+1, m.Model, version, startAt.Local().Format("15:04:05"), st.Launches, st.Planned)
	return nil
}

// tickSteady는 일정 부하의 진행을 세고, 구간 핀·자동 일시 중지·다음 묶음 시작을 처리한다. r.mu를 잡고 부른다.
func (r *Runner) tickSteady(ctx context.Context, snap fleet.Snapshot, now time.Time) {
	s, st := r.st.Scenario, r.st.Steady
	vs := vehiclesOf(s, snap)
	on := online(vs)
	st.Total, st.Off, st.Updating = len(on), len(vs)-len(on), countUpdating(on)
	st.ByModel = steadyByModel(s, st, on)
	r.watch(snap, vs, now, -1)
	if r.st.Paused {
		return
	}
	if sec := s.Steady.sectionAt(now.Sub(st.Sections[0].Start)); sec != st.Section {
		r.logf("구간 %s → %s · 받는 중 %d대", SectionLabels[st.Section], SectionLabels[sec], st.Updating)
		st.Section = sec
	}
	r.pinSections(ctx, now)
	if st.Section == SectionDone {
		// 캠페인 진행 시간은 보통 내리기 구간보다 길어, 그대로 두면 시험이 끝난 뒤에도 배포가 이어진다.
		// 시험 구간 밖의 부하가 남지 않게 아직 진행 중인 캠페인을 INACTIVE로 바꾸고 끝낸다.
		if err := r.setRunning(ctx, ota.StatusInactive); err != nil {
			r.st.Error = "남은 캠페인 끄기 실패: " + err.Error()
			r.logf("남은 캠페인 끄기 실패 · %s", err)
			return
		}
		r.st.Running, r.st.Finished = false, true
		r.logf("일정 부하 완료 · 캠페인 %d개 · 받는 중이던 %d대 남기고 캠페인 끔 · %s", st.Launches, st.Updating, dur(now.Sub(r.st.StartedAt)))
		return
	}
	r.autoPause(ctx, now, true)
	if r.st.Paused || st.NextAt.IsZero() {
		return
	}
	if lead := time.Duration(s.StartDelayMinutes) * time.Minute; now.Before(st.NextAt.Add(-lead)) {
		return
	}
	if err := r.launchSteady(ctx, now); err != nil {
		r.st.Error = err.Error()
		r.logf("묶음 시작 실패 · %s", err)
	}
}

// pinSections는 때가 된 구간 핀을 남긴다. 실패해도 다시 찍지 않고 기록에 남긴다.
func (r *Runner) pinSections(ctx context.Context, now time.Time) {
	st := r.st.Steady
	if r.deps.Pin == nil {
		return
	}
	for i, p := range st.pins() {
		if i >= len(st.PinsSent) || st.PinsSent[i] || now.Before(p.at) {
			continue
		}
		st.PinsSent[i] = true
		if err := r.deps.Pin(ctx, "POINT", p.text, p.at); err != nil {
			r.logf("구간 핀 실패 · %s", err)
			continue
		}
		r.logf("구간 핀 · %s", p.text)
	}
}

// steadyByModel은 묶음마다 마지막으로 시작한 버전에 도달한 켜진 차량 수다.
func steadyByModel(s Scenario, st *SteadyState, on []fleet.VehicleStatus) []ModelCount {
	latest := map[string]string{}
	for _, c := range st.Campaigns {
		latest[c.Model] = c.Version
	}
	idx := map[string]int{}
	out := make([]ModelCount, 0, len(s.Models))
	for _, m := range s.Models {
		idx[m.Model] = len(out)
		out = append(out, ModelCount{Model: m.Model})
	}
	for _, v := range on {
		mc := &out[idx[v.Model]]
		mc.Total++
		if want := latest[v.Model]; want != "" && CompareVersions(v.CurrentVersion, want) >= 0 {
			mc.Done++
		}
	}
	return out
}
