package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runclient"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// ---- 인프라 장애 ----
// 실행 서버 모드: 앱 → 실행 서버 API → io에서 astra 장애 스크립트. 길이 뒤 복구·감지·핀·기록지는 실행 서버가
// 맡으므로 앱을 닫아도 된다(internal/faultrun). 복구가 실패하면 실행 서버가 새 장애를 모두 막고 앱이 경고한다.
// 장비가 다르면 장애를 함께 넣을 수 있다. 같은 장비와 같은 쌍의 반대쪽은 실행 서버·장애 스크립트가 거부한다.
// 앱 직접 실행(실행 서버 사용 꺼짐): 앱 → io(SSH) → 장애 스크립트. 길이 뒤 복구를 앱이 부르므로 그동안 앱을
// 닫으면 복구가 불리지 않고, 감지·복구 시각과 기록지도 남기지 않는다(넣을 때 핀 하나만).

// eventInfraFault는 인프라 장애 진행 줄(넣음·핀·복구)을 화면 기록으로 보낸다.
const eventInfraFault = "infra-fault:log"

// InfraFaultLine은 화면 기록 한 줄이다.
type InfraFaultLine struct {
	Text string `json:"text"`
	Err  bool   `json:"err"`
}

func (a *App) infraLog(text string, isErr bool) {
	log.Printf("인프라 장애: %s", text)
	runtime.EventsEmit(a.ctx, eventInfraFault, InfraFaultLine{Text: text, Err: isErr})
}

// InfraFaultOptions는 고를 수 있는 인프라 장애 종류와 대상이다.
func (a *App) InfraFaultOptions() faults.InfraOptions { return faults.Options() }

// InfraFaultImpact는 넣기 전 확인 창에 보일 영향 범위다. 목록에 없으면 오류다.
func (a *App) InfraFaultImpact(part, target string, durationSec int) (string, error) {
	f, err := faults.NewInfraFault(part, target, durationSec)
	if err != nil {
		return "", err
	}
	return f.Impact() + "\n" + recoveryNote(a.config().UseRunServer, f), nil
}

// recoveryNote는 누가 되돌리는지다. 실행 서버면 앱을 닫아도 되고, 앱 직접 실행이면 앱이 켜져 있어야 한다.
func recoveryNote(server bool, f faults.InfraFault) string {
	if server {
		return "실행 서버(io)가 되돌리므로 앱을 닫아도 됩니다. 감지·복구 시각을 장애 기록지와 Grafana 핀으로 남깁니다."
	}
	if f.DurationSec > 0 {
		return "앱이 되돌리므로 그동안 앱을 닫으면 복구가 불리지 않습니다. 설정에서 '실행 서버 사용'을 켜면 io가 되돌리고 기록지를 남깁니다."
	}
	return "앱이 되돌립니다. 감지·복구 시각은 실행 서버 모드에서만 기록지로 남습니다."
}

// InjectInfraFault는 인프라 장애를 넣는다. 실행 서버 모드면 넣기만 기다리고 돌아오며, 길이 뒤 복구는
// 실행 서버가 한다(진행은 InfraFaultView로 읽는다). 앱 직접 실행이면 넣고 핀을 남긴 뒤 길이가 지나
// 복구 짝을 부를 때까지 돌아오지 않는다. 오류도 기록 줄로 보낸다.
func (a *App) InjectInfraFault(part, target string, durationSec int) (faults.InfraResult, error) {
	f, err := faults.NewInfraFault(part, target, durationSec)
	if err != nil {
		a.infraLog(err.Error(), true)
		return faults.InfraResult{}, err
	}
	if a.config().UseRunServer {
		return a.serverInjectInfra(f)
	}
	return a.injectInfraDirect(f, "", nil)
}

// injectInfraDirect는 앱 직접 실행으로 장애를 넣고 핀을 남긴 뒤, 길이가 지나 복구 짝을 부를 때까지 돌아오지 않는다.
// who는 기록 줄 앞에 붙일 넣은 쪽(비면 붙이지 않음)이다. injected가 있으면 넣었을 때(nil) 또는 넣지 못했을 때(오류)
// 한 번 부른다.
func (a *App) injectInfraDirect(f faults.InfraFault, who string, injected func(error)) (faults.InfraResult, error) {
	if who != "" {
		who += " · "
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Duration(f.DurationSec)*time.Second+10*time.Minute)
	defer cancel()
	called := false
	res, err := a.injector().InjectInfra(ctx, f, func(out string) {
		a.infraLog(who+f.Label()+" 넣음: "+out, false)
		if _, perr := a.AddPin(faults.PinCategory(f.Target.Pair), "인프라 장애 "+f.Label(), 0); perr != nil {
			a.infraLog("핀을 남기지 못했습니다: "+perr.Error(), true)
		}
		if injected != nil {
			called = true
			injected(nil)
		}
	})
	if err != nil {
		a.infraLog(who+err.Error(), true)
	} else {
		a.infraLog(who+f.Label()+" 되돌림: "+res.RecoveryOutput, false)
	}
	if injected != nil && !called {
		injected(err)
	}
	return res, err
}

// scenarioFault는 앱 직접 실행에서 시나리오 장애(#101)를 넣는 scenario.Deps.Fault다. 인프라 카드와 같은 경로(#97)로
// 넣고 핀을 남기면 돌아오고, 길이가 지나 복구 짝을 부르는 것은 뒤에서 이어 간다. 그래서 그동안 앱을 닫으면 복구가
// 불리지 않는다(인프라 카드와 같음). 같은 장비나 같은 쌍 반대쪽에 앞 장애가 남아 있으면 장애 스크립트가 거부해 오류가 된다.
// 넣기와 되돌리기는 앱 수명(a.ctx)을 따르므로 실행기의 ctx는 쓰지 않는다.
func (a *App) scenarioFault(_ context.Context, f faults.InfraFault, owner string) error {
	done := make(chan error, 1)
	go func() {
		_, _ = a.injectInfraDirect(f, owner, func(err error) { done <- err })
	}()
	return <-done
}

// serverInjectInfra는 실행 서버에 장애를 넣는다. 넣은 사람은 이 앱 이름(계정@컴퓨터)으로 남는다.
func (a *App) serverInjectInfra(f faults.InfraFault) (faults.InfraResult, error) {
	var rec faultrun.Record
	err := a.withRunServer(runServerControlTimeout, func(ctx context.Context, cl *runclient.Client) error {
		var err error
		rec, err = cl.InjectInfra(ctx, runapi.InfraFaultRequest{Owner: scenarioOwner(), Part: f.Part.ID, Target: f.Target.Name, DurationSec: f.DurationSec})
		return err
	})
	if err != nil {
		a.infraLog(err.Error(), true)
		return faults.InfraResult{Fault: f.Label()}, err
	}
	a.infraLog(fmt.Sprintf("%s 넣음(실행 서버): %s · %s에 %s", f.Label(), rec.Output, rec.RecoverAt.Local().Format("15:04:05"), f.Recovery.Name), false)
	return faults.InfraResult{Fault: f.Label(), Output: rec.Output}, nil
}

// InfraFaultView는 실행 서버의 인프라 장애 상태다. Server가 거짓이면(앱 직접 실행) 나머지는 비어 있다.
type InfraFaultView struct {
	Server bool `json:"server"`
	// Error는 실행 서버에 붙지 못했거나 서버가 인프라 장애를 받지 않는 이유다.
	Error string `json:"error,omitempty"`
	// Status는 끝나지 않은 장애(actives), 복구에 실패해 새 장애를 막고 있는 장애(blockedAll), 최근 기록이다.
	faultrun.Status
}

// InfraFaultView는 실행 서버의 인프라 장애 진행과 막힘을 읽는다. 화면이 주기적으로 불러 단계 변화와
// 복구 실패를 기록·경고한다.
func (a *App) InfraFaultView() InfraFaultView {
	v := InfraFaultView{Server: a.config().UseRunServer}
	if v.Server {
		err := a.withRunServer(runServerReadTimeout, func(ctx context.Context, cl *runclient.Client) error {
			st, err := cl.InfraStatus(ctx)
			if err == nil {
				v.Status = st
			}
			return err
		})
		if err != nil {
			v.Error = err.Error()
		}
	}
	v.Status = fillInfraLists(v.Status)
	return v
}

// fillInfraLists는 화면이 목록(actives, blockedAll, recent)만 보면 되게 빈 목록을 채운다. 장애를 하나만 받던
// 실행 서버는 active·blocked 하나씩만 보내므로 그것을 목록으로 옮긴다(앱만 먼저 올렸을 때).
func fillInfraLists(st faultrun.Status) faultrun.Status {
	if st.Actives == nil {
		st.Actives = []faultrun.Record{}
		if st.Active != nil {
			st.Actives = append(st.Actives, *st.Active)
		}
	}
	if st.BlockedAll == nil {
		st.BlockedAll = []faultrun.Record{}
		if st.Blocked != nil {
			st.BlockedAll = append(st.BlockedAll, *st.Blocked)
		}
	}
	if st.Recent == nil {
		st.Recent = []faultrun.Record{}
	}
	return st
}

// RecoverInfraFault는 앱 직접 실행에서 그 장비의 지금 장애(part, target)의 복구 짝을 바로 부른다.
// 실행 서버 모드에서 복구에 실패한 장애는 RetryInfraFault로 다시 복구한다.
func (a *App) RecoverInfraFault(part, target string) (string, error) {
	if a.config().UseRunServer {
		// 실행 서버가 길이 뒤 되돌리고 시각을 기록한다. 앱이 장애 스크립트를 따로 부르면 그 기록과 어긋난다.
		return "", errors.New("실행 서버 모드에서는 실행 서버가 되돌립니다. 복구에 실패한 장애는 인프라 카드의 '다시 복구'로 다시 복구해 주십시오")
	}
	f, err := faults.FindInfraFault(part, target)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(a.ctx, faults.RecoveryTimeout)
	defer cancel()
	return a.injector().RecoverInfra(ctx, f)
}

// RetryInfraFault는 복구에 실패한 장애(기록 번호 id)의 복구를 실행 서버가 다시 하게 한다.
func (a *App) RetryInfraFault(id int64) (string, error) {
	return a.resolveInfraFault(id, (*runclient.Client).RetryInfra, " 다시 복구 중(실행 서버)")
}

// resolveInfraFault는 복구에 실패한 장애 id를 실행 서버에서 resolve로 풀고, 그 장애의 이름에 done을 붙여 돌려준다.
func (a *App) resolveInfraFault(id int64, resolve func(*runclient.Client, context.Context, int64) (faultrun.Record, error), done string) (string, error) {
	var rec faultrun.Record
	err := a.withRunServer(runServerReadTimeout, func(ctx context.Context, cl *runclient.Client) error {
		var err error
		rec, err = resolve(cl, ctx, id)
		return err
	})
	if err != nil {
		return "", err
	}
	return rec.Label + done, nil
}

// DismissInfraFault는 복구에 실패한 장애(기록 번호 id)를 확인 처리한다. 대상을 손으로 원래대로 돌려놓은 뒤
// 부른다. 복구에 실패한 장애가 더 남아 있지 않으면 실행 서버가 새 장애를 다시 받는다.
func (a *App) DismissInfraFault(id int64) (string, error) {
	return a.resolveInfraFault(id, (*runclient.Client).DismissInfra, " 확인 처리함")
}

// InfraFaultStatus는 지금 장애를 모두 한 줄로 읽는다. 앱 직접 실행이면 astra 장애 스크립트의 상태(없으면 none),
// 실행 서버 모드면 실행 서버의 진행·막힘이다.
func (a *App) InfraFaultStatus() (string, error) {
	if !a.config().UseRunServer {
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		return a.injector().InfraStatus(ctx)
	}
	v := a.InfraFaultView()
	if v.Error != "" {
		return "", errors.New(v.Error)
	}
	return infraStatusText(v), nil
}

// infraStatusText는 끝나지 않은 장애와 복구에 실패한 장애를 모두(넣은 순서) 적는다. 없으면 none이다.
func infraStatusText(v InfraFaultView) string {
	var parts []string
	for _, r := range v.Actives {
		parts = append(parts, fmt.Sprintf("진행 중 %s (%s)", r.Label, r.State))
	}
	for _, r := range v.BlockedAll {
		parts = append(parts, fmt.Sprintf("복구 실패로 막힘 %s: %s", r.Label, r.Error))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " · ")
}

// ExportInfraSheet는 실행 서버의 장애 기록지 전체를 고른 곳에 CSV로, 같은 이름의 .md로 Markdown 표를
// 저장한다. 취소하면 빈 문자열이다. 회차별 기록지는 작업 폴더의 faults.csv·faults.md에 있다.
func (a *App) ExportInfraSheet() (string, error) {
	if !a.config().UseRunServer {
		return "", errors.New("장애 기록지는 실행 서버 모드에서만 남습니다. 설정에서 '실행 서버 사용'을 켜 주십시오")
	}
	dst, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "장애 기록지 저장",
		DefaultFilename: "infra-faults-" + time.Now().Format("0102-1504") + ".csv",
		Filters:         []runtime.FileFilter{{DisplayName: "CSV", Pattern: "*.csv"}},
	})
	if err != nil || dst == "" {
		return "", err
	}
	var sheet []runreport.FaultRecord
	err = a.withRunServer(runServerReadTimeout, func(ctx context.Context, cl *runclient.Client) error {
		var err error
		sheet, err = cl.InfraSheet(ctx)
		return err
	})
	if err != nil {
		return "", err
	}
	csv, err := runreport.FaultSheetCSV(sheet, time.Local)
	if err != nil {
		return "", err
	}
	dst = strings.TrimSuffix(dst, ".csv")
	if err := os.WriteFile(dst+".csv", []byte(csv), 0o644); err != nil {
		return "", err
	}
	md := "# 장애 기록지\n\n" + runreport.FaultSheetMarkdown(sheet, time.Local)
	if err := os.WriteFile(dst+".md", []byte(md), 0o644); err != nil {
		return "", err
	}
	return dst + ".csv", nil
}
