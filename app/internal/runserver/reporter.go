package runserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/panelshot"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/redact"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

// 작업 폴더(보고서 폴더)에 남기는 결과 파일 이름이다. 폴더 이름이 작업 ID(RUN_ID)다.
const (
	// ReportFile·ReportCSVFile은 결과 요약(io 차량 기준)과 차량별 기록이다.
	ReportFile    = "report.md"
	ReportCSVFile = "report.csv"
	// RangeFile은 회차 구간의 구간 리포트(지표·로그)다. Grafana 토큰이 없으면 남기지 않는다.
	RangeFile = "range.md"
	// VerdictFile·VerdictJSONFile은 합격 기준 판정·시험 조건·유실 대조·장애 기록지다.
	VerdictFile     = "verdict.md"
	VerdictJSONFile = "verdict.json"
	// FaultsFile·FaultsCSVFile은 장애 기록지 표(구간 안에 넣은 인프라 장애)다. 넣은 장애가 없으면 남기지 않는다.
	FaultsFile    = "faults.md"
	FaultsCSVFile = "faults.csv"
)

// 구간 리포트에 적는 Grafana annotation 태그다. 앱(pin.go, launch_record.go)과 같다.
const (
	launchTag = "loadtest-launch"
	// annotationLimit은 태그마다 읽는 annotation 수다(앱 annotationListLimit과 같다).
	annotationLimit = 200
	// launchLookback은 구간 시작 전 띄우기 기록을 얼마나 거슬러 볼지다(앱과 같다).
	launchLookback = 24 * time.Hour
)

// shotsTimeout은 기록지 패널 사진을 모두 받는 데 쓰는 시간이다. 보고서 제한 시간(reportTimeout) 안에서
// 판정 파일을 남길 시간을 남긴다. 넘으면 남은 사진은 받지 못한 이유와 함께 목록에만 남는다.
const shotsTimeout = 4 * time.Minute

// ReportGrafana는 구간 리포트·측정에 쓰는 Grafana 조회다. grafana.Client가 채운다.
type ReportGrafana interface {
	rangereport.Source
	List(ctx context.Context, tag string, limit int) ([]grafana.Item, error)
}

// Reporter는 회차가 끝나면 보고서 파일을 만들고 판정 요약을 알린다.
type Reporter struct {
	Fleet ReportFleet
	// Grafana가 nil이면 구간 리포트를 남기지 않고 지표 항목은 재지 못함이다.
	Grafana    ReportGrafana
	GrafanaURL string
	// Shots는 기록지 패널 사진을 받는다(grafana.Client). nil이면 사진과 사진 목록을 남기지 않는다.
	Shots panelshot.Renderer
	// Stats가 nil이면 유실 건수는 재지 못함이다.
	Stats    runreport.StatsReader
	Criteria runreport.Criteria
	// AgentImage는 태그 없는 차량 에이전트 이미지다. 묶음을 띄운 태그를 붙여 시험 조건에 적는다.
	AgentImage string
	// Access는 차량이 OTA 서버·CDN에 붙는 경로다(접속 주소 고정 여부).
	Access string
	// Dir은 작업 폴더의 부모(실행 서버 -data)다. 알림에 보고서 위치로 적는다.
	Dir string
	// Faults는 from~to에 넣은 인프라 장애 기록지다((*faultrun.Manager).Sheet). nil이면 장애 기록지 없이
	// 복구 시간을 알림으로 잰다.
	Faults func(from, to time.Time) []runreport.FaultRecord
	// Notify는 판정 요약을 보낸다(Discord). nil이면 보내지 않는다.
	Notify func(ctx context.Context, text string) error
	// Now가 nil이면 time.Now다.
	Now func() time.Time
}

// Write는 작업 하나의 보고서 파일을 모두 만들어 write로 남긴다. 구간은 실행 시작부터 end까지다.
// 지표·통계 조회가 실패하면 그 항목만 재지 못함으로 남긴다.
func (p *Reporter) Write(ctx context.Context, job runqueue.Job, st scenario.State, end time.Time, write func(name string, data []byte) error) (runreport.Report, error) {
	return p.write(ctx, job, st, end, nil, write)
}

// write는 보고서를 만든다. prev가 있으면(다시 만들기) io·OTA 서버에서 읽는 부분(차량 수·묶음, 결과 요약,
// 유실 대조)은 다시 읽지 않고 prev 값을 그대로 쓴다. 회차 뒤 묶음을 지우거나 캠페인을 지우면 그 값이
// 지금 상태로 바뀌어 처음 결과를 잃기 때문이다. 지표(Grafana)에서 읽는 부분만 다시 만든다.
func (p *Reporter) write(ctx context.Context, job runqueue.Job, st scenario.State, end time.Time, prev *runreport.Report, write func(name string, data []byte) error) (runreport.Report, error) {
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	from := st.StartedAt
	if from.IsZero() {
		from = job.StartedAt
	}
	rep := runreport.Report{
		RunID: job.ID, Title: scenarioTitle(st),
		Range:    rangereport.Range{Text: fmt.Sprintf("회차 %d %s", job.ID, scenarioTitle(st)), From: from, To: end},
		Location: filepath.Join(p.Dir, strconv.FormatInt(job.ID, 10)), Generated: now,
		Canceled:   job.Status == runqueue.StatusCanceled,
		Conditions: runreport.Conditions{ScenarioFile: st.File, Access: p.Access},
	}
	files := map[string]string{}
	if p.Faults != nil {
		rep.Faults = p.Faults(rep.Range.From, rep.Range.To)
	}
	if len(rep.Faults) > 0 {
		csv, err := runreport.FaultSheetCSV(rep.Faults, now.Location())
		if err != nil {
			return runreport.Report{}, err
		}
		files[FaultsCSVFile] = csv
		files[FaultsFile] = fmt.Sprintf("# 회차 %d 장애 기록지: %s\n\n", job.ID, rep.Title) + runreport.FaultSheetMarkdown(rep.Faults, now.Location())
	}
	var lost runreport.Value
	if prev != nil {
		rep.Conditions.Vehicles, rep.Conditions.Batches, rep.Loss = prev.Conditions.Vehicles, prev.Conditions.Batches, prev.Loss
		lost = runreport.Value{Err: "처음 보고서에 유실 값 없음"}
		for _, c := range prev.Verdict.Checks {
			if c.Metric == runreport.MetricLost {
				lost = c.Value
			}
		}
	} else {
		var err error
		if lost, err = p.readIO(ctx, st, now, &rep, files); err != nil {
			return runreport.Report{}, err
		}
	}

	var m runreport.Measurements
	if p.Grafana != nil {
		var pins, launches []rangereport.Pin
		if list, err := p.Grafana.List(ctx, pinTag, annotationLimit); err == nil {
			pins = pinsIn(list, rep.Range.From, rep.Range.To)
		}
		if list, err := p.Grafana.List(ctx, launchTag, annotationLimit); err == nil {
			launches = pinsIn(list, rep.Range.From.Add(-launchLookback), rep.Range.To)
		}
		rep.Conditions.Launches = launches
		files[RangeFile] = rangereport.Build(ctx, p.Grafana, rep.Range, pins, launches, p.GrafanaURL, now)
		m = runreport.Measure(ctx, p.Grafana, rep.Range, rep.Faults)
		if server, edge, err := runreport.Images(ctx, p.Grafana, rep.Range); err != nil {
			rep.Conditions.ImagesErr = err.Error()
		} else {
			rep.Conditions.ServerImages, rep.Conditions.EdgeImages = server, edge
		}
	} else {
		// 유실 건수는 아래에서 덮어쓴다.
		m = runreport.Measurements{}
		for _, metric := range runreport.Metrics {
			m[metric] = runreport.Value{Err: "Grafana 토큰 없음"}
		}
		rep.Conditions.ImagesErr = "Grafana 토큰 없음"
	}
	if p.Shots != nil {
		// 사진(PNG)은 가림 필터를 거치지 않고 바로 남긴다(패널 범례는 VM·클러스터·파드 이름이다). 받지 못한
		// 사진은 사진 목록에 이유가 남는다. 사진이 늦어도 판정 파일·알림이 밀리지 않게 시간을 따로 정한다.
		sctx, cancel := context.WithTimeout(ctx, shotsTimeout)
		shots := panelshot.Take(sctx, p.Shots, panelshot.Plan(job.ID, rep.Range.From, rep.Range.To, rep.Faults), write)
		cancel()
		files[panelshot.Index] = panelshot.Markdown(job.ID, shots, p.GrafanaURL)
	}
	m[runreport.MetricLost] = lost
	rep.Verdict = runreport.Judge(p.Criteria, m)
	rep.Files = []string{VerdictFile, VerdictJSONFile}
	for _, name := range []string{RangeFile, FaultsFile, FaultsCSVFile, panelshot.Index} {
		if _, ok := files[name]; ok {
			rep.Files = append(rep.Files, name)
		}
	}
	rep.Files = append(rep.Files, ReportFile, ReportCSVFile)
	files[VerdictFile] = rep.Markdown()
	js, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return rep, err
	}
	files[VerdictJSONFile] = string(js)

	// 보고서는 분석 계정(Claude)에게도 넘기므로 비밀값을 가리고 사설 IP를 VM 이름으로 바꿔 남긴다.
	// 다시 만들 때 io 기준 파일(report.md·report.csv)은 files에 없어 처음 것을 그대로 둔다.
	f := redact.Default()
	for _, name := range rep.Files {
		data, ok := files[name]
		if !ok {
			continue
		}
		if err := write(name, []byte(f.String(data))); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// readIO는 io 차량 현황·업데이트 기록과 캠페인 통계를 읽어 결과 요약 파일, 시험 조건의 차량 수·묶음,
// 유실 대조를 채우고 유실 건수를 돌려준다.
func (p *Reporter) readIO(ctx context.Context, st scenario.State, now time.Time, rep *runreport.Report, files map[string]string) (runreport.Value, error) {
	snap, err := p.Fleet.Status(ctx)
	if err != nil {
		return runreport.Value{}, err
	}
	lines, err := p.Fleet.BatchFlowLogs(ctx, "")
	if err != nil {
		return runreport.Value{}, err
	}
	updates := scenarioUpdates(lines, st)
	md, csv, err := scenarioReport(snap, updates, st, p.GrafanaURL, now)
	if err != nil {
		return runreport.Value{}, err
	}
	files[ReportFile], files[ReportCSVFile] = md, csv
	for _, b := range snap.Batches {
		rep.Conditions.Vehicles += b.Total
		bc := runreport.BatchCondition{Name: b.Name, Vehicles: b.Total}
		if spec, err := p.Fleet.BatchSpec(ctx, b.Name); err == nil && spec.AgentVersion != "" {
			bc.AgentImage = p.AgentImage + ":" + spec.AgentVersion
		}
		rep.Conditions.Batches = append(rep.Conditions.Batches, bc)
	}
	if p.Stats == nil {
		return runreport.Value{Err: "OTA 토큰 없음"}, nil
	}
	var lost runreport.Value
	rep.Loss, lost = runreport.CountLoss(ctx, p.Stats, updates, st.CampaignIDs())
	return lost, nil
}

// Send는 판정 요약을 알린다. Notify가 없으면 아무것도 하지 않는다.
// 바깥(Discord)으로 나가는 글이라 보고서와 같은 가림 필터를 거친다.
func (p *Reporter) Send(ctx context.Context, rep runreport.Report) error {
	if p.Notify == nil {
		return nil
	}
	return p.Notify(ctx, redact.Default().String(rep.Summary()))
}

// ErrJobNotFinished는 끝나지 않은 작업의 보고서를 다시 만들려 할 때다.
var ErrJobNotFinished = errors.New("끝나지 않은 작업은 보고서를 다시 만들 수 없습니다")

// ErrNoState는 시작 전에 끝나 실행 상태가 없는 작업의 보고서를 만들려 할 때다.
var ErrNoState = errors.New("실행 상태가 없는 작업(시작 전에 끝남)은 보고서를 만들 수 없습니다")

// Rebuild는 끝난 작업의 보고서를 같은 작업 ID(RUN_ID)로 다시 만들어 덮어쓴다. 구간은 실행 시작부터
// 작업이 끝난 시각까지라 처음 만들 때와 거의 같다. 처음 보고서(verdict.json)가 있으면 io·OTA 서버에서
// 읽은 부분(결과 요약, 차량 수·묶음, 유실 대조)은 그대로 두고 지표로 재는 부분만 다시 만든다.
// 처음 보고서가 없으면(보고서를 못 남긴 작업) 모두 지금 상태로 만든다. 알림은 보내지 않는다.
func (p *Reporter) Rebuild(ctx context.Context, q *runqueue.Queue, id int64) (runreport.Report, error) {
	job, err := q.Job(id)
	if err != nil {
		return runreport.Report{}, err
	}
	if !job.Finished() {
		return runreport.Report{}, ErrJobNotFinished
	}
	raw, err := q.State(id)
	if errors.Is(err, runqueue.ErrNotFound) {
		return runreport.Report{}, ErrNoState
	}
	if err != nil {
		return runreport.Report{}, err
	}
	var st scenario.State
	if err := json.Unmarshal(raw, &st); err != nil {
		return runreport.Report{}, fmt.Errorf("실행 상태 읽기 실패: %w", err)
	}
	var prev *runreport.Report
	switch b, err := q.File(id, VerdictJSONFile); {
	case err == nil:
		prev = &runreport.Report{}
		if err := json.Unmarshal(b, prev); err != nil {
			return runreport.Report{}, fmt.Errorf("처음 보고서(%s) 읽기 실패: %w", VerdictJSONFile, err)
		}
	case !errors.Is(err, runqueue.ErrNotFound):
		return runreport.Report{}, err
	}
	return p.write(ctx, job, st, job.EndedAt, prev, func(name string, data []byte) error { return q.WriteFile(id, name, data) })
}

// pinsIn은 from~to 안에 찍힌 annotation을 시각 순으로 고른다(목록은 최근 것부터다).
func pinsIn(list []grafana.Item, from, to time.Time) []rangereport.Pin {
	var out []rangereport.Pin
	for i := len(list) - 1; i >= 0; i-- {
		t := time.UnixMilli(list[i].Time)
		if !t.Before(from) && !t.After(to) {
			out = append(out, rangereport.Pin{Text: list[i].Text, At: t})
		}
	}
	return out
}
