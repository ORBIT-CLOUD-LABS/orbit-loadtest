package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/faults"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ghcr"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/keychain"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runapi"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/selfupdate"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/store"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/vaultsign"
)

// 프런트로 보내는 이벤트 이름이다.
const (
	eventLaunch = "launch:progress"
	eventLog    = "logs:line"
	eventDelete = "delete:progress"
	eventFW     = "firmware:progress"
)

// App은 프런트(frontend/dist)가 부르는 메서드를 가진다. Wails가 공개 메서드를
// window.go.main.App.<이름>으로 노출한다.
type App struct {
	ctx   context.Context
	store store.Store

	mu         sync.Mutex
	statusMu   sync.Mutex
	cfg        store.Config
	stopLogs   context.CancelFunc
	lastStatus fleet.Snapshot
	// lastStatusAt은 lastStatus를 읽은 때다. 시나리오 실행기가 오래된 현황인지 본다.
	lastStatusAt time.Time
	// sections는 현황 구역 머리별로 마지막으로 읽은 본문, partsAt은 조각마다 읽은 때다.
	// 화면이 조각 일부만 읽을 때 나머지를 여기서 채운다. statusMu로 지킨다.
	sections map[string]string
	partsAt  map[string]time.Time
	// ghLogin은 키체인 GitHub PAT의 계정 이름이다. 처음 확인할 때 채운다.
	ghLogin  string
	scenario *scenario.Runner
	// launches는 진행 중인 띄우기를 묶음 이름으로 찾아 멈추는 함수다. mu로 지킨다.
	launches map[string]context.CancelFunc
	share    scenarioShare
	// rs는 설정에서 실행 서버를 켰을 때 쓰는 io 실행 서버 터널이다.
	rs runServerConn
}

func newApp(st store.Store) *App { return &App{store: st} }

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	if exe, err := os.Executable(); err == nil {
		selfupdate.CleanupOld(exe)
	}
	cfg, err := a.store.LoadConfig()
	if err != nil {
		runtime.LogErrorf(ctx, "load config: %v", err)
	}
	a.cfg = cfg
	a.startScenarioRunner()
	a.startHeartbeat()
}

// shutdown은 앱이 끝날 때 실행 서버 터널(ssh)을 닫는다. 실행 서버의 작업은 io에서 계속 돈다.
func (a *App) shutdown(context.Context) { a.rs.close() }

func (a *App) config() store.Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

func (a *App) runner() remote.Runner { return remote.SSH{Host: a.config().SSHHost} }

func (a *App) manager() *fleet.Manager {
	c := a.config()
	return &fleet.Manager{
		Runner:        a.runner(),
		Images:        fleet.Images{Agent: c.AgentImage, DockerCLI: c.DockerCLIImage, Netshoot: c.NetshootImage},
		EnvFile:       c.EnvFile,
		PinnedAddress: c.PinnedAddress,
	}
}

func (a *App) grafana() (grafana.Client, bool) {
	token, err := keychain.Grafana.Get()
	if err != nil || token == "" {
		return grafana.Client{}, false
	}
	return grafana.Client{BaseURL: a.config().GrafanaURL, Token: token}, true
}

// ---- 앱 업데이트 ----

// UpdateInfo는 지금 버전과 GitHub Release의 최신 버전이다.
type UpdateInfo struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	URL       string `json:"url"`
	Available bool   `json:"available"`
}

// AppVersion은 지금 실행 중인 앱 버전이다.
func (a *App) AppVersion() string { return version }

// CheckUpdate는 GitHub Release에서 최신 앱 버전을 찾는다.
func (a *App) CheckUpdate() (UpdateInfo, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	r, err := selfupdate.Client{}.Latest(ctx)
	if err != nil {
		return UpdateInfo{Current: version}, err
	}
	return UpdateInfo{Current: version, Latest: r.Version, URL: r.URL, Available: selfupdate.Newer(r.Version, version)}, nil
}

// InstallUpdate는 이 OS용 최신 파일(Mac dmg, Windows exe)로 앱을 바꾸고 새 앱을
// 여는 일을 띄운 뒤 앱을 끝낸다. 띄운 차량은 io에서 계속 돈다.
func (a *App) InstallUpdate() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	c := selfupdate.Client{}
	r, err := c.Latest(ctx)
	if err != nil {
		return err
	}
	if !selfupdate.Newer(r.Version, version) {
		return fmt.Errorf("이미 최신 버전(%s)이다", version)
	}
	if err := c.Install(ctx, exe, r); err != nil {
		return err
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		runtime.Quit(a.ctx)
	}()
	return nil
}

// ---- 설정 ----

// GetConfig는 앱 설정을 반환한다.
func (a *App) GetConfig() store.Config { return a.config() }

// SaveConfig는 앱 설정을 저장한다.
func (a *App) SaveConfig(c store.Config) error {
	if err := fleet.ValidatePinnedAddress(c.PinnedAddress); err != nil {
		return err
	}
	if err := a.store.SaveConfig(c); err != nil {
		return err
	}
	a.mu.Lock()
	a.cfg = c
	a.mu.Unlock()
	return nil
}

// HasGrafanaToken은 키체인에 토큰이 있는지 알려 준다. 키체인을 읽지 못하면 오류를 돌려준다.
func (a *App) HasGrafanaToken() (bool, error) {
	t, err := keychain.Grafana.Get()
	if err != nil {
		return false, err
	}
	return t != "", nil
}

// SetGrafanaToken은 Grafana 서비스 계정 토큰을 키체인에 저장한다.
func (a *App) SetGrafanaToken(token string) error { return keychain.Grafana.Set(token) }

// HasAdminToken은 키체인에 OTA 관리자 토큰이 있는지 알려 준다.
func (a *App) HasAdminToken() (bool, error) {
	t, err := keychain.OTAAdmin.Get()
	return t != "", err
}

// SetAdminToken은 OTA 서버 관리자 토큰을 키체인에 저장한다. 지우기 때 서버
// 차량도 지우는 데 쓴다.
func (a *App) SetAdminToken(token string) error { return keychain.OTAAdmin.Set(token) }

// deleteOnServer는 컨테이너를 지운 차량을 OTA 서버 DB에서도 지우고 결과를
// 한 줄로 돌려준다. 관리자 토큰이 없으면 지우지 않고 그렇다고 알린다.
func (a *App) deleteOnServer(ctx context.Context, ids []string) string {
	if len(ids) == 0 {
		return "서버에서 지울 차량 없음"
	}
	token, err := keychain.OTAAdmin.Get()
	if err != nil {
		return "서버 차량은 남음: 키체인 읽기 실패: " + err.Error()
	}
	if token == "" {
		return fmt.Sprintf("서버 차량 %d대는 남음 (설정에 OTA 관리자 토큰 없음)", len(ids))
	}
	return ota.Client{BaseURL: a.config().OTAURL, Token: token}.DeleteVehicles(ctx, ids).Summary()
}

// CheckConnection은 io SSH와 Docker 접근을 확인한다.
func (a *App) CheckConnection() (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	out, err := a.runner().Run(ctx, "docker version --format '{{.Server.Version}}'; test -r "+remote.Quote(a.config().EnvFile)+" && echo env-ok || echo env-missing\n")
	if err != nil {
		return "", fmt.Errorf("%w (키로 접속이 안 되면 설정 → 연결의 Mac 공개 키 io에 등록을 누릅니다)", err)
	}
	return out, nil
}

// ---- 프리셋 ----

// ListPresets는 저장된 부하 설정을 반환한다.
func (a *App) ListPresets() ([]store.Preset, error) { return a.store.Presets() }

// SavePreset은 부하 설정을 이름 붙여 저장한다.
func (a *App) SavePreset(name string, spec fleet.Spec) error { return a.store.SavePreset(name, spec) }

// DeletePreset은 프리셋을 지운다.
func (a *App) DeletePreset(name string) error { return a.store.DeletePreset(name) }

// LastSpec은 마지막으로 띄운 부하 설정을 반환한다. 처음이면 nil이다.
func (a *App) LastSpec() (*fleet.Spec, error) {
	spec, ok, err := a.store.LastSpec()
	if err != nil || !ok {
		return nil, err
	}
	return &spec, nil
}

// LatestAgentVersion은 GHCR에 올라간 agent 이미지의 가장 높은 버전을 반환한다.
func (a *App) LatestAgentVersion() (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	return ghcr.Client{}.LatestVersion(ctx, a.config().AgentImage)
}

// ---- 띄우기 ----

// Launch는 묶음 이름을 정해 바로 반환하고, 띄우기는 뒤에서 진행한다. 진행은
// launch:progress 이벤트로 보낸다. agent 버전이 비어 있으면 GHCR 최신 버전을 쓴다.
func (a *App) Launch(spec fleet.Spec) (string, error) {
	asEntered := spec
	if spec.AgentVersion == "" {
		v, err := a.LatestAgentVersion()
		if err != nil {
			return "", fmt.Errorf("agent 최신 버전을 찾지 못했다, 버전을 직접 넣는다: %w", err)
		}
		spec.AgentVersion = v
	}
	m := a.manager()
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	p, err := m.Prepare(ctx, spec)
	cancel()
	if err != nil {
		return "", err
	}
	if err := a.store.SaveLastSpec(asEntered); err != nil {
		runtime.LogWarningf(a.ctx, "save last spec: %v", err)
	}
	// Grafana 구간 표시는 띄우기와 따로, 위쪽 "구간 시작·마감" 버튼으로 남긴다.
	lctx, lcancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	if a.launches == nil {
		a.launches = map[string]context.CancelFunc{}
	}
	a.launches[p.Batch] = lcancel
	a.mu.Unlock()
	go func() {
		defer a.CancelLaunch(p.Batch)
		started := time.Now()
		recorded := false
		err := m.Launch(lctx, p, spec, "", func(pr fleet.Progress) {
			runtime.EventsEmit(a.ctx, eventLaunch, pr)
			// 접속 주소는 첫 진행에 정해져 있다. 시험 조건으로 Grafana에 한 번 남긴다.
			if !recorded {
				recorded = true
				go func() {
					if err := a.recordLaunch(pr, started); err != nil {
						runtime.LogWarningf(a.ctx, "record launch: %v", err)
					}
				}()
			}
		})
		// 중단은 Launch가 Canceled로 이미 알렸다.
		if err != nil && !errors.Is(err, context.Canceled) {
			runtime.EventsEmit(a.ctx, eventLaunch, fleet.Progress{Batch: p.Batch, Done: true, Errors: []string{err.Error()}})
		}
	}()
	return p.Batch, nil
}

// CancelLaunch는 묶음의 진행 중인 띄우기를 멈춘다. 이미 뜬 차량은 그대로 둔다.
// 진행 중인 띄우기가 없으면 아무것도 하지 않는다.
func (a *App) CancelLaunch(batch string) {
	a.mu.Lock()
	cancel := a.launches[batch]
	delete(a.launches, batch)
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ---- 현황 ----

// Status는 현황을 읽는다.
// 차량이 많으면 한 번 읽는 데 갱신 주기보다 오래 걸린다. 읽기가 겹치면 SSH
// 세션이 쌓여 io sshd의 MaxSessions(기본 10)를 넘으므로, 읽는 중이면 기다렸다가
// 한 번에 하나씩만 읽는다.
func (a *App) Status() (fleet.Snapshot, error) { return a.StatusFor(nil) }

// ---- 멈추기·켜기·지우기 ----

// StopBatch는 묶음을 멈춘다.
func (a *App) StopBatch(batch string) error {
	// 띄우기가 아직 돌면 멈춘 뒤에도 새 차량이 뜨므로 먼저 멈춘다.
	a.CancelLaunch(batch)
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	return a.manager().StopBatch(ctx, batch)
}

// StartBatch는 멈춘 묶음을 다시 켠다.
func (a *App) StartBatch(batch string) error {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	return a.manager().StartBatch(ctx, batch)
}

// DeleteProgress는 지우기 진행이다. delete:progress 이벤트로 보낸다.
type DeleteProgress struct {
	// Key는 지우는 대상이다: 묶음 이름, 또는 고른 차량이면 "selected".
	Key   string `json:"key"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

func (a *App) deleteProgress(key string) func(fleet.DeleteProgress) {
	return func(p fleet.DeleteProgress) {
		runtime.EventsEmit(a.ctx, eventDelete, DeleteProgress{Key: key, Done: p.Done, Total: p.Total})
	}
}

// DeleteBatch는 묶음의 컨테이너와 상태 볼륨을 fleet.DeleteChunk대씩 나눠
// 지우고, 그 차량들을 OTA 서버 DB에서도 지운다. 컨테이너를 먼저 지워 지운
// 차량이 다시 체크인·등록하지 않게 한다. 반환값은 서버 삭제 결과 한 줄이다.
func (a *App) DeleteBatch(batch string) (string, error) {
	a.CancelLaunch(batch)
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	m := a.manager()
	ids, err := m.BatchVehicleIDs(ctx, batch)
	if err != nil {
		return "", err
	}
	if err := m.DeleteBatch(ctx, batch, ids, a.deleteProgress(batch)); err != nil {
		return "", err
	}
	return a.deleteOnServer(ctx, ids), nil
}

// ClearServerBatch는 묶음 컨테이너는 그대로 두고 그 차량들을 OTA 서버 DB에서만 지운다.
// 시나리오를 처음부터 다시 돌릴 때 서버 기록(업데이트 결과·이벤트)을 비우는 용도다.
// 켜져 있는 차량은 다음 체크인 때 다시 등록된다.
func (a *App) ClearServerBatch(batch string) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	ids, err := a.manager().BatchVehicleIDs(ctx, batch)
	if err != nil {
		return "", err
	}
	return a.clearOnServer(ctx, ids)
}

// ClearServerVehicles는 고른 차량을 OTA 서버 DB에서만 지운다. 컨테이너는 그대로 둔다.
func (a *App) ClearServerVehicles(ids []string) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	return a.clearOnServer(ctx, ids)
}

// ClearFirmwareBatch는 묶음 차량 컨테이너 안에 받은 펌웨어 파일을 지운다. 컨테이너는 그대로 둔다.
func (a *App) ClearFirmwareBatch(batch string) (fleet.FirmwareClearResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	ids, err := a.manager().BatchVehicleIDs(ctx, batch)
	if err != nil {
		return fleet.FirmwareClearResult{}, err
	}
	return a.manager().ClearFirmware(ctx, ids)
}

// ClearFirmwareVehicles는 고른 차량 컨테이너 안에 받은 펌웨어 파일을 지운다.
func (a *App) ClearFirmwareVehicles(ids []string) (fleet.FirmwareClearResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	return a.manager().ClearFirmware(ctx, ids)
}

// ResetStateBatch는 묶음 차량의 상태를 처음으로 돌린다: 멈추고 상태 파일·받은 펌웨어를 지운 뒤 다시 켠다.
// 에이전트는 켤 때 상태 파일이 없으면 시작 버전 IDLE로 새로 만든다.
func (a *App) ResetStateBatch(batch string) (fleet.StateResetResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	ids, err := a.manager().BatchVehicleIDs(ctx, batch)
	if err != nil {
		return fleet.StateResetResult{}, err
	}
	return a.manager().ResetState(ctx, ids, nil)
}

// ResetStateVehicles는 고른 차량의 상태를 처음으로 돌린다.
func (a *App) ResetStateVehicles(ids []string) (fleet.StateResetResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	return a.manager().ResetState(ctx, ids, nil)
}

// clearOnServer는 deleteOnServer와 같지만, 토큰이 없으면 아무것도 지우지 못하므로 오류로 알린다.
func (a *App) clearOnServer(ctx context.Context, ids []string) (string, error) {
	token, err := keychain.OTAAdmin.Get()
	if err != nil {
		return "", fmt.Errorf("키체인 읽기 실패: %w", err)
	}
	if token == "" {
		return "", fmt.Errorf("설정에 OTA 관리자 토큰이 없어 서버 기록을 지울 수 없습니다")
	}
	return a.deleteOnServer(ctx, ids), nil
}

// VehicleAction은 고른 차량을 stop, start, delete 한다. delete면 OTA 서버
// DB에서도 지우고 그 결과 한 줄을 돌려준다.
// 지우기는 fleet.DeleteChunk대씩 나눠 한다.
func (a *App) VehicleAction(action string, ids []string) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	if action != "delete" {
		return "", a.manager().Vehicles(ctx, action, ids)
	}
	if err := a.manager().DeleteVehicles(ctx, ids, a.deleteProgress("selected")); err != nil {
		return "", err
	}
	return a.deleteOnServer(ctx, ids), nil
}

// ---- 펌웨어 만들기 ----

// FirmwareProgress는 펌웨어 만들기 진행이다. firmware:progress 이벤트로 보낸다.
type FirmwareProgress struct {
	Done  int           `json:"done"`
	Total int           `json:"total"`
	File  firmware.File `json:"file"`
}

// GenerateFirmware는 차종(쉼표로 여러 개)×버전(쉼표로 여러 개)마다 sizeMB 크기의
// 가짜 펌웨어를 dir에 만들고 목록 firmware.csv를 쓴다. sign이면 파일마다 Vault
// Transit(firmware-signing)으로 서명하고, 받은 공개 키로 확인한 서명만 넣는다.
// 쓴 폴더는 다음 기본값으로 저장한다.
func (a *App) GenerateFirmware(models, versions string, sizeMB int, dir string, sign bool) ([]firmware.File, error) {
	r := firmware.Request{Models: firmware.Split(models), Versions: firmware.Split(versions), SizeMB: sizeMB, Dir: expandHome(strings.TrimSpace(dir))}
	if sign {
		r.Sign = a.firmwareSigner()
	}
	files, err := firmware.Generate(r, func(done, total int, f firmware.File) {
		runtime.EventsEmit(a.ctx, eventFW, FirmwareProgress{Done: done, Total: total, File: f})
	})
	if err != nil {
		return files, err
	}
	if c := a.config(); c.FirmwareDir != r.Dir {
		c.FirmwareDir = r.Dir
		if err := a.SaveConfig(c); err != nil {
			runtime.LogWarningf(a.ctx, "save firmware dir: %v", err)
		}
	}
	return files, nil
}

// firmwareSigner는 Vault로 서명하고, 처음 한 번 받은 공개 키로 서명을 확인한다.
// 서버도 같은 공개 키로 확인하므로 여기서 통과하면 등록에서 서명 때문에 막히지 않는다.
func (a *App) firmwareSigner() func(firmware.File) (string, string, error) {
	c := a.config()
	vc := &vaultsign.Client{
		Addr: c.VaultAddr, CACert: expandHome(c.VaultCACert),
		TokenFile: filepath.Join(vaultsign.OrbitDir(), "vault-token"),
		PAT:       keychain.GitHubPAT.Get,
	}
	var keys map[string]ed25519.PublicKey
	return func(f firmware.File) (string, string, error) {
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		payload := vaultsign.Payload(f.Model, f.Version, f.SHA256, f.Size)
		sig, err := vc.Sign(ctx, payload)
		if err != nil {
			return "", "", err
		}
		if keys == nil {
			if keys, err = vc.PublicKeys(ctx); err != nil {
				return "", "", fmt.Errorf("공개 키 조회: %w", err)
			}
		}
		if !vaultsign.Verify(keys[sig.KeyID], payload, sig) {
			return "", "", fmt.Errorf("Vault가 준 서명이 %s 공개 키로 확인되지 않는다", sig.KeyID)
		}
		return sig.KeyID, sig.Value, nil
	}
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

// ChooseFirmwareDir는 폴더 고르기 창을 띄운다. 취소하면 빈 문자열이다.
func (a *App) ChooseFirmwareDir() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "펌웨어 저장 폴더", DefaultDirectory: a.config().FirmwareDir, CanCreateDirectories: true,
	})
}

// RevealInFinder는 파일이나 폴더를 Finder(Windows는 탐색기)에서 보여 준다.
func (a *App) RevealInFinder(path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return reveal(path)
}

// ---- Grafana 구간 표시 ----

// OpenAnnotation은 지금 열려 있는(시작만 하고 마감하지 않은) 구간이다. 없으면 nil이다.
func (a *App) OpenAnnotation() (*store.Annotation, error) {
	an, ok, err := a.store.OpenAnnotation()
	if err != nil || !ok {
		return nil, err
	}
	return &an, nil
}

// StartAnnotation은 지금 시각에 Grafana 구간 시작을 남긴다. 태그는 loadtest라
// 대시보드의 "부하 시험" annotation에 보인다. text가 비면 기본 글을 쓴다.
// 이미 열린 구간이 있으면 새로 만들지 않는다.
func (a *App) StartAnnotation(text string) (*store.Annotation, error) {
	if open, err := a.OpenAnnotation(); err != nil || open != nil {
		if err == nil {
			err = fmt.Errorf("이미 시작한 구간이 있다: %s", open.Text)
		}
		return nil, err
	}
	g, ok := a.grafana()
	if !ok {
		return nil, fmt.Errorf("설정에 Grafana 토큰이 없다")
	}
	now := time.Now()
	if text = strings.TrimSpace(text); text == "" {
		text = "부하 시험 " + now.Format("01-02 15:04")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	id, err := g.Create(ctx, text, []string{"loadtest"}, now, time.Time{})
	if err != nil {
		return nil, err
	}
	an := store.Annotation{ID: id, Text: text, StartedAt: now.Unix()}
	if err := a.store.SaveOpenAnnotation(an); err != nil {
		return nil, fmt.Errorf("구간은 Grafana에 남겼지만(id %s) 앱에 기억하지 못했다: %w", id, err)
	}
	return &an, nil
}

// EndAnnotation은 열린 구간의 끝을 지금으로 바꿔 Grafana에 구간으로 남긴다.
func (a *App) EndAnnotation() error {
	an, ok, err := a.store.OpenAnnotation()
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("시작한 구간이 없다")
	}
	g, gok := a.grafana()
	if !gok {
		return fmt.Errorf("설정에 Grafana 토큰이 없다")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	if err := g.SetEnd(ctx, an.ID, time.Now()); err != nil {
		return err
	}
	return a.store.ClearOpenAnnotation()
}

// annotationTag는 이 앱이 남기는 구간의 태그다. 목록·삭제도 이 태그만 다룬다.
const annotationTag = "loadtest"

// annotationListLimit는 설정 화면에서 한 번에 불러오는 구간 수다.
const annotationListLimit = 200

// ListAnnotations는 Grafana에 남은 loadtest 구간과 핀을 최근 것부터 읽는다.
func (a *App) ListAnnotations() ([]grafana.Item, error) {
	g, ok := a.grafana()
	if !ok {
		return nil, fmt.Errorf("설정에 Grafana 토큰이 없다")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	ranges, err := g.List(ctx, annotationTag, annotationListLimit)
	if err != nil {
		return nil, err
	}
	pins, err := g.List(ctx, pinTag, annotationListLimit)
	if err != nil {
		return nil, err
	}
	return mergeByTime(ranges, pins), nil
}

// DeleteAnnotations는 고른 구간을 Grafana에서 지우고 지운 수를 돌려준다. 하나가
// 실패해도 나머지는 지우고, 실패는 모아서 알린다. 지운 것 중에 앱이 열어 둔
// 구간이 있으면 앱의 기억도 지워 위쪽 버튼이 구간 시작으로 돌아간다.
func (a *App) DeleteAnnotations(ids []int64) (int, error) {
	g, ok := a.grafana()
	if !ok {
		return 0, fmt.Errorf("설정에 Grafana 토큰이 없다")
	}
	open, hasOpen, err := a.store.OpenAnnotation()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	deleted := 0
	var fails []string
	for _, id := range ids {
		if err := g.Delete(ctx, id); err != nil {
			fails = append(fails, fmt.Sprintf("%d: %v", id, err))
			continue
		}
		deleted++
		if hasOpen && open.ID == strconv.FormatInt(id, 10) {
			if err := a.store.ClearOpenAnnotation(); err != nil {
				fails = append(fails, fmt.Sprintf("%d: 앱의 열린 구간 기억 지우기 실패: %v", id, err))
			}
		}
	}
	if len(fails) > 0 {
		return deleted, fmt.Errorf("%d개 실패: %s", len(fails), strings.Join(fails, "; "))
	}
	return deleted, nil
}

// ---- 로그 ----

// FollowLogs는 차량 한 대의 로그를 logs:line 이벤트로 보낸다. 다른 차량을
// 보고 있었으면 그 스트림은 끝낸다.
func (a *App) FollowLogs(id string) {
	a.StopLogs()
	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	a.stopLogs = cancel
	a.mu.Unlock()
	go func() {
		err := a.manager().FollowLogs(ctx, id, func(line string) {
			runtime.EventsEmit(a.ctx, eventLog, fleet.LogLine{Vehicle: id, Line: line})
		})
		if err != nil {
			runtime.EventsEmit(a.ctx, eventLog, fleet.LogLine{Vehicle: id, Line: "[로그 끊김] " + err.Error()})
		}
	}()
}

// StopLogs는 로그 따라 읽기를 끝낸다.
func (a *App) StopLogs() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopLogs != nil {
		a.stopLogs()
		a.stopLogs = nil
	}
}

// BatchErrors는 묶음의 최근 경고·오류 로그를 모은다.
func (a *App) BatchErrors(batch string, sinceMinutes int) ([]fleet.LogLine, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
	defer cancel()
	return a.manager().BatchErrors(ctx, batch, sinceMinutes)
}

// ---- 장애 주입 ----

func (a *App) injector() faults.Injector {
	return faults.Injector{Runner: a.runner(), Netshoot: a.config().NetshootImage}
}

// FaultResult는 장애 주입 결과다.
type FaultResult struct {
	OK     int `json:"ok"`
	Failed int `json:"failed"`
}

func (a *App) runFault(script string) (FaultResult, error) {
	// 실행 서버가 걸 때와 같은 시간이다.
	ctx, cancel := context.WithTimeout(a.ctx, runapi.FaultTimeout)
	defer cancel()
	ok, failed, err := a.injector().Run(ctx, script)
	return FaultResult{OK: ok, Failed: failed}, err
}

// InjectNetem은 고른 차량에 지연·손실·대역 제한을 건다. durationSec이 0보다
// 크면 그 시간 뒤 io에서 스스로 푼다. 실행 서버를 쓰면 서버에 맡긴다.
func (a *App) InjectNetem(ids []string, n faults.Netem, durationSec int) (FaultResult, error) {
	if a.config().UseRunServer {
		return a.serverFault(runapi.FaultRequest{Action: runapi.FaultNetem, IDs: ids, Netem: n, ClearAfterSec: durationSec})
	}
	script, err := faults.NetemScript(ids, n, a.config().NetshootImage)
	if err != nil {
		return FaultResult{}, err
	}
	return a.runFault(script + faults.Later(durationSec, faults.ClearNetemScript(ids, a.config().NetshootImage)))
}

// InjectVerifyFault는 고른 차량에 설치 검증 실패(서명 불일치·모르는 키·해시 불일치)를
// 일으킨다. 대기 중인 차량만 바꾸고, 켜져 있던 차량은 다시 켜 바로 검증하게 한다.
func (a *App) InjectVerifyFault(ids []string, f fleet.VerifyFault) (fleet.VerifyFaultResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	return a.manager().InjectVerifyFault(ctx, ids, f)
}

// PowerCut은 고른 차량 가운데 그 순간 설치 중인 차량을 강제로 끄고 afterSec초 뒤 다시 켠다.
func (a *App) PowerCut(ids []string, afterSec int) (fleet.PowerCutResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	return a.manager().PowerCut(ctx, ids, afterSec)
}

// CorruptFirmware는 고른 차량 가운데 설치 중인 차량을 끄고 받은 펌웨어 파일을 손상시킨 뒤 다시 켠다.
func (a *App) CorruptFirmware(ids []string) (fleet.CorruptResult, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	return a.manager().CorruptFirmware(ctx, ids)
}

// ClearNetem은 지연·손실을 지운다. 실행 서버를 쓰면 서버에 맡긴다.
func (a *App) ClearNetem(ids []string) (FaultResult, error) {
	if a.config().UseRunServer {
		return a.serverFault(runapi.FaultRequest{Action: runapi.FaultClearNetem, IDs: ids})
	}
	return a.runFault(faults.ClearNetemScript(ids, a.config().NetshootImage))
}

// Disconnect는 고른 차량의 네트워크를 끊는다. durationSec이 0보다 크면 그 시간
// 뒤 io에서 원래 네트워크에 스스로 다시 붙인다.
func (a *App) Disconnect(ids []string, durationSec int) (FaultResult, error) {
	return a.runFault(faults.DisconnectScript(ids) + faults.Later(durationSec, a.reconnectScript(ids)))
}

// Reconnect는 끊은 차량을 원래 네트워크에 다시 붙인다.
func (a *App) Reconnect(ids []string) (FaultResult, error) {
	return a.runFault(a.reconnectScript(ids))
}

func (a *App) reconnectScript(ids []string) string {
	a.mu.Lock()
	nets := map[string]string{}
	for _, v := range a.lastStatus.Vehicles {
		nets[v.ID] = v.Network
	}
	a.mu.Unlock()
	return faults.ReconnectScript(ids, func(id string) string { return nets[id] })
}

// KillAndRestart는 고른 차량을 강제로 죽이고 afterSec초 뒤 다시 켠다.
func (a *App) KillAndRestart(ids []string, afterSec int) error {
	ctx, cancel := context.WithTimeout(a.ctx, time.Duration(afterSec+120)*time.Second)
	defer cancel()
	_, err := a.runner().Run(ctx, faults.KillScript(ids, afterSec))
	return err
}
