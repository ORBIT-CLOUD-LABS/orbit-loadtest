// Package panelshot은 회차 하나의 Grafana 패널 사진을 정하고 받아 보고서 폴더의 첨부 폴더에 남긴다.
//
// 어떤 패널을 어느 구간으로 받을지는 장애 검증 부하테스트 기록지 양식(analysis/record-template.md)의
// 사진 1~4와 원인 후보를 따른다. 분석 계정의 Claude는 사진을 받지 못하므로, 실행 서버가 받아 두고
// 사진 목록(Index)을 남기면 Claude가 기록지에서 그 파일을 가리킨다.
package panelshot

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// Dir은 보고서 폴더 안의 사진 폴더, Index는 그 안의 사진 목록 파일이다.
const (
	Dir   = "첨부"
	Index = Dir + "/shots.md"
)

// margin은 장애 구간 앞뒤로 더 보는 시간이다(양식: 주입 5분 전 ~ 복구 끝 5분 뒤).
const margin = 5 * time.Minute

// maxFailures는 연달아 이만큼 받지 못하면 남은 사진을 받지 않는 수다. 렌더러가 없거나 토큰 권한이 모자라면
// 모든 사진이 같은 이유로 실패하므로, 한 장마다 제한 시간을 기다리지 않는다.
const maxFailures = 2

// Panel은 대시보드의 패널 하나다. Slug는 파일 이름에 쓰는 짧은 이름이다.
type Panel struct {
	Dashboard string
	UID       string
	Slug      string
	ID        int
	Title     string
}

// 기록지가 쓰는 패널이다. id는 orbit-infrastructure lgtm 대시보드 JSON과 같다.
var (
	server5xx     = Panel{"OTA 서버 현황", "orbit-server", "ota-server", 23, "5xx 응답 (API·상태 코드별)"}
	checkinP99    = Panel{"네트워크 현황", "adwc4tx", "network", 34, "체크인 · 매니페스트 응답 시간 p95 · p99"}
	vipOwner      = Panel{"네트워크 현황", "adwc4tx", "network", 35, "VIP 주인"}
	runningPods   = Panel{"클러스터 파드", "orbit-k8s-pods", "cluster-pods", 26, "서비스별 Running 파드 수 (Main·Sub)"}
	otaRequests   = Panel{"네트워크 현황", "adwc4tx", "network", 27, "OTA 클러스터별 받은 요청"}
	cdnRequests   = Panel{"네트워크 현황", "adwc4tx", "network", 28, "CDN 클러스터별 받은 요청"}
	dbPending     = Panel{"OTA 서버 현황", "orbit-server", "ota-server", 12, "DB 커넥션 대기·타임아웃"}
	dbConnections = Panel{"OTA 서버 현황", "orbit-server", "ota-server", 17, "DB 커넥션 수와 RDS 한도"}
	edgeStatus    = Panel{"OTA 서버 현황", "orbit-server", "ota-server", 13, "CDN Edge 상태"}
	podRestarts   = Panel{"클러스터 파드", "orbit-k8s-pods", "cluster-pods", 24, "재시작 많은 파드"}
)

// Role은 사진이 기록지의 어느 자리에 들어가는지다.
type Role string

const (
	RoleBase     Role = "사진 1 기준 구간"
	RoleFault    Role = "사진 2 주입부터 복구 끝까지"
	RoleFailover Role = "사진 3 넘김"
	RoleFaultErr Role = "사진 4 장애 구간 오류와 지연"
	RoleCause    Role = "원인 후보"
)

// Shot은 받을 사진 하나다. Err가 있으면 받지 못한 이유다.
type Shot struct {
	Role     Role
	Panel    Panel
	From, To time.Time
	File     string
	Err      string
}

// errorPanels는 오류와 지연(사진 1·4), causePanels는 원인 후보 패널이다.
var (
	errorPanels = []Panel{server5xx, checkinP99}
	causePanels = []Panel{dbPending, dbConnections, edgeStatus, podRestarts}
)

// Plan은 회차 구간 from~to와 그 안에 넣은 장애로 받을 사진 목록을 정한다. 기준 구간은 회차 시작부터 첫
// 장애 주입까지이고, 장애가 없으면 회차 전체다. 파일 이름의 시각은 KST다.
func Plan(runID int64, from, to time.Time, faults []runreport.FaultRecord) []Shot {
	var shots []Shot
	used := map[string]bool{}
	add := func(role Role, a, b time.Time, panels ...Panel) {
		for _, p := range panels {
			// 같은 패널을 같은 시각(초)부터 다른 구간으로 받으면(첫 주입이 회차 시작 5분 뒤) 이름이 겹친다.
			// Take는 같은 파일을 한 번만 받으므로 이름을 따로 둔다.
			file := fileName(runID, p, a)
			base := strings.TrimSuffix(file, ".png")
			for n := 2; used[file]; n++ {
				file = fmt.Sprintf("%s-%d.png", base, n)
			}
			used[file] = true
			shots = append(shots, Shot{Role: role, Panel: p, From: a, To: b, File: file})
		}
	}
	if len(faults) == 0 {
		add(RoleBase, from, to, errorPanels...)
		add(RoleCause, from, to, causePanels...)
		return shots
	}
	first := faults[0]
	fa, fb := faultWindow(faults, to)
	if first.Injected.After(from) {
		add(RoleBase, from, first.Injected, errorPanels...)
	}
	pair := targetPair(first.Target)
	signal := vipOwner
	if pair == "ota" || pair == "cdn" {
		signal = runningPods
	}
	add(RoleFault, fa, fb, signal)
	add(RoleFailover, fa, fb, failoverPanels(pair)...)
	add(RoleFaultErr, fa, fb, errorPanels...)
	add(RoleCause, fa, fb, causePanels...)
	return shots
}

// faultWindow는 첫 주입 5분 전부터 마지막 복구 끝 5분 뒤까지다. 복구 끝이 없으면 회차 끝까지 본다.
func faultWindow(faults []runreport.FaultRecord, runEnd time.Time) (time.Time, time.Time) {
	from, to := faults[0].Injected, faults[0].Injected
	for _, f := range faults {
		if f.Injected.Before(from) {
			from = f.Injected
		}
		end := f.Recovered
		if end.IsZero() {
			end = runEnd
		}
		if end.After(to) {
			to = end
		}
	}
	return from.Add(-margin), to.Add(margin)
}

// targetPair는 장애 대상의 쌍(fw, rp-core, rp-ota, rp-cdn, ota, cdn)이다. 목록에 없는 대상이면 빈 문자열이다.
func targetPair(name string) string {
	t, _ := catalog.FindTarget(name)
	return t.Pair
}

// failoverPanels는 대상 쌍에서 요청을 대신 받는 것이 보이는 패널이다. OTA·CDN 어느 쪽인지 모르면(fw·rp-core)
// 둘 다 받는다.
func failoverPanels(pair string) []Panel {
	switch {
	case strings.HasSuffix(pair, "ota"):
		return []Panel{otaRequests}
	case strings.HasSuffix(pair, "cdn"):
		return []Panel{cdnRequests}
	}
	return []Panel{otaRequests, cdnRequests}
}

// fileName은 양식의 사진 파일 이름 YYYYMMDD-HHMMSS-r<RUN_ID>-<대시보드>-<패널 id>.png다.
func fileName(runID int64, p Panel, at time.Time) string {
	return fmt.Sprintf("%s/%s-r%d-%s-%d.png", Dir, at.In(grafana.KST).Format("20060102-150405"), runID, p.Slug, p.ID)
}

// Renderer는 패널 사진을 받는다. grafana.Client가 채운다.
type Renderer interface {
	RenderPanel(ctx context.Context, uid string, panelID int, from, to time.Time) ([]byte, error)
}

// Take는 사진을 차례로 받아 write로 남기고, 받은 결과(받지 못한 이유 포함)를 돌려준다. 같은 파일은 한 번만
// 받는다. 연달아 maxFailures번 받지 못하면 남은 사진은 받지 않고 같은 이유를 적는다.
func Take(ctx context.Context, r Renderer, shots []Shot, write func(name string, data []byte) error) []Shot {
	out := slices.Clone(shots)
	done := map[string]string{} // 받은 파일 → 받지 못한 이유(받았으면 "")
	failures, last := 0, ""
	for i := range out {
		s := &out[i]
		if reason, ok := done[s.File]; ok {
			s.Err = reason
			continue
		}
		if failures >= maxFailures {
			s.Err = "앞 사진을 연달아 받지 못해 받지 않음: " + last
			continue
		}
		png, err := r.RenderPanel(ctx, s.Panel.UID, s.Panel.ID, s.From, s.To)
		if err == nil {
			err = write(s.File, png)
		}
		if err != nil {
			s.Err = err.Error()
			failures, last = failures+1, s.Err
		} else {
			failures = 0
		}
		done[s.File] = s.Err
	}
	return out
}

// Markdown은 사진 목록(Index)이다. 분석 계정의 Claude가 기록지에서 사진을 가리킬 때 읽는다.
func Markdown(runID int64, shots []Shot, grafanaURL string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 회차 %d 패널 사진\n\n", runID)
	b.WriteString("기록지에서는 보고서 폴더 기준 경로(`./" + Dir + "/...`)로 가리킨다. 받지 못한 사진은 상태에 이유가 있다.\n\n")
	b.WriteString("| 자리 | 파일 | 대시보드 · 패널 | 구간 (KST) | Grafana | 상태 |\n| --- | --- | --- | --- | --- | --- |\n")
	tf := func(t time.Time) string { return t.In(grafana.KST).Format("2006-01-02 15:04:05") }
	for _, s := range shots {
		link := "-"
		if grafanaURL != "" {
			link = fmt.Sprintf("[열기](%s%s)", strings.TrimRight(grafanaURL, "/"), grafana.PanelPath(s.Panel.UID, s.Panel.ID, s.From, s.To))
		}
		status := "받음"
		if s.Err != "" {
			status = "사진 없음: " + strings.NewReplacer("|", "/", "\n", " ").Replace(s.Err)
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s · %s (패널 %d) | %s ~ %s | %s | %s |\n",
			s.Role, s.File, s.Panel.Dashboard, s.Panel.Title, s.Panel.ID, tf(s.From), tf(s.To), link, status)
	}
	return b.String()
}
