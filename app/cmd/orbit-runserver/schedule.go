package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetlayout"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleetswitch"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/schedule"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/settle"
)

// fleetPoll은 차량 묶음 전환 뒤 대기 상태를 다시 읽는 간격이다.
const fleetPoll = 10 * time.Second

// scheduleDeps는 일정이 쓰는 바깥 수단이다.
type scheduleDeps struct {
	cfg   runserver.Config
	fleet *fleet.Manager
	// fleetLock은 io 차량 묶음 잠금이다. 묶음 전환이 API 띄우기·시나리오 작업과 함께 잡는다.
	fleetLock *fleet.ChangeLock
	runner    remote.Runner
	queue     *runqueue.Queue
	notify    func(ctx context.Context, msg string) error
	// infra는 인프라 복구 짝을 부르는 astra 장애 스크립트 접속이다.
	infra faults.InfraSSH
	// faults는 인프라 장애 자동 복구다. nil이면(장애 스크립트 키 없음) 장애가 있는 계획은 rejected로 옮긴다.
	faults *faultrun.Manager
	// analysisSocket은 분석 계정의 Claude를 부르는 소켓(#108)이다. 비면 Claude를 부르지 않는다.
	analysisSocket string
}

// newScheduler는 서버 안 일정을 만든다. 설정 파일이 없으면 상태 조회만 되고 켤 수 없는 일정이다.
// 분석 소켓이 있으면 상시 시험 회차 끝의 분석과 복구 고르기에 분석 계정의 Claude를 부른다(#108). 없으면
// 휴지 동안 잔잔해지지 않은 상시 시험 회차는 복구를 고르지 못해 상시 시험을 멈춘다.
func newScheduler(path, dataDir string, d scheduleDeps) (*schedule.Scheduler, error) {
	s := &schedule.Scheduler{Queue: d.queue, Notify: d.notify}
	if d.faults != nil {
		s.Faults = faultGate{d.faults}
	}
	if path != "" {
		c, err := schedule.LoadConfig(path)
		if err != nil {
			return nil, err
		}
		if err := wireSchedule(s, c, d); err != nil {
			return nil, err
		}
		var writeJob analysis.WriteJobFile
		if d.queue != nil {
			writeJob = d.queue.WriteFile
		}
		wireAnalysis(s, d.analysisSocket, dataDir, writeJob)
	}
	if err := s.Open(filepath.Join(dataDir, "schedule")); err != nil {
		return nil, err
	}
	return s, nil
}

func wireSchedule(s *schedule.Scheduler, c schedule.Config, d scheduleDeps) error {
	layout, err := fleetlayout.Load(c.LayoutFile)
	if err != nil {
		return fmt.Errorf("차량 묶음 구성: %w", err)
	}
	cat, err := catalog.Seed()
	if c.CatalogFile != "" {
		cat, err = catalog.Load(c.CatalogFile)
	}
	if err != nil {
		return fmt.Errorf("상시 시험 목록: %w", err)
	}
	if p := layout.Validate(cat); len(p) > 0 {
		return fmt.Errorf("차량 묶음 구성이 목록과 맞지 않습니다: %s", strings.Join(p, "; "))
	}
	otaClient, err := d.cfg.OTA()
	if err != nil {
		return err
	}
	cluster := settle.Checker{Rules: c.Settle, Fleet: d.fleet, OTA: otaClient, Layout: layout}
	if g, ok := d.cfg.Grafana(); ok {
		cluster.Prom, s.Pins = g, g
	}
	s.Config, s.Catalog, s.CatalogPath, s.Layout, s.Cluster = c, cat, c.CatalogFile, layout, cluster
	s.Fleets = fleetswitch.Switcher{
		Fleet: d.fleet, Layout: layout, Catalog: cat, Wait: time.Duration(c.FleetSwitchMinutes) * time.Minute, Poll: fleetPoll,
		Lock: d.fleetLock,
	}
	s.Recovery = recovery.Actions{
		Infra: func(ctx context.Context, command string) error {
			_, err := d.runner.Run(ctx, d.infra.Script(strings.Fields(command)...))
			return err
		},
		DeactivateCampaign: func(ctx context.Context, name string) error { return deactivateByName(ctx, otaClient, name) },
	}
	return nil
}

// deactivateByName은 이름이 name인 활성·일시 중지 캠페인을 비활성으로 바꾼다.
func deactivateByName(ctx context.Context, c ota.Client, name string) error {
	cs, err := c.Campaigns(ctx, "")
	if err != nil {
		return err
	}
	for _, cp := range cs {
		if cp.Name == name && (cp.Status == ota.StatusActive || cp.Status == ota.StatusPaused) {
			return c.SetCampaignStatus(ctx, cp.CampaignID, ota.StatusInactive)
		}
	}
	return fmt.Errorf("활성 · 일시 중지 캠페인 %s가 없습니다", name)
}
