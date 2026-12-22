// Command orbit-runserver는 io에 상주하는 부하 시험 실행 서버다. 시나리오 작업을 큐로 받아 하나씩
// 끝까지 돌리고(핀·자동 일시 중지·다음 단계 포함), 끝나면 보고서를 남긴다. 상태는 -data 폴더에 남겨
// 다시 떠도 돌던 작업을 이어 간다. API는 io의 유닉스 소켓에만 열어 소켓 그룹(docker)만 붙고,
// 바깥에서는 SSH 터널(소켓 전달)로 붙는다.
// 설치·갱신 절차는 docs/io-setup.md "실행 서버"다.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/analysis"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/discord"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faultrun"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runqueue"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runserver"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/store"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/vaultsign"
)

// version은 빌드할 때 -ldflags "-X main.version=..."로 넣는다.
var version = "dev"

// shutdownTimeout은 끝낼 때 처리 중인 API 요청을 기다리는 시간이다.
const shutdownTimeout = 10 * time.Second

type options struct {
	socket           string
	socketGroup      string
	dataDir          string
	otaURL           string
	otaTokenFile     string
	grafanaURL       string
	grafanaTokenFile string
	edgeTokenFile    string
	vaultAddr        string
	vaultCACert      string
	vaultRoleID      string
	vaultSecretFile  string
	envFile          string
	pinnedAddress    string
	images           fleet.Images
	criteriaFile     string
	discordFile      string
	scheduleFile     string
	faultHost        string
	faultKeyFile     string
	analysisSocket   string
	showVersion      bool
}

func parseFlags(args []string) (options, error) {
	def := store.DefaultConfig()
	var o options
	fs := flag.NewFlagSet("orbit-runserver", flag.ContinueOnError)
	fs.StringVar(&o.socket, "socket", runapi.SocketPath, "API 유닉스 소켓 경로. 인증이 없어 TCP로는 열지 않는다")
	fs.StringVar(&o.socketGroup, "socket-group", "docker", "API 소켓 그룹. 이 그룹만 붙는다(실행 서버 계정이 속한 그룹). 비면 실행 서버 계정 그룹")
	fs.StringVar(&o.dataDir, "data", "/var/lib/orbit-runserver", "작업·실행 상태·보고서를 남기는 폴더")
	fs.StringVar(&o.otaURL, "ota-url", def.OTAURL, "OTA 서버 주소")
	fs.StringVar(&o.otaTokenFile, "ota-token-file", "", "OTA 관리자 토큰 파일 (필수)")
	fs.StringVar(&o.grafanaURL, "grafana-url", def.GrafanaURL, "Grafana 주소")
	fs.StringVar(&o.grafanaTokenFile, "grafana-token-file", "", "Grafana 서비스 계정 토큰 파일. 비면 핀을 남기지 않는다")
	fs.StringVar(&o.edgeTokenFile, "cdn-edge-token-file", "", "CDN Edge 토큰 파일(퍼지 목록 조회). 비면 자동 회차를 돌리지 않는다")
	fs.StringVar(&o.vaultAddr, "vault-addr", vaultsign.DefaultAddr, "Vault 주소")
	fs.StringVar(&o.vaultCACert, "vault-ca-cert", "/etc/orbit-loadtest/vault-ca.crt", "Vault 내부 CA 인증서")
	fs.StringVar(&o.vaultRoleID, "vault-role-id", "", "펌웨어 서명 전용 Vault AppRole의 role id. 비면 자동 회차를 돌리지 않는다")
	fs.StringVar(&o.vaultSecretFile, "vault-secret-id-file", "", "AppRole secret id 파일. 서명할 때마다 읽고 값은 남기지 않는다")
	fs.StringVar(&o.envFile, "env-file", def.EnvFile, "차량 컨테이너 env 파일")
	fs.StringVar(&o.pinnedAddress, "pinned-address", "", "OTA 서버·CDN 이름에 고정할 주소(앱의 접속 주소 고정). 비면 io에서 푼 주소")
	fs.StringVar(&o.images.Agent, "agent-image", def.AgentImage, "태그 없는 차량 에이전트 이미지")
	fs.StringVar(&o.images.DockerCLI, "docker-cli-image", def.DockerCLIImage, "볼륨 읽기·타이머에 쓰는 docker CLI 이미지")
	fs.StringVar(&o.images.Netshoot, "netshoot-image", def.NetshootImage, "장애 주입(tc)에 쓰는 이미지")
	fs.StringVar(&o.criteriaFile, "criteria-file", "", "합격 기준 파일(JSON). 비면 모든 항목이 기준 미정이라 판정 보류다")
	fs.StringVar(&o.discordFile, "discord-webhook-file", "", "회차 판정 요약을 보낼 Discord 웹훅 URL 파일. 비면 보내지 않는다")
	fs.StringVar(&o.scheduleFile, "schedule-file", "", "일정 설정 파일(JSON: 휴지, 회차 제한 시간, 중지 파일, 잔잔함 규칙, 안전 한도, 기준·상시 시험). 비면 일정을 켤 수 없다")
	fs.StringVar(&o.faultHost, "fault-host", "", "io에서 닿는 astra 주소(인프라 장애 스크립트). 비면 인프라 장애를 받지 않는다")
	fs.StringVar(&o.faultKeyFile, "fault-key-file", "", "astra 장애 스크립트 전용 개인키 파일. 비었거나 빈 파일이면 인프라 장애를 받지 않는다")
	fs.StringVar(&o.analysisSocket, "analysis-socket", "", "분석 계정의 Claude를 부르는 소켓(orbit-analysis.socket, "+analysis.SocketPath+"). 비면 상시 시험 회차 끝에 Claude를 부르지 않는다")
	fs.BoolVar(&o.showVersion, "version", false, "버전을 찍고 끝낸다")
	if err := fs.Parse(args); err != nil || o.showVersion {
		return o, err
	}
	if o.socket == "" {
		return o, errors.New("-socket이 필요합니다")
	}
	if o.otaTokenFile == "" {
		return o, errors.New("-ota-token-file이 필요합니다")
	}
	if o.vaultRoleID != "" && o.vaultSecretFile == "" {
		return o, errors.New("-vault-role-id에는 -vault-secret-id-file이 필요합니다")
	}
	return o, nil
}

// infraSSH는 인프라 장애 스크립트 접속이다. 주소나 키가 없으면(빈 키 파일 포함) 거짓이다.
// 실행 서버 계정은 홈 폴더가 없어 known_hosts를 작업 폴더에 둔다.
func infraSSH(o options) (faults.InfraSSH, bool, error) {
	if o.faultHost == "" || o.faultKeyFile == "" {
		return faults.InfraSSH{}, false, nil
	}
	key, err := readSecret(o.faultKeyFile)
	if err != nil {
		return faults.InfraSSH{}, false, fmt.Errorf("인프라 장애 키 읽기: %w", err)
	}
	if key == "" {
		return faults.InfraSSH{}, false, nil
	}
	return faults.InfraSSH{Host: o.faultHost, Key: o.faultKeyFile, KnownHosts: filepath.Join(o.dataDir, "orbit-fault-known_hosts")}, true, nil
}

// readSecret은 비밀값 파일의 첫 내용을 읽는다. path가 비면 빈 문자열이다.
func readSecret(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// accessText는 보고서 시험 조건에 적는 접속 경로다. 고정 주소에 따라 fw 주소 변환을 거치는지가 달라진다.
func accessText(pinned string) string {
	if pinned == "" {
		return "접속 주소 고정 안 함 (io에서 푼 주소)"
	}
	return "접속 주소 고정 " + pinned
}

func main() {
	if err := run(); err != nil {
		slog.Error("실행 서버 종료", "err", err)
		os.Exit(1)
	}
}

func run() error {
	o, err := parseFlags(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if o.showVersion {
		fmt.Println(version)
		return nil
	}
	otaToken, err := readSecret(o.otaTokenFile)
	if err != nil {
		return fmt.Errorf("OTA 토큰 읽기: %w", err)
	}
	if otaToken == "" {
		return errors.New("OTA 토큰 파일이 비어 있습니다")
	}
	grafanaToken, err := readSecret(o.grafanaTokenFile)
	if err != nil {
		return fmt.Errorf("Grafana 토큰 읽기: %w", err)
	}
	edgeToken, err := readSecret(o.edgeTokenFile)
	if err != nil {
		return fmt.Errorf("CDN Edge 토큰 읽기: %w", err)
	}
	cfg := runserver.Config{
		OTAURL: o.otaURL, OTAAdminToken: otaToken, GrafanaURL: o.grafanaURL, GrafanaToken: grafanaToken, CDNEdgeToken: edgeToken,
		Vault: runserver.Vault{Addr: o.vaultAddr, CACert: o.vaultCACert, RoleID: o.vaultRoleID, SecretIDFile: o.vaultSecretFile},
	}
	criteria, err := runreport.LoadCriteria(o.criteriaFile)
	if err != nil {
		return err
	}
	webhook, err := readSecret(o.discordFile)
	if err != nil {
		return fmt.Errorf("Discord 웹훅 URL 읽기: %w", err)
	}

	// io 안에서 돌므로 SSH 없이 docker를 바로 부른다.
	runner := remote.Local{}
	m := &fleet.Manager{Runner: runner, Images: o.images, EnvFile: o.envFile, PinnedAddress: o.pinnedAddress}
	// io 차량 묶음을 바꾸는 쪽(API 띄우기, 일정 묶음 전환, 시나리오 작업)이 모두 이 잠금 하나를 잡는다.
	fleetLock := &fleet.ChangeLock{}
	reports := &runserver.Reporter{
		Fleet: m, GrafanaURL: o.grafanaURL, Criteria: criteria,
		AgentImage: o.images.Agent, Access: accessText(o.pinnedAddress), Dir: o.dataDir,
	}
	if g, ok := cfg.Grafana(); ok {
		reports.Grafana, reports.Shots = g, g
	}
	if c, err := cfg.OTA(); err == nil {
		reports.Stats = c
	}
	if webhook != "" {
		reports.Notify = discord.Webhook{URL: webhook}.Send
	}
	infra, infraOK, err := infraSSH(o)
	if err != nil {
		return err
	}
	rounds := runserver.NewRounds(cfg, filepath.Join(o.dataDir, "rounds"), m)
	executor := &runserver.ScenarioExecutor{
		Deps: runserver.NewScenarioDeps(cfg, runserver.RunnerSnapshot(m)), Reports: reports, Rounds: rounds,
	}
	q, err := runqueue.Open(o.dataDir, executor)
	if err != nil {
		return fmt.Errorf("작업 폴더 열기: %w", err)
	}
	q.Gate = fleetGate(fleetLock)
	injector := faults.Injector{Runner: runner, Netshoot: o.images.Netshoot, Infra: infra}
	// 펌웨어 만들기(POST /v1/firmware)는 자동 회차와 같은 서명(AppRole)·OTA 자격증명을 쓴다.
	api := &runapi.Server{Queue: q, Control: executor, Reports: reports, Fleet: m, Faults: injector, Firmware: rounds, Version: version}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// API로 받은 띄우기는 요청이 끝나도 실행 서버가 끝날 때까지 이어 간다.
	api.Launcher = &fleetLauncher{ctx: ctx, fleet: m, lock: fleetLock}
	deps := scheduleDeps{cfg: cfg, fleet: m, fleetLock: fleetLock, runner: runner, queue: q, notify: reports.Notify, infra: infra,
		analysisSocket: o.analysisSocket}
	if infraOK {
		fr := newFaultRun(cfg, injector, q, o.dataDir)
		// 다시 떴으면 끝나지 않은 장애의 복구 타이머를 이어 간다.
		if err := fr.Open(ctx); err != nil {
			return fmt.Errorf("인프라 장애 기록 열기: %w", err)
		}
		api.Infra, reports.Faults = fr, fr.Sheet
		// 일정이 넣은 회차의 장애도 같은 자동 복구로 넣고 되돌린다. 작업이 큐에서 돌기 전에 연결한다.
		executor.Faults = roundFaults{runs: fr}
		// 시나리오에 적은 장애(#101)도 같은 자동 복구로 넣는다.
		executor.ScenarioFaults = scenarioFaults{runs: fr}
		deps.faults = fr
	}
	sched, err := newScheduler(o.scheduleFile, o.dataDir, deps)
	if err != nil {
		return fmt.Errorf("일정: %w", err)
	}
	if o.scheduleFile != "" {
		rounds.Settle = sched.Settle
	}
	api.Schedule = sched
	ln, err := listenSocket(o.socket, o.socketGroup)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: api.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	queued := make(chan struct{})
	go func() { q.Run(ctx); close(queued) }()
	go sched.Run(ctx)
	slog.Info("실행 서버 시작", "version", version, "socket", o.socket, "socket_group", o.socketGroup, "data", o.dataDir, "grafana_pins", grafanaToken != "",
		"auto_round", rounds.Ready(), "criteria", o.criteriaFile, "discord", webhook != "", "infra_faults", infraOK,
		"schedule", o.scheduleFile, "analysis", o.analysisSocket)

	select {
	case <-ctx.Done():
	case err := <-served:
		stop()
		<-queued
		return err
	}
	slog.Info("끝내는 중 · 돌던 작업은 다시 뜨면 이어 감")
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err = srv.Shutdown(sctx)
	<-queued
	return err
}

// newFaultRun은 인프라 장애 자동 복구다. Grafana 토큰이 있으면 감지 신호(Prometheus)를 읽고 핀을 남긴다.
// 장애를 넣을 때 돌던 작업을 RUN_ID로 적는다.
func newFaultRun(cfg runserver.Config, injector faults.Injector, q *runqueue.Queue, dir string) *faultrun.Manager {
	fr := &faultrun.Manager{
		Injector: injector, Dir: dir,
		RunID: func() int64 {
			if j, ok := q.Running(); ok {
				return j.ID
			}
			return 0
		},
	}
	if g, ok := cfg.Grafana(); ok {
		fr.Signals, fr.Pin = faultrun.PromSignals{Prom: g}, faultrun.PinFunc(runserver.PinFunc(g))
	}
	return fr
}
